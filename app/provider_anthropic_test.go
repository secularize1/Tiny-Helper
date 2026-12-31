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

func anthropicSend(w http.ResponseWriter, events ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, s := range events {
		var v struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal([]byte(s), &v)
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", v.Type, s)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
	}
}

const anthropicTestStart = `{"type":"message_start","message":{"type":"message","id":"msg_fixture","role":"assistant","content":[],"stop_reason":null,"usage":{"input_tokens":20,"cache_creation_input_tokens":10,"cache_read_input_tokens":30,"output_tokens":1}}}`
const anthropicTestTextStart = `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`
const anthropicTestTextDelta = `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`
const anthropicTestBlockStop = `{"type":"content_block_stop","index":0}`
const anthropicTestEnd = `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`
const anthropicTestStop = `{"type":"message_stop"}`
const anthropicTestToolStart = `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tool_1","name":"write_file","input":{}}}`
const anthropicTestToolDelta = `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a.txt\",\"text\":\"verified\"}"}}`
const anthropicTestToolEnd = `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":21}}`

func anthropicFixtureConfig(raw, root, mode string) Config {
	c := testAgentConfig(raw+"/v1", root, mode)
	c.APIKey = "fixture-anthropic-key"
	c.Protocol = "anthropic_messages"
	return c
}

func TestAnthropicActualAgentToolContinuation(t *testing.T) {
	root := t.TempDir()
	var count atomic.Int32
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/v1/messages" || r.Header.Get("x-api-key") != "fixture-anthropic-key" || r.Header.Get("Authorization") != "" || r.Header.Get("anthropic-version") != "2023-06-01" {
			t.Errorf("wrong request path or auth: %s", r.URL.Path)
			http.Error(w, "bad request", 400)
			return
		}
		var body struct {
			Messages  []anthropicMessage           `json:"messages"`
			System    string                       `json:"system"`
			Tools     []map[string]json.RawMessage `json:"tools"`
			Max       int                          `json:"max_tokens"`
			Reasoning json.RawMessage              `json:"reasoning_effort"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if body.System == "" || body.Max != 1024 || len(body.Tools) == 0 || len(body.Reasoning) != 0 {
			t.Error("Messages request semantics not preserved")
		}
		for _, tool := range body.Tools {
			if len(tool["name"]) == 0 || len(tool["input_schema"]) == 0 || len(tool["function"]) != 0 {
				t.Error("incorrect Anthropic tool conversion")
			}
		}
		switch count.Add(1) {
		case 1:
			anthropicSend(w, anthropicTestStart,
				`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"PRIVATE_FIXTURE"}}`,
				`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-fixture"}}`,
				anthropicTestBlockStop,
				`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tool_write","name":"write_file","input":{}}}`,
				`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"path\":\"a.txt\","}}`,
				`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"text\":\"verified\"}"}}`,
				`{"type":"content_block_stop","index":1}`,
				anthropicTestToolEnd, anthropicTestStop)
		case 2:
			n := len(body.Messages)
			if n < 3 {
				t.Errorf("too few messages: %d", n)
				return
			}
			prev := body.Messages[n-2]
			result := body.Messages[n-1]
			if prev.Role != "assistant" || len(prev.Content) != 2 || !strings.Contains(string(prev.Content[0]), "PRIVATE_FIXTURE") || !strings.Contains(string(prev.Content[0]), "sig-fixture") || !strings.Contains(string(prev.Content[1]), "tool_write") || result.Role != "user" || len(result.Content) != 1 || !strings.Contains(string(result.Content[0]), "tool_write") || !strings.Contains(string(result.Content[0]), "OK:") {
				t.Error("opaque continuation/tool result not preserved")
			}
			raw, err := os.ReadFile(filepath.Join(root, "a.txt"))
			if err != nil || string(raw) != "verified" {
				t.Error("real file not written", err)
			}
			// Distinct tool; real read verification on next turn.
			anthropicSend(w, anthropicTestStart,
				`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"tool_read","name":"workspace","input":{"op":"read","path":"a.txt"}}}`,
				anthropicTestBlockStop, anthropicTestToolEnd, anthropicTestStop)
		case 3:
			bodyText, _ := json.Marshal(body.Messages)
			if !strings.Contains(string(bodyText), "tool_read") || !strings.Contains(string(bodyText), "verified") {
				t.Error("verified read result missing")
			}
			anthropicSend(w, anthropicTestStart, anthropicTestTextStart, anthropicTestTextDelta, anthropicTestBlockStop, anthropicTestEnd, anthropicTestStop)
		default:
			t.Error("unexpected retry")
			http.Error(w, "unexpected", 500)
		}
	}))
	defer server.Close()
	a := newApp()
	c := anthropicFixtureConfig(server.URL, root, "native")
	var events []Event
	a.run(context.Background(), c, "Write a.txt with verified, then read it back and confirm.", func(e Event) {
		events = append(events, e)
		if e.Kind == "approval" {
			a.mu.Lock()
			a.pending[e.ID] <- Decision{Allow: true}
			a.mu.Unlock()
		}
		if e.Kind == "error" || e.Kind == "incomplete" {
			t.Errorf("unexpected %s: %s", e.Kind, e.Text)
		}
	})
	done := false
	for _, e := range events {
		if e.Kind == "done" {
			done = true
		}
		if strings.Contains(e.Text, "PRIVATE_FIXTURE") || strings.Contains(e.Text, "sig-fixture") {
			t.Error("private block leaked to events")
		}
	}
	if count.Load() != 3 || !done {
		t.Fatalf("calls=%d done=%v", count.Load(), done)
	}
	history, _ := json.Marshal(a.history)
	if !strings.Contains(string(history), "tool_write") || !strings.Contains(string(history), "tool_read") {
		t.Error("verified normal terminal turn lost canonical tool history")
	}
	if strings.Contains(string(history), "PRIVATE_FIXTURE") || strings.Contains(string(history), "sig-fixture") {
		t.Error("private thinking persisted in canonical history")
	}
}

