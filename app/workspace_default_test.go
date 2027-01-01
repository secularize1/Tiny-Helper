package main

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDialogueDefaultWorkspaceLifecycle(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	preferred := filepath.Join(root, "D", "Documents", "Tiny Helper")
	fallback := filepath.Join(root, "user", "Documents", "Tiny Helper")
	// This models both the preferred drive and its fallback without touching a
	// real Documents or Windows install. The real startup uses the same helper.
	def := createDefaultWorkspace(preferred, fallback)
	if def == "" {
		t.Fatal("default missing")
	}
	a := newApp()
	a.defaultWorkspace = def
	if e := a.loadStore(data); e != nil {
		t.Fatal(e)
	}
	local := httptest.NewServer(a.handler())
	defer local.Close()
	action := func(a *App, local *httptest.Server, ep string, payload any) PublicState {
		t.Helper()
		res := postLocal(t, local, a, ep, payload)
		defer res.Body.Close()
		if res.StatusCode != 200 {
			b, _ := io.ReadAll(res.Body)
			t.Fatalf("%s: %s %s", ep, res.Status, b)
		}
		var s PublicState
		if e := json.NewDecoder(res.Body).Decode(&s); e != nil {
			t.Fatal(e)
		}
		return s
	}
	initial := a.publicLocked()
	if initial.Config.Workspace != def {
		t.Fatalf("fresh dialogue missing default: %q", initial.Config.Workspace)
	}
	custom := filepath.Join(root, "custom")
	if e := os.MkdirAll(custom, 0700); e != nil {
		t.Fatal(e)
	}
	chosen := action(a, local, "/api/workspace/select", map[string]string{"chatID": initial.Active, "path": custom})
	if !samePath(chosen.Config.Workspace, custom) {
		t.Fatal("explicit project missing")
	}
	newChat := action(a, local, "/api/chat/new", map[string]string{})
	if newChat.Active == initial.Active || newChat.Config.Workspace != def {
		t.Fatal("new chat leaked previous custom path", newChat.Config.Workspace)
	}
	// Changing one path has no effect on other chat or future defaults.
	old := action(a, local, "/api/chat/select", map[string]string{"id": initial.Active})
	if !samePath(old.Config.Workspace, custom) {
		t.Fatal("existing explicit workspace was changed")
	}
	action(a, local, "/api/chat/select", map[string]string{"id": newChat.Active})
	action(a, local, "/api/workspace/select", map[string]string{"chatID": newChat.Active, "path": ""})
	third := action(a, local, "/api/chat/new", map[string]string{})
	if third.Config.Workspace != def {
		t.Fatal("new dialog inherited explicit clear")
	}
	local.Close()
	b := newApp()
	b.defaultWorkspace = def
	if e := b.loadStore(data); e != nil {
		t.Fatal(e)
	}
	next := httptest.NewServer(b.handler())
	defer next.Close()
	if got := action(b, next, "/api/chat/select", map[string]string{"id": newChat.Active}).Config.Workspace; got != "" {
		t.Fatal("explicit clear reselected on restart", got)
	}
	if got := action(b, next, "/api/chat/select", map[string]string{"id": initial.Active}).Config.Workspace; !samePath(got, custom) {
		t.Fatal("custom workspace lost on restart", got)
	}
	if got := action(b, next, "/api/chat/select", map[string]string{"id": third.Active}).Config.Workspace; got != def {
		t.Fatal("default lost on restart", got)
	}
	// An invalid explicitly selected folder stays selected rather than silently
	// switching the Agent to a different project.
	if e := os.Remove(custom); e != nil {
		t.Fatal(e)
	}
	c := newApp()
	c.defaultWorkspace = def
	if e := c.loadStore(data); e != nil {
		t.Fatal(e)
	}
	if got := c.chatLocked(initial.Active).Config.Workspace; !samePath(got, custom) {
		t.Fatal("invalid explicit path silently replaced", got)
	}
}

func TestDefaultWorkspaceBackfillsOnlyUnusedUnselectedChats(t *testing.T) {
	root := t.TempDir()
	a := newApp()
	if e := a.loadStore(filepath.Join(root, "data")); e != nil {
		t.Fatal(e)
	}
	// Include a legacy inactive blank chat, explicit clear, a used historical
	// chat, and a nonempty custom path.
	a.state.Chats = append(a.state.Chats,
		&Chat{ID: "inactive-blank", Config: defaultConfig()},
		&Chat{ID: "cleared", Config: defaultConfig(), WorkspaceExplicit: true},
		&Chat{ID: "used", Config: defaultConfig(), Events: []Event{{Kind: "user", Text: "done"}}},
		&Chat{ID: "explicit-invalid", Config: Config{Workspace: filepath.Join(root, "gone")}})
	if e := a.saveLocked(); e != nil {
		t.Fatal(e)
	}
	b := newApp()
	b.defaultWorkspace = createDefaultWorkspace(filepath.Join(root, "default"))
	if e := b.loadStore(filepath.Join(root, "data")); e != nil {
		t.Fatal(e)
	}
	if b.activeLocked().Config.Workspace != b.defaultWorkspace || b.chatLocked("inactive-blank").Config.Workspace != b.defaultWorkspace {
		t.Fatal("unused chat did not adopt new default")
	}
	if b.chatLocked("cleared").Config.Workspace != "" || b.chatLocked("used").Config.Workspace != "" || b.chatLocked("explicit-invalid").Config.Workspace != filepath.Join(root, "gone") {
		t.Fatal("changed explicit/historical selection")
	}
}
