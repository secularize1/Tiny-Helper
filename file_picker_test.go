package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFilePickerMetadataAndRestrictions(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{"src/main.go": "package main", "notes/中文 空格.txt": "private-fixture-content", ".env": "key", "nested/credentials.json": "secret", ".ssh/config": "secret", ".codex/session": "secret", "node_modules/pkg/index.js": "dependency", "build/out.txt": "artifact", "README.md": "readme"}
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte(content), 0600); e != nil {
			t.Fatal(e)
		}
	}
	outside := t.TempDir()
	_ = os.WriteFile(filepath.Join(outside, "outside.txt"), []byte("outside secret"), 0600)
	_ = os.Symlink(outside, filepath.Join(root, "link"))
	w, e := newWorkspace(root, 5000, 5)
	if e != nil {
		t.Fatal(e)
	}
	result, e := w.pickFiles(context.Background(), "", 200, 20000)
	if e != nil {
		t.Fatal(e)
	}
	got := map[string]int64{}
	for _, f := range result.Files {
		got[f.Path] = f.Size
	}
	if len(got) != 3 || got["src/main.go"] != int64(len(files["src/main.go"])) || got["notes/中文 空格.txt"] != int64(len(files["notes/中文 空格.txt"])) || got["README.md"] == 0 {
		t.Fatalf("unexpected file metadata: %#v", got)
	}
	result, e = w.pickFiles(context.Background(), "MAIN.GO", 200, 20000)
	if e != nil || len(result.Files) != 1 || result.Files[0].Path != "src/main.go" {
		t.Fatalf("query: %v %#v", e, result)
	}
	result, e = w.pickFiles(context.Background(), "", 1, 20000)
	if e != nil || !result.Limited || len(result.Files) != 1 {
		t.Fatalf("unbounded output: %v %#v", e, result)
	}
	result, e = w.pickFiles(context.Background(), "nomatch", 200, 1)
	if e != nil || !result.Limited || len(result.Files) != 0 {
		t.Fatalf("unbounded scan: %v %#v", e, result)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = w.pickFiles(ctx, "", 200, 20000); !errors.Is(e, context.Canceled) {
		t.Fatalf("cancel not honored: %v", e)
	}
}
func TestFilePickerAPIActiveChatAndNoContent(t *testing.T) {
	root := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "data.txt"), []byte("private-content-do-not-return"), 0600); e != nil {
		t.Fatal(e)
	}
	a := newApp()
	a.activeLocked().Config.Workspace = root
	id := a.state.Active
	s := httptest.NewServer(a.handler())
	defer s.Close()
	r := postLocal(t, s, a, "/api/workspace/files", map[string]string{"chatID": id, "query": "data"})
	body, e := io.ReadAll(r.Body)
	r.Body.Close()
	if e != nil || r.StatusCode != 200 || strings.Contains(string(body), "private-content") || strings.Contains(string(body), root) {
		t.Fatalf("unexpected response: %d %q %v", r.StatusCode, body, e)
	}
	var result FilePickerResults
	if e = json.Unmarshal(body, &result); e != nil || len(result.Files) != 1 || result.Files[0].Path != "data.txt" {
		t.Fatalf("metadata: %v %#v", e, result)
	}
	r = postLocal(t, s, a, "/api/workspace/files", map[string]string{"chatID": "stale"})
	r.Body.Close()
	if r.StatusCode != 409 {
		t.Fatalf("stale chat listed: %d", r.StatusCode)
	}
	a.mu.Lock()
	a.activeLocked().Config.Mode = "chat"
	a.mu.Unlock()
	r = postLocal(t, s, a, "/api/workspace/files", map[string]string{"chatID": id})
	r.Body.Close()
	if r.StatusCode != 409 {
		t.Fatalf("chat-only mode listed: %d", r.StatusCode)
	}
}

func TestSelectWorkspaceIsolatedAndTransactional(t *testing.T) {
	a := newApp()
	if e := a.loadStore(t.TempDir()); e != nil {
		t.Fatal(e)
	}
	previous := a.publicLocked()
	root := t.TempDir()
	marker := filepath.Join(root, "keep.txt")
	if e := os.WriteFile(marker, []byte("user file"), 0600); e != nil {
		t.Fatal(e)
	}
	s := httptest.NewServer(a.handler())
	defer s.Close()
	choose := func(id, path string, want int) {
		t.Helper()
		r := postLocal(t, s, a, "/api/workspace/select", map[string]string{"chatID": id, "path": path})
		defer r.Body.Close()
		if r.StatusCode != want {
			b, _ := io.ReadAll(r.Body)
			t.Fatalf("select %q: HTTP %d not %d %s", path, r.StatusCode, want, b)
		}
	}
	missing := postLocal(t, s, a, "/api/workspace/select", map[string]string{"chatID": previous.Active})
	missing.Body.Close()
	if missing.StatusCode != 400 {
		t.Fatal("missing path accepted")
	}
	choose(previous.Active, "relative", 400)
	choose(previous.Active, filepath.Join(root, "missing"), 400)
	choose(previous.Active, marker, 400)
	choose("stale", root, 409)
	if a.publicLocked().Config != previous.Config {
		t.Fatal("invalid selection changed config")
	}
	a.mu.Lock()
	a.busy = true
	a.mu.Unlock()
	choose(previous.Active, root, 409)
	a.mu.Lock()
	a.busy = false
	a.mu.Unlock()
	choose(previous.Active, root, 200)
	canonical, e := filepath.EvalSymlinks(root)
	if e != nil {
		t.Fatal(e)
	}
	expected := previous.Config
	expected.Workspace = canonical
	if a.publicLocked().Config != expected {
		t.Fatal("workspace selection changed unrelated parameters")
	}
	// A storage failure must leave the prior project in use.
	a.storePath = filepath.Join(marker, "state.json")
	choose(previous.Active, "", 500)
	if a.publicLocked().Config != expected {
		t.Fatal("failed save changed workspace")
	}
	a.storePath = ""
	choose(previous.Active, "", 200)
	if a.publicLocked().Config.Workspace != "" {
		t.Fatal("clear selection failed")
	}
	if b, e := os.ReadFile(marker); e != nil || string(b) != "user file" {
		t.Fatal("project content changed", e)
	}
}