func TestAnthropicStreamAndJSONUsage(t *testing.T) {
	for _, stream := range []bool{true, false} {
		t.Run(fmt.Sprint(stream), func(t *testing.T) {
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if stream {
					anthropicSend(w, anthropicTestStart, anthropicTestTextStart, anthropicTestTextDelta, anthropicTestBlockStop,
						`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
						anthropicTestEnd, anthropicTestStop)
				} else {
					w.Header().Set("Content-Type", "application/json")
					io.WriteString(w, `{"type":"message","id":"msg_fixture","role":"assistant","content":[{"type":"text","text":"hello"}],"stop_reason":"end_turn","usage":{"input_tokens":20,"cache_creation_input_tokens":10,"cache_read_input_tokens":30,"output_tokens":4}}`)
				}
			}))
			defer p.Close()
			a := newApp()
			c := anthropicFixtureConfig(p.URL, t.TempDir(), "chat")
			var usageEvent Event
			reply, u, finish, err := a.completion(context.Background(), c, []Message{{Role: "system", Content: "system"}, {Role: "user", Content: "test"}}, func(e Event) {
				if e.Kind == "usage" {
					usageEvent = e
				}
			})
			if err != nil || finish != "stop" || reply.Content != "hello" || !reply.AnthropicFinal || len(reply.ToolCalls) != 0 || u == nil || u.Prompt != 60 || u.Completion != 4 || u.Total != 64 || u.Cached == nil || *u.Cached != 30 || u.CacheCreation == nil || *u.CacheCreation != 10 || usageEvent.Usage != u || usageEvent.Metrics == nil || (usageEvent.Metrics.FirstMS != nil) != stream {
				t.Fatalf("usage/reply mismatch: %+v %+v %s %v", reply, u, finish, err)
			}
		})
	}
}

func TestAnthropicRejectsMalformedOrIncompleteTools(t *testing.T) {
	cases := map[string][]string{
		"missing_terminal":   {anthropicTestStart, anthropicTestToolStart, anthropicTestToolDelta, anthropicTestBlockStop, anthropicTestToolEnd},
		"truncated":          {anthropicTestStart, anthropicTestToolStart, anthropicTestToolDelta, anthropicTestBlockStop, `{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`, anthropicTestStop},
		"overload":           {anthropicTestStart, anthropicTestToolStart, anthropicTestToolDelta, anthropicTestBlockStop, `{"type":"error","error":{"type":"overloaded_error","message":"Overload fixture-anthropic-key"}}`},
		"bad_json":           {anthropicTestStart, anthropicTestToolStart, `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{"}}`, anthropicTestBlockStop, anthropicTestToolEnd, anthropicTestStop},
		"missing_id":         {anthropicTestStart, `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","name":"write_file","input":{}}}`, anthropicTestToolDelta, anthropicTestBlockStop, anthropicTestToolEnd, anthropicTestStop},
		"duplicate_id":       {anthropicTestStart, anthropicTestToolStart, anthropicTestToolDelta, anthropicTestBlockStop, `{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"tool_1","name":"write_file","input":{}}}`, `{"type":"content_block_stop","index":1}`, anthropicTestToolEnd, anthropicTestStop},
		"missing_block_stop": {anthropicTestStart, anthropicTestToolStart, anthropicTestToolDelta, anthropicTestToolEnd, anthropicTestStop},
		"wrong_index":        {anthropicTestStart, anthropicTestToolStart, `{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{}"}}`, anthropicTestToolEnd, anthropicTestStop},
		"server_tool":        {anthropicTestStart, `{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srvtool","name":"web_search","input":{}}}`, anthropicTestBlockStop, anthropicTestToolEnd, anthropicTestStop},
		"bad_end":            {anthropicTestStart, anthropicTestToolStart, anthropicTestToolDelta, anthropicTestBlockStop, anthropicTestEnd, anthropicTestStop},
	}
	for name, events := range cases {
		t.Run(name, func(t *testing.T) {
			var calls atomic.Int32
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); anthropicSend(w, events...) }))
			defer p.Close()
			a := newApp()
			root := t.TempDir()
			c := anthropicFixtureConfig(p.URL, root, "native")
			done := false
			a.run(context.Background(), c, "Write a.txt with verified", func(e Event) {
				if e.Kind == "done" {
					done = true
				}
				if strings.Contains(e.Text, c.APIKey) {
					t.Error("key in error event")
				}
			})
			if done || calls.Load() != 1 {
				t.Fatalf("unsafe completion or retry: %v %d", done, calls.Load())
			}
			if _, err := os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
				t.Fatal("partial response executed a tool")
			}
		})
	}
}

func TestAnthropicCancelAndNoRedirect(t *testing.T) {
	var otherHits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { otherHits.Add(1) }))
	defer other.Close()
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
	}))
	a := newApp()
	c := anthropicFixtureConfig(p.URL, t.TempDir(), "native")
	if _, _, _, err := a.completion(context.Background(), c, []Message{{Role: "user", Content: "test"}}, func(Event) {}); err == nil || otherHits.Load() != 0 {
		t.Fatal("redirect accepted")
	}
	p.Close()
	p = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		anthropicSend(w, anthropicTestStart, anthropicTestToolStart, anthropicTestToolDelta)
		<-r.Context().Done()
	}))
	defer p.Close()
	c = anthropicFixtureConfig(p.URL, t.TempDir(), "native")
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	reply, _, _, err := a.completion(ctx, c, []Message{{Role: "user", Content: "test"}}, func(Event) {})
	if err == nil || len(reply.ToolCalls) != 0 {
		t.Fatal("cancelled stream released a tool")
	}
}

