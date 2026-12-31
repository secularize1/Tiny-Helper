package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkspaceBoundaries(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("old"), 0644)
	os.WriteFile(filepath.Join(root, ".env"), []byte("secret"), 0600)
	os.WriteFile(filepath.Join(outside, "private"), []byte("never"), 0600)
	w, err := newWorkspace(root, 2000, 60)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../private", filepath.Join(outside, "private"), ".env", "x/../.env"} {
		if _, e := w.resolve(p, false); e == nil {
			t.Fatalf("escaped: %s", p)
		}
	}
	if os.Symlink(outside, filepath.Join(root, "escape")) == nil {
		if _, e := w.resolve("escape/private", false); e == nil {
			t.Fatal("symlink escape")
		}
	}
	no := func(a, b, c string) bool { return false }
	yes := func(a, b, c string) bool { return true }
	if v := w.execute(context.Background(), ToolArgs{Op: "edit", Path: "a.txt", Old: "old", New: "new"}, false, no); !strings.Contains(v, "DENIED") {
		t.Fatal(v)
	}
	if v := w.execute(context.Background(), ToolArgs{Op: "edit", Path: "a.txt", Old: "old", New: "new"}, false, yes); !strings.Contains(v, "OK") {
		t.Fatal(v)
	}
	raw, _ := os.ReadFile(filepath.Join(root, "a.txt"))
	if string(raw) != "new" {
		t.Fatal(string(raw))
	}
	if v := w.execute(context.Background(), ToolArgs{Op: "run", Command: "echo NEVER"}, false, no); !strings.Contains(v, "DENIED") {
		t.Fatal(v)
	}
	if v := w.execute(context.Background(), ToolArgs{Op: "run", Command: "echo HELPER_OK"}, false, yes); !strings.Contains(v, "HELPER_OK") {
		t.Fatal(v)
	}
	if v := w.execute(context.Background(), ToolArgs{Op: "search", Path: ".", Query: "secret"}, false, no); strings.Contains(v, ".env") {
		t.Fatal(v)
	}
}

func TestCompactionAndPreset(t *testing.T) {
	c := Config{Mode: "native", Context: 8192, Output: 1024}
	preset := estimate([]Message{{Role: "system", Content: promptFor(c)}}, c.Mode)
	// Separate read/write/edit contracts are worth a small fixed cost; still below 735 tokens including the local shell and explicit write policy.
	if preset > 735 {
		t.Fatalf("preset too large: %d", preset)
	}
	history := []Message{{Role: "user", Content: strings.Repeat("old", 2000)}, {Role: "assistant", Content: strings.Repeat("old", 2000)}}
	current := []Message{{Role: "user", Content: "current task"}, {Role: "assistant", Content: "", ToolCalls: []Call{{ID: "call", Type: "function", Function: Function{Name: "workspace", Arguments: "{}"}}}}, {Role: "tool", ToolID: "call", Content: strings.Repeat("x", 10000)}}
	out, n, e := compact(history, current, c, 2000)
	if e != nil {
		t.Fatal(e)
	}
	if n == 0 || estimate(out, c.Mode) > 2000 {
		t.Fatal("did not compact")
	}
	if out[1].Content != "current task" || out[len(out)-1].ToolID != "call" {
		t.Fatal("broken message group")
	}
	if _, _, e = compact(nil, []Message{{Role: "user", Content: strings.Repeat("x", 20000)}}, c, 2000); e == nil {
		t.Fatal("silently truncated user")
	}
	t.Logf("preset estimate %d tokens, schema bytes %d", preset, len(toolSchema))
}

