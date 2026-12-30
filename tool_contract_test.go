package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestExplicitFileArgumentContract(t *testing.T) {
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{`{"op":"read","path":"probe.txt"}`, true},
		{`{"op":"edit","path":"probe.txt","old":"before","new":"after"}`, true},
		{`{"op":"edit","path":"probe.txt","old":"before","new":""}`, true},
		{`{"op":"edit","path":"probe.txt","old":"before"}`, false},
		{`{"op":"edit","path":"probe.txt","old":"before","new":null}`, false},
		{`{"op":"edit","path":"probe.txt","text":"status=after"}`, false},
		{`{"op":"edit","path":"probe.txt","edits":[{"old":"a","new":"b"},{"old":"c","new":""}]}`, true},
		{`{"op":"edit","path":"probe.txt","edits":[{"old":"a"}]}`, false},
		{`{"op":"edit","path":"probe.txt","edits":[{"old":"","new":"b"}]}`, false},
		{`{"op":"edit","path":"probe.txt","edits":[]}`, false},
		{`{"op":"write","path":"probe.txt","text":""}`, true},
		{`{"op":"write","path":"probe.txt"}`, false},
		{`{"op":"write","path":"probe.txt","text":null}`, false},
		{`{"op":"write","path":"probe.txt","text":123}`, false},
		{`null`, false},
	} {
		_, err := decodeWorkspaceArgs([]byte(tc.raw))
		if (err == nil) != tc.ok {
			t.Errorf("%s: got %v want valid=%v", tc.raw, err, tc.ok)
		}
		_, matched, e := parseTextTool("TOOL " + tc.raw)
		if !matched || (e == nil) != tc.ok {
			t.Errorf("text contract differs: %s %v", tc.raw, e)
		}
	}
}
func contractTool(w http.ResponseWriter, id, args string, names ...string) {
	name := "workspace"
	if len(names) > 0 {
		name = names[0]
	}
	chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": id, "type": "function", "function": map[string]string{"name": name, "arguments": args}}}}, "finish_reason": "tool_calls"}}})
	sendSSE(w, string(chunk))
}
func TestMalformedGemmaEditRepairOnlyOnce(t *testing.T) {
	for _, repairSucceeds := range []bool{true, false} {
		t.Run(fmt.Sprint(repairSucceeds), func(t *testing.T) {
			root := t.TempDir()
			file := filepath.Join(root, "probe.txt")
			before := "status=before\nnonce=KEEP\n"
			_ = os.WriteFile(file, []byte(before), 0600)
			calls, approvals, corrections := 0, 0, 0
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body struct{ Messages []Message }
				_ = json.NewDecoder(r.Body).Decode(&body)
				switch calls {
				case 1:
					contractTool(w, "bad", `{"op":"edit","path":"probe.txt","text":"1 | status=after"}`)
				case 2:
					if !strings.Contains(body.Messages[0].Content, "file tool rejected") || !strings.Contains(body.Messages[len(body.Messages)-1].Content, "text is WRITE only") {
						t.Error("missing precise repair guidance")
					}
					sendSSE(w, `{"choices":[{"delta":{"content":"Premature success."},"finish_reason":"stop"}]}`)
				case 3:
					if repairSucceeds {
						contractTool(w, "fixed", `{"path":"probe.txt","old":"status=before","new":"status=after"}`, "edit_file")
					} else {
						sendSSE(w, `{"choices":[{"delta":{"content":"Still falsely claims success."},"finish_reason":"stop"}]}`)
					}
				case 4:
					if !repairSucceeds {
						t.Error("unbounded retry")
					}
					if strings.Contains(body.Messages[0].Content, "file tool rejected") {
						t.Error("stale repair hint")
					}
					sendSSE(w, `{"choices":[{"delta":{"content":"Done."},"finish_reason":"stop"}]}`)
				default:
					t.Error("too many model requests")
					w.WriteHeader(500)
				}
			}))
			defer p.Close()
			a := newApp()
			cfg := Config{BaseURL: p.URL, Model: "fixture", Workspace: root, Mode: "native", Context: 8192, Output: 1024, Steps: 8, ToolChars: 2000, Timeout: 10}
			var done, incomplete bool
			a.run(context.Background(), cfg, "edit probe.txt", func(e Event) {
				switch e.Kind {
				case "approval":
					approvals++
					actual, _ := os.ReadFile(file)
					if string(actual) != before {
						t.Error("wrote before approval")
					}
					a.mu.Lock()
					a.pending[e.ID] <- Decision{Allow: true}
					a.mu.Unlock()
				case "verification":
					corrections++
				case "done":
					done = true
				case "incomplete":
					incomplete = true
				case "error":
					t.Error(e.Text)
				}
			})
			actual, _ := os.ReadFile(file)
			if corrections != 1 {
				t.Fatalf("correction count %d", corrections)
			}
			if repairSucceeds {
				if calls != 4 || !done || incomplete || approvals != 1 || string(actual) != strings.ReplaceAll(before, "before", "after") {
					t.Fatalf("repair failed: calls=%d approvals=%d done=%v incomplete=%v file=%s", calls, approvals, done, incomplete, actual)
				}
			} else {
				if calls != 3 || done || !incomplete || approvals != 0 || string(actual) != before {
					t.Fatalf("false success was accepted: calls=%d approvals=%d done=%v incomplete=%v", calls, approvals, done, incomplete)
				}
			}
		})
	}
}
func TestDeniedEditDoesNotTriggerCorrection(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "p.txt")
	_ = os.WriteFile(file, []byte("unchanged"), 0600)
	calls := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			contractTool(w, "denied", `{"op":"edit","path":"p.txt","old":"unchanged","new":"changed"}`)
		} else {
			sendSSE(w, `{"choices":[{"delta":{"content":"Claimed success."},"finish_reason":"stop"}]}`)
		}
	}))
	defer p.Close()
	a := newApp()
	cfg := Config{BaseURL: p.URL, Model: "fixture", Workspace: root, Mode: "native", Context: 8192, Output: 1024, Steps: 8, ToolChars: 2000, Timeout: 10}
	var incomplete bool
	a.run(context.Background(), cfg, "change p.txt", func(e Event) {
		switch e.Kind {
		case "approval":
			a.mu.Lock()
			a.pending[e.ID] <- Decision{Allow: false}
			a.mu.Unlock()
		case "verification", "done":
			t.Errorf("denied action reported/retried as success: %+v", e)
		case "incomplete":
			incomplete = true
		}
	})
	actual, _ := os.ReadFile(file)
	if calls != 2 || !incomplete || string(actual) != "unchanged" {
		t.Fatal("denial not respected")
	}
}
func TestMalformedTextWriteNeverOverwrites(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "p.txt")
	_ = os.WriteFile(file, []byte("preserve"), 0600)
	calls := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			sendSSE(w, `{"choices":[{"delta":{"content":"TOOL {\"op\":\"write\",\"path\":\"p.txt\"}"},"finish_reason":"stop"}]}`)
		} else {
			sendSSE(w, `{"choices":[{"delta":{"content":"Claimed success."},"finish_reason":"stop"}]}`)
		}
	}))
	defer p.Close()
	a := newApp()
	cfg := Config{BaseURL: p.URL, Model: "fixture", Workspace: root, Mode: "text", Context: 8192, Output: 1024, Steps: 6, ToolChars: 2000, Timeout: 10, AllowEdits: true}
	var incomplete bool
	a.run(context.Background(), cfg, "modify p.txt", func(e Event) {
		if e.Kind == "incomplete" {
			incomplete = true
		}
		if e.Kind == "done" {
			t.Fatal("false complete")
		}
	})
	actual, _ := os.ReadFile(file)
	if calls != 3 || !incomplete || string(actual) != "preserve" {
		t.Fatalf("invalid text write escaped validation: %d %q", calls, actual)
	}
}

