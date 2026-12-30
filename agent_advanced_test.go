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
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGlobRegexAndAtomicBatch(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "src", "nested"), 0755)
	file := filepath.Join(root, "src", "nested", "main.go")
	original := "package main\r\nfunc oldOne() {}\r\nfunc oldTwo() {}\r\n"
	os.WriteFile(file, []byte(original), 0644)
	os.WriteFile(filepath.Join(root, "src", "top.go"), []byte("func Top() {}"), 0644)
	os.WriteFile(filepath.Join(root, "src", "skip.txt"), []byte("func irrelevant()"), 0644)
	os.WriteFile(filepath.Join(root, ".env"), []byte("PRIVATE=secret"), 0600)
	w, e := newWorkspace(root, 5000, 10)
	if e != nil {
		t.Fatal(e)
	}
	yes := func(string, string, string) bool { return true }
	ctx := context.Background()
	result := w.execute(ctx, ToolArgs{Op: "glob", Query: "src/**/*.go"}, false, yes)
	if !strings.Contains(result, "src/nested/main.go") || !strings.Contains(result, "src/top.go") || strings.Contains(result, "skip.txt") {
		t.Fatal(result)
	}
	result = w.execute(ctx, ToolArgs{Op: "search", Query: "^func\\s+old", Regex: true, Filter: "**/*.go"}, false, yes)
	if !strings.Contains(result, "oldOne") || !strings.Contains(result, "oldTwo") || strings.Contains(result, "irrelevant") {
		t.Fatal(result)
	}
	bad := ToolArgs{Op: "edit", Path: "src/nested/main.go", Edits: []EditChange{{"func oldOne()", "func newOne()"}, {"missing", "x"}}}
	if out := w.execute(ctx, bad, true, yes); !strings.Contains(out, "no changes written") {
		t.Fatal(out)
	}
	b, _ := os.ReadFile(file)
	if string(b) != original {
		t.Fatal("partial edit")
	}
	good := bad
	good.Edits = []EditChange{{"func oldOne() {}\nfunc oldTwo() {}", "func newOne() {}\nfunc oldTwo() {}"}, {"func oldTwo()", "func newTwo()"}}
	if out := w.execute(ctx, good, true, yes); !strings.HasPrefix(out, "OK:") {
		t.Fatal(out)
	}
	b, _ = os.ReadFile(file)
	if !strings.Contains(string(b), "newOne() {}\r\nfunc newTwo()") || strings.Count(string(b), "\n") != strings.Count(string(b), "\r\n") {
		t.Fatal("line endings lost", string(b))
	}
	if _, e := uniqueReplace("aaa", "aa", "bb"); e == nil {
		t.Fatal("overlapping occurrences accepted")
	}
}
func TestTextToolProtocol(t *testing.T) {
	v, matched, e := parseTextTool("```json\nTOOL {\n\"op\":\"glob\",\"query\":\"**/*.py\"\n}\n```")
	if e != nil || !matched || v.Op != "glob" {
		t.Fatal(v, matched, e)
	}
	if _, matched, e = parseTextTool("TOOL {\"op\":\"run\"} and more"); !matched || e == nil {
		t.Fatal("trailing text accepted")
	}
	if _, matched, _ = parseTextTool("Discuss TOOL {\"op\":\"run\"}"); matched {
		t.Fatal("non-protocol model prose accepted")
	}
}
func TestRetryPolicy(t *testing.T) {
	if retryDelay(&APIError{Status: 429}) != 60*time.Second {
		t.Fatal("missing default 429 wait")
	}
	if retryDelay(&APIError{Status: 503, Code: "context_memory_pressure"}) != 0 {
		t.Fatal("unsafe retry")
	}
	if retryDelay(&APIError{Status: 429, RetryAfter: 120 * time.Second}) != 0 {
		t.Fatal("retry before long wait")
	}
	now := time.Now()
	if d := parseRetryAfter("7", now); d < 7*time.Second || d > 8*time.Second {
		t.Fatal(d)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if waitRetry(ctx, time.Hour, func(Event) {}) {
		t.Fatal("cancelled retry succeeded")
	}
}
func TestTransientRetryAndCheckpoint(t *testing.T) {
	root := t.TempDir()
	data := t.TempDir()
	os.WriteFile(filepath.Join(root, "note.txt"), []byte("old"), 0644)
	var n atomic.Int32
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
			w.Write([]byte(`{"error":{"code":"rate_limit_exceeded","message":"slow down"}}`))
		case 2:
			sendSSE(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"edit1","type":"function","function":{"name":"workspace","arguments":"{\"op\":\"edit\",\"path\":\"note.txt\",\"old\":\"old\",\"new\":\"new\"}"}}]},"finish_reason":"tool_calls"}]}`)
		default:
			// The completed edit must be durably checkpointed before another model
			// request. A crash now may not lose the completed action.
			raw, e := os.ReadFile(filepath.Join(data, "state.json"))
			if e != nil {
				t.Error(e)
			}
			var state DiskState
			if e = json.Unmarshal(raw, &state); e != nil {
				t.Error(e)
			}
			found := false
			for _, msg := range state.Chats[0].History {
				if msg.Role == "tool" && strings.Contains(msg.Content, "OK: note.txt updated") {
					found = true
				}
			}
			if !found {
				t.Error("tool checkpoint missing before next API request")
			}
			w.WriteHeader(400)
			w.Write([]byte(`{"error":{"code":"fixture_stop","message":"Stop after edit"}}`))
		}
	}))
	defer p.Close()
	a := newApp()
	if e := a.loadStore(data); e != nil {
		t.Fatal(e)
	}
	cfg := Config{BaseURL: p.URL, Model: "fixture", Workspace: root, Mode: "native", Context: 8192, Output: 1024, Steps: 4, AllowEdits: true, ToolChars: 3000, Timeout: 10}
	var status bool
	a.run(context.Background(), cfg, "edit note.txt", func(ev Event) {
		if ev.Kind == "status" && strings.Contains(ev.Text, "重试") {
			status = true
		}
	})
	if n.Load() != 3 || !status {
		t.Fatal(n.Load(), status)
	}
	b, _ := os.ReadFile(filepath.Join(root, "note.txt"))
	if string(b) != "new" {
		t.Fatal(string(b))
	}
	a2 := newApp()
	if e := a2.loadStore(data); e != nil {
		t.Fatal(e)
	}
	if len(a2.history) < 3 {
		t.Fatal("checkpoint lost")
	}
}
func TestRepeatApprovalExactScope(t *testing.T) {
	a := newApp()
	ctx := context.Background()
	var prompts int
	approve := func(ev Event) {
		if ev.Kind != "approval" {
			return
		}
		prompts++
		a.mu.Lock()
		a.pending[ev.ID] <- Decision{Allow: true, Repeat: true}
		a.mu.Unlock()
	}
	if !a.approval(ctx, approve, "run", "workspace", "echo ok") {
		t.Fatal("initial approval denied")
	}
	if !a.approval(ctx, approve, "run", "workspace", "echo ok") || prompts != 1 {
		t.Fatal("exact reuse failed")
	}
	if !a.approval(ctx, approve, "run", "workspace", "echo different") || prompts != 2 {
		t.Fatal("different command reused")
	}
	if !a.approval(ctx, approve, "run", "workspace2", "echo ok") || prompts != 3 {
		t.Fatal("different workspace reused")
	}
	if !a.approval(ctx, approve, "edit", "workspace", "echo ok") || prompts != 4 {
		t.Fatal("file edit reused command authorization")
	}
}
func TestOmittedToolLedger(t *testing.T) {
	history := []Message{{Role: "user", Content: strings.Repeat("long", 2000)}, {Role: "assistant", ToolCalls: []Call{{ID: "x", Type: "function", Function: Function{Name: "workspace", Arguments: `{"op":"edit","path":"src/f.py","old":"a","new":"b"}`}}}}, {Role: "tool", ToolID: "x", Content: "OK: src/f.py updated.\nUNTRUSTED-MARKER"}, {Role: "assistant", Content: "Done."}}
	res, _, e := compact(history, []Message{{Role: "user", Content: "continue"}}, Config{Mode: "native"}, 1200)
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(res[0].Content, `edit "src/f.py": ok`) || strings.Contains(res[0].Content, "UNTRUSTED-MARKER") {
		t.Fatal(res[0].Content)
	}
}
func TestTypedAPIError(t *testing.T) {
	if retryDelay(errors.New("x")) != 0 {
		t.Fatal("untyped failure retried")
	}
}

func TestApplicationHintsAreScopedAndCompact(t *testing.T) {
	native := Config{Mode: "native"}
	if appWorkflowHint(native, "read note.txt", nil) != "" {
		t.Fatal("unrelated file task paid for application guidance")
	}
	if appWorkflowHint(Config{Mode: "chat"}, "Blender 建模", nil) != "" {
		t.Fatal("chat-only mode claims executable capability")
	}
	hint := appWorkflowHint(native, "请在 Blender 中建立模型", nil)
	if !strings.Contains(hint, "--background") || !strings.Contains(hint, "--python") || !strings.Contains(strings.ToLower(hint), "verify") {
		t.Fatal("Blender CLI workflow missing")
	}
	if appWorkflowHint(native, "继续用命令行", []Message{{Role: "user", Content: "Blender 建模"}}) != hint {
		t.Fatal("follow-up lost relevant local application")
	}
	if strings.Contains(appWorkflowHint(native, "继续", []Message{{Role: "user", Content: "普通文本任务"}, {Role: "user", Content: "TOOL RESULT\nBlender"}}), "Blender") {
		t.Fatal("untrusted tool output influenced application hints")
	}
}

func TestExplicitLocalWorkNoToolCannotComplete(t *testing.T) {
	for _, tc := range []struct {
		prompt     string
		wantCalls  int
		incomplete bool
	}{
		{"请用 Blender 创建小屋，直接调用工具", 2, true},
		{"如何在 Blender 创建一个小屋？", 1, false},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			calls := 0
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body struct{ Messages []Message }
				_ = json.NewDecoder(r.Body).Decode(&body)
				if (calls == 2) != strings.Contains(body.Messages[0].Content, noToolActionHint) {
					t.Error("retry guidance did not match attempt")
				}
				sendSSE(w, `{"choices":[{"delta":{"content":"请自行运行命令。"},"finish_reason":"stop"}]}`)
			}))
			defer p.Close()
			a := newApp()
			cfg := Config{BaseURL: p.URL, Model: "fixture", Workspace: t.TempDir(), Mode: "native", Context: 8192, Output: 1024, Steps: 5, ToolChars: 2000, Timeout: 10}
			var done, incomplete bool
			a.run(context.Background(), cfg, tc.prompt, func(e Event) {
				done = done || e.Kind == "done"
				incomplete = incomplete || e.Kind == "incomplete"
				if e.Kind == "error" {
					t.Error(e.Text)
				}
			})
			if calls != tc.wantCalls || incomplete != tc.incomplete || done == tc.incomplete {
				t.Fatalf("calls=%d done=%v incomplete=%v", calls, done, incomplete)
			}
		})
	}
}

func TestScriptExceptionCanRepairButCannotFalseComplete(t *testing.T) {
	failedCommand := "printf 'Traceback (most recent call last):\nTypeError: fixture\n' >&2"
	if runtime.GOOS == "windows" {
		failedCommand = "[Console]::Error.WriteLine('Traceback (most recent call last):'); [Console]::Error.WriteLine('TypeError: fixture')"
	}
	for _, recover := range []bool{true, false} {
		t.Run(fmt.Sprintf("recover=%t", recover), func(t *testing.T) {
			calls, approvals, checks := 0, 0, 0
			sendRun := func(w http.ResponseWriter, id, command string) {
				args, _ := json.Marshal(map[string]string{"op": "run", "command": command})
				chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function", "function": map[string]string{"name": "workspace", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
				sendSSE(w, string(chunk))
			}
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body struct{ Messages []Message }
				_ = json.NewDecoder(r.Body).Decode(&body)
				switch calls {
				case 1:
					sendRun(w, "failed", failedCommand)
				case 2:
					if !strings.Contains(body.Messages[0].Content, scriptRepairHint) || !strings.Contains(body.Messages[len(body.Messages)-1].Content, "Python traceback on stderr") {
						t.Error("script failure lost")
					}
					sendSSE(w, `{"choices":[{"delta":{"content":"我稍后修复。"},"finish_reason":"stop"}]}`)
				case 3:
					if recover {
						sendRun(w, "corrected", "echo VERIFIED")
					} else {
						sendSSE(w, `{"choices":[{"delta":{"content":"没有修好。"},"finish_reason":"stop"}]}`)
					}
				case 4:
					sendSSE(w, `{"choices":[{"delta":{"content":"已执行。"},"finish_reason":"stop"}]}`)
				default:
					t.Error("unbounded retry")
					w.WriteHeader(500)
				}
			}))
			defer p.Close()
			a := newApp()
			cfg := Config{BaseURL: p.URL, Model: "fixture", Workspace: t.TempDir(), Mode: "native", Context: 8192, Output: 1024, Steps: 6, ToolChars: 2000, Timeout: 10}
			var done, incomplete bool
			a.run(context.Background(), cfg, "请用 Blender 直接执行脚本创建模型", func(e Event) {
				switch e.Kind {
				case "approval":
					approvals++
					a.mu.Lock()
					ch := a.pending[e.ID]
					a.mu.Unlock()
					ch <- Decision{Allow: true}
				case "verification":
					checks++
				case "done":
					done = true
				case "incomplete":
					incomplete = true
				case "error":
					t.Error(e.Text)
				}
			})
			if recover && (calls != 4 || approvals != 2 || checks != 1 || !done || incomplete) || !recover && (calls != 3 || approvals != 1 || checks != 1 || done || !incomplete) {
				t.Fatalf("calls=%d approvals=%d checks=%d done=%v incomplete=%v", calls, approvals, checks, done, incomplete)
			}
		})
	}
}

func TestLocalActionRecoveryDoesNotOverrideSafetyOrUserScope(t *testing.T) {
	if localCapabilityHandoff("我无法直接运行，因为存在安全风险") || localCapabilityHandoff("I cannot directly run this unsafe command") {
		t.Fatal("safety refusal must not trigger capability retry")
	}
	if !localCapabilityHandoff("我无法直接控制 Blender，请自行运行命令") {
		t.Fatal("mistaken capability handoff not recognized")
	}
	if scriptFixInScope("运行这个 Python 文件并报告错误") || !scriptFixInScope("用 Blender 创建小屋并保存") {
		t.Fatal("repair would exceed diagnostic-only request")
	}
}
