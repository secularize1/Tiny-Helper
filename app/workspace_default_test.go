package main

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"
)

func assertDatedWorkspace(t *testing.T, root, selected string) {
	t.Helper()
	if !filepath.IsAbs(selected) || selected == root || !regexp.MustCompile(`^chat-[0-9a-f]{20}(-[0-9]+)?$`).MatchString(filepath.Base(selected)) {
		t.Fatalf("not a dedicated workspace: root=%q selected=%q", root, selected)
	}
	day := filepath.Dir(selected)
	if _, e := time.Parse("2006-01-02", filepath.Base(day)); e != nil {
		t.Fatalf("invalid date folder: %q", day)
	}
	want, e := os.Stat(root)
	if e != nil {
		t.Fatal(e)
	}
	got, e := os.Stat(filepath.Dir(day))
	if e != nil || !os.SameFile(want, got) {
		t.Fatalf("workspace outside default: root=%q selected=%q err=%v", root, selected, e)
	}
	if stat, e := os.Stat(selected); e != nil || !stat.IsDir() {
		t.Fatalf("workspace not created: %q: %v", selected, e)
	}
}

func TestDialogueDefaultWorkspaceLifecycle(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	preferred := filepath.Join(root, "D", "Documents", "Tiny Helper")
	fallback := filepath.Join(root, "user", "Documents", "Tiny Helper")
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
		var st PublicState
		if e := json.NewDecoder(res.Body).Decode(&st); e != nil {
			t.Fatal(e)
		}
		return st
	}
	initial := a.publicLocked()
	originalPath := initial.Config.Workspace
	assertDatedWorkspace(t, def, originalPath)
	if !initial.WorkspaceAuto {
		t.Fatal("generated workspace display metadata missing")
	}
	sentinel := filepath.Join(originalPath, "keep.txt")
	if e := os.WriteFile(sentinel, []byte("user work"), 0600); e != nil {
		t.Fatal(e)
	}
	custom := filepath.Join(root, "custom")
	if e := os.MkdirAll(custom, 0700); e != nil {
		t.Fatal(e)
	}
	// Windows GetTempPath may use 8.3 spellings or junctions. The API
	// deliberately stores the resolved path, not the spelling originally sent.
	canonical, e := filepath.EvalSymlinks(custom)
	if e != nil {
		t.Fatal(e)
	}
	chosen := action(a, local, "/api/workspace/select", map[string]string{"chatID": initial.Active, "path": custom})
	if chosen.WorkspaceAuto {
		t.Fatal("explicit workspace mislabeled")
	}
	if !samePath(chosen.Config.Workspace, canonical) {
		t.Fatalf("explicit project missing: got %q, canonical %q, selected %q", chosen.Config.Workspace, canonical, custom)
	}
	selectedInfo, e := os.Stat(custom)
	if e != nil {
		t.Fatal(e)
	}
	chosenInfo, e := os.Stat(chosen.Config.Workspace)
	if e != nil || !os.SameFile(selectedInfo, chosenInfo) {
		t.Fatalf("selected workspace changed directory identity: %q vs %q: %v", custom, chosen.Config.Workspace, e)
	}
	nextChat := action(a, local, "/api/chat/new", map[string]string{})
	assertDatedWorkspace(t, def, nextChat.Config.Workspace)
	if nextChat.Active == initial.Active || samePath(nextChat.Config.Workspace, originalPath) {
		t.Fatal("new chat reused a workspace")
	}
	old := action(a, local, "/api/chat/select", map[string]string{"id": initial.Active})
	if !samePath(old.Config.Workspace, canonical) {
		t.Fatal("existing explicit workspace changed")
	}
	action(a, local, "/api/chat/select", map[string]string{"id": nextChat.Active})
	action(a, local, "/api/workspace/select", map[string]string{"chatID": nextChat.Active, "path": ""})
	third := action(a, local, "/api/chat/new", map[string]string{})
	assertDatedWorkspace(t, def, third.Config.Workspace)
	if samePath(third.Config.Workspace, nextChat.Config.Workspace) || samePath(third.Config.Workspace, originalPath) {
		t.Fatal("new workspace not unique")
	}
	// Renaming and subsequent activity must not relocate this stored directory.
	action(a, local, "/api/chat/rename", map[string]string{"id": third.Active, "title": "renamed"})
	a.mu.Lock()
	a.chatLocked(third.Active).Updated = time.Now().AddDate(0, 0, 1).UnixMilli()
	if e := a.saveLocked(); e != nil {
		t.Fatal(e)
	}
	a.mu.Unlock()
	local.Close()
	b := newApp()
	b.defaultWorkspace = def
	if e := b.loadStore(data); e != nil {
		t.Fatal(e)
	}
	local2 := httptest.NewServer(b.handler())
	defer local2.Close()
	if got := action(b, local2, "/api/chat/select", map[string]string{"id": nextChat.Active}).Config.Workspace; got != "" {
		t.Fatal("explicit clear reselected on restart", got)
	}
	if got := action(b, local2, "/api/chat/select", map[string]string{"id": initial.Active}).Config.Workspace; !samePath(got, canonical) {
		t.Fatal("custom workspace lost on restart", got)
	}
	if got := action(b, local2, "/api/chat/select", map[string]string{"id": third.Active}).Config.Workspace; got != third.Config.Workspace {
		t.Fatal("dated workspace moved on later day", got)
	}
	if raw, e := os.ReadFile(sentinel); e != nil || string(raw) != "user work" {
		t.Fatal("workspace selection removed original files", e)
	}
	if e := os.Remove(custom); e != nil {
		t.Fatal(e)
	}
	c := newApp()
	c.defaultWorkspace = def
	if e := c.loadStore(data); e != nil {
		t.Fatal(e)
	}
	if got := c.chatLocked(initial.Active).Config.Workspace; !samePath(got, canonical) {
		t.Fatal("invalid explicit path silently replaced", got)
	}
}

