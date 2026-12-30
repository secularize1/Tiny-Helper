package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestViewPrefsPersistAndRemainLocal(t *testing.T) {
	a := newApp()
	dir := t.TempDir()
	if err := a.loadStore(dir); err != nil {
		t.Fatal(err)
	}
	if a.publicLocked().View != (ViewPrefs{Theme: "system", Panel: "auto"}) {
		t.Fatal("missing migration defaults")
	}
	server := httptest.NewServer(a.handler())
	defer server.Close()
	a.mu.Lock()
	a.busy = true
	a.mu.Unlock()
	// Appearance can be changed while a single model task runs.
	res := postLocal(t, server, a, "/api/ui/settings", ViewPrefs{Theme: "dark", Panel: "open"})
	var prefs ViewPrefs
	_ = json.NewDecoder(res.Body).Decode(&prefs)
	res.Body.Close()
	if res.StatusCode != 200 || prefs != (ViewPrefs{Theme: "dark", Panel: "open"}) {
		t.Fatalf("view update: %d %#v", res.StatusCode, prefs)
	}
	if len(a.history) != 0 || len(a.activeLocked().Events) != 0 {
		t.Fatal("appearance leaked into task history")
	}
	a2 := newApp()
	if err := a2.loadStore(dir); err != nil {
		t.Fatal(err)
	}
	if a2.publicLocked().View != prefs {
		t.Fatal("view preferences lost")
	}
	res = postLocal(t, server, a, "/api/ui/settings", ViewPrefs{Theme: "invalid", Panel: "open"})
	res.Body.Close()
	if res.StatusCode != 400 || a.publicLocked().View != prefs {
		t.Fatal("invalid preferences accepted")
	}
	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	a.storePath = filepath.Join(blocked, "state.json")
	a.mu.Unlock()
	res = postLocal(t, server, a, "/api/ui/settings", ViewPrefs{Theme: "light", Panel: "closed"})
	res.Body.Close()
	if res.StatusCode != 500 || a.publicLocked().View != prefs {
		t.Fatal("failed appearance save modified state")
	}
}
