package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func replayFixture(id, path string, n int) []Message {
	return fixtureGroup(id, "write", path, strings.Repeat("code line "+id+"\n", n), fmt.Sprintf("OK: %s updated (123 bytes; LF; read-back verified).", path))
}
func seededReplayHistory() []Message {
	h := []Message{{Role: "user", Content: "Keep the project constraints exactly: do not overwrite protected.txt"}}
	h = append(h, replayFixture("old-a", "source a.py", 550)...)
	h = append(h, Message{Role: "assistant", Content: "Created the initial source. Keep test behavior."}, Message{Role: "user", Content: "Continue the work and verify exact result"})
	h = append(h, replayFixture("old-b", "nested/b.py", 500)...)
	h = append(h, fixtureGroup("failed", "run", "", "", "ERROR: test failure at exact line 42 — do not assume success")...)
	h = append(h, Message{Role: "assistant", Content: "Test failed; inspect it before rerunning."})
	h = append(h, Message{Role: "user", Content: "Fix next part without repeating earlier writes."})
	h = append(h, replayFixture("recent", "latest.py", 100)...)
	h = append(h, fixtureGroup("read", "read", "latest.py", "", "Raw lines 1–3 of 3 (this header is not file text):\nexact current anchor\n")...)
	h = append(h, Message{Role: "assistant", Content: "Latest file read complete."})
	return h
}
func TestReplayProjectionPreservesInstructionsEvidenceAndGroups(t *testing.T) {
	c := Config{Mode: "native", Context: 8192, Output: 1024}
	h := seededReplayHistory()
	before, _ := json.Marshal(h)
	next, res := planReplay(h, nil, c, "")
	if !res.Changed || res.Removed != 2 || res.Before-res.After < 1000 || len(next) != 2 {
		t.Fatalf("unexpected result: %+v markers=%d", res, len(next))
	}
	projected, _ := replayProjection(h, next)
	wire, _ := json.Marshal(projected)
	for _, s := range []string{"do not overwrite protected.txt", "source a.py", "nested/b.py", "read-back verified", "ERROR: test failure", "exact line 42", "exact current anchor", "latest.py", "Latest file read complete"} {
		if !strings.Contains(string(wire), s) {
			t.Fatalf("lost %q", s)
		}
	}
	if strings.Contains(string(wire), "code line old-a") || strings.Contains(string(wire), "code line old-b") || !strings.Contains(string(wire), "code line recent") || strings.Contains(string(wire), "ReplayCheckpoint") {
		t.Fatal("old payload retained or recent payload lost")
	}
	if after, _ := json.Marshal(h); string(after) != string(before) {
		t.Fatal("original history mutated")
	}
	again, noop := planReplay(h, next, c, "")
	if noop.Changed || noop.Before != noop.After || len(again) != len(next) {
		t.Fatal("manual compaction not idempotent")
	}
	if got := strings.Join(toolLedger(projected), "\n"); !strings.Contains(got, `write "source a.py": ok (historical`) || !strings.Contains(got, `write "nested/b.py": ok (historical`) {
		t.Fatalf("emergency ledger lost historical outcomes: %s", got)
	}
	// Failed/unknown, generic OK, read and multi-call groups cannot become checkpoints.
	for _, out := range []string{"OK: a.py updated.", "UNKNOWN: effects may remain", "DENIED: user rejected", "ERROR: failed", "OK: a.py updated (10 bytes; LF; read-back verified).\nUNTRUSTED"} {
		g := fixtureGroup("x", "write", "a.py", strings.Repeat("bad", 2000), out)
		if _, ok := replayMutation(g); ok {
			t.Fatalf("unsafe candidate accepted %q", out)
		}
	}
}
func TestReplayTextToolProtocolRetained(t *testing.T) {
	g := replayFixture("text", "text.py", 600)
	g = []Message{{Role: "assistant", Content: "TOOL " + g[0].ToolCalls[0].Function.Arguments}, {Role: "user", Content: "TOOL RESULT\n" + g[1].Content}}
	h := append([]Message{{Role: "user", Content: "Original request"}}, g...)
	h = append(h, Message{Role: "assistant", Content: "No additional action"})
	h = append(h, replayFixture("last1", "one.py", 100)...)
	h = append(h, replayFixture("last2", "two.py", 100)...)
	marks, res := planReplay(h, nil, Config{Mode: "text"}, "")
	if !res.Changed || res.Removed != 1 {
		t.Fatalf("text compaction failed %+v", res)
	}
	p, _ := replayProjection(h, marks)
	if p[0].Content != "Original request" || p[1].Role != "assistant" || len(p[1].ToolCalls) != 0 || strings.Contains(p[1].Content, "TOOL RESULT\n") {
		t.Fatal("dangling text result")
	}
}
func TestReplayAutoHighWaterHysteresisAndLargeContext(t *testing.T) {
	h := seededReplayHistory()
	cur := []Message{{Role: "user", Content: "Next user task"}}
	small := Config{Mode: "native", Context: 8192, Output: 1024}
	big := Config{Mode: "native", Context: 1048576, Output: 131072}
	var policy replayAuto
	next, res := policy.consider(h, cur, nil, small, newContextBudget(small), "", 0)
	if !res.Changed || len(next) == 0 {
		t.Fatalf("8k high-water failed: %+v", res)
	}
	for step := 1; step <= 10; step++ {
		_, r := policy.consider(h, cur, next, small, newContextBudget(small), "", step)
		if r.Changed {
			t.Fatal("recompacted already stable history")
		}
	}
	policy = replayAuto{}
	_, r := policy.consider(h, cur, nil, big, newContextBudget(big), "", 0)
	if r.Changed || policy.attempted {
		t.Fatal("needless compaction on 1M context")
	}
	policy = replayAuto{}
	_, r = policy.consider(nil, cur, nil, small, newContextBudget(small), "", 0)
	if r.Changed || policy.attempted {
		t.Fatal("short request changed")
	}
	// An observed provider estimate ratio reduces the trigger threshold.
	calibrated := newContextBudget(big)
	calibrated.limit = 5000
	_, r = policy.consider(h, cur, nil, big, calibrated, "", 1)
	if !r.Changed {
		t.Fatal("calibrated budget ignored")
	}
}
func replayPost(t *testing.T, s *httptest.Server, a *App, path string, req any, code int, out any) []byte {
	t.Helper()
	r := postLocal(t, s, a, path, req)
	defer r.Body.Close()
	b, e := io.ReadAll(r.Body)
	if e != nil || r.StatusCode != code {
		t.Fatalf("%s status=%d want=%d err=%v body=%s", path, r.StatusCode, code, e, b)
	}
	if out != nil {
		if e := json.Unmarshal(b, out); e != nil {
			t.Fatal(e)
		}
	}
	return b
}
func replaySetup(t *testing.T, upURL string, history []Message, context int) (*App, *httptest.Server, string, Config) {
	t.Helper()
	a := newApp()
	dir := t.TempDir()
	if e := a.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	canonical, e := filepath.EvalSymlinks(root)
	if e != nil {
		t.Fatal(e)
	}
	root = canonical
	s := httptest.NewServer(a.handler())
	t.Cleanup(s.Close)
	var state PublicState
	replayPost(t, s, a, "/api/profile/save", map[string]string{"name": "Fixture", "baseURL": upURL}, 200, &state)
	c := state.Config
	c.ChatID = state.Active
	c.Model = "fixture"
	c.Workspace = root
	c.Context = context
	c.Output = 1024
	c.Steps = 4
	c.AllowEdits = true
	replayPost(t, s, a, "/api/chat/settings", c, 200, &state)
	a.mu.Lock()
	a.history = history
	a.mode = c.Mode
	a.project = root
	a.provider = upURL + "|" + fmt.Sprintf("%x", sha256.Sum256(nil))
	a.activeLocked().Events = []Event{{Kind: "user", Text: "Original visible task"}, {Kind: "text", Text: "Original visible response"}}
	a.syncChatLocked()
	e = a.saveLocked()
	a.mu.Unlock()
	if e != nil {
		t.Fatal(e)
	}
	return a, s, dir, c
}
func TestReplayManualAPIAndFutureProviderPayload(t *testing.T) {
	var calls atomic.Int32
	var sent []Message
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body struct {
			Messages []Message `json:"messages"`
		}
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		sent = body.Messages
		sendSSE(w, `{"choices":[{"delta":{"content":"Finished follow-up."},"finish_reason":"stop"}]}`)
	}))
	defer up.Close()
	h := seededReplayHistory()
	a, s, dir, c := replaySetup(t, up.URL, h, 32768)
	type response struct {
		compactResult
		State PublicState `json:"state"`
	}
	var result response
	replayPost(t, s, a, "/api/context/compact", map[string]string{"chatID": "stale"}, 409, nil)
	a.mu.Lock()
	a.busy = true
	a.mu.Unlock()
	replayPost(t, s, a, "/api/context/compact", map[string]string{"chatID": c.ChatID}, 409, nil)
	a.mu.Lock()
	a.busy = false
	a.mu.Unlock()
	// Save failure is atomic; no replay marks, history, or events are changed.
	oldPath := a.storePath
	a.storePath = dir
	replayPost(t, s, a, "/api/context/compact", map[string]string{"chatID": c.ChatID}, 500, nil)
	a.storePath = oldPath
	if len(a.activeLocked().CompactedGroups) != 0 {
		t.Fatal("failed save retained marks")
	}
	replayPost(t, s, a, "/api/context/compact", map[string]string{"chatID": c.ChatID}, 200, &result)
	if calls.Load() != 0 || !result.Changed || result.Before <= result.After || result.Removed <= 0 || len(result.State.Events) != 2 || result.State.Events[1].Text != "Original visible response" {
		t.Fatalf("manual API changed transcript or called provider: %+v", result)
	}
	oldAfter := result.After
	replayPost(t, s, a, "/api/context/compact", map[string]string{"chatID": c.ChatID}, 200, &result)
	if result.Changed || result.Before != oldAfter || result.After != oldAfter {
		t.Fatal("repeat manual not idempotent")
	}
	// Reload from persisted state, run through actual HTTP handler, compare the
	// provider payload to the raw pre-compaction history and ensure no extra calls.
	b := newApp()
	if e := b.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	bs := httptest.NewServer(b.handler())
	defer bs.Close()
	if len(b.activeLocked().CompactedGroups) != 2 {
		t.Fatal("markers not durable")
	}
	raw, _ := json.Marshal(h)
	restored, _ := json.Marshal(b.history)
	if string(raw) != string(restored) {
		t.Fatal("raw history lost on disk")
	}
	p := "Continue with the actual latest file. No further operation required."
	events := replayPost(t, bs, b, "/api/run", RunInput{Config: c, Prompt: p}, 200, nil)
	if calls.Load() != 1 || !strings.Contains(string(events), "Finished follow-up") {
		t.Fatalf("follow-up provider calls=%d events=%s", calls.Load(), events)
	}
	wire, _ := json.Marshal(sent)
	for _, v := range []string{"do not overwrite protected.txt", "source a.py", "exact current anchor", "ERROR: test failure", "code line recent", p} {
		if !strings.Contains(string(wire), v) {
			t.Fatalf("future payload lost %q", v)
		}
	}
	if strings.Contains(string(wire), "code line old-a") || strings.Contains(string(wire), "code line old-b") {
		t.Fatal("full old file payload was replayed")
	}
	original := append(append([]Message{{Role: "system", Content: promptFor(c)}}, h...), Message{Role: "user", Content: p})
	if estimate(sent, c.Mode) >= estimate(original, c.Mode)-1000 {
		t.Fatal("future request not meaningfully reduced")
	}
	t.Logf("actual fixture payload estimated tokens: %d → %d", estimate(original, c.Mode), estimate(sent, c.Mode))
	if _, e := os.Stat(filepath.Join(dir, "state.json")); e != nil {
		t.Fatal(e)
	}
}
func TestReplayAutoActualRunOnlyWhenNeeded(t *testing.T) {
	for _, context := range []int{8192, 1048576} {
		t.Run(fmt.Sprint(context), func(t *testing.T) {
			var calls atomic.Int32
			var sent []Message
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var body struct {
					Messages []Message `json:"messages"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				sent = body.Messages
				sendSSE(w, `{"choices":[{"delta":{"content":"Done."},"finish_reason":"stop"}]}`)
			}))
			defer up.Close()
			a, s, _, c := replaySetup(t, up.URL, seededReplayHistory(), context)
			ev := replayPost(t, s, a, "/api/run", RunInput{Config: c, Prompt: "Next short answer"}, 200, nil)
			wire, _ := json.Marshal(sent)
			if calls.Load() != 1 {
				t.Fatal("unexpected extra model calls")
			}
			if context == 8192 {
				if !strings.Contains(string(ev), "已压缩旧上下文") || len(a.activeLocked().CompactedGroups) == 0 || strings.Contains(string(wire), "code line old-a") {
					t.Fatalf("small context failed auto replay: %s", ev)
				}
			} else {
				if strings.Contains(string(ev), "已压缩旧上下文") || len(a.activeLocked().CompactedGroups) != 0 || !strings.Contains(string(wire), "code line old-a") {
					t.Fatal("large context needlessly compacted")
				}
			}
		})
	}
}

func TestReplayCompactionAfterActualWorkspaceWrites(t *testing.T) {
	var calls atomic.Int32
	var followup []Message
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body struct {
			Messages []Message `json:"messages"`
		}
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
			return
		}
		last := body.Messages[len(body.Messages)-1]
		if last.Role == "user" && strings.HasPrefix(last.Content, "Create file ") {
			path := strings.TrimPrefix(last.Content, "Create file ")
			payload := strings.Repeat("# generated for "+path+"\n", 180)
			args, _ := json.Marshal(ToolArgs{Op: "write", Path: path, Text: payload})
			delta := map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "create-" + path, "type": "function", "function": map[string]any{"name": "workspace", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}}
			raw, _ := json.Marshal(delta)
			sendSSE(w, string(raw))
			return
		}
		if last.Role == "tool" {
			sendSSE(w, `{"choices":[{"delta":{"content":"Created and verified the file."},"finish_reason":"stop"}]}`)
			return
		}
		followup = body.Messages
		sendSSE(w, `{"choices":[{"delta":{"content":"Continued without repeating writes."},"finish_reason":"stop"}]}`)
	}))
	defer up.Close()
	a, s, _, c := replaySetup(t, up.URL, nil, 65536)
	for i := 0; i < 4; i++ {
		path := fmt.Sprintf("part%d.py", i)
		out := replayPost(t, s, a, "/api/run", RunInput{Config: c, Prompt: "Create file " + path}, 200, nil)
		if !strings.Contains(string(out), "read-back verified") || !strings.Contains(string(out), "Created and verified") {
			t.Fatalf("actual write %s not verified: %s", path, out)
		}
		raw, e := os.ReadFile(filepath.Join(c.Workspace, path))
		if e != nil || string(raw) != strings.Repeat("# generated for "+path+"\n", 180) {
			t.Fatalf("actual file %s mismatched: %v", path, e)
		}
	}
	if calls.Load() != 8 {
		t.Fatalf("expected 8 actual calls, got %d", calls.Load())
	}
	var result struct {
		compactResult
		State PublicState `json:"state"`
	}
	replayPost(t, s, a, "/api/context/compact", map[string]string{"chatID": c.ChatID}, 200, &result)
	if !result.Changed || result.Removed != 2 || calls.Load() != 8 {
		t.Fatalf("actual work compaction failed: %+v", result)
	}
	replayPost(t, s, a, "/api/run", RunInput{Config: c, Prompt: "Continue without changing files"}, 200, nil)
	raw, _ := json.Marshal(followup)
	if calls.Load() != 9 || strings.Contains(string(raw), "# generated for part0.py") || strings.Contains(string(raw), "# generated for part1.py") || !strings.Contains(string(raw), "# generated for part3.py") || !strings.Contains(string(raw), "part0.py updated") {
		t.Fatalf("actual follow-up lost evidence or re-ran work; calls=%d", calls.Load())
	}
	for i := 0; i < 4; i++ {
		path := fmt.Sprintf("part%d.py", i)
		data, e := os.ReadFile(filepath.Join(c.Workspace, path))
		if e != nil || string(data) != strings.Repeat("# generated for "+path+"\n", 180) {
			t.Fatalf("compaction altered %s: %v", path, e)
		}
	}
	t.Logf("4 real workspace writes; persisted replay estimate %d → %d, 0 additional model calls, exact files unchanged", result.Before, result.After)
}
