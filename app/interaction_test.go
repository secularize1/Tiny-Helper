package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStopTargetsOnlyCurrentRun(t *testing.T) {
	a := newApp()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.runID = "new-run"
	a.cancel = cancel
	a.busy = true
	s := httptest.NewServer(a.handler())
	defer s.Close()
	for _, id := range []string{"old-run", "new-run"} {
		res := postLocal(t, s, a, "/api/stop", map[string]string{"requestID": id})
		var v map[string]bool
		_ = json.NewDecoder(res.Body).Decode(&v)
		res.Body.Close()
		if res.StatusCode != 200 || v["active"] != (id == "new-run") {
			t.Fatalf("invalid stop response: %d %#v", res.StatusCode, v)
		}
		if (ctx.Err() != nil) != (id == "new-run") {
			t.Fatal("stale stop cancelled a new task")
		}
	}
}

func TestUnchangedSettingsDoNotWriteAndFailureRollsBack(t *testing.T) {
	a := newApp()
	dir := t.TempDir()
	if err := a.loadStore(dir); err != nil {
		t.Fatal(err)
	}
	state := a.publicLocked()
	c := state.Config
	c.ChatID = state.Active
	s := httptest.NewServer(a.handler())
	defer s.Close()
	// A write would fail against a regular file as parent directory.
	bad := filepath.Join(dir, "bad")
	if err := os.WriteFile(bad, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	a.storePath = filepath.Join(bad, "state.json")
	res := postLocal(t, s, a, "/api/chat/settings", c)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("identical settings caused disk write: %d", res.StatusCode)
	}
	c.Steps = c.Steps + 1
	res = postLocal(t, s, a, "/api/chat/settings", c)
	res.Body.Close()
	if res.StatusCode != 500 {
		t.Fatalf("expected storage failure: %d", res.StatusCode)
	}
	if a.publicLocked().Config.Steps != state.Config.Steps {
		t.Fatal("failed settings were applied")
	}
}

func TestStaleModelDiscoveryNotSaved(t *testing.T) {
	a := newApp()
	if e := a.loadStore(t.TempDir()); e != nil {
		t.Fatal(e)
	}
	started, release := make(chan struct{}), make(chan struct{})
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		writeJSON(w, 200, map[string]any{"data": []ModelInfo{{"old-model", 8192, 1024}}})
	}))
	defer p.Close()
	s := httptest.NewServer(a.handler())
	defer s.Close()
	res := postLocal(t, s, a, "/api/profile/save", map[string]string{"name": "fixture", "baseURL": p.URL})
	var initial PublicState
	_ = json.NewDecoder(res.Body).Decode(&initial)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	c := initial.Config
	done := make(chan int, 1)
	go func() { r := postLocal(t, s, a, "/api/models", c); done <- r.StatusCode; r.Body.Close() }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("model request not started")
	}
	res = postLocal(t, s, a, "/api/profile/save", map[string]string{"id": c.ProfileID, "name": "fixture", "baseURL": p.URL + "/changed"})
	res.Body.Close()
	close(release)
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	select {
	case status := <-done:
		if status != 409 {
			t.Fatalf("stale discovery accepted: %d", status)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("stale request did not finish")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.profileLocked(c.ProfileID).Models) != 0 {
		t.Fatal("old endpoint models leaked into new profile")
	}
}
func TestInvalidProfileCannotMutateState(t *testing.T) {
	a := newApp()
	s := httptest.NewServer(a.handler())
	defer s.Close()
	before := a.publicLocked()
	res := postLocal(t, s, a, "/api/profile/save", map[string]string{"name": "invalid", "baseURL": "https://example.test/v1", "key": strings.Repeat("a", 4097)})
	res.Body.Close()
	if res.StatusCode != 400 || len(a.publicLocked().Profiles) != len(before.Profiles) || a.publicLocked().Config.ProfileID != before.Config.ProfileID {
		t.Fatal("invalid profile mutated live state")
	}
}

func TestProfileSaveFailureRollsBack(t *testing.T) {
	a := newApp()
	dir := t.TempDir()
	if err := a.loadStore(dir); err != nil {
		t.Fatal(err)
	}
	// A user-configured connection, not a built-in provider.
	a.state.Profiles = []*Profile{{ID: "existing", Name: "Existing", BaseURL: "https://example.test/v1"}}
	a.activeLocked().Config.ProfileID = "existing"
	if err := a.saveLocked(); err != nil {
		t.Fatal(err)
	}
	initial := a.publicLocked()
	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	a.storePath = filepath.Join(blocked, "state.json")
	s := httptest.NewServer(a.handler())
	defer s.Close()
	for _, data := range []map[string]string{{"name": "new", "baseURL": "https://example.test/v1", "key": "fixture"}, {"id": "existing", "name": "changed", "baseURL": "https://other.test/v1", "key": "fixture"}} {
		res := postLocal(t, s, a, "/api/profile/save", data)
		res.Body.Close()
		if res.StatusCode != 500 {
			t.Fatalf("expected profile save failure: %d", res.StatusCode)
		}
		now := a.publicLocked()
		if len(now.Profiles) != len(initial.Profiles) || now.Profiles[0].BaseURL != initial.Profiles[0].BaseURL || now.Profiles[0].HasKey || now.Config != initial.Config {
			t.Fatal("failed profile update changed live state")
		}
	}
}
