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

func testAgentConfig(url, root, mode string) Config {
	return Config{BaseURL: url, Model: "fixture", Workspace: root, Mode: mode, Context: 8192, Output: 1024, Steps: 8, ToolChars: 2000, Timeout: 10, AllowEdits: true}
}

func TestProviderCompatibilityNegotiationPreservesSemantics(t *testing.T) {
	n := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		if string(body["model"]) != `"fixture"` || string(body["reasoning_effort"]) != `"high"` || len(body["tools"]) == 0 || !strings.Contains(string(body["messages"]), "hello") {
			t.Error("request meaning changed", string(body["messages"]))
		}
		switch n {
		case 1:
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"code":123,"param":"stream_options","message":"Unsupported parameter: stream_options"}}`)
		case 2:
			if body["stream_options"] != nil {
				t.Error("usage parameter not removed")
			}
			w.WriteHeader(422)
			fmt.Fprint(w, `{"error":{"code":"unsupported_parameter","param":"parallel_tool_calls","message":"Unsupported parameter"}}`)
		case 3:
			if body["parallel_tool_calls"] != nil {
				t.Error("parallel parameter not removed")
			}
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"param":"max_tokens","message":"max_tokens is not supported; use max_completion_tokens instead"}}`)
		case 4:
			if body["max_tokens"] != nil || string(body["max_completion_tokens"]) != "1024" {
				t.Error("budget changed")
			}
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"param":"stream","code":"unsupported_parameter","message":"streaming is not supported"}}`)
		case 5, 6:
			if string(body["stream"]) != "false" || body["stream_options"] != nil || body["parallel_tool_calls"] != nil || string(body["max_completion_tokens"]) != "1024" {
				t.Error("learned settings lost")
			}
			writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": "answer"}, "finish_reason": "stop"}}})
		default:
			t.Error("unexpected retry")
			w.WriteHeader(500)
		}
	}))
	defer p.Close()
	a := newApp()
	c := testAgentConfig(p.URL, t.TempDir(), "native")
	c.Reasoning = "high"
	var opts requestOptions
	var notices int
	for i := 0; i < 2; i++ {
		m, _, _, err := a.completionWithOptions(context.Background(), c, []Message{{Role: "user", Content: "hello"}}, func(e Event) {
			if e.Kind == "status" {
				notices++
			}
		}, &opts)
		if err != nil || m.Content != "answer" {
			t.Fatalf("compatibility failed: %v %+v", err, m)
		}
	}
	if n != 6 || notices != 4 {
		t.Fatalf("unexpected negotiations: %d %d", n, notices)
	}
}

func TestUnsupportedToolsSwitchOnlyToVerifiedTextProtocol(t *testing.T) {
	root := t.TempDir()
	n := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch n {
		case 1:
			if body["tools"] == nil {
				t.Error("native not attempted")
			}
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":{"param":"tools","code":"unsupported_parameter","message":"tools are not supported"}}`)
		case 2:
			if body["tools"] != nil || !strings.Contains(string(body["messages"]), "TOOL") {
				t.Error("text contract not installed")
			}
			sendSSE(w, `{"choices":[{"delta":{"content":"TOOL {\"op\":\"write\",\"path\":\"hello.txt\",\"text\":\"hello\"}"},"finish_reason":"stop"}]}`)
		case 3:
			if body["tools"] != nil || !strings.Contains(string(body["messages"]), "read-back verified") {
				t.Error("actual write evidence missing")
			}
			sendSSE(w, `{"choices":[{"delta":{"content":"Verified."},"finish_reason":"stop"}]}`)
		default:
			t.Error("unexpected request")
			w.WriteHeader(500)
		}
	}))
	defer p.Close()
	a := newApp()
	c := testAgentConfig(p.URL, root, "native")
	done, tools := false, 0
	a.run(context.Background(), c, "Create hello.txt in workspace", func(e Event) {
		if e.Kind == "tool" {
			tools++
		}
		if e.Kind == "done" {
			done = true
		}
		if e.Kind == "error" || e.Kind == "incomplete" {
			t.Error(e.Text)
		}
		if e.Kind == "text" && strings.Contains(e.Text, "TOOL") {
			t.Error("tool protocol leaked")
		}
	})
	b, _ := os.ReadFile(filepath.Join(root, "hello.txt"))
	if n != 3 || tools != 1 || !done || string(b) != "hello" {
		t.Fatalf("bad fallback %d %d %v %q", n, tools, done, b)
	}
}

