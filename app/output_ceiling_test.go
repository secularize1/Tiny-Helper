package main

import (
	"context"
	"encoding/json"
	"errors"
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

func ceilingError(w http.ResponseWriter, status int, code, param, detail string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "param": param, "message": detail}})
}
func ceilingSetup(t *testing.T, upURL, active string) (*App, *httptest.Server, string, Config) {
	t.Helper()
	a, s, dir := onboardApp(t)
	var d struct {
		DraftID string      `json:"draftID"`
		Models  []ModelInfo `json:"models"`
	}
	onboardPost(t, s, a, "/api/onboarding/discover", onboardingConnection{Name: "Fixture", BaseURL: upURL}, 200, &d)
	var state PublicState
	onboardPost(t, s, a, "/api/onboarding/finish", map[string]any{"draftID": d.DraftID, "selected": []string{active}, "activeModel": active}, 200, &state)
	cfg := state.Config
	cfg.ChatID = state.Active
	cfg.Workspace = t.TempDir()
	cfg.Mode = "native"
	cfg.AllowEdits = true
	cfg.Steps = 4
	cfg.Reasoning = "high"
	onboardPost(t, s, a, "/api/chat/settings", cfg, 200, nil)
	return a, s, dir, cfg
}
func ceilingEvents(t *testing.T, a *App, s *httptest.Server, c Config, prompt string) []Event {
	t.Helper()
	raw := postLocal(t, s, a, "/api/run", RunInput{Config: c, Prompt: prompt})
	defer raw.Body.Close()
	if raw.StatusCode != 200 {
		b, _ := io.ReadAll(raw.Body)
		t.Fatalf("run %d: %s", raw.StatusCode, b)
	}
	dec := json.NewDecoder(raw.Body)
	var events []Event
	for {
		var e Event
		err := dec.Decode(&e)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	return events
}
func ceilingCatalog(w http.ResponseWriter) {
	io.WriteString(w, `{"object":"list","data":[{"id":"unknown","object":"model","created":0,"owned_by":"fixture"},{"id":"known","context_length":1048576,"max_output_tokens":4096},{"id":"wide","context_length":1048576,"max_output_tokens":131072}]}`)
}
func TestOutputCeilingUnknownOnboardingActualRun(t *testing.T) {
	for _, alias := range []bool{false, true} {
		t.Run(fmt.Sprintf("completion_field_%t", alias), func(t *testing.T) {
			var calls atomic.Int32
			var desired atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/models" {
					ceilingCatalog(w)
					return
				}
				n := calls.Add(1)
				var body map[string]json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&body)
				if string(body["model"]) != `"unknown"` || string(body["reasoning_effort"]) != `"high"` || len(body["tools"]) == 0 {
					t.Error("request semantics changed")
				}
				if alias && n == 1 {
					if string(body["max_tokens"]) != "131072" {
						t.Errorf("initial max_tokens=%s", body["max_tokens"])
					}
					ceilingError(w, 400, "unsupported_parameter", "max_tokens", "max_tokens is not supported; use max_completion_tokens instead")
					return
				}
				ordinal := n
				if alias {
					ordinal--
				}
				field := "max_tokens"
				other := "max_completion_tokens"
				if alias {
					field, other = other, field
				}
				if ordinal <= 3 && body[other] != nil {
					t.Errorf("both output fields present: %+v", body)
				}
				switch ordinal {
				case 1:
					if string(body[field]) != "131072" {
						t.Errorf("initial budget=%s", body[field])
					}
					ceilingError(w, 422, "integer_above_max_value", field, "Invalid output budget: integer above maximum value. Expected a value <= 32768, but got 131072 instead.")
				case 2:
					if string(body[field]) != "32768" {
						t.Errorf("retry budget=%s", body[field])
					}
					sendSSE(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"write1","type":"function","function":{"name":"workspace","arguments":"{\"op\":\"write\",\"path\":\"output.txt\",\"text\":\"verified\"}"}}]},"finish_reason":"tool_calls"}]}`)
				case 3:
					if string(body[field]) != "32768" || !strings.Contains(string(body["messages"]), "read-back verified") {
						t.Errorf("learned cap/tool result missing: %s", body[field])
					}
					sendSSE(w, `{"choices":[{"delta":{"content":"File verified."},"finish_reason":"stop"}]}`)
				case 4: // A fresh run starts with the saved desired budget, not a learned cap.
					if string(body["max_tokens"]) == "131072" {
						desired.Store(131072)
					}
					sendSSE(w, `{"choices":[{"delta":{"content":"New turn."},"finish_reason":"stop"}]}`)
				default:
					t.Error("unexpected extra request")
					w.WriteHeader(500)
				}
			}))
			defer up.Close()
			a, s, dir, cfg := ceilingSetup(t, up.URL+"/v1", "unknown")
			if cfg.Context != 1048576 || cfg.Output != 131072 {
				t.Fatalf("unknown onboarding defaults changed: %+v", cfg)
			}
			events := ceilingEvents(t, a, s, cfg, "Create output.txt in the workspace.")
			var requestOutputs []int
			var notice bool
			var done bool
			for _, e := range events {
				if e.Kind == "model_request" {
					requestOutputs = append(requestOutputs, e.Metrics.Output)
					if e.Metrics.ConfiguredOutput != 131072 {
						t.Fatalf("requested target missing in metrics: %+v", e.Metrics)
					}
				}
				if e.Kind == "status" && strings.Contains(e.Text, "报告单次输出上限 32768") {
					notice = true
				}
				if e.Kind == "done" {
					done = true
				}
				if e.Kind == "error" {
					t.Error(e.Text)
				}
			}
			expected := []int{131072, 32768, 32768}
			if alias {
				expected = []int{131072, 131072, 32768, 32768}
			}
			if fmt.Sprint(requestOutputs) != fmt.Sprint(expected) || !done || !notice || calls.Load() != int32(len(expected)) {
				t.Fatalf("requests=%v count=%d done=%v notice=%v", requestOutputs, calls.Load(), done, notice)
			}
			raw, e := os.ReadFile(filepath.Join(cfg.Workspace, "output.txt"))
			if e != nil || string(raw) != "verified" {
				t.Fatalf("tool not executed exactly: %q %v", raw, e)
			}
			b := newApp()
			if e := b.loadStore(dir); e != nil {
				t.Fatal(e)
			}
			state := b.publicLocked()
			if state.Config.Output != 131072 || state.Config.Context != 1048576 || state.Profiles[0].ModelBudgets["unknown"] != (ModelBudget{1048576, 131072}) || state.Profiles[0].Models[0].Output != 0 {
				t.Fatalf("saved desired budget mutated: %+v", state.Config)
			}
			bs := httptest.NewServer(b.handler())
			defer bs.Close()
			ceilingEvents(t, b, bs, cfg, "Another short answer")
			if desired.Load() != 131072 {
				t.Fatal("per-run ceiling leaked across runs")
			}
		})
	}
}
func TestOutputCeilingKnownAndWideNoRetry(t *testing.T) {
	for _, model := range []string{"known", "wide"} {
		t.Run(model, func(t *testing.T) {
			var calls atomic.Int32
			want := 4096
			if model == "wide" {
				want = 131072
			}
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/models" {
					ceilingCatalog(w)
					return
				}
				calls.Add(1)
				var body map[string]json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&body)
				if string(body["max_tokens"]) != fmt.Sprint(want) {
					t.Errorf("wrong published cap %s", body["max_tokens"])
				}
				sendSSE(w, `{"choices":[{"delta":{"content":"Accepted."},"finish_reason":"stop"}]}`)
			}))
			defer up.Close()
			a, s, _, cfg := ceilingSetup(t, up.URL, model)
			events := ceilingEvents(t, a, s, cfg, "Answer briefly")
			for _, e := range events {
				if e.Kind == "model_request" && (e.Metrics.Output != want || e.Metrics.ConfiguredOutput != want) {
					t.Fatal("known cap metrics wrong")
				}
			}
			if calls.Load() != 1 {
				t.Fatal("unnecessary retry")
			}
		})
	}
}
func TestOutputCeilingRejectsAmbiguousAndUnrelatedErrors(t *testing.T) {
	cases := []struct {
		name                string
		status              int
		code, param, detail string
		action              bool
	}{
		{"generic", 400, "invalid_request_error", "", "maximum is 32768", false},
		{"missing numeric", 400, "invalid_value", "max_tokens", "max_tokens exceeds supported maximum", true},
		{"unsupported field", 400, "unsupported_parameter", "max_tokens", "max_tokens is not supported", false},
		{"invalid value without ceiling", 400, "invalid_value", "max_tokens", "invalid value", false},
		{"structured auth", 400, "invalid_api_key", "max_tokens", "maximum is 32768", false},
		{"lower bound", 400, "integer_below_min_value", "max_tokens", "max_tokens must be greater than or equal to 64", false},
		{"price symbol", 400, "invalid_value", "max_tokens", "maximum is 32768 $", false},
		{"wrong field", 400, "invalid_value", "max_completion_tokens", "maximum is 32768", false},
		{"ambiguous", 422, "invalid_value", "max_tokens", "maximum is 32768 or 65536", true},
		{"multiple ceilings", 400, "invalid_value", "max_tokens", "maximum is 32768; maximum is 65536", true},
		{"range", 400, "invalid_value", "max_tokens", "expected between 64 and 32768; maximum is 32768", true},
		{"context", 400, "context_length_exceeded", "max_tokens", "combined context maximum is 32768", false},
		{"auth", 401, "invalid_api_key", "max_tokens", "maximum is 32768", false},
		{"price", 400, "invalid_value", "max_tokens", "maximum is 32768 USD", false},
		{"malformed", 400, "invalid_request_error", "max_tokens", "malformed request, maximum is 32768", false},
		{"fraction", 422, "invalid_value", "max_tokens", "maximum is 32768.5", true},
		{"formatted", 422, "invalid_value", "max_tokens", "maximum is 32,768", true},
		{"not lower", 400, "invalid_value", "max_tokens", "maximum is 131072", true},
		{"too small", 400, "invalid_value", "max_tokens", "maximum is 32", true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				ceilingError(w, tt.status, tt.code, tt.param, tt.detail)
			}))
			defer up.Close()
			a := newApp()
			c := testAgentConfig(up.URL, t.TempDir(), "chat")
			c.Context = 1048576
			c.Output = 131072
			var opts requestOptions
			_, _, _, e := a.completionWithOptions(context.Background(), c, []Message{{Role: "user", Content: "test"}}, func(Event) {}, &opts)
			var action *outputSettingsError
			if e == nil || calls.Load() != 1 || opts.outputCeiling != 0 || errors.As(e, &action) != tt.action {
				t.Fatalf("got calls=%d ceiling=%d error=%v action=%v", calls.Load(), opts.outputCeiling, e, action)
			}
		})
	}
}
func TestOutputCeilingSecondRejectionActionNoMoreAdaptation(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			ceilingCatalog(w)
			return
		}
		n := calls.Add(1)
		if n == 1 {
			ceilingError(w, 400, "invalid_value", "max_tokens", "maximum output tokens is 32768")
		} else {
			ceilingError(w, 400, "invalid_value", "max_tokens", "maximum output tokens is 16384")
		}
	}))
	defer up.Close()
	a, s, _, cfg := ceilingSetup(t, up.URL, "unknown")
	events := ceilingEvents(t, a, s, cfg, "Answer briefly")
	var action bool
	for _, e := range events {
		if e.Kind == "error" && e.Action == "model_output_settings" && e.Model == "unknown" && e.ProfileID == cfg.ProfileID {
			action = true
		}
	}
	if !action || calls.Load() != 2 {
		t.Fatalf("expected one reduction and settings action: calls=%d action=%v", calls.Load(), action)
	}
}
func TestOutputCeilingNoRetryAfterPartialOrCancellation(t *testing.T) {
	t.Run("partial response", func(t *testing.T) {
		var calls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Partial text"}}]}`+"\n\n"+`data: {"error":{"code":"invalid_value","param":"max_tokens","message":"maximum is 32768"}}`+"\n\n")
		}))
		defer up.Close()
		a := newApp()
		c := testAgentConfig(up.URL, t.TempDir(), "chat")
		c.Context = 1048576
		c.Output = 131072
		var opts requestOptions
		m, _, _, e := a.completionWithOptions(context.Background(), c, []Message{{Role: "user", Content: "test"}}, func(Event) {}, &opts)
		if e == nil || m.Content != "Partial text" || calls.Load() != 1 || opts.outputCeiling != 0 {
			t.Fatalf("partial response retry %v %+v", e, m)
		}
	})
	t.Run("cancel before retry", func(t *testing.T) {
		var calls atomic.Int32
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			ceilingError(w, 400, "invalid_value", "max_tokens", "maximum is 32768")
		}))
		defer up.Close()
		a := newApp()
		c := testAgentConfig(up.URL, t.TempDir(), "chat")
		c.Context = 1048576
		c.Output = 131072
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var opts requestOptions
		var requests int
		_, _, _, e := a.completionWithOptions(ctx, c, []Message{{Role: "user", Content: "test"}}, func(e Event) {
			if e.Kind == "model_request" {
				requests++
			}
			if e.Kind == "status" {
				cancel()
			}
		}, &opts)
		if !errors.Is(e, context.Canceled) || calls.Load() != 1 || requests != 1 {
			t.Fatalf("canceled retry: calls=%d events=%d err=%v", calls.Load(), requests, e)
		}
	})
}