func TestReadReturnsRawBytesAndRange(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "p.txt")
	raw := "first\r\nsecond\r\nthird"
	_ = os.WriteFile(file, []byte(raw), 0600)
	w, e := newWorkspace(root, 2000, 10)
	if e != nil {
		t.Fatal(e)
	}
	got, e := w.read(file, ToolArgs{})
	if e != nil || got != raw {
		t.Fatalf("raw text lost: %q %v", got, e)
	}
	got, e = w.read(file, ToolArgs{Start: 2, End: 2})
	if e != nil || !strings.HasSuffix(got, "second\r\n") || strings.Contains(got, "2 |") {
		t.Fatalf("range polluted: %q %v", got, e)
	}
	_ = os.WriteFile(file, []byte("ERROR: literal file text"), 0600)
	got, e = w.read(file, ToolArgs{})
	if e != nil || strings.HasPrefix(got, "ERROR:") || !strings.HasSuffix(got, "ERROR: literal file text") {
		t.Fatal("literal status mistaken for error")
	}
}
func TestDedicatedEditLedgerAndRepeatBound(t *testing.T) {
	call := Call{ID: "x", Function: Function{Name: "edit_file", Arguments: `{"path":"a.txt","edits":[{"old":"a","new":"b"}]}`}}
	args, e := decodeNativeCall(call)
	if e != nil || args.Op != "edit" || len(args.Edits) != 1 {
		t.Fatal(args, e)
	}
	ledger := toolLedger([]Message{{Role: "assistant", ToolCalls: []Call{call}}, {Role: "tool", ToolID: "x", Content: "OK: a.txt updated"}})
	if len(ledger) != 1 || !strings.Contains(ledger[0], `edit "a.txt": ok`) {
		t.Fatal(ledger)
	}
	var evidence mutationEvidence
	for i := 0; i < 3; i++ {
		evidence.record(args, "ERROR: invalid parameters", true)
	}
	if !evidence.repeatedInvalid() {
		t.Fatal("malformed repeated calls not bounded")
	}
	evidence.record(args, "OK: a.txt updated", false)
	if evidence.pending() || evidence.repeatedInvalid() {
		t.Fatal("success did not resolve the failure")
	}
}

