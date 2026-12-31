package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestExplicitProtocolRoutes(t *testing.T) {
	for _, tc := range []struct{ p, op string }{{protocolChat, "/chat/completions"}, {protocolResponses, "/responses"}, {protocolAnthropic, "/messages"}} {
		t.Run(tc.p, func(t *testing.T) {
			for _, raw := range []string{"https://example.test/proxy/v1", "https://example.test/proxy/v1" + tc.op + "/", "https://example.test/proxy/v1/models"} {
				if got, e := providerEndpointFor(raw, tc.op, tc.p); e != nil || got != "https://example.test/proxy/v1"+tc.op {
					t.Fatalf("operation=%q %v", got, e)
				}
				if got, e := providerEndpointFor(raw, "/models", tc.p); e != nil || got != "https://example.test/proxy/v1/models" {
					t.Fatalf("models=%q %v", got, e)
				}
			}
			for _, wrong := range []string{"/chat/completions", "/responses", "/messages"} {
				if wrong == tc.op {
					continue
				}
				if _, e := providerEndpointFor("https://example.test/v1"+wrong, "/models", tc.p); e == nil {
					t.Fatal("cross-protocol URL was accepted")
				}
				if _, e := providerEndpointFor("https://example.test/v1", wrong, tc.p); e == nil {
					t.Fatal("cross-protocol route was accepted")
				}
			}
		})
	}
	if _, e := cleanConfig(Config{BaseURL: "https://example.test", Protocol: "guess"}); e == nil {
		t.Fatal("unknown protocol guessed")
	}
}

func TestNativeModelDiscoveryAuthPaginationCaps(t *testing.T) {
	const key = "private-protocol-fixture-key"
	for _, protocol := range []string{protocolChat, protocolResponses, protocolAnthropic} {
		t.Run(protocol, func(t *testing.T) {
			var requests atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.URL.Path != "/v1/models" {
					t.Errorf("unexpected operation %s %s", r.Method, r.URL.Path)
				}
				if protocol == protocolAnthropic {
					if r.Header.Get("x-api-key") != key || r.Header.Get("Authorization") != "" || r.Header.Get("anthropic-version") != "2023-06-01" {
						t.Error("wrong Messages discovery auth")
					}
					if requests.Add(1) == 1 {
						if r.URL.RawQuery != "" {
							t.Error("unexpected first page query")
						}
						io.WriteString(w, `{"data":[{"id":"first","max_input_tokens":200000,"max_tokens":8192}],"has_more":true,"last_id":"cursor+&?"}`)
					} else {
						if r.URL.Query().Get("after_id") != "cursor+&?" {
							t.Error("paging cursor not encoded")
						}
						io.WriteString(w, `{"data":[{"id":"second","max_input_tokens":100000,"max_tokens":4096}],"has_more":false,"last_id":"second"}`)
					}
				} else {
					requests.Add(1)
					if r.Header.Get("Authorization") != "Bearer "+key || r.Header.Get("x-api-key") != "" || r.Header.Get("anthropic-version") != "" {
						t.Error("wrong OpenAI auth")
					}
					io.WriteString(w, `{"data":[{"id":"first","context_length":65536,"max_output_tokens":8192}]}`)
				}
			}))
			defer up.Close()
			a, s, _ := onboardApp(t)
			op := map[string]string{protocolChat: "/chat/completions", protocolResponses: "/responses", protocolAnthropic: "/messages"}[protocol]
			var draft struct {
				DraftID string      `json:"draftID"`
				Models  []ModelInfo `json:"models"`
			}
			onboardPost(t, s, a, "/api/onboarding/discover", onboardingConnection{Name: "Fixture", BaseURL: up.URL + "/v1" + op, Key: key, Protocol: protocol}, 200, &draft)
			wantCount, wantContext := 1, 65536
			if protocol == protocolAnthropic {
				wantCount, wantContext = 2, 200000
			}
			if len(draft.Models) != wantCount || draft.Models[0].Context != wantContext || draft.Models[0].Output != 8192 || requests.Load() != int32(wantCount) {
				t.Fatalf("discovery: %+v requests=%d", draft, requests.Load())
			}
			var state PublicState
			raw := onboardPost(t, s, a, "/api/onboarding/finish", map[string]any{"draftID": draft.DraftID, "selected": []string{"first"}}, 200, &state)
			if state.Config.Protocol != protocol || state.Profiles[0].Protocol != protocol || state.Config.Context != wantContext || state.Config.Output != 8192 || strings.Contains(raw, key) {
				t.Fatal("persisted protocol/caps/credential exposure")
			}
			// Profile selection, not a forged per-run protocol, is authoritative.
			cfg, err := a.resolveConfig(Config{ProfileID: state.Config.ProfileID, Protocol: "wrong", Model: "first", Context: wantContext, Output: 8192}, true)
			if err != nil || cfg.Protocol != protocol || cfg.APIKey != key {
				t.Fatalf("profile did not own protocol: %+v %v", cfg, err)
			}
		})
	}
}

