package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeBudgetBatch(w http.ResponseWriter, n, start int) {
	calls := make([]Call, n)
	for i := range calls {
		seq := start + i
		calls[i] = Call{Index: i, ID: fmt.Sprintf("budget-%d", seq), Type: "function", Function: Function{Name: "write_file", Arguments: fmt.Sprintf(`{"path":"file-%d.txt","text":"verified-%d"}`, seq, seq)}}
	}
	writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", ToolCalls: calls}, "finish_reason": "tool_calls"}}})
}
func budgetFinal(w http.ResponseWriter) {
	writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: "Task status confirmed."}, "finish_reason": "stop"}}})
}
func TestToolBudgetDefaultAndExplicitLimits(t *testing.T) {
	if defaultConfig().Steps != 128 || normalizeConfig(Config{}).Steps != 128 || normalizeConfig(Config{Steps: 900}).Steps != 512 || normalizeConfig(Config{Steps: 10}).Steps != 10 || normalizeConfig(Config{Steps: 8}).Steps != 8 {
		t.Fatal("tool budget defaults/bounds or explicit saved limit changed")
	}
}
func TestToolBudgetBatchOverflowPreservesAllCallIDs(t *testing.T) {
	root := t.TempDir()
	n := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n != 1 {
			t.Error("overflow requested more model responses")
		}
		writeBudgetBatch(w, 4, 1)
	}))
	defer p.Close()
	a := newApp()
	if err := a.loadStore(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	c := testAgentConfig(p.URL, root, "native")
	c.Steps = 2
	steps, skipped, done, incomplete := 0, 0, false, false
	a.run(context.Background(), c, "Create four files in the workspace", func(e Event) {
		a.record(e)
		switch e.Kind {
		case "tool":
			steps++
		case "tool_budget_skipped":
			skipped += e.SkippedTools
		case "incomplete":
			incomplete = strings.Contains(e.Text, "超预算")
		case "done":
			done = true
		}
	})
	if n != 1 || steps != 2 || skipped != 2 || !incomplete || done {
		t.Fatalf("incorrect overflow outcome requests=%d steps=%d skipped=%d done=%v incomplete=%v", n, steps, skipped, done, incomplete)
	}
	for i := 1; i <= 4; i++ {
		b, err := os.ReadFile(filepath.Join(root, fmt.Sprintf("file-%d.txt", i)))
		if i <= 2 && (err != nil || string(b) != fmt.Sprintf("verified-%d", i)) || i > 2 && !os.IsNotExist(err) {
			t.Fatalf("unexpected actual file %d %q %v", i, b, err)
		}
	}
	found := false
	for i, m := range a.history {
		if len(m.ToolCalls) != 4 {
			continue
		}
		found = true
		for j, call := range m.ToolCalls {
			result := a.history[i+j+1]
			if result.Role != "tool" || result.ToolID != call.ID || (j >= 2 && result.Content != toolBudgetNotRun) || (j < 2 && !strings.HasPrefix(result.Content, "OK:")) {
				t.Fatalf("bad persisted result #%d %+v", j, result)
			}
		}
	}
	if !found {
		t.Fatal("lost original provider tool group")
	}
}
func TestToolBudgetExactLimitAllowsFinalAnswer(t *testing.T) {
	root := t.TempDir()
	n := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n <= 12 {
			writeBudgetBatch(w, 1, n)
		} else {
			var b struct{ Messages []Message }
			if err := json.NewDecoder(r.Body).Decode(&b); err != nil || !strings.Contains(b.Messages[0].Content, "tool call budget") {
				t.Error("final request missing exhausted-budget instruction")
			}
			budgetFinal(w)
		}
	}))
	defer p.Close()
	a := newApp()
	c := testAgentConfig(p.URL, root, "native")
	c.Steps = 12
	steps, done := 0, false
	a.run(context.Background(), c, "Create twelve files", func(e Event) {
		if e.Kind == "tool" {
			steps++
		}
		if e.Kind == "done" {
			done = true
		}
	})
	if n != 13 || steps != 12 || !done {
		t.Fatalf("exact budget should permit final status requests=%d tools=%d done=%v", n, steps, done)
	}
	for i := 1; i <= 12; i++ {
		if b, err := os.ReadFile(filepath.Join(root, fmt.Sprintf("file-%d.txt", i))); err != nil || string(b) != fmt.Sprintf("verified-%d", i) {
			t.Fatal("missing actual operation", i, err)
		}
	}
}

func TestToolBudgetTextOverflowAndFinalAnswer(t *testing.T) {
	for _, overflow := range []bool{false, true} {
		t.Run(fmt.Sprint(overflow), func(t *testing.T) {
			root := t.TempDir()
			n := 0
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n++
				if n == 1 || overflow && n == 2 {
					writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": Message{Role: "assistant", Content: fmt.Sprintf(`TOOL {"op":"write","path":"text-%d.txt","text":"verified"}`, n)}, "finish_reason": "stop"}}})
				} else {
					budgetFinal(w)
				}
			}))
			defer p.Close()
			a := newApp()
			c := testAgentConfig(p.URL, root, "text")
			c.Steps = 1
			steps, skipped, done := 0, 0, false
			a.run(context.Background(), c, "Create fixture text", func(e Event) {
				if e.Kind == "tool" {
					steps++
				}
				if e.Kind == "tool_budget_skipped" {
					skipped += e.SkippedTools
				}
				if e.Kind == "done" {
					done = true
				}
			})
			if n != 2 || steps != 1 || done == overflow || (skipped > 0) != overflow {
				t.Fatalf("wrong text budget: requests=%d steps=%d skipped=%d done=%v", n, steps, skipped, done)
			}
			if _, err := os.Stat(filepath.Join(root, "text-2.txt")); !os.IsNotExist(err) {
				t.Fatal("overflow text call executed")
			}
			if overflow {
				found := false
				for _, m := range a.history {
					if strings.Contains(m.Content, toolBudgetNotRun) {
						found = true
					}
				}
				if !found {
					t.Fatal("missing text overflow placeholder")
				}
			}
		})
	}
}

func TestIndependentModelAttemptBudgetStopsCompatibilityRetry(t *testing.T) {
	calls := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":{"code":"unsupported_parameter","param":"stream_options","message":"unsupported parameter"}}`)
	}))
	defer p.Close()
	budget := 1
	opts := requestOptions{requestBudget: &budget}
	a := newApp()
	requests := 0
	_, _, _, err := a.completionWithOptions(context.Background(), testAgentConfig(p.URL, t.TempDir(), "native"), []Message{{Role: "user", Content: "hi"}}, func(e Event) {
		if e.Kind == "model_request" {
			requests++
		}
	}, &opts)
	if !errors.Is(err, errModelRequestBudget) || calls != 1 || requests != 1 || budget != 0 {
		t.Fatalf("request guard failed: %v calls=%d events=%d remaining=%d", err, calls, requests, budget)
	}
}
