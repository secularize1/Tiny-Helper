package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLargeConfigAndModelMetadata(t *testing.T) {
	if c := normalizeConfig(Config{}); c.Context != 8192 || c.Output != 1024 {
		t.Fatalf("default changed: %+v", c)
	}
	c := normalizeConfig(Config{Context: 2_000_000, Output: 500_000})
	if c.Context != 1_048_576 || c.Output != 131_072 {
		t.Fatalf("limits not normalized: %+v", c)
	}
	for _, item := range []struct {
		raw             string
		context, output int
	}{
		{`{"id":"ds","context_window":1048576,"max_output_tokens":393216}`, 1_048_576, 393_216},
		{`{"id":"router","context_length":1048576,"top_provider":{"context_length":524288,"max_completion_tokens":65536}}`, 524_288, 65_536},
		{`{"id":"both","context_length":1000000,"context_window":800000,"max_output_tokens":32000,"top_provider":{"max_completion_tokens":64000}}`, 800_000, 32_000},
		{`{"id":"unknown","context_length":null,"max_output_tokens":-1}`, 0, 0},
	} {
		var m ModelInfo
		if err := json.Unmarshal([]byte(item.raw), &m); err != nil || m.Context != item.context || m.Output != item.output {
			t.Fatalf("metadata %s -> %+v (%v)", item.raw, m, err)
		}
		// Only normalized canonical fields are retained in disk/public state.
		var restored ModelInfo
		raw, _ := json.Marshal(m)
		if err := json.Unmarshal(raw, &restored); err != nil || restored != m {
			t.Fatalf("metadata round trip failed: %s: %+v", raw, restored)
		}
		x := c
		x.Model = m.ID
		got, err := applyModelCaps(x, []ModelInfo{m})
		if err != nil || got.Context != positiveMin(c.Context, m.Context) || got.Output != min(positiveMin(c.Output, m.Output), got.Context/2) {
			t.Fatalf("cap failed: %+v (%v)", got, err)
		}
		x.Context, x.Output = 8192, 1024
		got, err = applyModelCaps(x, []ModelInfo{m})
		if err != nil || got.Context != 8192 || got.Output != 1024 {
			t.Fatalf("known model raised explicit lower config: %+v (%v)", got, err)
		}
	}
	if c := normalizeConfig(Config{Context: 8192, Output: 131072}); c.Output != 4096 {
		t.Fatal("input reservation lost")
	}
	if completionTimeout(1024) != 20*time.Minute || completionTimeout(131072) < time.Hour || completionTimeout(131072) > 2*time.Hour {
		t.Fatal("large completion deadline not bounded or small changed")
	}
}