func TestWriteFileContractAndMissingRead(t *testing.T) {
	root := t.TempDir()
	w, e := newWorkspace(root, 2000, 10)
	if e != nil {
		t.Fatal(e)
	}
	result := w.execute(context.Background(), ToolArgs{Op: "read", Path: "new.py"}, false, func(string, string, string) bool { return false })
	if !strings.HasPrefix(result, "ERROR: file not found.") || !strings.Contains(result, "write_file") || strings.Contains(result, root) {
		t.Fatalf("missing-file feedback: %s", result)
	}
	mk := func(raw string) Call { return Call{Function: Function{Name: "write_file", Arguments: raw}} }
	a, e := decodeNativeCall(mk(`{"path":"new.py","text":"print(1)"}`))
	if e != nil || a.Op != "write" || a.Path != "new.py" {
		t.Fatal(a, e)
	}
	if _, e = decodeNativeCall(mk(`{"path":"new.py"}`)); e == nil {
		t.Fatal("missing text accepted")
	}
	if res := w.execute(context.Background(), a, false, func(string, string, string) bool { return true }); !strings.HasPrefix(res, "OK:") || !strings.Contains(res, "no final newline") {
		t.Fatal(res)
	}
	a.Text += "\n"
	if res := w.execute(context.Background(), a, true, func(string, string, string) bool { return true }); !strings.Contains(res, "ends with newline") {
		t.Fatal(res)
	}
	if res := w.execute(context.Background(), a, true, func(string, string, string) bool { return true }); !strings.Contains(res, "unchanged") || !strings.Contains(res, "ends with newline") {
		t.Fatal(res)
	}
}
func TestMissingFileReadCycleStops(t *testing.T) {
	root := t.TempDir()
	calls := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		contractTool(w, fmt.Sprint("read", calls), `{"op":"read","path":"new.py"}`)
	}))
	defer p.Close()
	a := newApp()
	cfg := Config{BaseURL: p.URL, Model: "fixture", Workspace: root, Mode: "native", Context: 8192, Output: 1024, Steps: 8, ToolChars: 2000, Timeout: 10}
	var incomplete bool
	a.run(context.Background(), cfg, "create new.py", func(e Event) {
		if e.Kind == "incomplete" {
			incomplete = true
		}
		if e.Kind == "done" {
			t.Error("missing read loop marked done")
		}
	})
	if calls != 3 || !incomplete {
		t.Fatalf("loop not stopped: calls=%d incomplete=%v", calls, incomplete)
	}
}
func TestFailedCommandDoesNotMarkTaskComplete(t *testing.T) {
	for _, recover := range []bool{false, true} {
		t.Run(fmt.Sprint(recover), func(t *testing.T) {
			root := t.TempDir()
			calls := 0
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if calls == 1 {
					contractTool(w, "failed", `{"op":"run","command":"exit 7"}`)
					return
				}
				if calls == 2 && recover {
					contractTool(w, "corrected", `{"op":"run","command":"echo verified"}`)
					return
				}
				sendSSE(w, `{"choices":[{"delta":{"content":"Done."},"finish_reason":"stop"}]}`)
			}))
			defer p.Close()
			a := newApp()
			cfg := Config{BaseURL: p.URL, Model: "fixture", Workspace: root, Mode: "native", Context: 8192, Output: 1024, Steps: 8, ToolChars: 2000, Timeout: 10}
			var incomplete, done bool
			a.run(context.Background(), cfg, "run explicitly approved command", func(e Event) {
				if e.Kind == "approval" {
					a.mu.Lock()
					a.pending[e.ID] <- Decision{Allow: true}
					a.mu.Unlock()
				}
				if e.Kind == "incomplete" && e.Op == "run" {
					incomplete = true
				}
				if e.Kind == "done" {
					done = true
				}
			})
			if recover {
				if !done || incomplete || calls != 3 {
					t.Fatal("successful later command not recognized")
				}
			} else {
				if done || !incomplete || calls != 2 {
					t.Fatal("failed command reported done")
				}
			}
		})
	}
}