func postLocal(t *testing.T, server *httptest.Server, a *App, path string, v any) *http.Response {
	t.Helper()
	b, _ := json.Marshal(v)
	req, _ := http.NewRequest("POST", server.URL+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Tiny-Token", a.token)
	res, e := server.Client().Do(req)
	if e != nil {
		t.Fatal(e)
	}
	return res
}
func sendSSE(w http.ResponseWriter, chunks ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, c := range chunks {
		fmt.Fprintf(w, "data: %s\n\n", c)
		w.(http.Flusher).Flush()
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}
func TestAgentEndToEnd(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("one"), 0644)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-key" {
			t.Error("missing provider auth")
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/v1/models" {
			writeJSON(w, 200, map[string]any{"data": []ModelInfo{{ID: "fixture-model", Context: 16384, Output: 4096}}})
			return
		}
		var body struct {
			Messages []Message       `json:"messages"`
			Tools    json.RawMessage `json:"tools"`
			Max      int             `json:"max_tokens"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		if len(body.Tools) == 0 || body.Max != 1024 {
			t.Errorf("wrong request: %+v", body)
		}
		switch calls.Add(1) {
		case 1:
			sendSSE(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","type":"function","function":{"name":"workspace","arguments":"{\"op\":\"read\","}}]}}]}`, `{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"path\":\"a.txt\"}"}}]},"finish_reason":"tool_calls"}]}`)
		case 2:
			if !strings.Contains(body.Messages[len(body.Messages)-1].Content, "one") {
				t.Error("tool result missing")
			}
			sendSSE(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c2","type":"function","function":{"name":"workspace","arguments":"{\"op\":\"edit\",\"path\":\"a.txt\",\"old\":\"one\",\"new\":\"two\"}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			if !strings.Contains(body.Messages[len(body.Messages)-1].Content, "OK:") {
				t.Error("edit result missing")
			}
			sendSSE(w, `{"choices":[{"delta":{"content":"Verified."},"finish_reason":"stop"}]}`, `{"choices":[],"usage":{"prompt_tokens":200,"completion_tokens":5,"total_tokens":205}}`)
		}
	}))
	defer provider.Close()
	a := newApp()
	local := httptest.NewServer(a.handler())
	defer local.Close()
	res, _ := http.Get(local.URL + "/api/info")
	if res.StatusCode != 401 {
		t.Fatal("unauthenticated", res.StatusCode)
	}
	res.Body.Close()
	c := Config{BaseURL: provider.URL + "/v1", APIKey: "fixture-key", Model: "fixture-model", Workspace: root, Context: 16384, Output: 1024, Mode: "native", Steps: 6, ToolChars: 3000, Timeout: 10}
	res = postLocal(t, local, a, "/api/models", c)
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	res.Body.Close()
	res = postLocal(t, local, a, "/api/run", RunInput{Config: c, Prompt: "Read and change a.txt"})
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	scan := bufio.NewScanner(res.Body)
	gotApproval, gotDone, gotText := false, false, false
	for scan.Scan() {
		var e Event
		if err := json.Unmarshal(scan.Bytes(), &e); err != nil {
			t.Fatal(err)
		}
		switch e.Kind {
		case "approval":
			gotApproval = true
			approved := postLocal(t, local, a, "/api/approve", map[string]any{"id": e.ID, "allow": true})
			if approved.StatusCode != 200 {
				t.Fatal(approved.Status)
			}
			approved.Body.Close()
		case "done":
			gotDone = true
		case "text":
			gotText = gotText || strings.Contains(e.Text, "Verified.")
		case "error":
			t.Fatal(e.Text)
		}
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(root, "a.txt"))
	if !gotApproval || !gotDone || !gotText || string(b) != "two" {
		t.Fatalf("approval=%v done=%v text=%v file=%s", gotApproval, gotDone, gotText, b)
	}
}

func TestNoToolOnIncompleteStream(t *testing.T) {
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"workspace","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`+"\n\n")
	}))
	defer p.Close()
	a := newApp()
	c := Config{BaseURL: p.URL, Model: "m", Mode: "native", Output: 128}
	if _, _, _, e := a.completion(context.Background(), c, []Message{{Role: "user", Content: "x"}}, func(Event) {}); e == nil {
		t.Fatal("incomplete stream accepted")
	}
}
func TestApprovalStop(t *testing.T) {
	a := newApp()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() { done <- a.approval(ctx, func(Event) { cancel() }, "run", ".", "x") }()
	select {
	case v := <-done:
		if v {
			t.Fatal("cancel approved")
		}
	case <-time.After(time.Second):
		t.Fatal("approval did not cancel")
	}
}
func TestRemoteHTTPDenied(t *testing.T) {
	if _, e := cleanConfig(Config{BaseURL: "http://example.org/v1"}); e == nil {
		t.Fatal("remote plaintext accepted")
	}
}
func TestPlainChatNoTools(t *testing.T) {
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if bytes.Contains(b, []byte("\"tools\"")) {
			t.Error("chat unexpectedly has tools")
		}
		sendSSE(w, `{"choices":[{"delta":{"content":"Hi"},"finish_reason":"stop"}]}`)
	}))
	defer p.Close()
	a := newApp()
	c := Config{BaseURL: p.URL, Model: "x", Mode: "chat", Output: 256}
	m, _, _, e := a.completion(context.Background(), c, []Message{{Role: "user", Content: "Hi"}}, func(Event) {})
	if e != nil || m.Content != "Hi" {
		t.Fatal(m, e)
	}
}