func readLargeState(t *testing.T, res *http.Response) PublicState {
	t.Helper()
	defer res.Body.Close()
	if res.StatusCode != 200 {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("local API HTTP %d: %s", res.StatusCode, b)
	}
	var s PublicState
	if err := json.NewDecoder(res.Body).Decode(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestLargeContextOutputEndToEnd(t *testing.T) {
	// >2 MiB actual pasted task. Its existing estimate fits inside the 1M
	// context after reserving 128K output. No model or external network.
	prompt := "Answer the exact fixture:\n" + strings.Repeat("fixture words abcdef0123456789\n", 72_000)
	answer := "Large verified answer.\n" + strings.Repeat("<>& abc\n", 170_000)
	trace := strings.Repeat("reason abc0123\n", 90_000)
	if len(prompt) <= 2<<20 || len(answer) <= 1<<20 || len(trace) <= 1<<20 || len(answer)+len(trace) > 4<<20 {
		t.Fatalf("bad fixture lengths prompt=%d answer=%d reasoning=%d", len(prompt), len(answer), len(trace))
	}
	for _, mode := range []string{"native", "text"} {
		t.Run(mode, func(t *testing.T) {
			calls, requestEstimate := 0, 0
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/models" {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"data":[{"id":"fixture","context_window":1048576,"max_output_tokens":393216}]}`)
					return
				}
				if r.URL.Path != "/chat/completions" {
					t.Errorf("unexpected provider route %s", r.URL.Path)
					w.WriteHeader(404)
					return
				}
				calls++
				var body struct {
					Messages []Message       `json:"messages"`
					Max      int             `json:"max_tokens"`
					Stream   bool            `json:"stream"`
					Tools    json.RawMessage `json:"tools"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
					w.WriteHeader(400)
					return
				}
				requestEstimate = estimate(body.Messages, mode)
				if body.Max != 131072 || len(body.Messages) != 2 || body.Messages[1].Content != prompt || estimate(body.Messages, mode) > 1048576-131072-128 {
					t.Errorf("request lost actual prompt/reserve: max=%d messages=%d", body.Max, len(body.Messages))
					w.WriteHeader(400)
					return
				}
				if (len(body.Tools) > 0) != (mode == "native") {
					t.Error("unexpected tool-protocol payload")
				}
				if mode == "text" && calls == 1 {
					if !body.Stream {
						t.Error("first request not streaming")
					}
					w.WriteHeader(400)
					fmt.Fprint(w, `{"error":{"code":"unsupported_parameter","param":"stream","message":"streaming is not supported"}}`)
					return
				}
				chunk := func(key, value string, finish string) []byte {
					field := map[string]any{key: value}
					var choice map[string]any
					if mode == "native" {
						choice = map[string]any{"delta": field}
					} else {
						choice = map[string]any{"message": field}
					}
					if finish != "" {
						choice["finish_reason"] = finish
					}
					b, _ := json.Marshal(map[string]any{"choices": []any{choice}})
					return b
				}
				if mode == "native" {
					if !body.Stream {
						t.Error("native stream unexpectedly disabled")
					}
					w.Header().Set("Content-Type", "text/event-stream")
					// Several reasoning chunks plus one escaped text frame above
					// the old 2MiB SSE frame limit.
					for i := 0; i < len(trace); i += 9000 {
						last := min(i+9000, len(trace))
						fmt.Fprintf(w, "data: %s\n\n", chunk("reasoning_content", trace[i:last], ""))
					}
					data := chunk("content", answer, "stop")
					if len(data) <= 2<<20 {
						t.Error("encoded frame didn't exercise old ceiling")
					}
					fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
				} else {
					if body.Stream {
						t.Error("non-stream compatibility retry not honored")
					}
					w.Header().Set("Content-Type", "application/json")
					raw, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": answer, "reasoning_content": trace}, "finish_reason": "stop"}}})
					if len(raw) <= 4<<20 {
						t.Error("encoded response didn't exercise old ceiling")
					}
					_, _ = w.Write(raw)
				}
			}))
			defer provider.Close()
			a := newApp()
			dir := t.TempDir()
			if err := a.loadStore(dir); err != nil {
				t.Fatal(err)
			}
			local := httptest.NewServer(a.handler())
			defer local.Close()
			profile := readLargeState(t, postLocal(t, local, a, "/api/profile/save", map[string]any{"name": "fixture", "baseURL": provider.URL}))
			config := Config{ChatID: profile.Active, ProfileID: profile.Config.ProfileID, Model: "fixture", Workspace: t.TempDir(), Mode: mode, Context: 1048576, Output: 131072, Steps: 1}
			res := postLocal(t, local, a, "/api/models", config)
			defer res.Body.Close()
			var models struct{ Models []ModelInfo }
			if err := json.NewDecoder(res.Body).Decode(&models); err != nil || len(models.Models) != 1 || models.Models[0].Context != 1048576 || models.Models[0].Output != 393216 {
				t.Fatalf("discovery %+v %v", models, err)
			}
			settings := readLargeState(t, postLocal(t, local, a, "/api/chat/settings", config))
			if settings.Config.Context != 1048576 || settings.Config.Output != 131072 {
				t.Fatal("large settings lost")
			}
			run := postLocal(t, local, a, "/api/run", RunInput{Config: config, Prompt: prompt})
			defer run.Body.Close()
			if run.StatusCode != 200 {
				raw, _ := io.ReadAll(run.Body)
				t.Fatalf("large task refused: %d %s", run.StatusCode, raw)
			}
			d := json.NewDecoder(run.Body)
			var visible, reasoning strings.Builder
			done, requests := false, 0
			for {
				var e Event
				if err := d.Decode(&e); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				switch e.Kind {
				case "model_request":
					requests++
					if e.Metrics.Context != 1048576 || e.Metrics.Output != 131072 {
						t.Fatal("metrics limits lost")
					}
				case "text":
					visible.WriteString(e.Text)
				case "reasoning":
					reasoning.WriteString(e.Text)
				case "done":
					done = true
				case "error", "incomplete":
					t.Fatalf("unexpected failure: %s", e.Text)
				}
			}
			wantCalls := 1
			if mode == "text" {
				wantCalls = 2
			}
			if !done || visible.String() != answer || reasoning.String() != trace || calls != wantCalls || requests != wantCalls {
				t.Fatalf("response mismatch: done=%v visible=%d trace=%d calls=%d", done, visible.Len(), reasoning.Len(), calls)
			}
			// Reload the actual atomic state file, not an in-memory assertion.
			restored := newApp()
			if err := restored.loadStore(dir); err != nil {
				t.Fatal(err)
			}
			if len(restored.history) != 2 || restored.history[0].Content != prompt || restored.history[1].Content != answer {
				t.Fatal("large model replay history not durable")
			}
			st := restored.publicLocked()
			if st.Config.Context != 1048576 || st.Config.Output != 131072 {
				t.Fatal("settings not durable")
			}
			visible.Reset()
			reasoning.Reset()
			foundPrompt := false
			for _, e := range st.Events {
				switch e.Kind {
				case "user":
					foundPrompt = e.Text == prompt
				case "text":
					visible.WriteString(e.Text)
				case "reasoning":
					reasoning.WriteString(e.Text)
				}
			}
			if !foundPrompt || visible.String() != answer || reasoning.String() != trace {
				t.Fatal("full display transcript not durable")
			}
			t.Logf("verified %s: prompt %d bytes, estimate %d / reserved-input target %d, answer %d bytes, reasoning %d bytes; %d actual mock requests; reload exact", mode, len(prompt), requestEstimate, newContextBudget(config).target(), len(answer), len(trace), calls)
		})
	}
}

func TestRunBodyBoundsAreScoped(t *testing.T) {
	calls := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.WriteHeader(500) }))
	defer p.Close()
	a := newApp()
	local := httptest.NewServer(a.handler())
	defer local.Close()
	c := Config{BaseURL: p.URL, Model: "fixture", Mode: "chat", Context: 1048576, Output: 131072}
	for _, item := range []struct {
		cfg        Config
		size, want int
	}{
		{c, 3 << 20, 400}, // fits transport, but not the reserved token budget.
		{Config{BaseURL: p.URL, Model: "fixture", Mode: "chat", Context: 8192, Output: 1024}, 2 << 20, 400},
		{c, maxRunBodyBytes + 1, 413},
	} {
		res := postLocal(t, local, a, "/api/run", RunInput{Config: item.cfg, Prompt: strings.Repeat("x", item.size)})
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != item.want {
			t.Fatalf("request size %d: HTTP %d, want %d", item.size, res.StatusCode, item.want)
		}
	}
	res := postLocal(t, local, a, "/api/profile/save", map[string]string{"name": strings.Repeat("x", 2<<20), "baseURL": p.URL})
	_ = res.Body.Close()
	if res.StatusCode != 400 || calls != 0 || a.busy || len(a.activeLocked().Events) != 0 || len(a.state.Profiles) != 0 {
		t.Fatal("oversized or unrelated API request was accepted/recorded")
	}
}

func TestLargeResponseGuardsNeverEmitOrExecuteOversizedContent(t *testing.T) {
	for _, kind := range []string{"small", "combined", "tool"} {
		t.Run(kind, func(t *testing.T) {
			out := 131072
			if kind == "small" {
				out = 1024
			}
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var response any
				switch kind {
				case "small":
					response = map[string]any{"content": strings.Repeat("a", 1<<20+1)}
				case "combined":
					response = map[string]any{"reasoning_content": strings.Repeat("r", 3<<20), "content": strings.Repeat("a", 2<<20)}
				case "tool":
					response = map[string]any{"tool_calls": []any{map[string]any{"id": "oversize", "function": map[string]any{"name": "write_file", "arguments": `{"path":"a.txt","text":"` + strings.Repeat("x", 200001) + `"}`}}}}
				}
				finish := "stop"
				if kind == "tool" {
					finish = "tool_calls"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": response, "finish_reason": finish}}})
			}))
			defer p.Close()
			count := 0
			reply, _, _, err := newApp().completion(context.Background(), Config{BaseURL: p.URL, Model: "fixture", Output: out, Mode: "native"}, []Message{{Role: "user", Content: "test"}}, func(e Event) {
				if e.Kind == "text" || e.Kind == "reasoning" {
					count += len(e.Text)
				}
			})
			if err == nil || count > responseBounds(out).combined || len(reply.ToolCalls) > 0 {
				t.Fatalf("unsafe response: err=%v emitted=%d calls=%d", err, count, len(reply.ToolCalls))
			}
		})
	}
	if _, ok, e := parseTextTool(`TOOL {"op":"write","path":"x","text":"` + strings.Repeat("x", 1<<20) + `"}`); !ok || e == nil {
		t.Fatal("text tool envelope widened")
	}
}

func TestLargeHistoryRetentionAndStreamCoalescing(t *testing.T) {
	var h []Message
	for i := 0; i < 300; i++ {
		h = append(h, Message{Role: "user", Content: fmt.Sprint(i)}, Message{Role: "assistant", Content: "ok"})
	}
	if got := trimOldTurns(h, 8192); len(got) != 240 {
		t.Fatalf("small replay changed: %d", len(got))
	}
	if got := trimOldTurns(h, 1048576); len(got) != len(h) {
		t.Fatal("large replay unnecessarily trimmed short turns")
	}
	big := strings.Repeat("x", 7<<20)
	old := []Message{{Role: "user", Content: big}, {Role: "assistant", Content: big}, {Role: "user", Content: "new"}, {Role: "assistant", Content: "new answer"}}
	if got := trimOldTurns(old, 1048576); len(got) != 2 || got[0].Content != "new" {
		t.Fatal("old replay not byte-bounded")
	}
	a := newApp()
	part := strings.Repeat("hello!", 128)
	a.record(Event{Kind: "text", Text: "prefix"})
	snapshot := a.activeLocked().Events[0].Text
	for i := 0; i < 3000; i++ {
		a.record(Event{Kind: "text", Text: part})
	}
	if snapshot != "prefix" || len(a.activeLocked().Events) != 1 || a.activeLocked().Events[0].Text != "prefix"+strings.Repeat(part, 3000) {
		t.Fatal("stream coalescing mutated past snapshot or lost bytes")
	}
}

func TestLargeContextNearBudgetBoundary(t *testing.T) {
	c := normalizeConfig(Config{Mode: "native", Context: 1048576, Output: 131072})
	target := newContextBudget(c).target()
	prefix := Message{Role: "system", Content: promptFor(c)}
	task := Message{Role: "user", Content: ""}
	// Find the largest ASCII payload accepted by the exact local preflight,
	// then check the adjacent rejected byte. This is an estimate, not a
	// claim that a vendor tokenizer would return the same token count.
	lo, hi := 0, 3*c.Context
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if promptFits(c, strings.Repeat("x", mid)) {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	task.Content = strings.Repeat("x", lo)
	if estimate([]Message{prefix, task}, c.Mode) != target || !promptFits(c, task.Content) || promptFits(c, task.Content+"x") {
		t.Fatal("reserved output boundary not exact")
	}
	t.Logf("accepted estimate boundary %d / %d, %d prompt bytes; next byte rejected, %d output + 128 reserved", target, target, lo, c.Output)
}

func TestLargeCompletionRemainsCancelable(t *testing.T) {
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"partial"}}]}`+"\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
			t.Error("large request cancellation did not reach provider")
		}
	}))
	defer p.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := newApp()
	reply, _, _, err := a.completion(ctx, Config{BaseURL: p.URL, Model: "fixture", Mode: "chat", Output: 131072}, []Message{{Role: "user", Content: "test"}}, func(e Event) {
		if e.Kind == "text" {
			cancel()
		}
	})
	if err == nil || reply.Content != "partial" || a.client.Timeout != providerTimeout {
		t.Fatal("large request did not cancel or shared deadline mutated")
	}
}