func TestProviderDoesNotDowngradeReasoningOrAuth(t *testing.T) {
	for _, status := range []int{400, 401, 403, 429} {
		err := &APIError{Status: status, Code: "unsupported_parameter", Param: "reasoning_effort", Detail: "reasoning_effort not supported"}
		var opt requestOptions
		if opt.adapt(err, Config{Mode: "native", Reasoning: "high"}) != "" || nativeToolsUnsupported(err) {
			t.Fatal("silently changed user choice or auth")
		}
	}
	if nativeToolsUnsupported(&APIError{Status: 400, Code: "invalid_request_error", Param: "tools", Detail: "schema invalid"}) {
		t.Fatal("schema error treated as lack of tools")
	}
	if !hasNativeHistory([]Message{{Role: "assistant", ToolCalls: []Call{{ID: "prior"}}}}) {
		t.Fatal("native history not detected")
	}
}

func TestTruncatedAndFilteredToolsNeverExecute(t *testing.T) {
	for _, mode := range []string{"native", "text"} {
		for _, finish := range []string{"length", "content_filter", "unknown"} {
			t.Run(mode+"/"+finish, func(t *testing.T) {
				root := t.TempDir()
				n := 0
				p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					n++
					var delta map[string]any
					args := `{"op":"write","path":"should-not-exist.txt","text":"unsafe to execute truncated response"}`
					if mode == "native" {
						delta = map[string]any{"tool_calls": []any{map[string]any{"index": 0, "id": "call1", "type": "function", "function": map[string]string{"name": "workspace", "arguments": args}}}}
					} else {
						delta = map[string]any{"content": "TOOL " + args}
					}
					b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": delta, "finish_reason": finish}}})
					sendSSE(w, string(b))
				}))
				defer p.Close()
				a := newApp()
				incomplete := false
				a.run(context.Background(), testAgentConfig(p.URL, root, mode), "Create should-not-exist.txt", func(e Event) {
					if e.Kind == "tool" || e.Kind == "approval" || e.Kind == "done" {
						t.Errorf("unusable response executed or completed: %+v", e)
					}
					if e.Kind == "error" || e.Kind == "incomplete" {
						incomplete = true
					}
				})
				if _, err := os.Stat(filepath.Join(root, "should-not-exist.txt")); !os.IsNotExist(err) || !incomplete || n != 1 {
					t.Fatalf("unexpected result %v %t %d", err, incomplete, n)
				}
			})
		}
	}
}

func TestToolBatchRejectsDuplicateIDs(t *testing.T) {
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sendSSE(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"same","type":"function","function":{"name":"write_file","arguments":"{}"}},{"index":1,"id":"same","type":"function","function":{"name":"write_file","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer p.Close()
	_, _, _, err := newApp().completion(context.Background(), testAgentConfig(p.URL, t.TempDir(), "native"), []Message{{Role: "user", Content: "test"}}, func(Event) {})
	if err == nil {
		t.Fatal("duplicate protocol IDs accepted")
	}
}

func TestReadFailureCannotClaimCompletion(t *testing.T) {
	n := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n == 1 {
			contractTool(w, "read", `{"op":"read","path":"missing.txt"}`)
		} else {
			sendSSE(w, `{"choices":[{"delta":{"content":"Read the file successfully."},"finish_reason":"stop"}]}`)
		}
	}))
	defer p.Close()
	var incomplete bool
	newApp().run(context.Background(), testAgentConfig(p.URL, t.TempDir(), "native"), "Read missing.txt", func(e Event) {
		if e.Kind == "done" {
			t.Fatal("failed read marked done")
		}
		incomplete = incomplete || e.Kind == "incomplete"
	})
	if !incomplete || n != 2 {
		t.Fatalf("bad failure outcome %d %t", n, incomplete)
	}
}

func TestLargeSuccessfulWriteCompactsToVerifiedLedger(t *testing.T) {
	for _, mode := range []string{"native", "text"} {
		c := Config{Mode: mode}
		raw, _ := json.Marshal(map[string]string{"op": "write", "path": "large.txt", "text": strings.Repeat("large source line\n", 1000)})
		assistant := Message{Role: "assistant"}
		result := Message{Role: "tool", ToolID: "write1", Content: "OK: large.txt updated (18000 bytes; read-back verified)."}
		if mode == "native" {
			assistant.ToolCalls = []Call{{ID: "write1", Type: "function", Function: Function{Name: "workspace", Arguments: string(raw)}}}
		} else {
			assistant.Content = "TOOL " + string(raw)
			result = Message{Role: "user", Content: "TOOL RESULT\n" + result.Content}
		}
		current := []Message{{Role: "user", Content: "Create large.txt and verify the result"}, assistant, result}
		msgs, removed, err := compact(nil, current, c, 1800)
		if err != nil || removed != 2 || len(msgs) != 2 || !strings.Contains(msgs[0].Content, `write "large.txt": ok`) || msgs[1].Content != current[0].Content || estimate(msgs, mode) > 1800 {
			t.Fatalf("successful large mutation lost: %v %d %+v", err, removed, msgs)
		}
		current[2].Content = strings.Replace(current[2].Content, "OK:", "ERROR:", 1)
		if _, _, err := compact(nil, current, c, 1800); err == nil {
			t.Fatal("failed large mutation silently dropped")
		}
	}
}

