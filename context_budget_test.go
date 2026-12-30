package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureGroup(id, op, path, extra, out string) []Message {
	args, _ := json.Marshal(map[string]string{"op": op, "path": path, "text": extra})
	return []Message{{Role: "assistant", ToolCalls: []Call{{ID: id, Type: "function", Function: Function{Name: "workspace", Arguments: string(args)}}}}, {Role: "tool", ToolID: id, Content: out}}
}
func TestCompactionKeepsRecentTextToolTurn(t *testing.T) {
	c := Config{Mode: "text"}
	recent := []Message{{Role: "user", Content: "recent question"}, {Role: "assistant", Content: `TOOL {"op":"read","path":"guide.md"}`}, {Role: "user", Content: "TOOL RESULT\nrecent file data"}, {Role: "assistant", Content: "recent answer"}}
	h := append([]Message{{Role: "user", Content: strings.Repeat("old ", 2000)}, {Role: "assistant", Content: "old answer"}}, recent...)
	cur := []Message{{Role: "user", Content: "continue recent question"}}
	target := estimate(append(append([]Message{{Role: "system", Content: promptFor(c)}}, recent...), cur...), c.Mode) + 100
	result, removed, err := compact(h, cur, c, target)
	if err != nil || removed != 2 || len(result) != 6 || result[1].Content != recent[0].Content || result[3].Content != recent[2].Content || result[5].Content != cur[0].Content {
		t.Fatalf("recent text protocol lost: removed=%d err=%v result=%#v", removed, err, result)
	}
	if nextTurn([]Message{{Role: "user", Content: "question"}, {Role: "assistant", Content: "normal answer"}, {Role: "user", Content: "TOOL RESULT\nactual user's quoted text"}}, 0) != 2 {
		t.Fatal("actual user prompt was treated as synthetic result")
	}
}
func TestCompactionPreservesNewestToolAndCountsOnce(t *testing.T) {
	c := Config{Mode: "native"}
	old := fixtureGroup("old", "read", "a.txt", "", strings.Repeat("old result ", 1500))
	latest := fixtureGroup("new", "read", "b.txt", "", strings.Repeat("latest exact result ", 66))
	cur := append(append([]Message{{Role: "user", Content: "current task"}}, old...), latest...)
	capped := append([]Message{{Role: "system", Content: promptFor(c)}}, cur...)
	capped[3].Content = capText(capped[3].Content, 600)
	target := estimate(capped, c.Mode) + 100
	got, n, err := compact(nil, cur, c, target)
	if err != nil || n != 1 || len(got) != 6 || got[5].Content != latest[1].Content || got[4].ToolCalls[0].ID != "new" || got[3].ToolID != "old" || !strings.Contains(got[3].Content, "truncated") || cur[2].Content != old[1].Content {
		t.Fatalf("newest tool not protected, n=%d err=%v", n, err)
	}
}
func TestCompactionWholeMutationGroupLedger(t *testing.T) {
	c := Config{Mode: "native"}
	old := fixtureGroup("big", "write", "a.txt", strings.Repeat("huge content ", 900), "OK: a.txt written\nRAW-SECRET-MARKER")
	latest := fixtureGroup("recent", "read", "b.txt", "", "exact new file data")
	cur := append(append([]Message{{Role: "user", Content: "original request"}}, old...), latest...)
	result, n, err := compact(nil, cur, c, 1400)
	if err != nil || n != 2 || len(result) != 4 || !strings.Contains(result[0].Content, `write "a.txt": ok`) || strings.Contains(result[0].Content, "RAW-SECRET") || result[1].Content != "original request" || result[2].ToolCalls[0].ID != "recent" || result[3].ToolID != "recent" || result[3].Content != latest[1].Content {
		t.Fatalf("unsafe group compaction: n=%d err=%v result=%#v", n, err, result)
	}
}
func TestContextBudgetOnlyTightens(t *testing.T) {
	b := newContextBudget(Config{Context: 8192, Output: 4096})
	initial := b.target()
	b.observe(500, &Usage{Prompt: 1000})
	if b.target() != initial/2 || b.adjusted(500) != 1000 {
		t.Fatalf("not calibrated: %#v", b)
	}
	before := b.target()
	b.observe(1000, &Usage{Prompt: 100})
	b.observe(1000, nil)
	if b.target() != before {
		t.Fatal("budget loosened")
	}
	b.tighten(750)
	if b.target() >= 750 || b.target() >= before {
		t.Fatal("retry not strictly smaller")
	}
	b.observe(50, &Usage{Prompt: int(^uint(0) >> 1)})
	if b.scale != 8000 {
		t.Fatal("unbounded provider usage")
	}
}
func TestAdaptiveContextRetryKeepsOutputAndBudget(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "note.txt"), []byte(strings.Repeat("line with sample code and enough data\n", 125)), 0600); err != nil {
		t.Fatal(err)
	}
	calls := 0
	rejected := 0
	var sizes []int
	var firstUsage int
	cfg := Config{Model: "fixture", Workspace: root, Mode: "native", Context: 4096, Output: 1024, Steps: 5, ToolChars: 5000, Timeout: 10}
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
			Max      int       `json:"max_tokens"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		calls++
		size := estimate(body.Messages, "native")
		sizes = append(sizes, size)
		if body.Max != 1024 {
			t.Errorf("changed requested output cap: %d", body.Max)
		}
		if !strings.Contains(body.Messages[1].Content, "inspect note") {
			t.Error("current prompt lost")
		}
		switch calls {
		case 1:
			firstUsage = size * 2
			sendSSE(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"read1","type":"function","function":{"name":"workspace","arguments":"{\"op\":\"read\",\"path\":\"note.txt\"}"}}]},"finish_reason":"tool_calls"}]}`, fmt.Sprintf(`{"choices":[],"usage":{"prompt_tokens":%d,"completion_tokens":15}}`, firstUsage))
		case 2:
			rejected = size
			if size > (cfg.Context-cfg.Output-128)/2 {
				t.Errorf("calibration failed: %d", size)
			}
			w.WriteHeader(400)
			w.Write([]byte(`{"error":{"code":"context_length_exceeded","message":"fixture limit"}}`))
		case 3:
			if size >= rejected {
				t.Errorf("retry did not shrink: %d >= %d", size, rejected)
			}
			sendSSE(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"list1","type":"function","function":{"name":"workspace","arguments":"{\"op\":\"list\",\"depth\":1}"}}]},"finish_reason":"tool_calls"}]}`)
		case 4:
			if size > rejected*7/8 || size > (cfg.Context-cfg.Output-128)*3/8 {
				t.Errorf("retry budget forgotten on next call: %d", size)
			}
			sendSSE(w, `{"choices":[{"delta":{"content":"Done."},"finish_reason":"stop"}]}`)
		default:
			t.Error("unnecessary additional request")
			w.WriteHeader(500)
		}
	}))
	defer p.Close()
	cfg.BaseURL = p.URL
	a := newApp()
	var done bool
	a.run(context.Background(), cfg, "inspect note", func(e Event) {
		if e.Kind == "done" {
			done = true
		}
		if e.Kind == "error" {
			t.Error(e.Text)
		}
	})
	if calls != 4 || !done {
		t.Fatalf("calls=%d sizes=%v done=%v", calls, sizes, done)
	}
}
func TestInterruptedResponseStoresProseNotPartialTool(t *testing.T) {
	root := t.TempDir()
	calls := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body struct{ Messages []Message }
		_ = json.NewDecoder(r.Body).Decode(&body)
		if calls == 1 {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Visible partial answer."}}]}`+"\n\n"+`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"unfinished","function":{"name":"workspace","arguments":"{\"op\":\"write\""}}]}}]}`+"\n\n")
			return // deliberately missing finish and DONE
		}
		found := false
		for _, m := range body.Messages {
			if len(m.ToolCalls) > 0 {
				t.Fatal("partial call replayed")
			}
			if m.Role == "assistant" && strings.Contains(m.Content, "Visible partial answer.") && strings.Contains(m.Content, "interrupted") {
				found = true
			}
		}
		if !found {
			t.Error("visible partial answer lost")
		}
		sendSSE(w, `{"choices":[{"delta":{"content":"Continued."},"finish_reason":"stop"}]}`)
	}))
	defer p.Close()
	a := newApp()
	cfg := Config{BaseURL: p.URL, Model: "fixture", Workspace: root, Mode: "native", Context: 8192, Output: 1024, Steps: 3, ToolChars: 3000, Timeout: 10}
	var failed, done bool
	a.run(context.Background(), cfg, "answer", func(e Event) {
		if e.Kind == "error" {
			failed = true
		}
	})
	if !failed || calls != 1 {
		t.Fatal("interrupted response retried")
	}
	a.run(context.Background(), cfg, "continue", func(e Event) {
		if e.Kind == "done" {
			done = true
		}
	})
	if !done || calls != 2 {
		t.Fatalf("could not continue: %d", calls)
	}
}

