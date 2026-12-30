package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLiteralProgramChild(t *testing.T) {
	for i, v := range os.Args {
		if v == "--tiny-argv-probe" {
			b, _ := json.Marshal(os.Args[i+1:])
			fmt.Println("TINY_ARGV=" + string(b))
			os.Exit(0)
		}
		if v == "--tiny-exit-probe" {
			os.Exit(7)
		}
		if v == "--tiny-stream-probe" {
			// Sequential large writes force the wrapper to drain both pipes
			// before WaitForExit instead of buffering until exit.
			fmt.Fprintln(os.Stdout, "STDOUT_PROBE")
			fmt.Fprintln(os.Stderr, "STDERR_PROBE")
			fmt.Fprintln(os.Stdout, strings.Repeat("a", 256*1024))
			fmt.Fprintln(os.Stderr, strings.Repeat("b", 256*1024))
			os.Exit(0)
		}
		if v == "--tiny-cancel-probe" && i+1 < len(os.Args) {
			fmt.Println("READY")
			time.Sleep(1500 * time.Millisecond)
			_ = os.WriteFile(os.Args[i+1], []byte("late"), 0600)
			os.Exit(0)
		}
	}
}
func testChildArgs(extra ...string) ToolArgs {
	exe, _ := os.Executable()
	return ToolArgs{Op: "run", Program: exe, Args: append([]string{"-test.run=^TestLiteralProgramChild$", "--"}, extra...)}
}
func TestStructuredProgramLiteralArgs(t *testing.T) {
	root := t.TempDir()
	w, e := newWorkspace(root, 3000, 10)
	if e != nil {
		t.Fatal(e)
	}
	values := []string{"file with spaces.txt", "https://example.com/?a=1&b=2", "single'quote", "double\"quote", "", "backslash\\", "$HOME", "$(echo SHOULD_NOT_EXPAND)", "a;b|c", "line\nbreak", "--flag", "中文"}
	a := testChildArgs(append([]string{"--tiny-argv-probe"}, values...)...)
	approved := 0
	result := w.execute(context.Background(), a, false, func(op, path, detail string) bool {
		approved++
		if op != "run_program" || path != w.root || !strings.Contains(detail, "Args: [") || !strings.Contains(detail, "file with spaces.txt") || !strings.Contains(detail, "?a=1&b=2") {
			t.Errorf("incorrect approval %s %s", op, detail)
		}
		return true
	})
	var actual []string
	for _, line := range strings.Split(result, "\n") {
		if strings.HasPrefix(line, "TINY_ARGV=") {
			if e := json.Unmarshal([]byte(strings.TrimPrefix(line, "TINY_ARGV=")), &actual); e != nil {
				t.Fatal(e)
			}
		}
	}
	if !strings.HasPrefix(result, "Exit 0") || !reflect.DeepEqual(actual, values) || approved != 1 {
		t.Fatalf("literal arguments changed: got=%#v want=%#v result=%s approvals=%d", actual, values, result, approved)
	}
}
func TestStructuredProgramDenialAndExitCode(t *testing.T) {
	w, e := newWorkspace(t.TempDir(), 2000, 10)
	if e != nil {
		t.Fatal(e)
	}
	a := testChildArgs("--tiny-argv-probe", "must not run")
	out := w.execute(context.Background(), a, false, func(string, string, string) bool { return false })
	if !strings.HasPrefix(out, "DENIED:") || strings.Contains(out, "TINY_ARGV=") {
		t.Fatal("denied executable ran", out)
	}
	a = testChildArgs("--tiny-exit-probe")
	out = w.execute(context.Background(), a, false, func(string, string, string) bool { return true })
	if !strings.HasPrefix(out, "ERROR:") || !strings.Contains(out, "exit status 7") {
		t.Fatal("native exit status lost", out)
	}
}
func TestStructuredProgramBothPipes(t *testing.T) {
	w, e := newWorkspace(t.TempDir(), 1<<20, 10)
	if e != nil {
		t.Fatal(e)
	}
	out := w.execute(context.Background(), testChildArgs("--tiny-stream-probe"), false, func(string, string, string) bool { return true })
	if !strings.HasPrefix(out, "Exit 0") || !strings.Contains(out, "stderr present") || !strings.Contains(out, "STDOUT_PROBE") || !strings.Contains(out, "STDERR_PROBE") || len(out) < 512*1024 {
		t.Fatal("native output pipes lost or blocked", capText(out, 400))
	}
}
func TestStructuredProgramCancellation(t *testing.T) {
	w, e := newWorkspace(t.TempDir(), 2000, 10)
	if e != nil {
		t.Fatal(e)
	}
	marker := filepath.Join(w.root, "late.txt")
	a := testChildArgs("--tiny-cancel-probe", marker)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ready := false
	out := w.executeWithProgress(ctx, a, false, func(string, string, string) bool { return true }, func(s string) {
		if strings.Contains(s, "READY") {
			ready = true
			cancel()
		}
	})
	if !ready || !strings.Contains(out, "ERROR:") {
		t.Fatalf("cancel did not stop real child: %v %s", ready, out)
	}
	time.Sleep(1700 * time.Millisecond)
	if _, e = os.Stat(marker); !os.IsNotExist(e) {
		t.Fatal("child survived cancellation")
	}
}
func TestStructuredProgramContractAndApprovalScope(t *testing.T) {
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{`{"program":"python3","args":[]}`, true},
		{`{"program":"curl","args":["url with spaces","a&b"]}`, true},
		{`{"program":"python3"}`, false},
		{`{"program":"python3","args":null}`, false},
		{`{"program":"python3","args":[null]}`, false},
		{`{"program":"python3","args":[1]}`, false},
		{`{"program":"python3","args":[],"command":"echo unsafe"}`, false},
		{`{"program":"-bad","args":[]}`, false},
		{`{"program":"python3","args":["nul\u0000arg"]}`, false},
		{`{"command":"echo hi"}`, false},
	} {
		a, e := decodeNativeCall(Call{Function: Function{Name: "run_program", Arguments: tc.raw}})
		if (e == nil) != tc.ok {
			t.Errorf("%s %+v %v", tc.raw, a, e)
		}
	}
	a := newApp()
	prompts := 0
	approve := func(e Event) {
		if e.Kind == "approval" {
			prompts++
			a.mu.Lock()
			a.pending[e.ID] <- Decision{Allow: true, Repeat: true}
			a.mu.Unlock()
		}
	}
	if !a.approval(context.Background(), approve, "run_program", "workspace", "same") || !a.approval(context.Background(), approve, "run_program", "workspace", "same") || prompts != 1 {
		t.Fatal("exact literal repeat approval failed")
	}
	if !a.approval(context.Background(), approve, "run", "workspace", "same") || prompts != 2 {
		t.Fatal("literal approval leaked to shell command")
	}
}

func TestJoinedOptionErrorGuidesButDoesNotReinterpret(t *testing.T) {
	w, e := newWorkspace(t.TempDir(), 2000, 10)
	if e != nil {
		t.Fatal(e)
	}
	exe, _ := os.Executable()
	a := ToolArgs{Op: "run", Program: exe, Args: []string{"-unknown option with spaces"}}
	approvals := 0
	result := w.execute(context.Background(), a, false, func(op, path, detail string) bool { approvals++; return true })
	if approvals != 1 || !strings.HasPrefix(result, "ERROR:") || !strings.Contains(result, "arguments are literal") {
		t.Fatalf("expected real failure and bounded hint, got %s", result)
	}
}
