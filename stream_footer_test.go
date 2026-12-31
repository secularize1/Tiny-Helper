package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestStreamingRepeatedFinishUsageFooter(t *testing.T) {
	root := t.TempDir()
	requests := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		switch requests {
		case 1:
			sendSSE(w,
				`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"workspace","arguments":"{\"op\":\"write\",\"path\":\"result.txt\",\"text\":\"verified\",\"final_newline\":true}"}}]}}]}`,
				`{"choices":[{"index":0,"delta":{"content":"","role":"assistant","reasoning":null},"finish_reason":"tool_calls"}]}`,
				`{"choices":[{"index":0,"delta":{"content":"","role":"assistant"},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":1007,"completion_tokens":159,"total_tokens":1166}}`)
		default:
			sendSSE(w,
				`{"choices":[{"index":0,"delta":{"content":"Done."},"finish_reason":"stop"}]}`,
				`{"choices":[{"index":0,"delta":{"content":"","role":"assistant"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1100,"completion_tokens":12,"total_tokens":1112}}`)
		}
	}))
	defer provider.Close()
	var tools, complete, usage int
	a := newApp()
	a.run(context.Background(), testAgentConfig(provider.URL, root, "native"), "Create result.txt containing verified.", func(e Event) {
		switch e.Kind {
		case "tool":
			tools++
		case "done":
			complete++
		case "usage":
			usage++
		case "error", "incomplete":
			t.Errorf("valid footer rejected: %s", e.Text)
		}
	})
	b, err := os.ReadFile(filepath.Join(root, "result.txt"))
	if err != nil || string(b) != "verified\n" || requests != 2 || tools != 1 || complete != 1 || usage != 2 {
		t.Fatalf("result=%q err=%v requests=%d tools=%d complete=%d usage=%d", b, err, requests, tools, complete, usage)
	}
}

func TestStreamingFooterRejectsActualPayload(t *testing.T) {
	for _, tc := range []struct {
		name, delta, finish string
		usage               bool
	}{
		{"content", `{"role":"assistant","content":"another answer"}`, "tool_calls", true},
		{"tool", `{"role":"assistant","tool_calls":[{"index":0,"function":{"arguments":"extra"}}]}`, "tool_calls", true},
		{"reasoning", `{"role":"assistant","reasoning_content":"late reasoning"}`, "tool_calls", true},
		{"unknown_reasoning", `{"role":"assistant","reasoning":{"text":"unexpected"}}`, "tool_calls", true},
		{"unknown_reasoning_no_role", `{"reasoning":{"text":"unexpected"}}`, "tool_calls", true},
		{"other_role", `{"role":"user"}`, "tool_calls", true},
		{"tool_id", `{"role":"assistant","tool_call_id":"unexpected"}`, "tool_calls", true},
		{"different_finish", `{"role":"assistant","content":""}`, "stop", true},
		{"not_usage", `{"role":"assistant","content":""}`, "tool_calls", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				footer := `{"choices":[{"index":0,"delta":` + tc.delta + `,"finish_reason":"` + tc.finish + `"}]`
				if tc.usage {
					footer += `,"usage":{"prompt_tokens":9,"completion_tokens":2}`
				}
				footer += "}"
				sendSSE(w,
					`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"workspace","arguments":"{\"op\":\"write\",\"path\":\"no.txt\",\"text\":\"unsafe\"}"}}]},"finish_reason":"tool_calls"}]}`,
					footer)
			}))
			defer provider.Close()
			a := newApp()
			bad := false
			a.run(context.Background(), testAgentConfig(provider.URL, root, "native"), "Create no.txt", func(e Event) {
				if e.Kind == "tool" || e.Kind == "approval" || e.Kind == "done" {
					t.Errorf("post-finish payload executed: %+v", e)
				}
				if e.Kind == "error" || e.Kind == "incomplete" {
					bad = true
				}
			})
			if _, err := os.Stat(filepath.Join(root, "no.txt")); !os.IsNotExist(err) || !bad {
				t.Fatalf("unsafe footer accepted: %v %t", err, bad)
			}
		})
	}
}