// A seeded set of multi-call native and text groups guards against dangling
// calls or synthetic text results as history and payload sizes vary.
func TestCompactionProtocolGroupsAcrossBudgets(t *testing.T) {
	for _, mode := range []string{"native", "text"} {
		for seed := 1; seed <= 30; seed++ {
			c := Config{Mode: mode}
			h := []Message{{Role: "user", Content: "old question " + strings.Repeat("q", seed*90)}, {Role: "assistant", Content: "old answer"}}
			cur := []Message{{Role: "user", Content: "immutable current task"}}
			for i := 0; i < 5; i++ {
				id := fmt.Sprintf("call%d", i)
				payload := strings.Repeat("some text ", (seed*17+i*43)%450)
				if mode == "native" {
					pair := fixtureGroup(id, "read", "a.txt", "", payload)
					if i%2 == 0 {
						extra := fixtureGroup(id+"b", "read", "b.txt", "", payload)
						pair[0].ToolCalls = append(pair[0].ToolCalls, extra[0].ToolCalls...)
						pair = append(pair, extra[1])
					}
					cur = append(cur, pair...)
				} else {
					cur = append(cur, Message{Role: "assistant", Content: `TOOL {"op":"read","path":"a.txt"}`}, Message{Role: "user", Content: "TOOL RESULT\n" + payload})
				}
			}
			original, _ := json.Marshal(cur)
			for _, target := range []int{950, 1600, 2400, 4000} {
				got, _, err := compact(h, cur, c, target)
				if err != nil {
					continue
				} // may not fit even the newest complete group
				if estimate(got, mode) > target {
					t.Fatalf("over-budget result: %s %d", mode, target)
				}
				found := false
				for i := 0; i < len(got); i++ {
					m := got[i]
					if m.Role == "user" && m.Content == "immutable current task" {
						found = true
					}
					if mode == "native" {
						if m.Role == "tool" {
							t.Fatalf("orphan tool %s", m.ToolID)
						}
						for _, call := range m.ToolCalls {
							i++
							if i >= len(got) || got[i].Role != "tool" || got[i].ToolID != call.ID {
								t.Fatal("dangling native call")
							}
						}
					} else if m.Role == "assistant" {
						_, matched, _ := parseTextTool(m.Content)
						if matched {
							i++
							if i >= len(got) || !textResult(got, i) {
								t.Fatal("dangling text call")
							}
						}
					}
				}
				if !found {
					t.Fatal("user prompt lost")
				}
			}
			after, _ := json.Marshal(cur)
			if string(after) != string(original) {
				t.Fatal("input mutated")
			}
		}
	}
}