func TestAnthropicBodyGroupsToolResultsAndScope(t *testing.T) {
	c := Config{Model: "fixture", Mode: "native", Output: 1024}
	msgs := []Message{
		{Role: "system", Content: "system"}, {Role: "user", Content: "task"},
		{Role: "assistant", Content: "work", ToolCalls: []Call{{ID: "x", Type: "function", Function: Function{Name: "workspace", Arguments: `{"op":"read"}`}}, {ID: "y", Type: "function", Function: Function{Name: "workspace", Arguments: `{"op":"read"}`}}}},
		{Role: "tool", ToolID: "x", Content: "OK: file"}, {Role: "tool", ToolID: "y", Content: "ERROR: missing"},
	}
	body, err := anthropicBody(c, msgs, requestOptions{scope: turnScope{noWrites: true, noCommands: true}})
	if err != nil {
		t.Fatal(err)
	}
	wire, _ := json.Marshal(body)
	if strings.Contains(string(wire), "write_file") || strings.Contains(string(wire), "run_program") || strings.Contains(string(wire), "\"role\":\"tool\"") || !strings.Contains(string(wire), "\"is_error\":true") {
		t.Fatal("scope/tool result framing invalid")
	}
	m := body["messages"].([]anthropicMessage)
	if len(m) != 3 || len(m[2].Content) != 2 {
		t.Fatal("tool results not grouped")
	}
	msgs[4].ToolID = "wrong"
	if _, err = anthropicBody(c, msgs, requestOptions{}); err == nil {
		t.Fatal("unmatched tool result accepted")
	}
}

