//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBlenderStandardInstallLookup(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"Blender 4.9", "Blender 4.10", "Blender 8.0", "Not Blender"} {
		dir := filepath.Join(root, "Blender Foundation", name)
		if e := os.MkdirAll(dir, 0700); e != nil {
			t.Fatal(e)
		}
		if name != "Blender 8.0" {
			if e := os.WriteFile(filepath.Join(dir, "blender.exe"), []byte("fixture, never executed"), 0600); e != nil {
				t.Fatal(e)
			}
		}
	}
	want := filepath.Join(root, "Blender Foundation", "Blender 4.10", "blender.exe")
	if got := blenderProgramIn(root); got != want {
		t.Fatalf("got %q want %q", got, want)
	}
	if blenderProgramIn("relative") != "" || localNativeExecutable(`\\server\share\blender.exe`) {
		t.Fatal("unsafe nonlocal fallback")
	}
}