func TestDeniedActionNotRequestedAgain(t *testing.T) {
	root := t.TempDir()
	n, approvals := 0, 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n <= 2 {
			contractTool(w, fmt.Sprintf("write%d", n), `{"op":"write","path":"p.txt","text":"new"}`)
		} else {
			sendSSE(w, `{"choices":[{"delta":{"content":"Not completed."},"finish_reason":"stop"}]}`)
		}
	}))
	defer p.Close()
	a := newApp()
	c := testAgentConfig(p.URL, root, "native")
	c.AllowEdits = false
	a.run(context.Background(), c, "Create p.txt", func(e Event) {
		if e.Kind == "approval" {
			approvals++
			a.mu.Lock()
			a.pending[e.ID] <- Decision{Allow: false}
			a.mu.Unlock()
		}
		if e.Kind == "done" {
			t.Fatal("denied task marked done")
		}
	})
	if approvals != 1 || n != 3 {
		t.Fatalf("repeated approval request: %d %d", approvals, n)
	}
	if _, err := os.Stat(filepath.Join(root, "p.txt")); !os.IsNotExist(err) {
		t.Fatal("denied file created")
	}
}

func TestAdjacentDuplicateMutationRunsOnce(t *testing.T) {
	root := t.TempDir()
	n, changes := 0, 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		if n == 1 {
			sendSSE(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"first","function":{"name":"write_file","arguments":"{\"path\":\"p.txt\",\"text\":\"new\"}"}},{"index":1,"id":"second","function":{"name":"write_file","arguments":"{\"path\":\"p.txt\",\"text\":\"new\"}"}}]},"finish_reason":"tool_calls"}]}`)
		} else {
			var body map[string]json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&body)
			if !strings.Contains(string(body["messages"]), "original result reused") {
				t.Error("duplicate not acknowledged")
			}
			sendSSE(w, `{"choices":[{"delta":{"content":"Verified."},"finish_reason":"stop"}]}`)
		}
	}))
	defer p.Close()
	newApp().run(context.Background(), testAgentConfig(p.URL, root, "native"), "Create p.txt", func(e Event) {
		if e.Kind == "file_change" {
			changes++
		}
		if e.Kind == "error" || e.Kind == "incomplete" {
			t.Error(e.Text)
		}
	})
	if n != 2 || changes != 1 {
		t.Fatalf("duplicate side effect: %d %d", n, changes)
	}
}

func TestMultilineSSEAndNoDataAfterFinish(t *testing.T) {
	for _, extra := range []bool{false, true} {
		p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, ": keepalive\n\ndata: {\"choices\":[\n"+"data: {\"delta\":{\"content\":\"hello\"},\"finish_reason\":\"stop\"}]}\n\n")
			if extra {
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"late\"}}]}\n\n")
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		m, _, _, err := newApp().completion(context.Background(), testAgentConfig(p.URL, t.TempDir(), "chat"), []Message{{Role: "user", Content: "hello"}}, func(Event) {})
		p.Close()
		if (err != nil) != extra || m.Content != "hello" {
			t.Fatalf("extra=%t: %q %v", extra, m.Content, err)
		}
	}
}

func TestTextModeStreamsOnlyProse(t *testing.T) {
	for _, tc := range []struct {
		parts []string
		want  string
	}{
		{[]string{"T", "his", " is an answer"}, "This is an answer"},
		{[]string{"  TO", "OL ", "{\"op\":\"list\"}"}, ""},
		{[]string{"`", "``json\nTOOL ", "{\"op\":\"list\"}\n```"}, ""},
		{[]string{"```python\n", "print(1)\n```"}, "```python\nprint(1)\n```"},
	} {
		p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var chunks []string
			for i, part := range tc.parts {
				finish := ""
				if i == len(tc.parts)-1 {
					finish = "stop"
				}
				b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": part}, "finish_reason": finish}}})
				chunks = append(chunks, string(b))
			}
			sendSSE(w, chunks...)
		}))
		var got strings.Builder
		_, _, _, err := newApp().completion(context.Background(), testAgentConfig(p.URL, t.TempDir(), "text"), []Message{{Role: "user", Content: "test"}}, func(e Event) {
			if e.Kind == "text" {
				got.WriteString(e.Text)
			}
		})
		p.Close()
		if err != nil || got.String() != tc.want {
			t.Fatalf("parts %q: %q %v", tc.parts, got.String(), err)
		}
	}
}