func TestAnthropicMalformedPaginationFailsClosed(t *testing.T) {
	for _, reply := range []string{`{"data":[],"has_more":true,"last_id":"x"}`, `{"data":[{"id":"m"}],"has_more":true}`, `{"data":[{"id":"m"}],"has_more":true,"last_id":"x"}`} {
		t.Run(reply, func(t *testing.T) {
			var n atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { n.Add(1); io.WriteString(w, reply) }))
			defer up.Close()
			a := newApp()
			_, e := a.models(context.Background(), Config{Protocol: protocolAnthropic, BaseURL: up.URL, APIKey: "fixture"})
			if e == nil || n.Load() > 2 {
				t.Fatalf("pagination did not stop: %v %d", e, n.Load())
			}
		})
	}
}

func TestProtocolMigrationAndIdentityWithoutCredentialCarry(t *testing.T) {
	dir := t.TempDir()
	state := newState()
	state.OnboardingPending = false
	state.Profiles = []*Profile{{ID: "legacy", Name: "Legacy", BaseURL: "https://example.test/v1", Models: []ModelInfo{{"same-id", 65536, 8192}}, SelectedModels: []string{"same-id"}, ModelBudgets: map[string]ModelBudget{"same-id": {65536, 8192}}}}
	first := state.Chats[0]
	first.Config.ProfileID = "legacy"
	first.Config.Model = "same-id"
	first.Config.Protocol = ""
	first.History = []Message{{Role: "user", Content: "old Chat history"}, {Role: "assistant", Content: "old answer"}}
	second := &Chat{ID: "second", Title: "Second", Config: first.Config}
	state.Chats = append(state.Chats, second)
	b, _ := json.Marshal(state)
	if e := os.WriteFile(filepath.Join(dir, "state.json"), b, 0600); e != nil {
		t.Fatal(e)
	}
	a := newApp()
	if e := a.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	s := httptest.NewServer(a.handler())
	defer s.Close()
	a.vault["legacy"] = "old-secret-key"
	if a.state.Profiles[0].Protocol != protocolChat || a.activeLocked().Config.Protocol != protocolChat || len(a.history) != 2 {
		t.Fatal("legacy state not migrated")
	}
	var next PublicState
	// No key provided: same URL, different protocol is new credential identity.
	onboardPost(t, s, a, "/api/profile/save", map[string]any{"id": "legacy", "name": "Changed", "baseURL": "https://example.test/v1", "protocol": protocolResponses}, 200, &next)
	if next.Profiles[0].Protocol != protocolResponses || next.Profiles[0].HasKey || len(next.Profiles[0].Models) != 0 || len(next.Profiles[0].SelectedModels) != 0 || len(next.Profiles[0].ModelBudgets) != 0 || next.Config.Model != "" || next.Config.Protocol != protocolResponses {
		t.Fatalf("protocol transition carried old state: %+v", next)
	}
	if a.state.Chats[1].Config.Protocol != protocolResponses || a.state.Chats[1].Config.Model != "" {
		t.Fatal("inactive configuration carried stale protocol/model")
	}
	// Malformed protocol operation must not mutate persisted profile.
	onboardPost(t, s, a, "/api/profile/save", map[string]any{"id": "legacy", "name": "Bad", "baseURL": "https://example.test/v1/messages", "protocol": protocolResponses}, 400, nil)
	if a.state.Profiles[0].Name != "Changed" {
		t.Fatal("invalid endpoint changed profile")
	}
	// Old API caller lacking protocol retains current explicit native protocol.
	onboardPost(t, s, a, "/api/profile/save", map[string]any{"id": "legacy", "name": "Rename", "baseURL": "https://example.test/v1", "key": "new-secret-key"}, 200, &next)
	if next.Profiles[0].Protocol != protocolResponses || !next.Profiles[0].HasKey {
		t.Fatal("legacy caller erased native provider choice")
	}
}