func TestDefaultWorkspaceBackfillsOnlyUnusedUnselectedChats(t *testing.T) {
	root := t.TempDir()
	def := createDefaultWorkspace(filepath.Join(root, "default"))
	a := newApp()
	if e := a.loadStore(filepath.Join(root, "data")); e != nil {
		t.Fatal(e)
	}
	a.state.Chats = append(a.state.Chats,
		&Chat{ID: "inactive-blank", Config: defaultConfig()},
		&Chat{ID: "cleared", Config: defaultConfig(), WorkspaceExplicit: true},
		&Chat{ID: "used", Config: defaultConfig(), Events: []Event{{Kind: "user", Text: "done"}}},
		&Chat{ID: "implicit-shared", Config: Config{Workspace: def}},
		&Chat{ID: "used-shared", Config: Config{Workspace: def}, Events: []Event{{Kind: "user", Text: "existing"}}},
		&Chat{ID: "explicit-shared", Config: Config{Workspace: def}, WorkspaceExplicit: true},
		&Chat{ID: "explicit-invalid", Config: Config{Workspace: filepath.Join(root, "gone")}})
	sentinel := filepath.Join(def, "old-file.txt")
	if e := os.WriteFile(sentinel, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := a.saveLocked(); e != nil {
		t.Fatal(e)
	}
	b := newApp()
	b.defaultWorkspace = def
	if e := b.loadStore(filepath.Join(root, "data")); e != nil {
		t.Fatal(e)
	}
	paths := map[string]bool{}
	for _, id := range []string{b.state.Active, "inactive-blank", "implicit-shared"} {
		work := b.chatLocked(id).Config.Workspace
		assertDatedWorkspace(t, def, work)
		if paths[work] {
			t.Fatal("backfilled chats shared a folder")
		}
		paths[work] = true
	}
	if b.chatLocked("cleared").Config.Workspace != "" || b.chatLocked("used").Config.Workspace != "" || b.chatLocked("used-shared").Config.Workspace != def || b.chatLocked("explicit-shared").Config.Workspace != def || b.chatLocked("explicit-invalid").Config.Workspace != filepath.Join(root, "gone") {
		t.Fatal("changed explicit/historical selection")
	}
	if raw, e := os.ReadFile(sentinel); e != nil || string(raw) != "keep" {
		t.Fatal("legacy user files were moved", e)
	}
}

func TestAutomaticWorkspaceDateAndCollision(t *testing.T) {
	root := t.TempDir()
	first := time.Date(2026, 1, 2, 13, 0, 0, 0, time.Local)
	second := first.AddDate(0, 0, 1)
	p, e := createChatWorkspace(root, "same-stable-id", first.UnixMilli())
	if e != nil {
		t.Fatal(e)
	}
	assertDatedWorkspace(t, root, p)
	if filepath.Base(filepath.Dir(p)) != "2026-01-02" {
		t.Fatal(p)
	}
	sentinel := filepath.Join(p, "keep")
	if e := os.WriteFile(sentinel, []byte("untouched"), 0600); e != nil {
		t.Fatal(e)
	}
	other, e := createChatWorkspace(root, "same-stable-id", first.UnixMilli())
	if e != nil {
		t.Fatal(e)
	}
	if samePath(p, other) {
		t.Fatal("collision reused existing folder")
	}
	if raw, e := os.ReadFile(sentinel); e != nil || string(raw) != "untouched" {
		t.Fatal("existing folder modified", e)
	}
	later, e := createChatWorkspace(root, "next-stable-id", second.UnixMilli())
	if e != nil {
		t.Fatal(e)
	}
	if filepath.Base(filepath.Dir(later)) != "2026-01-03" {
		t.Fatal(later)
	}
}

func TestAutomaticWorkspaceRejectsDateLinkOrBlockingFile(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	day := time.Now().Format("2006-01-02")
	blocked := filepath.Join(root, day)
	if e := os.WriteFile(blocked, []byte("keep"), 0600); e != nil {
		t.Fatal(e)
	}
	c := &Chat{ID: "blocked", Config: Config{Workspace: root}}
	seedInstallWorkspace(c, root)
	if c.Config.Workspace != "" || c.WorkspaceError == "" {
		t.Fatal("failed creation silently selected shared root", c.Config.Workspace)
	}
	if raw, e := os.ReadFile(blocked); e != nil || string(raw) != "keep" {
		t.Fatal("blocking file changed", e)
	}
	if e := os.Remove(blocked); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(outside, blocked); e != nil {
		t.Skip("symlink creation unavailable: " + e.Error())
	}
	if got, e := createChatWorkspace(root, "escape", time.Now().UnixMilli()); e == nil || got != "" {
		t.Fatal("accepted linked date directory", got)
	}
	entries, e := os.ReadDir(outside)
	if e != nil || len(entries) != 0 {
		t.Fatal("wrote outside date directory", entries, e)
	}
}

func TestAutoDialogueWorkspaceDisplay(t *testing.T) {
	c := &Chat{ID: "fixture"}
	p := chatWorkspacePrefix(c.ID)
	for _, tc := range []struct {
		name           string
		explicit, want bool
	}{
		{p, false, true}, {p + "-2", false, true}, {p + "-32", false, true},
		{p + "-33", false, false}, {p + "-01", false, false}, {p, true, false},
		{chatWorkspacePrefix("different"), false, false}, {"Project", false, false},
	} {
		c.Config.Workspace = filepath.Join("root", "2027-01-01", tc.name)
		c.WorkspaceExplicit = tc.explicit
		if got := autoDialogueWorkspace(c); got != tc.want {
			t.Errorf("%s explicit=%v: %v", tc.name, tc.explicit, got)
		}
	}
	c.Config.Workspace = filepath.Join("root", "not-a-date", p)
	c.WorkspaceExplicit = false
	if autoDialogueWorkspace(c) {
		t.Fatal("ordinary directory mislabeled")
	}
}