func TestStderrWithZeroExitIsVisible(t *testing.T) {
	root := t.TempDir()
	w, e := newWorkspace(root, 2000, 10)
	if e != nil {
		t.Fatal(e)
	}
	command := "printf diagnostic >&2"
	if runtime.GOOS == "windows" {
		command = "[Console]::Error.WriteLine('diagnostic')"
	}
	result := w.execute(context.Background(), ToolArgs{Op: "run", Command: command}, false, func(string, string, string) bool { return true })
	if !strings.HasPrefix(result, "Exit 0\n[stderr present;") || !strings.Contains(result, "diagnostic") {
		t.Fatalf("missing error-stream warning: %s", result)
	}
	var evidence workflowEvidence
	evidence.record(ToolArgs{Op: "run"}, result)
	if evidence.commandFailed {
		t.Fatal("stderr alone is not a nonzero exit")
	}
}

func TestExplicitFinalNewlinePolicy(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		text, want string
		flag       *bool
	}{
		{"old", "old", nil}, {"old\n\n", "old\n\n", nil},
		{"old", "old\n", &yes}, {"", "\n", &yes}, {"old\n", "old\n", &yes},
		{"one\r\ntwo", "one\r\ntwo\r\n", &yes}, {"one\r", "one\r\n", &yes},
		{"old\r\n\r\n", "old", &no}, {"old\n", "old", &no}, {"old  ", "old  ", &no},
	} {
		if got := effectiveWriteText(ToolArgs{Text: tc.text, FinalNewline: tc.flag}); got != tc.want {
			t.Errorf("%q => %q want %q", tc.text, got, tc.want)
		}
	}
	for _, raw := range []string{
		`{"op":"write","path":"a","text":"a","final_newline":null}`,
		`{"op":"write","path":"a","text":"a","final_newline":"true"}`,
		`{"op":"edit","path":"a","old":"a","new":"b","final_newline":true}`,
		`{"op":"read","path":"a","final_newline":false}`,
	} {
		if _, e := decodeWorkspaceArgs([]byte(raw)); e == nil {
			t.Fatalf("accepted invalid ending: %s", raw)
		}
	}
	root := t.TempDir()
	w, e := newWorkspace(root, 2000, 10)
	if e != nil {
		t.Fatal(e)
	}
	call := Call{Function: Function{Name: "write_file", Arguments: `{"path":"a.txt","text":"alpha","final_newline":true}`}}
	a, e := decodeNativeCall(call)
	if e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(root, "a.txt")
	out := w.execute(context.Background(), a, false, func(op, path, detail string) bool {
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatal("file changed before approval")
		}
		if strings.Contains(detail, "无末尾换行") {
			t.Fatal("preview differs from required ending")
		}
		return true
	})
	got, _ := os.ReadFile(file)
	if string(got) != "alpha\n" || !strings.Contains(out, "ends with newline") {
		t.Fatalf("unexpected write bytes %q: %s", got, out)
	}
	a.FinalNewline = &no
	out = w.execute(context.Background(), a, false, func(op, path, detail string) bool {
		old, _ := os.ReadFile(file)
		if string(old) != "alpha\n" {
			t.Fatal("changed before approval")
		}
		if !strings.Contains(detail, "无末尾换行") {
			t.Fatal("preview missing exact ending")
		}
		return false
	})
	got, _ = os.ReadFile(file)
	if string(got) != "alpha\n" || !strings.HasPrefix(out, "DENIED:") {
		t.Fatal("denial did not preserve exact bytes")
	}
}

