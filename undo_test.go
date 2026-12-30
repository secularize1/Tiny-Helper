package main

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setupUndo(t *testing.T) (*App, *Workspace, string) {
	t.Helper()
	root := t.TempDir()
	p := filepath.Join(root, "note.txt")
	if e := os.WriteFile(p, []byte("old\n"), 0600); e != nil {
		t.Fatal(e)
	}
	a := newApp()
	if e := a.loadStore(t.TempDir()); e != nil {
		t.Fatal(e)
	}
	a.activeLocked().Config.Workspace = root
	w, e := newWorkspace(root, 1000, 60)
	if e != nil {
		t.Fatal(e)
	}
	a.project = w.root
	a.mode = "native"
	w.onUndo = func(c UndoCandidate) string { return a.registerUndo(root, c) }
	return a, w, p
}
func changeForUndo(t *testing.T, a *App, w *Workspace, old, new string) string {
	t.Helper()
	id := ""
	out := w.executeWithProgress(context.Background(), ToolArgs{Op: "edit", Path: "note.txt", Old: old, New: new}, true, nil, nil, func(path string, c FileChange, d string) {
		id = c.UndoID
		a.record(Event{Kind: "file_change", Path: path, Text: d, Change: &c})
	})
	if !strings.HasPrefix(out, "OK:") || id == "" {
		t.Fatalf("undo not registered: %q %q", out, id)
	}
	return id
}
func TestUndoRestoresOnlyConfirmedLatestExistingFile(t *testing.T) {
	a, w, path := setupUndo(t)
	first := changeForUndo(t, a, w, "old", "first")
	latest := changeForUndo(t, a, w, "first", "second")
	if first == latest || len(a.publicLocked().UndoIDs) != 1 || a.undoBytes != len("first\n") {
		t.Fatal("latest backup not bounded")
	}
	s := httptest.NewServer(a.handler())
	defer s.Close()
	chatID := a.state.Active
	for _, request := range []map[string]any{
		{"chatID": chatID, "undoID": latest, "confirm": false},
		{"chatID": "different", "undoID": latest, "confirm": true},
		{"chatID": chatID, "undoID": first, "confirm": true},
	} {
		r := postLocal(t, s, a, "/api/workspace/undo", request)
		r.Body.Close()
		if r.StatusCode != 409 {
			t.Fatalf("invalid undo accepted %d", r.StatusCode)
		}
	}
	r := postLocal(t, s, a, "/api/workspace/undo", map[string]any{"chatID": chatID, "undoID": latest, "confirm": true})
	var response struct {
		State   PublicState
		Warning string
	}
	_ = json.NewDecoder(r.Body).Decode(&response)
	r.Body.Close()
	b, e := os.ReadFile(path)
	if r.StatusCode != 200 || e != nil || string(b) != "first\n" || len(response.State.UndoIDs) != 0 || len(a.undoEntries) != 0 {
		t.Fatalf("undo did not restore: %d %q %v %#v", r.StatusCode, b, e, response)
	}
	events := response.State.Events
	if len(events) < 3 || events[len(events)-1].Kind != "file_undo" || !strings.Contains(events[len(events)-1].Text, "+ first") {
		t.Fatal("undo audit missing")
	}
	if len(a.history) < 2 || !strings.Contains(a.history[len(a.history)-2].Content, "已撤销") {
		t.Fatal("model history not notified")
	}
	r = postLocal(t, s, a, "/api/workspace/undo", map[string]any{"chatID": chatID, "undoID": latest, "confirm": true})
	r.Body.Close()
	if r.StatusCode != 409 {
		t.Fatal("undo repeated")
	}
}

func TestUndoRefusesLaterContentOrIdentityAndNewFiles(t *testing.T) {
	for _, sameContent := range []bool{false, true} {
		a, w, path := setupUndo(t)
		id := changeForUndo(t, a, w, "old", "new")
		want := "user work\n"
		if sameContent {
			want = "new\n"
		}
		if e := atomicWrite(path, want, 0600); e != nil {
			t.Fatal(e)
		}
		s := httptest.NewServer(a.handler())
		r := postLocal(t, s, a, "/api/workspace/undo", map[string]any{"chatID": a.state.Active, "undoID": id, "confirm": true})
		r.Body.Close()
		s.Close()
		got, _ := os.ReadFile(path)
		if r.StatusCode != 409 || string(got) != want || len(a.undoEntries) != 0 {
			t.Fatalf("later file overwritten: same=%v status=%d %q", sameContent, r.StatusCode, got)
		}
	}
	a, w, _ := setupUndo(t)
	var id string
	out := w.executeWithProgress(context.Background(), ToolArgs{Op: "write", Path: "created.txt", Text: "new"}, true, nil, nil, func(p string, c FileChange, d string) { id = c.UndoID })
	if !strings.HasPrefix(out, "OK:") || id != "" || len(a.undoEntries) != 0 {
		t.Fatal("unsafe deletion undo offered")
	}
}
func TestUndoMemoryCapAndRestart(t *testing.T) {
	a, w, path := setupUndo(t)
	info, e := snapshotFileInfo(path)
	if e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 20; i++ {
		a.registerUndo(a.activeLocked().Config.Workspace, UndoCandidate{Root: w.root, Path: "file" + string(rune('a'+i)), Before: strings.Repeat("x", 1<<20), Existed: true, AfterInfo: info})
	}
	if len(a.undoEntries) > maxUndoEntries || a.undoBytes > maxUndoBytes {
		t.Fatal("undo backup cap exceeded")
	}
	id := changeForUndo(t, a, w, "old", "new")
	if id == "" {
		t.Fatal("undo missing")
	}
	a2 := newApp()
	if e = a2.loadStore(filepath.Dir(a.storePath)); e != nil {
		t.Fatal(e)
	}
	if len(a2.undoEntries) != 0 || len(a2.publicLocked().UndoIDs) != 0 {
		t.Fatal("raw undo backup persisted")
	}
}

func TestUndoFailsClosedWhenStorageUnavailableOrBusy(t *testing.T) {
	a, w, path := setupUndo(t)
	id := changeForUndo(t, a, w, "old", "new")
	s := httptest.NewServer(a.handler())
	defer s.Close()
	request := map[string]any{"chatID": a.state.Active, "undoID": id, "confirm": true}
	a.mu.Lock()
	a.busy = true
	a.mu.Unlock()
	r := postLocal(t, s, a, "/api/workspace/undo", request)
	r.Body.Close()
	if r.StatusCode != 409 {
		t.Fatal("busy undo accepted")
	}
	a.mu.Lock()
	a.busy = false
	a.storePath = filepath.Join(path, "state.json")
	a.mu.Unlock()
	r = postLocal(t, s, a, "/api/workspace/undo", request)
	r.Body.Close()
	b, e := os.ReadFile(path)
	if r.StatusCode != 500 || e != nil || string(b) != "new\n" || len(a.undoEntries) != 1 {
		t.Fatalf("storage guard failed: %d %q %v", r.StatusCode, b, e)
	}
}
