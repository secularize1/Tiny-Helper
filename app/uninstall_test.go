package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeUninstallFixture(t *testing.T, p string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p, []byte("fixture"), 0600); e != nil {
		t.Fatal(e)
	}
}
func fixtureWorkspaceState(t *testing.T, root, workspace string) {
	t.Helper()
	data, e := json.Marshal(map[string]any{"chats": []any{map[string]any{"config": map[string]string{"workspace": workspace}}}})
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, "state.json"), data, 0600); e != nil {
		t.Fatal(e)
	}
}
func assertGone(t *testing.T, path string) {
	t.Helper()
	if _, e := os.Lstat(path); !os.IsNotExist(e) {
		t.Fatalf("expected removed %s: %v", path, e)
	}
}
func TestUninstallKeepAndPurgeOnlyOwnedData(t *testing.T) {
	root, work, program := t.TempDir(), t.TempDir(), t.TempDir()
	fixtureWorkspaceState(t, root, work)
	workspaceFile := filepath.Join(work, "important.txt")
	writeUninstallFixture(t, workspaceFile)
	external := filepath.Join(work, "outside-cache.txt")
	writeUninstallFixture(t, external)
	cache := filepath.Join(root, "WebView", "Default", "cache.bin")
	writeUninstallFixture(t, cache)
	unknown := filepath.Join(root, "personal.txt")
	writeUninstallFixture(t, unknown)
	for _, p := range []string{"update.log", ".tiny-helper-12345", ".tinyhelper-ready-" + strings.Repeat("ab", 24)} {
		writeUninstallFixture(t, filepath.Join(root, p))
	}
	for _, p := range []string{".tinyhelper-update-12345.tmp", ".tinyhelper-backup-" + strings.Repeat("ab", 24) + ".tmp", ".tinyhelper-backup-" + strings.Repeat("cd", 24) + ".tmp.failed"} {
		writeUninstallFixture(t, filepath.Join(program, p))
	}
	programUser := filepath.Join(program, "notes.txt")
	writeUninstallFixture(t, programUser)
	if e := os.Symlink(work, filepath.Join(root, "WebView", "link")); e != nil {
		t.Logf("symlink fixture unavailable: %v", e)
	}
	if e := cleanOwnedAppData(root, false, work); e != nil {
		t.Fatal(e)
	}
	assertGone(t, filepath.Join(root, "WebView"))
	assertGone(t, filepath.Join(root, "update.log"))
	assertGone(t, filepath.Join(root, ".tiny-helper-12345"))
	if _, e := os.Stat(filepath.Join(root, "state.json")); e != nil {
		t.Fatal("keep option deleted history", e)
	}
	if e := cleanOwnedUpdaterFiles(program); e != nil {
		t.Fatal(e)
	}
	if entries, _ := os.ReadDir(program); len(entries) != 1 || entries[0].Name() != "notes.txt" {
		t.Fatal("unexpected install-dir cleanup", entries)
	}
	if e := cleanOwnedAppData(root, true, work); e != nil {
		t.Fatal(e)
	}
	assertGone(t, filepath.Join(root, "state.json"))
	for _, p := range []string{workspaceFile, external, unknown, programUser} {
		if _, e := os.Stat(p); e != nil {
			t.Fatal("user file lost", p, e)
		}
	}
	if e := removeEmptyDataRoot(root); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(root); e != nil {
		t.Fatal("directory containing user file deleted", e)
	}
}
func TestUninstallProtectsNestedWorkspaceAndReparseRoots(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "WebView", "user-project")
	sentinel := filepath.Join(project, "keep.txt")
	writeUninstallFixture(t, sentinel)
	fixtureWorkspaceState(t, root, project)
	if e := cleanOwnedAppData(root, true, project); e == nil {
		t.Fatal("overlap should be reported, not silently removed")
	}
	if _, e := os.Stat(sentinel); e != nil {
		t.Fatal("nested workspace lost", e)
	}
	target := t.TempDir()
	writeUninstallFixture(t, filepath.Join(target, "state.json"))
	link := filepath.Join(t.TempDir(), "TinyHelper")
	if e := os.Symlink(target, link); e == nil {
		if e = cleanOwnedAppData(link, true, ""); e == nil {
			t.Fatal("redirected root accepted")
		}
		if _, e = os.Stat(filepath.Join(target, "state.json")); e != nil {
			t.Fatal("redirected destination was touched")
		}
	}
}
func TestUninstallPurgedEmptyRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "TinyHelper")
	if e := os.Mkdir(root, 0700); e != nil {
		t.Fatal(e)
	}
	fixtureWorkspaceState(t, root, t.TempDir())
	writeUninstallFixture(t, filepath.Join(root, "WebView", "cache"))
	if e := cleanOwnedAppData(root, true, ""); e != nil {
		t.Fatal(e)
	}
	if e := removeEmptyDataRoot(root); e != nil {
		t.Fatal(e)
	}
	assertGone(t, root)
}

func TestUninstallRejectsRedirectedAncestor(t *testing.T) {
	target := t.TempDir()
	data := filepath.Join(target, "TinyHelper")
	sentinel := filepath.Join(data, "WebView", "cache")
	writeUninstallFixture(t, sentinel)
	parent := filepath.Join(t.TempDir(), "redirected")
	if e := os.Symlink(target, parent); e != nil {
		t.Skipf("symbolic link fixture unavailable: %v", e)
	}
	if e := cleanOwnedAppData(filepath.Join(parent, "TinyHelper"), true, ""); e == nil {
		t.Fatal("redirected ancestor accepted")
	}
	if _, e := os.Stat(sentinel); e != nil {
		t.Fatal("redirected ancestor destination was touched", e)
	}
}
