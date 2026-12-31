package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestEditPermissionFreshDefaultAndStoredFalse(t *testing.T) {
	root := t.TempDir()
	a := newApp()
	if e := a.loadStore(root); e != nil {
		t.Fatal(e)
	}
	if !a.activeLocked().Config.AllowEdits {
		t.Fatal("fresh default not automatic")
	}
	local := httptest.NewServer(a.handler())
	cfg := a.activeLocked().Config
	cfg.ChatID = a.state.Active
	cfg.AllowEdits = false
	res := postLocal(t, local, a, "/api/chat/settings", cfg)
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	res.Body.Close()
	if a.activeLocked().Config.AllowEdits {
		t.Fatal("manual false not respected")
	}
	res = postLocal(t, local, a, "/api/chat/new", map[string]string{})
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	res.Body.Close()
	if a.activeLocked().Config.AllowEdits {
		t.Fatal("new chat failed to inherit manual permission")
	}
	local.Close()
	reloaded := newApp()
	if e := reloaded.loadStore(root); e != nil {
		t.Fatal(e)
	}
	for _, chat := range reloaded.state.Chats {
		if chat.Config.AllowEdits {
			t.Fatal("stored manual false migrated to automatic")
		}
	}
	reopened := httptest.NewServer(reloaded.handler())
	defer reopened.Close()
	ids := []string{reloaded.state.Chats[0].ID, reloaded.state.Chats[1].ID}
	for _, id := range ids {
		r := postLocal(t, reopened, reloaded, "/api/chat/delete", map[string]string{"id": id})
		if r.StatusCode != 200 {
			t.Fatal(r.Status)
		}
		r.Body.Close()
	}
	if len(reloaded.state.Chats) != 1 || reloaded.activeLocked().Config.AllowEdits {
		t.Fatal("last-chat replacement silently escalated manual permission")
	}
	// An older serialized chat without the field remains conservative too.
	legacy := t.TempDir()
	encoded, _ := json.Marshal(reloaded.state)
	encoded = bytes.ReplaceAll(encoded, []byte(`,"allowEdits":false`), nil)
	if bytes.Contains(encoded, []byte("allowEdits")) {
		t.Fatal("legacy fixture didn't omit flag")
	}
	if e := os.WriteFile(filepath.Join(legacy, "state.json"), encoded, 0600); e != nil {
		t.Fatal(e)
	}
	old := newApp()
	if e := old.loadStore(legacy); e != nil {
		t.Fatal(e)
	}
	if old.activeLocked().Config.AllowEdits {
		t.Fatal("legacy no-flag chat unexpectedly escalated")
	}
}

func TestFreshDefaultWritesAndEditsWithVerifiedFileChanges(t *testing.T) {
	root := t.TempDir()
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			contractTool(w, "create", `{"path":"default.txt","text":"before\n"}`, "write_file")
		case 2:
			contractTool(w, "edit", `{"path":"default.txt","old":"before","new":"after"}`, "edit_file")
		default:
			sendSSE(w, `{"choices":[{"delta":{"content":"Verified."},"finish_reason":"stop"}]}`)
		}
	}))
	defer provider.Close()
	a := newApp()
	c := a.activeLocked().Config
	if !c.AllowEdits {
		t.Fatal("fresh active chat not auto")
	}
	c.BaseURL = provider.URL
	c.Model = "fixture"
	c.Workspace = root
	local := httptest.NewServer(a.handler())
	defer local.Close()
	raw, _ := json.Marshal(RunInput{Config: c, Prompt: "Write default.txt then edit it."})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, local.URL+"/api/run", bytes.NewReader(raw))
	req.Header.Set("X-Tiny-Token", a.token)
	res, e := http.DefaultClient.Do(req)
	if e != nil {
		t.Fatal(e)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	scan := bufio.NewScanner(res.Body)
	changes := 0
	done := false
	for scan.Scan() {
		var ev Event
		if e = json.Unmarshal(scan.Bytes(), &ev); e != nil {
			t.Fatal(e)
		}
		switch ev.Kind {
		case "approval":
			cancel()
			t.Fatal("ordinary default edit unexpectedly interrupted by approval")
		case "file_change":
			if ev.Change == nil || ev.Path != "default.txt" || !ev.Change.Exact {
				t.Fatal("missing verified actual file diff")
			}
			changes++
		case "done":
			done = true
		}
	}
	if e = scan.Err(); e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(filepath.Join(root, "default.txt"))
	if e != nil || string(data) != "after\n" || changes != 2 || !done {
		t.Fatalf("unexpected actual result %q changes=%d done=%t", data, changes, done)
	}
}

func TestDefaultAutoEditsKeepCommandAndWorkspaceGuards(t *testing.T) {
	root := t.TempDir()
	w, _ := newWorkspace(root, 5000, 10)
	approvals := 0
	deny := func(op, path, detail string) bool { approvals++; return false }
	if got := w.execute(context.Background(), ToolArgs{Op: "run", Command: "echo never executed"}, defaultConfig().AllowEdits, deny); !strings.HasPrefix(got, "DENIED:") || approvals != 1 {
		t.Fatalf("command approval gate changed: %s", got)
	}
	if got := w.execute(context.Background(), ToolArgs{Op: "write", Path: "../outside.txt", Text: "denied"}, defaultConfig().AllowEdits, deny); !strings.HasPrefix(got, "ERROR:") || approvals != 1 {
		t.Fatalf("workspace boundary changed: %s", got)
	}
	before := "# One\nstatus: pending\n\n# Two\nstatus: pending\n"
	path := filepath.Join(root, "note.md")
	_ = os.WriteFile(path, []byte(before), 0600)
	w.taskPrompt = "把 note.md 里面 Two 小节的 status 从 pending 改为 ready，One 小节原样保留。"
	got := w.execute(context.Background(), ToolArgs{Op: "edit", Path: "note.md", Old: "status: pending", New: "status: ready"}, defaultConfig().AllowEdits, deny)
	after, _ := os.ReadFile(path)
	if !strings.HasPrefix(got, "DENIED:") || approvals != 2 || string(after) != before {
		t.Fatalf("explicit ambiguous section candidate bypassed approval: %s", got)
	}
}
