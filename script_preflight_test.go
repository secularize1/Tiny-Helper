package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestMissingNamedScriptIsCorrectableNotDenied(t *testing.T) {
	root := t.TempDir()
	w, err := newWorkspace(root, 2000, 10)
	if err != nil {
		t.Fatal(err)
	}
	w.taskPrompt = "创建 scene.py，使用 Blender 运行并保存结果。"
	a := ToolArgs{Op: "run", Program: "blender", Args: []string{"--background", "--python-exit-code", "1", "--python", "scene.py"}}
	if out := missingNamedScript(w, a); !strings.Contains(out, "Nothing ran") {
		t.Fatal(out)
	}
	if missingNamedScript(w, ToolArgs{Op: "run", Program: "blender", Args: []string{"--version"}}) != "" {
		t.Fatal("version probe was blocked")
	}
	if missingNamedScript(w, ToolArgs{Op: "run", Program: "blender", Args: []string{"--python", "../scene.py"}}) != "" {
		t.Fatal("outside path probed or considered a workspace script")
	}
	_ = os.WriteFile(filepath.Join(root, "scene.py"), []byte("print(42)\n"), 0600)
	if missingNamedScript(w, a) != "" {
		t.Fatal("existing script blocked")
	}

	py, err := exec.LookPath("python3")
	if err != nil {
		py, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("Python interpreter not installed")
	}
	w.taskPrompt = "创建 new.py 并运行"
	call := ToolArgs{Op: "run", Program: py, Args: []string{"new.py"}}
	approvals := 0
	approve := func(string, string, string) bool { approvals++; return true }
	out := w.execute(context.Background(), call, false, approve)
	if !strings.HasPrefix(out, "ERROR: named script") || approvals != 0 {
		t.Fatalf("missing script prompted approval: %s %d", out, approvals)
	}
	_ = os.WriteFile(filepath.Join(root, "new.py"), []byte("print(42)\n"), 0600)
	out = w.execute(context.Background(), call, false, approve)
	if !strings.HasPrefix(out, "Exit 0\n42") || approvals != 1 {
		t.Fatalf("existing script not executed with single explicit approval: %s %d", out, approvals)
	}
}
