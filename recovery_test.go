package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHardExitRecoveryHelper(t *testing.T) {
	root := os.Getenv("TINY_RECOVERY_FIXTURE")
	if root == "" {
		return
	}
	a := newApp()
	if err := a.loadStore(filepath.Join(root, "data")); err != nil {
		t.Fatal(err)
	}
	cfg := Config{BaseURL: os.Getenv("TINY_RECOVERY_PROVIDER"), Model: "fixture", Workspace: root, Mode: "native", Context: 8192, Output: 1024, Steps: 4, AllowEdits: true, ToolChars: 3000, Timeout: 10}
	a.run(context.Background(), cfg, "edit one, then two, then three", func(e Event) {
		a.record(e)
		// The first edit is already durable. A hard exit before the second
		// executes simulates the unknown-outcome window. No defer gets to run.
		if e.Kind == "tool" && e.Path == "two.txt" {
			os.Exit(73)
		}
	})
	t.Fatal("fixture did not reach hard-exit boundary")
}

func TestHardExitRecoveryPreservesNativeBatch(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"one.txt", "two.txt", "three.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var requests atomic.Int32
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			calls := []map[string]any{}
			for i, name := range []string{"one.txt", "two.txt", "three.txt"} {
				b, _ := json.Marshal(ToolArgs{Op: "edit", Path: name, Old: "old", New: "new"})
				calls = append(calls, map[string]any{"index": i, "id": name, "type": "function", "function": map[string]string{"name": "workspace", "arguments": string(b)}})
			}
			b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": map[string]any{"tool_calls": calls}, "finish_reason": "tool_calls"}}})
			sendSSE(w, string(b))
			return
		}
		var body struct {
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		checkRecoveredGroup(t, body.Messages)
		sendSSE(w, `{"choices":[{"index":0,"delta":{"content":"Recovered; inspect files first."},"finish_reason":"stop"}]}`)
	}))
	defer p.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^TestHardExitRecoveryHelper$")
	cmd.Env = append(os.Environ(), "TINY_RECOVERY_FIXTURE="+root, "TINY_RECOVERY_PROVIDER="+p.URL)
	out, err := cmd.CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 73 {
		t.Fatalf("expected hard exit 73, got %v %s", err, out)
	}
	if requests.Load() != 1 {
		t.Fatalf("unexpected provider calls: %d", requests.Load())
	}
	assertFiles := func() {
		t.Helper()
		for name, want := range map[string]string{"one.txt": "new", "two.txt": "old", "three.txt": "old"} {
			b, e := os.ReadFile(filepath.Join(root, name))
			if e != nil || string(b) != want {
				t.Fatalf("%s: %q %v", name, b, e)
			}
		}
	}
	assertFiles()
	a := newApp()
	if e := a.loadStore(filepath.Join(root, "data")); e != nil {
		t.Fatal(e)
	}
	checkRecoveredGroup(t, a.history)
	events := a.activeLocked().Events
	if len(events) == 0 || events[len(events)-1].Kind != "recovery" || !strings.Contains(events[len(events)-1].Text, "one.txt：成功") || !strings.Contains(events[len(events)-1].Text, "two.txt：结果未知") || !strings.Contains(events[len(events)-1].Text, "three.txt：尚未执行") {
		t.Fatalf("recovery notice missing or inaccurate: %#v", events)
	}
	a2 := newApp()
	if e := a2.loadStore(filepath.Join(root, "data")); e != nil {
		t.Fatal(e)
	}
	count := 0
	for _, e := range a2.activeLocked().Events {
		if e.Kind == "recovery" {
			count++
		}
	}
	if count != 1 || requests.Load() != 1 {
		t.Fatalf("reopened repeatedly or auto replayed: %d %d", count, requests.Load())
	}
	assertFiles()
	cfg := Config{BaseURL: p.URL, Model: "fixture", Workspace: root, Mode: "native", Context: 8192, Output: 1024, Steps: 1, AllowEdits: true, ToolChars: 3000, Timeout: 10}
	a2.run(context.Background(), cfg, "resume; inspect before repeating", func(e Event) {})
	if requests.Load() != 2 {
		t.Fatalf("resume requests: %d", requests.Load())
	}
	assertFiles()
}
func checkRecoveredGroup(t *testing.T, messages []Message) {
	t.Helper()
	for i, m := range messages {
		if len(m.ToolCalls) != 3 {
			continue
		}
		if i+3 >= len(messages) {
			t.Fatal("incomplete native group")
		}
		for j, prefix := range []string{"OK: one.txt updated", "UNKNOWN:", "NOT RUN:"} {
			result := messages[i+j+1]
			if result.Role != "tool" || result.ToolID != m.ToolCalls[j].ID || !strings.HasPrefix(result.Content, prefix) {
				t.Fatalf("call %d: %#v", j, result)
			}
		}
		return
	}
	t.Fatal("missing recovered native call group")
}

func TestCheckpointFailureDoesNotExecuteMutation(t *testing.T) {
	root := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "note.txt"), []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("model called despite unsavable checkpoint")
		w.WriteHeader(500)
	}))
	defer p.Close()
	a := newApp()
	a.storePath = filepath.Join(root, "note.txt", "state.json")
	var reported bool
	a.run(context.Background(), Config{BaseURL: p.URL, Model: "fixture", Workspace: root, Mode: "native", Context: 8192, Output: 1024, Steps: 1, AllowEdits: true, ToolChars: 3000, Timeout: 10}, "edit", func(e Event) {
		if e.Kind == "error" && strings.Contains(e.Text, "无法保存") {
			reported = true
		}
	})
	if !reported {
		t.Fatal("storage failure not shown")
	}
	b, _ := os.ReadFile(filepath.Join(root, "note.txt"))
	if string(b) != "old" {
		t.Fatal("unexpected mutation")
	}
}

func TestCheckpointFailureBetweenModelAndTool(t *testing.T) {
	root := t.TempDir()
	note := filepath.Join(root, "note.txt")
	if e := os.WriteFile(note, []byte("old"), 0600); e != nil {
		t.Fatal(e)
	}
	a := newApp()
	if e := a.loadStore(filepath.Join(root, "data")); e != nil {
		t.Fatal(e)
	}
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.storePath = filepath.Join(note, "state.json")
		a.mu.Unlock()
		sendSSE(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"bad","type":"function","function":{"name":"workspace","arguments":"{\\\"op\\\":\\\"edit\\\",\\\"path\\\":\\\"note.txt\\\",\\\"old\\\":\\\"old\\\",\\\"new\\\":\\\"new\\\"}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer p.Close()
	var attempted, reported bool
	a.run(context.Background(), Config{BaseURL: p.URL, Model: "fixture", Workspace: root, Mode: "native", Context: 8192, Output: 1024, Steps: 1, AllowEdits: true, ToolChars: 3000, Timeout: 10}, "edit", func(e Event) {
		if e.Kind == "tool" {
			attempted = true
		}
		if e.Kind == "error" && strings.Contains(e.Text, "无法保存工具检查点") {
			reported = true
		}
	})
	b, _ := os.ReadFile(note)
	if attempted || !reported || string(b) != "old" {
		t.Fatalf("mutation checkpoint failed open: %v %v %q", attempted, reported, b)
	}
}