func TestAmbiguousToolArgumentsRejected(t *testing.T) {
	for _, raw := range []string{
		`{"op":"write","path":"a.txt","path":"b.txt","text":"x"}`,
		`{"op":"write","path":"a.txt","Path":"b.txt","text":"x"}`,
		`{"op":"edit","path":"a.txt","edits":[{"old":"one","new":"two","NEW":"three"}]}`,
		`{"op":"run","command":"one","Command":"two"}`,
	} {
		if _, err := decodeWorkspaceArgs([]byte(raw)); err == nil {
			t.Fatalf("ambiguous args accepted: %s", raw)
		}
	}
}

func TestTextEnvelopeCorrectionDoesNotExtractCallsFromProse(t *testing.T) {
	root := t.TempDir()
	n := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch n {
		case 1:
			sendSSE(w, `{"choices":[{"delta":{"content":"TOOL write(path=\"probe.txt\",text=\"first\")"},"finish_reason":"stop"}]}`)
		case 2:
			if !strings.Contains(string(body["messages"]), "Tool format rejected") {
				t.Error("missing concrete correction")
			}
			sendSSE(w, `{"choices":[{"delta":{"content":"Sorry.\nTOOL {\"op\":\"write\",\"path\":\"probe.txt\",\"text\":\"incorrect\"}"},"finish_reason":"stop"}]}`)
		case 3:
			if _, err := os.Stat(filepath.Join(root, "probe.txt")); !os.IsNotExist(err) {
				t.Error("prose was executed")
			}
			sendSSE(w, `{"choices":[{"delta":{"content":"TOOL {\"op\":\"write\",\"path\":\"probe.txt\",\"text\":\"verified\"}"},"finish_reason":"stop"}]}`)
		case 4:
			sendSSE(w, `{"choices":[{"delta":{"content":"Verified."},"finish_reason":"stop"}]}`)
		default:
			t.Error("unexpected repair retry")
			w.WriteHeader(500)
		}
	}))
	defer p.Close()
	var done bool
	newApp().run(context.Background(), testAgentConfig(p.URL, root, "text"), "Create probe.txt in the workspace", func(e Event) {
		done = done || e.Kind == "done"
		if e.Kind == "error" || e.Kind == "incomplete" {
			t.Error(e.Text)
		}
	})
	b, _ := os.ReadFile(filepath.Join(root, "probe.txt"))
	if n != 4 || !done || string(b) != "verified" {
		t.Fatalf("correction failed: %d %t %q", n, done, b)
	}
}

func TestSearchMatchesButMissingValueTriggersRead(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "note.txt"), []byte("channel=stable\ncode=actual-nonce\n"), 0600)
	n := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch n {
		case 1:
			sendSSE(w, `{"choices":[{"delta":{"content":"TOOL {\"op\":\"search\",\"path\":\".\",\"query\":\"channel=stable\"}"},"finish_reason":"stop"}]}`)
		case 2:
			sendSSE(w, `{"choices":[{"delta":{"content":"The code is not present in the search result."},"finish_reason":"stop"}]}`)
		case 3:
			if !strings.Contains(string(body["messages"]), "identified file") {
				t.Error("missing actual follow-up hint")
			}
			sendSSE(w, `{"choices":[{"delta":{"content":"TOOL {\"op\":\"read\",\"path\":\"note.txt\"}"},"finish_reason":"stop"}]}`)
		case 4:
			sendSSE(w, `{"choices":[{"delta":{"content":"code=actual-nonce"},"finish_reason":"stop"}]}`)
		default:
			t.Error("unexpected extra retry")
			w.WriteHeader(500)
		}
	}))
	defer p.Close()
	var done bool
	newApp().run(context.Background(), testAgentConfig(p.URL, root, "text"), "Find the stable file in the workspace and read the actual code", func(e Event) {
		done = done || e.Kind == "done"
		if e.Kind == "error" || e.Kind == "incomplete" {
			t.Error(e.Text)
		}
	})
	if n != 4 || !done {
		t.Fatalf("lookup did not continue: %d %t", n, done)
	}
}
