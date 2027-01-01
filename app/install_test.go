package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSeedInstallerWorkspaceWithoutOverwriting(t *testing.T) {
	d := t.TempDir()
	other := t.TempDir()
	for n, tc := range []struct {
		chat *Chat
		want string
	}{
		{&Chat{Config: Config{Mode: "native"}}, d},
		{&Chat{Config: Config{Mode: "native", Workspace: other}}, other},
		{&Chat{Config: Config{Mode: "native"}, WorkspaceExplicit: true}, ""},
		{&Chat{Config: Config{Mode: "chat"}}, d},
		{&Chat{Config: Config{Mode: "native"}, Events: []Event{{Kind: "user", Text: "old task"}}}, ""},
		{&Chat{Config: Config{Mode: "native"}, History: []Message{{Role: "user", Content: "old task"}}}, ""},
	} {
		tc.chat.ID = fmt.Sprintf("seed-%d", n)
		seedInstallWorkspace(tc.chat, d)
		if tc.want == d {
			assertDatedWorkspace(t, d, tc.chat.Config.Workspace)
			continue
		}
		if tc.chat.Config.Workspace != tc.want {
			t.Fatal(tc.chat.Config.Workspace, tc.want)
		}
	}
	file := filepath.Join(d, "file.txt")
	_ = os.WriteFile(file, []byte("fixture"), 0600)
	for _, p := range []string{"", "relative", file, filepath.Join(d, "missing")} {
		if got := usableInstallWorkspace(p); got != "" {
			t.Fatal("invalid workspace", p, got)
		}
	}
}

// A missing Documents parent should not force a fallback when the
// preferred drive root is available. No real Windows drive is touched.
func TestCreateDefaultWorkspace(t *testing.T) {
	root := t.TempDir()
	preferred := filepath.Join(root, "D", "Documents", "Tiny Helper")
	fallback := filepath.Join(root, "user", "Documents", "Tiny Helper")
	if got := createDefaultWorkspace(preferred, fallback); got != preferred {
		t.Fatalf("preferred=%q, got=%q", preferred, got)
	}
	if _, e := os.Stat(fallback); !os.IsNotExist(e) {
		t.Fatalf("created unnecessary fallback: %v", e)
	}
	sentinel := filepath.Join(preferred, "keep.txt")
	if e := os.WriteFile(sentinel, []byte("user work"), 0600); e != nil {
		t.Fatal(e)
	}
	if got := createDefaultWorkspace(preferred, fallback); got != preferred {
		t.Fatal("did not reuse preferred path", got)
	}
	if contents, e := os.ReadFile(sentinel); e != nil || string(contents) != "user work" {
		t.Fatal("existing user file was changed", e)
	}
	// Simulate an unavailable default folder (a file occupies the path).
	if got := createDefaultWorkspace("relative", sentinel, fallback); got != fallback {
		t.Fatal("did not select the documents fallback", got)
	}
	if got := createDefaultWorkspace("relative", sentinel); got != "" {
		t.Fatal("unexpected workspace", got)
	}
}

// A default folder may not resolve to an entire disk via a junction/link.
func TestAutomaticWorkspaceRejectsRootLink(t *testing.T) {
	root := t.TempDir()
	link := filepath.Join(root, "default")
	volume := filepath.VolumeName(root) + string(filepath.Separator)
	if e := os.Symlink(volume, link); e != nil {
		t.Skip("symlink creation unavailable: " + e.Error())
	}
	if got := usableInstallWorkspace(link); got != "" {
		t.Fatalf("root symlink accepted as automatic workspace: %q", got)
	}
}