func TestOpaqueNativeItemsNeverCrossChatOrCompact(t *testing.T) {
	m := Message{Role: "assistant", ResponsesItems: []json.RawMessage{json.RawMessage(`{"type":"reasoning","encrypted_content":"fixture"}`)}, AnthropicBlocks: []json.RawMessage{json.RawMessage(`{"type":"thinking","thinking":"private","signature":"sig"}`)}, ToolCalls: []Call{{ID: "id", Type: "function", Function: Function{Name: "write_file", Arguments: `{"path":"x","text":"long"}`}}}}
	b, _ := json.Marshal((requestOptions{}).body(Config{Mode: "native"}, []Message{m}))
	if strings.Contains(string(b), "responsesItems") || strings.Contains(string(b), "encrypted_content") || strings.Contains(string(b), "private") {
		t.Fatal("opaque native data leaked to Chat")
	}
	group := []Message{m, {Role: "tool", ToolID: "id", Content: "OK: x updated (read-back verified)."}}
	if compactableMutation(group) {
		t.Fatal("opaque group considered an ordinary mutation")
	}
	if _, ok := replayMutation(group); ok {
		t.Fatal("opaque group considered replay compaction")
	}
	if historyMessageBytes(m) <= len(m.Content)+len(m.ResponsesItems[0])+len(m.AnthropicBlocks[0]) {
		t.Fatal("opaque items missing byte accounting")
	}
}

func TestNativeOutputCeilingExactFieldOnly(t *testing.T) {
	for _, p := range []string{protocolResponses, protocolAnthropic} {
		t.Run(p, func(t *testing.T) {
			var n atomic.Int32
			field, route := "max_output_tokens", "/responses"
			if p == protocolAnthropic {
				field, route = "max_tokens", "/messages"
			}
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1"+route {
					t.Error("wrong route")
				}
				var body map[string]json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&body)
				w.Header().Set("Content-Type", "application/json")
				if n.Add(1) == 1 {
					if string(body[field]) != "4096" {
						t.Errorf("initial field %s=%s", field, body[field])
					}
					w.WriteHeader(400)
					if p == protocolAnthropic {
						io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens: value must be less than or equal to 2048"}}`)
					} else {
						io.WriteString(w, `{"error":{"code":"invalid_value","param":"max_output_tokens","message":"max_output_tokens must be less than or equal to 2048"}}`)
					}
					return
				}
				if string(body[field]) != "2048" {
					t.Errorf("retry field %s=%s", field, body[field])
				}
				if p == protocolAnthropic {
					io.WriteString(w, `{"type":"message","id":"msg_limit","role":"assistant","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":2,"output_tokens":1}}`)
				} else {
					io.WriteString(w, `{"id":"resp_limit","status":"completed","output":[{"id":"msg_limit","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"ok"}]}],"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}}`)
				}
			}))
			defer up.Close()
			a := newApp()
			c := normalizeConfig(Config{Protocol: p, Mode: "chat", BaseURL: up.URL + "/v1", Model: "fixture", Context: 16384, Output: 4096})
			var ev []Event
			reply, _, _, e := a.completionWithOptions(context.Background(), c, []Message{{Role: "system", Content: "Reply safely"}, {Role: "user", Content: "Hello"}}, func(e Event) { ev = append(ev, e) }, &requestOptions{})
			if e != nil || reply.Content != "ok" || n.Load() != 2 || c.Output != 4096 {
				t.Fatalf("native capped retry failed: %v %+v calls=%d", e, reply, n.Load())
			}
			var actual []int
			for _, e := range ev {
				if e.Kind == "model_request" {
					if e.Metrics.ConfiguredOutput != 4096 {
						t.Error("configured budget changed")
					}
					actual = append(actual, e.Metrics.Output)
				}
			}
			if len(actual) != 2 || actual[0] != 4096 || actual[1] != 2048 {
				t.Fatalf("bad request metrics: %v", actual)
			}
		})
	}
}

