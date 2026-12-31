package main

import (
	"context"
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
	"time"
)

func responsesFixtureConfig(base, root string) Config {
	c := testAgentConfig(base, root, "native")
	c.Protocol = "responses"
	c.Context = 32768
	c.Output = 4096
	c.Reasoning = "high"
	c.APIKey = "responses-fixture-secret-123"
	return c
}
func responseFixtureItem(id, text string) map[string]any {
	return map[string]any{"type": "message", "id": id, "role": "assistant", "status": "completed", "content": []any{map[string]any{"type": "output_text", "text": text, "annotations": []any{}}}}
}
func responseFixtureFunction(id, callID, args string) map[string]any {
	return map[string]any{"type": "function_call", "id": id, "call_id": callID, "name": "workspace", "arguments": args, "status": "completed"}
}
func responseFixtureReasoning(id string) map[string]any {
	return map[string]any{"type": "reasoning", "id": id, "summary": []any{}, "encrypted_content": "opaque-ciphertext-fixture"}
}
func responseFixtureTerminal(id, status string, items ...any) map[string]any {
	return map[string]any{"id": id, "object": "response", "status": status, "output": items, "usage": map[string]any{"input_tokens": 450, "output_tokens": 22, "total_tokens": 472, "input_tokens_details": map[string]int{"cached_tokens": 300}}}
}
func responseFixtureEvent(w http.ResponseWriter, event map[string]any) {
	raw, _ := json.Marshal(event)
	fmt.Fprintf(w, "event: %s\ndata: ", event["type"])
	n := len(raw) / 2
	w.Write(raw[:n])
	w.(http.Flusher).Flush()
	w.Write(raw[n:])
	fmt.Fprint(w, "\n\n")
	w.(http.Flusher).Flush()
}
func responseFixtureSSE(w http.ResponseWriter, events ...map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range events {
		responseFixtureEvent(w, e)
	}
}
func responseFixtureEnd(w http.ResponseWriter, id, status string, items ...any) {
	responseFixtureEvent(w, map[string]any{"type": "response." + status, "response": responseFixtureTerminal(id, status, items...)})
}
func responseFixtureWriteSSE(w http.ResponseWriter, args string) {
	r := responseFixtureReasoning("rs_1")
	f := responseFixtureFunction("fc_1", "call_1", args)
	added := responseFixtureFunction("fc_1", "call_1", "")
	added["status"] = "in_progress"
	responseFixtureSSE(w, map[string]any{"type": "response.created", "response": map[string]any{"id": "resp_1", "status": "in_progress"}}, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "reasoning", "id": "rs_1", "summary": []any{}}}, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": r}, map[string]any{"type": "response.output_item.added", "output_index": 1, "item": added}, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 1, "item_id": "fc_1", "delta": args[:len(args)/2]}, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 1, "item_id": "fc_1", "delta": args[len(args)/2:]}, map[string]any{"type": "response.function_call_arguments.done", "output_index": 1, "item_id": "fc_1", "arguments": args}, map[string]any{"type": "response.output_item.done", "output_index": 1, "item": f})
	responseFixtureEnd(w, "resp_1", "completed", r, f)
}
func responseFixtureTextSSE(w http.ResponseWriter, id, text string) {
	itemID := "msg_" + id
	item := responseFixtureItem(itemID, text)
	responseFixtureSSE(w, map[string]any{"type": "response.created", "response": map[string]any{"id": id, "status": "in_progress"}}, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "message", "id": itemID, "role": "assistant", "status": "in_progress", "content": []any{}}}, map[string]any{"type": "response.content_part.added", "item_id": itemID, "output_index": 0, "content_index": 0, "part": map[string]any{"type": "output_text", "text": ""}}, map[string]any{"type": "response.output_text.delta", "item_id": itemID, "output_index": 0, "content_index": 0, "delta": text[:len(text)/2]}, map[string]any{"type": "response.output_text.delta", "item_id": itemID, "output_index": 0, "content_index": 0, "delta": text[len(text)/2:]}, map[string]any{"type": "response.output_text.done", "item_id": itemID, "output_index": 0, "content_index": 0, "text": text}, map[string]any{"type": "response.content_part.done", "item_id": itemID, "output_index": 0, "content_index": 0, "part": map[string]any{"type": "output_text", "text": text}}, map[string]any{"type": "response.output_item.done", "output_index": 0, "item": item})
	responseFixtureEnd(w, id, "completed", item)
}
func responseFixtureRun(t *testing.T, a *App, s *httptest.Server, c Config, prompt string) []Event {
	t.Helper()
	return ceilingEvents(t, a, s, c, prompt)
}
func TestResponsesActualMultiTurnToolReplayAndReload(t *testing.T) {
	var calls atomic.Int32
	args := `{"op":"write","path":"response.txt","text":"real local write"}`
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.URL.Path != "/v1/responses" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer responses-fixture-secret-123" {
			t.Errorf("native route/auth mismatch %s", r.URL.Path)
		}
		var b map[string]json.RawMessage
		if e := json.NewDecoder(r.Body).Decode(&b); e != nil {
			t.Error(e)
			return
		}
		if string(b["store"]) != "false" || string(b["max_output_tokens"]) != "4096" || b["messages"] != nil || b["max_tokens"] != nil || b["previous_response_id"] != nil || !strings.Contains(string(b["include"]), "reasoning.encrypted_content") || string(b["reasoning"]) != `{"effort":"high"}` || string(b["parallel_tool_calls"]) != "false" {
			t.Errorf("incorrect native wire body: %s", b["input"])
		}
		var tools []map[string]json.RawMessage
		_ = json.Unmarshal(b["tools"], &tools)
		if len(tools) == 0 {
			t.Error("tools missing")
		}
		for _, tool := range tools {
			if string(tool["type"]) != `"function"` || tool["name"] == nil || tool["function"] != nil || string(tool["strict"]) != "false" {
				t.Errorf("nonflat/hosted tool: %+v", tool)
			}
		}
		var in []map[string]json.RawMessage
		_ = json.Unmarshal(b["input"], &in)
		switch n {
		case 1:
			if !strings.Contains(string(b["input"]), "Create response.txt") {
				t.Error("missing task")
			}
			responseFixtureWriteSSE(w, args)
		case 2, 3:
			foundReasoning, foundCall, foundResult := false, false, false
			for _, i := range in {
				switch string(i["type"]) {
				case `"reasoning"`:
					foundReasoning = string(i["encrypted_content"]) == `"opaque-ciphertext-fixture"` && string(i["id"]) == `"rs_1"`
				case `"function_call"`:
					foundCall = string(i["call_id"]) == `"call_1"` && string(i["id"]) == `"fc_1"`
				case `"function_call_output"`:
					foundResult = string(i["call_id"]) == `"call_1"` && strings.Contains(string(i["output"]), "read-back verified")
				}
			}
			if !foundReasoning || !foundCall || !foundResult {
				t.Errorf("stateless replay lost item: %v %v %v", foundReasoning, foundCall, foundResult)
			}
			if n == 2 {
				writeJSON(w, 200, responseFixtureTerminal("resp_2", "completed", responseFixtureItem("msg_2", "File verified.")))
			} else {
				if !strings.Contains(string(b["input"]), "File verified.") {
					t.Error("previous visible answer lost")
				}
				responseFixtureTextSSE(w, "resp_3", "Continued.")
			}
		default:
			t.Error("unnecessary response request")
			w.WriteHeader(500)
		}
	}))
	defer up.Close()
	a := newApp()
	dir := t.TempDir()
	if e := a.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	local := httptest.NewServer(a.handler())
	defer local.Close()
	c := responsesFixtureConfig(up.URL+"/v1", t.TempDir())
	events := responseFixtureRun(t, a, local, c, "Create response.txt in the workspace.")
	var usage int
	done := false
	for _, e := range events {
		if e.Kind == "error" {
			t.Error(e.Text)
		}
		if e.Kind == "done" {
			done = true
		}
		if e.Kind == "usage" {
			usage++
			if e.Usage.Prompt != 450 || e.Usage.Completion != 22 || e.Usage.Total != 472 || e.Usage.Cached == nil || *e.Usage.Cached != 300 || e.Metrics.Output != 4096 {
				t.Fatalf("usage mapping wrong %+v", e)
			}
		}
		if strings.Contains(e.Text, "opaque-ciphertext-fixture") {
			t.Fatal("opaque provider items leaked into UI")
		}
	}
	if calls.Load() != 2 || usage != 2 || !done {
		t.Fatalf("native tool loop count=%d usage=%d done=%v", calls.Load(), usage, done)
	}
	raw, e := os.ReadFile(filepath.Join(c.Workspace, "response.txt"))
	if e != nil || string(raw) != "real local write" {
		t.Fatalf("tool not executed %q %v", raw, e)
	}
	disk, _ := os.ReadFile(filepath.Join(dir, "state.json"))
	if !strings.Contains(string(disk), "opaque-ciphertext-fixture") || strings.Contains(string(disk), c.APIKey) {
		t.Fatal("opaque state missing or key persisted")
	}
	b := newApp()
	if e := b.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	bs := httptest.NewServer(b.handler())
	defer bs.Close()
	events = responseFixtureRun(t, b, bs, c, "Continue briefly.")
	if calls.Load() != 3 {
		t.Fatal("reload did not preserve context")
	}
	done = false
	for _, e := range events {
		if e.Kind == "done" {
			done = true
		}
		if e.Kind == "error" {
			t.Error(e.Text)
		}
	}
	if !done {
		t.Fatal("continuation failed")
	}
}
func TestResponsesIncompleteMalformedAndUnadvertisedNeverExecute(t *testing.T) {
	args := `{"op":"write","path":"must-not-exist.txt","text":"unsafe"}`
	cases := []struct {
		name string
		send func(http.ResponseWriter)
	}{
		{"missing terminal", func(w http.ResponseWriter) {
			responseFixtureSSE(w, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": responseFixtureFunction("fc_1", "call_1", "")}, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "item_id": "fc_1", "delta": args})
		}},
		{"incomplete terminal", func(w http.ResponseWriter) {
			responseFixtureSSE(w)
			responseFixtureEnd(w, "r1", "incomplete", responseFixtureFunction("fc_1", "call_1", args))
		}},
		{"duplicate call id", func(w http.ResponseWriter) {
			writeJSON(w, 200, responseFixtureTerminal("r1", "completed", responseFixtureFunction("fc_1", "call_1", args), responseFixtureFunction("fc_2", "call_1", args)))
		}},
		{"duplicate item id", func(w http.ResponseWriter) {
			writeJSON(w, 200, responseFixtureTerminal("r1", "completed", responseFixtureFunction("fc_1", "call_1", args), responseFixtureFunction("fc_1", "call_2", args)))
		}},
		{"mismatched stream id", func(w http.ResponseWriter) {
			responseFixtureSSE(w, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": responseFixtureFunction("fc_1", "call_1", "")})
			responseFixtureEnd(w, "r1", "completed", responseFixtureFunction("fc_other", "call_1", args))
		}},
		{"mismatched args", func(w http.ResponseWriter) {
			responseFixtureSSE(w, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 0, "item_id": "fc_1", "delta": "{}"})
			responseFixtureEnd(w, "r1", "completed", responseFixtureFunction("fc_1", "call_1", args))
		}},
		{"missing opaque reasoning", func(w http.ResponseWriter) {
			writeJSON(w, 200, responseFixtureTerminal("r1", "completed", map[string]any{"type": "reasoning", "id": "rs_1", "summary": []any{}}, responseFixtureFunction("fc_1", "call_1", args)))
		}},
		{"hosted tool", func(w http.ResponseWriter) {
			writeJSON(w, 200, responseFixtureTerminal("r1", "completed", map[string]any{"type": "web_search_call", "id": "ws_1", "status": "completed"}, responseFixtureFunction("fc_1", "call_1", args)))
		}},
		{"unadvertised function", func(w http.ResponseWriter) {
			f := responseFixtureFunction("fc_1", "call_1", args)
			f["name"] = "untrusted"
			writeJSON(w, 200, responseFixtureTerminal("r1", "completed", f))
		}},
		{"malformed arguments", func(w http.ResponseWriter) {
			writeJSON(w, 200, responseFixtureTerminal("r1", "completed", responseFixtureFunction("fc_1", "call_1", `{"op":`)))
		}},
		{"terminal extra event", func(w http.ResponseWriter) {
			responseFixtureSSE(w)
			responseFixtureEnd(w, "r1", "completed", responseFixtureFunction("fc_1", "call_1", args))
			responseFixtureEnd(w, "r1", "completed", responseFixtureFunction("fc_1", "call_1", args))
		}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); tt.send(w) }))
			defer up.Close()
			a := newApp()
			s := httptest.NewServer(a.handler())
			defer s.Close()
			c := responsesFixtureConfig(up.URL, t.TempDir())
			events := responseFixtureRun(t, a, s, c, "Create must-not-exist.txt in workspace.")
			failed := false
			for _, e := range events {
				if e.Kind == "error" || e.Kind == "incomplete" {
					failed = true
				}
				if e.Kind == "tool" || e.Kind == "file_change" {
					t.Errorf("malformed call executed: %+v", e)
				}
			}
			if calls.Load() != 1 || !failed {
				t.Fatalf("unexpected result: calls=%d failure=%v", calls.Load(), failed)
			}
			if _, e := os.Stat(filepath.Join(c.Workspace, "must-not-exist.txt")); !os.IsNotExist(e) {
				t.Fatal("unexpected file created")
			}
		})
	}
}
func TestResponsesSecretSafeTextAndNoRedirect(t *testing.T) {
	key := "responses-fixture-secret-123"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { responseFixtureTextSSE(w, "r1", "before "+key+" after") }))
	defer up.Close()
	a := newApp()
	c := responsesFixtureConfig(up.URL, t.TempDir())
	c.Mode = "chat"
	var visible strings.Builder
	m, _, finish, e := a.completeResponses(context.Background(), c, []Message{{Role: "user", Content: "hello"}}, func(e Event) {
		if e.Kind == "text" {
			visible.WriteString(e.Text)
		}
	}, requestOptions{})
	raw, _ := json.Marshal(m)
	if e != nil || finish != "stop" || visible.String() != "before [key] after" || m.Content != visible.String() || strings.Contains(string(raw), key) {
		t.Fatalf("secret-safe stream failed: %v %q", e, visible.String())
	}
	var reached atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { reached.Add(1); t.Error("provider redirect followed") }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()
	c.BaseURL = redirect.URL
	_, _, _, e = a.completeResponses(context.Background(), c, []Message{{Role: "user", Content: "hello"}}, func(Event) {}, requestOptions{})
	if e == nil || reached.Load() != 0 {
		t.Fatal("redirect accepted")
	}
}
func TestResponsesCancelActualHTTP(t *testing.T) {
	started := make(chan struct{})
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		responseFixtureSSE(w, map[string]any{"type": "response.output_text.delta", "item_id": "m1", "output_index": 0, "content_index": 0, "delta": "Partial visible text."})
		close(started)
		<-r.Context().Done()
	}))
	defer up.Close()
	a := newApp()
	s := httptest.NewServer(a.handler())
	defer s.Close()
	c := responsesFixtureConfig(up.URL, t.TempDir())
	c.Mode = "chat"
	done := make(chan []byte, 1)
	go func() {
		r := postLocal(t, s, a, "/api/run", RunInput{Config: c, Prompt: "Answer", RequestID: "responses-cancel"})
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		done <- b
	}()
	<-started
	onboardPost(t, s, a, "/api/stop", map[string]string{"requestID": "responses-cancel"}, 200, nil)
	select {
	case b := <-done:
		if !strings.Contains(string(b), "已停止") {
			t.Errorf("missing stop: %s", b)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel did not end response")
	}
	if calls.Load() != 1 {
		t.Fatal("cancel retried")
	}
}
func TestResponsesRejectsCorruptReplayAndBounds(t *testing.T) {
	c := responsesFixtureConfig("https://fixture.invalid", t.TempDir())
	f := responseFixtureFunction("fc_1", "call_1", `{"op":"list"}`)
	r, _ := json.Marshal(f)
	m := Message{Role: "assistant", ResponsesItems: []json.RawMessage{r}, ToolCalls: []Call{{ID: "wrong", Type: "function", Function: Function{Name: "workspace", Arguments: `{"op":"list"}`}}}}
	if _, _, e := responsesInput([]Message{m}, c); e == nil {
		t.Fatal("corrupt replay accepted")
	}
	m.ToolCalls[0].ID = "call_1"
	if _, _, e := responsesInput([]Message{m, {Role: "tool", ToolID: "wrong", Content: "result"}}, c); e == nil {
		t.Fatal("mismatched function_call_output accepted")
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, responseFixtureTerminal("r1", "completed", responseFixtureItem("m1", strings.Repeat("x", (1<<20)+1))))
	}))
	defer up.Close()
	a := newApp()
	c.BaseURL = up.URL
	c.Output = 1024
	c.Mode = "chat"
	_, _, _, e := a.completeResponses(context.Background(), c, []Message{{Role: "user", Content: "test"}}, func(Event) {}, requestOptions{})
	if e == nil {
		t.Fatal("output byte bound ignored")
	}
}
func TestResponsesNonstreamMissingUsageAndNoHostedTools(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&b)
		if string(b["stream"]) != "false" || b["tools"] != nil {
			t.Error("nonstream plain chat emitted tools")
		}
		writeJSON(w, 200, map[string]any{"id": "r1", "status": "completed", "output": []any{responseFixtureItem("m1", "Plain answer")}, "usage": map[string]any{"input_tokens": 12, "input_tokens_details": map[string]int{"cached_tokens": 99}}})
	}))
	defer up.Close()
	a := newApp()
	c := responsesFixtureConfig(up.URL, t.TempDir())
	c.Mode = "chat"
	m, u, f, e := a.completeResponses(context.Background(), c, []Message{{Role: "user", Content: "test"}}, func(Event) {}, requestOptions{nonStreaming: true})
	if e != nil || f != "stop" || m.Content != "Plain answer" || u == nil || u.Prompt != 12 || !u.missingCompletion || !u.missingTotal || u.Cached != nil {
		t.Fatalf("bad nonstream missing usage mapping: %v %+v", e, u)
	}
}

