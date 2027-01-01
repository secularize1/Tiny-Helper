package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOnlyShellQueryNeverLaunchesProcess(t *testing.T) {
	root := t.TempDir()
	w, err := newWorkspace(root, 4000, 30)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", ".env", "private.pem"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("secret content"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Symlink(t.TempDir(), filepath.Join(root, "outside"))
	approvals := 0
	approve := func(op, path, detail string) bool { approvals++; return false }
	for _, cmd := range []string{"pwd", "Get-Location", "ls", "ls .", "dir", "dir .", "Get-ChildItem", "Get-ChildItem ."} {
		result := w.execute(context.Background(), ToolArgs{Op: "run", Command: cmd}, false, approve)
		if !strings.Contains(result, "no shell launched") || strings.Contains(result, "DENIED:") || strings.Contains(result, "secret content") || strings.Contains(result, ".env") || strings.Contains(result, "private.pem") || strings.Contains(result, "outside") {
			t.Fatalf("%q: %s", cmd, result)
		}
		if cmd != "pwd" && cmd != "Get-Location" && !strings.Contains(result, "a.txt") {
			t.Fatalf("%q: no normal workspace listing", cmd)
		}
	}
	if approvals != 0 {
		t.Fatalf("read-only aliases requested %d approvals", approvals)
	}
	unsafe := []string{"ls; echo bad > touched.txt", "pwd\necho bad > touched.txt", "ls\n.", "ls ..", "ls /", "ls -la", "dir | Out-File touched.txt", "Get-ChildItem $(New-Item touched.txt)", "ls > touched.txt", "ls && echo bad", "pwd`", "ls $(touch touched.txt)", "ls*", "ls \".\"", "ls\x00"}
	for _, cmd := range unsafe {
		if result := w.execute(context.Background(), ToolArgs{Op: "run", Command: cmd}, false, approve); !strings.HasPrefix(result, "DENIED:") {
			t.Fatalf("unsafe %q bypassed explicit approval: %s", cmd, result)
		}
	}
	if approvals != len(unsafe) {
		t.Fatalf("unsafe approval count %d, want %d", approvals, len(unsafe))
	}
	if _, err := os.Stat(filepath.Join(root, "touched.txt")); !os.IsNotExist(err) {
		t.Fatal("compound command actually ran")
	}
}