func TestInterruptedAnthropicSignedGroupRecovery(t *testing.T) {
	current := []Message{{Role: "user", Content: "Create file"}, {Role: "assistant", AnthropicBlocks: []json.RawMessage{json.RawMessage(`{"type":"thinking","thinking":"secret_thought","signature":"sig"}`)}, ToolCalls: []Call{{ID: "signed-id", Type: "function", Function: Function{Name: "write_file", Arguments: `{"path":"a.txt","text":"done"}`}}}}, {Role: "tool", ToolID: "signed-id", Content: "OK: a.txt updated (read-back verified)."}}
	if !interruptedAnthropic(current) {
		t.Fatal("signed turn not detected")
	}
	a := newApp()
	dir := t.TempDir()
	if e := a.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	if e := a.checkpoint(nil, current, 8192, true); e != nil {
		t.Fatal(e)
	}
	if len(a.history) != 2 || a.history[0].Content != "Create file" || !strings.Contains(a.history[1].Content, "a.txt") || !strings.Contains(a.history[1].Content, "verify") || len(a.history[1].ToolCalls) > 0 {
		t.Fatalf("unsafe interrupted turn replay: %+v", a.history)
	}
	completed := append(append([]Message(nil), current...), Message{Role: "assistant", Content: "Done", AnthropicFinal: true})
	if interruptedAnthropic(completed) {
		t.Fatal("normal terminal completion treated as interrupted")
	}
	if e := a.checkpoint(nil, completed, 8192, true); e != nil {
		t.Fatal(e)
	}
	if len(a.history) != 4 || len(a.history[1].ToolCalls) != 1 || len(a.history[1].AnthropicBlocks) != 0 {
		t.Fatal("completed group canonical continuation lost")
	}
	// Actual restart from in-flight stored checkpoint: raw signed blocks never
	// hit disk, last incomplete turn becomes user request + historical evidence.
	a.mu.Lock()
	a.activeLocked().Config.Protocol = protocolAnthropic
	a.provider = "fixture|hash|anthropic_messages|p|m"
	a.activeLocked().Events = []Event{{Kind: "user", Text: "Create file"}, {Kind: "tool_result", Text: "OK: a.txt updated"}}
	a.mu.Unlock()
	if e := a.checkpoint(nil, current, 8192, false); e != nil {
		t.Fatal(e)
	}
	if raw := onboardDisk(t, dir); strings.Contains(raw, "secret_thought") || strings.Contains(raw, "signature") {
		t.Fatal("signed thought persisted")
	}
	b := newApp()
	if e := b.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	if len(b.history) != 2 || len(b.history[1].ToolCalls) != 0 || !strings.Contains(b.history[1].Content, "a.txt") || len(b.activeLocked().Events) != 3 || !strings.Contains(b.activeLocked().Events[2].Text, "签名推理") {
		t.Fatalf("unsafe restart recovery history=%+v events=%+v", b.history, b.activeLocked().Events)
	}
}