func TestResponsesReplayPhaseDirectCallerAndReasoningRemoval(t *testing.T) {
	c := responsesFixtureConfig("https://fixture.invalid", t.TempDir())
	pre := responseFixtureItem("m_pre", "Checking file.")
	pre["phase"] = "commentary"
	reason := responseFixtureReasoning("rs_original")
	reason["summary"] = []any{map[string]string{"type": "summary_text", "text": "provider-summary-not-for-UI"}}
	f := responseFixtureFunction("fc_original", "call_original", `{"op":"list"}`)
	f["caller"] = map[string]string{"type": "direct"}
	var items []json.RawMessage
	for _, item := range []map[string]any{pre, reason, f} {
		r, _ := json.Marshal(item)
		items = append(items, r)
	}
	m, _, e := validatedResponseItems(items, newResponsesIDs(), map[string]bool{"workspace": true}, c, false)
	if e != nil {
		t.Fatal(e)
	}
	msgs := []Message{{Role: "user", Content: "Inspect"}, m, {Role: "tool", ToolID: "call_original", Content: "actual list output"}}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		in := string(body["input"])
		if !strings.Contains(in, `"phase":"commentary"`) || !strings.Contains(in, `"summary_text"`) || !strings.Contains(in, `"provider-summary-not-for-UI"`) || strings.Count(in, `"caller":{"type":"direct"}`) != 2 {
			t.Errorf("phase/summary/direct caller not preserved: %s", in)
		}
		final := responseFixtureItem("m_final", "Done.")
		final["phase"] = "final_answer"
		terminal := responseFixtureTerminal("r1", "completed", final)
		terminal["input_transformations"] = []any{map[string]string{"type": "reasoning", "action": "removed", "reason": "prefix_mismatch", "id": "rs_original"}}
		writeJSON(w, 200, terminal)
	}))
	defer up.Close()
	c.BaseURL = up.URL
	a := newApp()
	notice := false
	reply, _, _, e := a.completeResponses(context.Background(), c, msgs, func(e Event) {
		if strings.Contains(e.Text, "provider-summary-not-for-UI") || strings.Contains(e.Text, "opaque-ciphertext") {
			t.Fatal("opaque fields emitted")
		}
		if e.Kind == "notice" && strings.Contains(e.Text, "加密推理项目未复用") {
			notice = true
		}
	}, requestOptions{})
	raw, _ := json.Marshal(reply.ResponsesItems)
	if e != nil || !notice || !strings.Contains(string(raw), `"phase":"final_answer"`) {
		t.Fatalf("reasoning-removal/phase handling failed %v %v %s", e, notice, raw)
	}
	for _, field := range []string{"program", "async", "namespace"} {
		bad := responseFixtureFunction("fc_bad", "call_bad", `{"op":"list"}`)
		switch field {
		case "program":
			bad["caller"] = map[string]string{"type": "program", "caller_id": "program_x"}
		case "async":
			bad["async"] = true
		case "namespace":
			bad["namespace"] = "other"
		}
		r, _ := json.Marshal(bad)
		if _, _, e := validatedResponseItems([]json.RawMessage{r}, newResponsesIDs(), map[string]bool{"workspace": true}, c, false); e == nil {
			t.Fatalf("unsupported %s call accepted", field)
		}
	}
}
func TestResponsesIncompleteNonstreamPreservesOnlyVisibleText(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		terminal := responseFixtureTerminal("r1", "incomplete", responseFixtureItem("m1", "Partial response"), responseFixtureFunction("fc1", "call1", `{"op":"write","path":"bad.txt","text":"bad"}`))
		terminal["incomplete_details"] = map[string]string{"reason": "max_output_tokens"}
		writeJSON(w, 200, terminal)
	}))
	defer up.Close()
	c := responsesFixtureConfig(up.URL, t.TempDir())
	a := newApp()
	var visible strings.Builder
	m, _, _, e := a.completeResponses(context.Background(), c, []Message{{Role: "user", Content: "test"}}, func(e Event) {
		if e.Kind == "text" {
			visible.WriteString(e.Text)
		}
	}, requestOptions{})
	if e == nil || m.Content != "Partial response" || visible.String() != m.Content || len(m.ToolCalls) != 0 || len(m.ResponsesItems) != 0 || !strings.Contains(e.Error(), "max_output_tokens") {
		t.Fatalf("partial output incorrectly handled: %+v %v", m, e)
	}
}