func TestPythonTracebackWithZeroExitIsFailure(t *testing.T) {
	root := t.TempDir()
	w, e := newWorkspace(root, 2000, 10)
	if e != nil {
		t.Fatal(e)
	}
	command := "printf 'Traceback (most recent call last):\nTypeError: fixture\n' >&2"
	if runtime.GOOS == "windows" {
		command = "[Console]::Error.WriteLine('Traceback (most recent call last):'); [Console]::Error.WriteLine('TypeError: fixture')"
	}
	result := w.execute(context.Background(), ToolArgs{Op: "run", Command: command}, false, func(string, string, string) bool { return true })
	if !strings.HasPrefix(result, "ERROR:") || !strings.Contains(result, "Python traceback on stderr despite exit code 0") || !strings.Contains(result, "TypeError: fixture") {
		t.Fatalf("exception was not surfaced: %s", result)
	}
	var evidence workflowEvidence
	evidence.record(ToolArgs{Op: "run"}, result)
	if !evidence.commandFailed || !evidence.scriptException {
		t.Fatal("exception was marked complete")
	}
	// A process may emit the marker over multiple writes and after the
	// user-visible output cap. Capture it separately without retaining logs.
	out := limitedOutput{limit: 5}
	stderr := stderrOutput{target: &out}
	for _, p := range []string{"Traceback (most ", "recent call ", "last):", "\nTypeError: fixture"} {
		_, _ = stderr.Write([]byte(p))
	}
	if !stderr.traceback || !strings.Contains(out.String(), "truncated") {
		t.Fatal("split/truncated traceback not recognized")
	}
}

func TestUnchangedFailedScriptRetryIsBounded(t *testing.T) {
	a := ToolArgs{Op: "run", Program: "blender", Args: []string{"--background", "--python", "script.py"}}
	var w workflowEvidence
	w.record(a, "ERROR: exit status 1; Python traceback on stderr")
	if !w.unchangedScriptRetry(a) {
		t.Fatal("unchanged failed invocation not recognized")
	}
	w.record(ToolArgs{Op: "edit", Path: "script.py"}, "OK: script.py unchanged (already matches requested content)")
	if !w.unchangedScriptRetry(a) {
		t.Fatal("no-op edit reset failure")
	}
	w.record(a, unchangedScriptFailure)
	if w.stuck() {
		t.Fatal("stopped after one blocked attempt")
	}
	w.record(a, unchangedScriptFailure)
	if !w.stuck() {
		t.Fatal("unbounded repeated failure")
	}
	w.record(ToolArgs{Op: "edit", Path: "script.py"}, "OK: script.py updated (30 bytes)")
	if w.stuck() || w.unchangedScriptRetry(a) {
		t.Fatal("actual correction was blocked")
	}
	w.record(a, "Exit 0")
	if w.commandFailed || w.scriptException {
		t.Fatal("successful correction did not clear failure")
	}
}

func TestListSpecificBinaryArtifactReturnsMetadata(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "house scene.blend")
	if e := os.WriteFile(p, []byte{0, 1, 2, 3, 4}, 0600); e != nil {
		t.Fatal(e)
	}
	w, e := newWorkspace(root, 2000, 10)
	if e != nil {
		t.Fatal(e)
	}
	result := w.execute(context.Background(), ToolArgs{Op: "list", Path: "house scene.blend"}, false, func(string, string, string) bool { t.Fatal("metadata requires no command approval"); return false })
	if !strings.Contains(result, "house scene.blend (file, 5 bytes)") || strings.ContainsRune(result, 0) {
		t.Fatalf("wrong metadata result %q", result)
	}
	result = w.execute(context.Background(), ToolArgs{Op: "list", Path: "missing.blend"}, false, nil)
	if !strings.HasPrefix(result, "ERROR:") {
		t.Fatalf("missing file not reported: %s", result)
	}
}
