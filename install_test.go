package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSeedInstallerWorkspaceWithoutOverwriting(t *testing.T) {
	d := t.TempDir()
	other := t.TempDir()
	for _, tc := range []struct {
		chat *Chat
		want string
	}{
		{&Chat{Config: Config{Mode: "native"}}, d},
		{&Chat{Config: Config{Mode: "native", Workspace: other}}, other},
		{&Chat{Config: Config{Mode: "chat"}}, ""},
		{&Chat{Config: Config{Mode: "native"}, Events: []Event{{Kind: "user", Text: "old task"}}}, ""},
		{&Chat{Config: Config{Mode: "native"}, History: []Message{{Role: "user", Content: "old task"}}}, ""},
	} {
		seedInstallWorkspace(tc.chat, d)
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
