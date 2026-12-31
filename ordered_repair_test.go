package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOrderedRepairExplicitOnly(t *testing.T) {
	for _, p := range []string{"帮我在当前工作区运行 invoice.py，修复其中的错误，保持原有输入数据不变，再运行一次确认", "Run invoice.py, fix the error, then run it again"} {
		if !explicitOrderedRepair(p, "invoice.py") {
			t.Fatal(p)
		}
	}
	for _, p := range []string{"修复 invoice.py，再运行一次", "读取 invoice.py，告诉我怎么修复", "不要运行 invoice.py，修复错误，再运行", "Run other_invoice.py, fix the error, then rerun", "运行 invoice.py，仅报告结果", "Run invoice.py then explain how to fix it"} {
		if explicitOrderedRepair(p, "invoice.py") {
			t.Fatalf("unrequested order inferred: %s", p)
		}
	}
}
func TestOrderedRepairNoMutationBeforeApprovedRun(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		python, err = exec.LookPath("python")
	}
	if err != nil {
		t.Skip("Python interpreter not installed")
	}
	root := t.TempDir()
	path := filepath.Join(root, "invoice.py")
	original := "items={'qty':11}\nprint(items['quantity'])\n"
	_ = os.WriteFile(path, []byte(original), 0600)
	w, err := newWorkspace(root, 2000, 10)
	if err != nil {
		t.Fatal(err)
	}
	actual, _ := w.resolve("invoice.py", false)
	w.orderedRepair = &orderedScriptRepair{path: actual, script: "invoice.py"}
	edit := ToolArgs{Op: "edit", Path: "invoice.py", Old: "['quantity']", New: "['qty']"}
	run := ToolArgs{Op: "run", Program: python, Args: []string{"invoice.py"}}
	approved := 0
	approve := func(string, string, string) bool { approved++; return true }
	if out := w.execute(context.Background(), edit, true, approve); !strings.Contains(out, "initial run") {
		t.Fatal(out)
	}
	b, _ := os.ReadFile(path)
	if string(b) != original || approved != 0 {
		t.Fatal("blocked edit wrote or requested approval")
	}
	if out := w.execute(context.Background(), run, true, func(string, string, string) bool { return false }); !strings.HasPrefix(out, "DENIED:") || w.orderedRepair.initialRan {
		t.Fatal("denied invocation counted as actual execution")
	}
	if out := w.execute(context.Background(), run, true, approve); !strings.Contains(out, "KeyError") || !w.orderedRepair.initialRan {
		t.Fatalf("actual initial failure missing %s", out)
	}
	if out := w.execute(context.Background(), edit, true, approve); !strings.HasPrefix(out, "OK:") || !w.orderedRepair.pending() {
		t.Fatal(out)
	}
	if out := w.execute(context.Background(), run, true, approve); !strings.HasPrefix(out, "Exit 0\n11") || w.orderedRepair.pending() {
		t.Fatalf("rerun did not verify %s", out)
	}
	if approved != 2 {
		t.Fatalf("expected two real command approvals, got %d", approved)
	}
}

func TestOrderedRepairPrematureModelAnswerIncomplete(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "invoice.py")
	_ = os.WriteFile(path, []byte("print(42)\n"), 0600)
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&b)
		if !strings.Contains(string(b["messages"]), "run before repair") {
			t.Error("ordered hint missing")
		}
		sendSSE(w, `{"choices":[{"delta":{"content":"已完成。"},"finish_reason":"stop"}]}`)
	}))
	defer p.Close()
	a := newApp()
	var incomplete bool
	a.run(context.Background(), testAgentConfig(p.URL, root, "native"), "运行 invoice.py，修复错误，再运行一次确认。", func(e Event) {
		if e.Kind == "done" || e.Kind == "approval" {
			t.Fatalf("unearned completion or execution: %+v", e)
		}
		if e.Kind == "incomplete" && strings.Contains(e.Text, "执行") {
			incomplete = true
		}
		if e.Kind == "incomplete" && strings.Contains(e.Text, "先运行") {
			incomplete = true
		}
	})
	if !incomplete {
		t.Fatal("missing ordered-workflow incomplete status")
	}
}