func TestAnthropicToolApprovalDenial(t *testing.T) {
	root := t.TempDir()
	var requests atomic.Int32
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch requests.Add(1) {
		case 1:
			anthropicSend(w, anthropicTestStart, anthropicTestToolStart, anthropicTestToolDelta, anthropicTestBlockStop, anthropicTestToolEnd, anthropicTestStop)
		case 2:
			body, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(body), `"is_error":true`) || !strings.Contains(string(body), "DENIED:") {
				t.Error("denial not reported as failed tool")
			}
			anthropicSend(w, anthropicTestStart, anthropicTestTextStart, anthropicTestTextDelta, anthropicTestBlockStop, anthropicTestEnd, anthropicTestStop)
		default:
			t.Error("unexpected denial retry")
			http.Error(w, "unexpected", 500)
		}
	}))
	defer p.Close()
	a := newApp()
	c := anthropicFixtureConfig(p.URL, root, "native")
	c.AllowEdits = false
	approvals := 0
	done := false
	a.run(context.Background(), c, "Write a.txt with verified", func(e Event) {
		if e.Kind == "approval" {
			approvals++
			a.mu.Lock()
			a.pending[e.ID] <- Decision{Allow: false}
			a.mu.Unlock()
		}
		if e.Kind == "done" {
			done = true
		}
	})
	if approvals != 1 || done || requests.Load() != 2 {
		t.Fatalf("approval policy not preserved: %d %v calls=%d", approvals, done, requests.Load())
	}
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
		t.Fatal("denied file write reached disk")
	}
}

