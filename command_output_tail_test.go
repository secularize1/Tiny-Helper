package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBoundedCommandOutputKeepsBothEnds(t *testing.T) {
	o := limitedOutput{limit: 80}
	for _, p := range []string{"BEGIN\n", strings.Repeat("p", 1000), "\nFINAL-STATS=123\n"} {
		n, e := o.Write([]byte(p))
		if e != nil || n != len(p) {
			t.Fatal("short write")
		}
	}
	r := o.String()
	if !strings.HasPrefix(r, "BEGIN") || !strings.Contains(r, "truncated") || !strings.HasSuffix(r, "FINAL-STATS=123\n") || o.buf.Len()+len(o.tail) > 80 {
		t.Fatal(r)
	}
	small := limitedOutput{limit: 80}
	for _, part := range []string{"中文", " output", "\n"} {
		small.Write([]byte(part))
	}
	if small.String() != "中文 output\n" {
		t.Fatal("short output was changed")
	}
}
func TestRealVerboseScriptRetainsLateTraceback(t *testing.T) {
	py, e := exec.LookPath("python3")
	if e != nil {
		py, e = exec.LookPath("python")
	}
	if e != nil {
		t.Skip("Python unavailable")
	}
	root := t.TempDir()
	script := "import sys\nprint('BEGIN',flush=True)\nprint('x'*30000,flush=True)\nprint('Traceback (most recent call last):',file=sys.stderr,flush=True)\nprint('TypeError: late actual diagnostic',file=sys.stderr,flush=True)\nprint('y'*30000,flush=True)\n"
	if e = os.WriteFile(filepath.Join(root, "verbose.py"), []byte(script), 0600); e != nil {
		t.Fatal(e)
	}
	w, e := newWorkspace(root, 1000, 15)
	if e != nil {
		t.Fatal(e)
	}
	got := w.execute(context.Background(), ToolArgs{Op: "run", Program: py, Args: []string{"verbose.py"}}, false, func(string, string, string) bool { return true })
	if !strings.HasPrefix(got, "ERROR:") || !strings.Contains(got, "Python traceback on stderr") || !strings.Contains(got, "TypeError: late actual diagnostic") {
		t.Fatalf("stderr tail lost: %s", got)
	}
}