func TestAnthropicNonstreamCompleteAndInvalidTools(t *testing.T) {
	for _, tc := range []struct {
		name, stop, input, id string
		valid                 bool
	}{
		{"complete", "tool_use", `{"path":"a.txt","text":"good"}`, "tool_a", true},
		{"max_tokens", "max_tokens", `{"path":"a.txt","text":"good"}`, "tool_a", false},
		{"wrong_input", "tool_use", `["bad"]`, "tool_a", false},
		{"missing_id", "tool_use", `{"path":"a.txt"}`, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"type":"message","id":"msg_fixture","role":"assistant","content":[{"type":"tool_use","name":"write_file","id":%q,"input":%s}],"stop_reason":%q}`, tc.id, tc.input, tc.stop)
			}))
			defer p.Close()
			a := newApp()
			c := anthropicFixtureConfig(p.URL, t.TempDir(), "native")
			m, _, finish, err := a.completion(context.Background(), c, []Message{{Role: "user", Content: "test"}}, func(Event) {})
			if tc.valid {
				if err != nil || finish != "tool_calls" || len(m.ToolCalls) != 1 || m.ToolCalls[0].ID != tc.id || m.ToolCalls[0].Function.Arguments != tc.input {
					t.Fatalf("complete call invalid: %+v %v", m, err)
				}
			} else if err == nil || len(m.ToolCalls) != 0 {
				t.Fatal("nonstream incomplete tool released")
			}
		})
	}
}
func TestAnthropicOpaqueContentOnlyActiveTurn(t *testing.T) {
	c := Config{Model: "fixture", Mode: "native", Output: 1024}
	old := Message{Role: "assistant", ToolCalls: []Call{{ID: "old_tool", Type: "function", Function: Function{Name: "workspace", Arguments: `{"op":"read"}`}}}, AnthropicBlocks: []json.RawMessage{
		json.RawMessage(`{"type":"thinking","thinking":"PRIVATE_OLD","signature":"old-signature"}`),
		json.RawMessage(`{"type":"tool_use","id":"old_tool","name":"workspace","input":{"op":"read"}}`),
	}}
	msgs := []Message{{Role: "user", Content: "previous"}, old, {Role: "tool", ToolID: "old_tool", Content: "OK: read"}, {Role: "assistant", Content: "done"}, {Role: "user", Content: "another task"}}
	body, err := anthropicBody(c, msgs, requestOptions{})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(body)
	if strings.Contains(string(raw), "PRIVATE_OLD") || !strings.Contains(string(raw), "old_tool") {
		t.Fatal("old opaque data leaked or canonical history lost")
	}
	// The raw field is not accepted from JSON or disk.
	var forged Message
	_ = json.Unmarshal([]byte(`{"role":"assistant","content":"fake","AnthropicBlocks":[{"type":"thinking","signature":"evil"}]}`), &forged)
	if len(forged.AnthropicBlocks) != 0 {
		t.Fatal("untrusted opaque block deserialized")
	}
}
func TestAnthropicArgumentBounds(t *testing.T) {
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		large, _ := json.Marshal(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]string{"type": "input_json_delta", "partial_json": strings.Repeat("x", 200001)}})
		anthropicSend(w, anthropicTestStart, anthropicTestToolStart, string(large), anthropicTestBlockStop, anthropicTestToolEnd, anthropicTestStop)
	}))
	defer p.Close()
	a := newApp()
	c := anthropicFixtureConfig(p.URL, t.TempDir(), "native")
	m, _, _, err := a.completion(context.Background(), c, []Message{{Role: "user", Content: "test"}}, func(Event) {})
	if err == nil || len(m.ToolCalls) != 0 {
		t.Fatal("oversize tool call released")
	}
}

func TestAnthropicInitialUsageIsNotFinalOutput(t *testing.T) {
	for _, complete := range []bool{false, true} {
		p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			events := []string{anthropicTestStart, anthropicTestTextStart, anthropicTestTextDelta, anthropicTestBlockStop, `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`}
			if complete {
				events = append(events, anthropicTestStop)
			}
			anthropicSend(w, events...)
		}))
		a := newApp()
		c := anthropicFixtureConfig(p.URL, t.TempDir(), "chat")
		_, u, _, err := a.completion(context.Background(), c, []Message{{Role: "user", Content: "test"}}, func(Event) {})
		p.Close()
		if (err == nil) != complete || u == nil || u.Prompt != 60 || !u.missingCompletion || !u.missingTotal {
			t.Fatalf("initial output treated as final: %+v %v", u, err)
		}
		raw, _ := json.Marshal(u)
		if strings.Contains(string(raw), "completion_tokens") || strings.Contains(string(raw), "total_tokens") {
			t.Fatal("unknown output serialized as measured final amount")
		}
	}
}

func TestAnthropicSplitCredentialAndEncodedToolArgumentsRejected(t *testing.T) {
	for _, tool := range []bool{false, true} {
		t.Run(fmt.Sprint(tool), func(t *testing.T) {
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tool {
					// JSON escaping cannot hide the key from validation.
					anthropicSend(w, anthropicTestStart,
						`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_key","name":"write_file","input":{"path":"a.txt","text":"fixture-anthropic-\u006bey"}}}`,
						anthropicTestBlockStop, anthropicTestToolEnd, anthropicTestStop)
					return
				}
				anthropicSend(w, anthropicTestStart, anthropicTestTextStart,
					`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Echo fixture-anthropic-"}}`,
					`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"key safe"}}`,
					anthropicTestBlockStop, anthropicTestEnd, anthropicTestStop)
			}))
			defer p.Close()
			a := newApp()
			root := t.TempDir()
			mode := "chat"
			prompt := "Reply"
			if tool {
				mode = "native"
				prompt = "Write a.txt with text"
			}
			c := anthropicFixtureConfig(p.URL, root, mode)
			var visible strings.Builder
			a.run(context.Background(), c, prompt, func(e Event) {
				if e.Kind == "text" {
					visible.WriteString(e.Text)
				}
				if e.Kind == "tool" && tool {
					t.Error("invalid tool reached execution")
				}
			})
			raw, _ := json.Marshal(a.history)
			if strings.Contains(visible.String(), c.APIKey) || strings.Contains(string(raw), c.APIKey) {
				t.Fatal("provider credential leaked via split text or history")
			}
			if tool {
				if _, e := os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(e) {
					t.Fatal("credential-bearing tool executed")
				}
			} else if visible.String() != "Echo [key] safe" {
				t.Fatalf("redacted text=%q", visible.String())
			}
		})
	}
}
