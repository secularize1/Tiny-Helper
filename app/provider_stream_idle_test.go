package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func sendIdleFixture(w http.ResponseWriter, protocol string, ended bool) {
	switch protocol {
	case protocolChat:
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		if ended {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		} else {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"tool_idle\",\"type\":\"function\",\"function\":{\"name\":\"write_file\",\"arguments\":\"{\\\"path\\\":\\\"a.txt\\\",\\\"text\\\":\\\"never\\\"}\"}}]}}]}\n\n")
		}
		w.(http.Flusher).Flush()
	case protocolResponses:
		if ended {
			responseFixtureTextSSE(w, "idle", "partial")
			return
		}
		responseFixtureSSE(w, map[string]any{"type": "response.created", "response": map[string]any{"id": "idle", "status": "in_progress"}}, map[string]any{"type": "response.output_item.added", "output_index": 0, "item": map[string]any{"type": "message", "id": "m_idle", "role": "assistant", "status": "in_progress", "content": []any{}}}, map[string]any{"type": "response.content_part.added", "output_index": 0, "item_id": "m_idle", "content_index": 0, "part": map[string]any{"type": "output_text", "text": ""}}, map[string]any{"type": "response.output_text.delta", "output_index": 0, "item_id": "m_idle", "content_index": 0, "delta": "partial"}, map[string]any{"type": "response.output_item.added", "output_index": 1, "item": responseFixtureFunction("f_idle", "c_idle", "")}, map[string]any{"type": "response.function_call_arguments.delta", "output_index": 1, "item_id": "f_idle", "delta": `{"op":"write","path":"a.txt","text":"never"}`})
	case protocolAnthropic:
		anthropicSend(w, anthropicTestStart, anthropicTestTextStart, strings.ReplaceAll(anthropicTestTextDelta, "hello", "partial"), anthropicTestBlockStop)
		if ended {
			anthropicSend(w, anthropicTestEnd, anthropicTestStop)
		} else {
			anthropicSend(w, strings.Replace(anthropicTestToolStart, `"index":0`, `"index":1`, 1), strings.Replace(anthropicTestToolDelta, `"index":0`, `"index":1`, 1), strings.Replace(anthropicTestBlockStop, `"index":0`, `"index":1`, 1))
		}
	}
}

func TestProviderStreamIdleActualLocalRun(t *testing.T) {
	for _, protocol := range []string{protocolChat, protocolResponses, protocolAnthropic} {
		t.Run(protocol, func(t *testing.T) {
			var calls atomic.Int32
			done := make(chan struct{})
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 1 {
					sendIdleFixture(w, protocol, true)
					return
				}
				sendIdleFixture(w, protocol, false)
				defer close(done)
				select {
				case <-r.Context().Done():
				case <-time.After(1500 * time.Millisecond):
				}
			}))
			defer up.Close()
			a := newApp()
			a.streamIdleTimeout = 200 * time.Millisecond
			workspace := t.TempDir()
			if err := a.loadStore(filepath.Join(t.TempDir(), "data")); err != nil {
				t.Fatal(err)
			}
			local := httptest.NewServer(a.handler())
			defer local.Close()
			cfg := testAgentConfig(up.URL, workspace, "native")
			cfg.Protocol = protocol
			cfg.Context = 1048576
			cfg.Output = 131072
			start := time.Now()
			events := ceilingEvents(t, a, local, cfg, "Create a.txt in workspace if fully requested.")
			elapsed := time.Since(start)
			var partial, errText string
			for _, e := range events {
				switch e.Kind {
				case "text":
					partial += e.Text
				case "error":
					errText += e.Text
				case "file_change", "tool", "approval":
					t.Fatalf("incomplete tool executed: %+v", e)
				}
				if e.Text == "已停止" {
					t.Fatal("stalled connection misclassified as user stop")
				}
			}
			t.Logf("actual /api/run elapsed %v, visible=%q, error=%q, requests=%d", elapsed, partial, errText, calls.Load())
			if partial != "partial" || !strings.Contains(errText, "无数据") || calls.Load() != 1 || elapsed > time.Second {
				t.Fatal("stalled stream did not fail promptly or preserve partial output")
			}
			if _, err := os.Stat(filepath.Join(workspace, "a.txt")); !os.IsNotExist(err) {
				t.Fatal("file created despite missing terminal")
			}
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("upstream not released")
			}
			second := ceilingEvents(t, a, local, cfg, "Continue with plain answer only.")
			var text string
			for _, e := range second {
				if e.Kind == "error" {
					t.Fatal(e.Text)
				}
				if e.Kind == "text" {
					text += e.Text
				}
			}
			if text != "partial" || calls.Load() != 2 {
				t.Fatalf("following task failed: %q calls %d", text, calls.Load())
			}
		})
	}
}

func TestProviderStreamSlowOrCancelled(t *testing.T) {
	for _, protocol := range []string{protocolChat, protocolResponses, protocolAnthropic} {
		for _, cancelled := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/stop=%t", protocol, cancelled), func(t *testing.T) {
				done := make(chan struct{})
				started := make(chan struct{})
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					defer close(done)
					close(started)
					w.Header().Set("Content-Type", "text/event-stream")
					fmt.Fprint(w, ": heartbeat\n\n")
					w.(http.Flusher).Flush()
					for i := 0; i < 10; i++ {
						select {
						case <-r.Context().Done():
							return
						case <-time.After(80 * time.Millisecond):
						}
						fmt.Fprint(w, ": heartbeat\n\n")
						w.(http.Flusher).Flush()
					}
					sendIdleFixture(w, protocol, true)
				}))
				defer up.Close()
				a := newApp()
				a.streamIdleTimeout = 250 * time.Millisecond
				local := httptest.NewServer(a.handler())
				defer local.Close()
				cfg := testAgentConfig(up.URL, t.TempDir(), "chat")
				cfg.Protocol = protocol
				b, _ := json.Marshal(RunInput{Config: cfg, Prompt: "An ordinary reply", RequestID: "slow-fixture"})
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				req, _ := http.NewRequestWithContext(ctx, "POST", local.URL+"/api/run", bytes.NewReader(b))
				req.Header.Set("X-Tiny-Token", a.token)
				resp, e := http.DefaultClient.Do(req)
				if e != nil {
					t.Fatal(e)
				}
				defer resp.Body.Close()
				if resp.StatusCode != 200 {
					t.Fatal(resp.Status)
				}
				decoder := json.NewDecoder(resp.Body)
				stopped, failed, content := 0, 0, ""
				sentStop := false
				start := time.Now()
				for {
					var e Event
					if decoder.Decode(&e) != nil {
						break
					}
					if cancelled && !sentStop && e.Kind == "model_request" {
						sentStop = true
						select {
						case <-started:
						case <-time.After(time.Second):
							t.Fatal("provider not started")
						}
						stop := postLocal(t, local, a, "/api/stop", map[string]string{"requestID": "slow-fixture"})
						if stop.StatusCode != 200 {
							t.Fatal(stop.Status)
						}
						stop.Body.Close()
					}
					if e.Kind == "error" {
						failed++
					}
					if e.Kind == "notice" && e.Text == "已停止" {
						stopped++
					}
					if e.Kind == "text" {
						content += e.Text
					}
				}
				if cancelled {
					if !sentStop || stopped != 1 || failed != 0 || content != "" {
						t.Fatalf("stop=%d failed=%d text=%q", stopped, failed, content)
					}
				} else if stopped != 0 || failed != 0 || content != "partial" || time.Since(start) < 500*time.Millisecond {
					t.Fatalf("slow heartbeat stream failed: stop=%d failed=%d text=%q", stopped, failed, content)
				}
				select {
				case <-done:
				case <-time.After(time.Second):
					t.Fatal("upstream not released")
				}
			})
		}
	}
}

func TestProviderResponsesBoundedTerminalTail(t *testing.T) {
	for _, tc := range []string{"clean-open", "heartbeats", "partial-frame", "extra-error", "cancel"} {
		t.Run(tc, func(t *testing.T) {
			var calls atomic.Int32
			terminalSent := make(chan struct{})
			providerClosed := make(chan struct{})
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) > 1 {
					responseFixtureTextSSE(w, "r2", "verified final")
					return
				}
				defer close(providerClosed)
				f := responseFixtureFunction("call_item", "call_id", `{"path":"a.txt","text":"exactly once"}`)
				f["name"] = "write_file"
				responseFixtureSSE(w)
				responseFixtureEnd(w, "r1", "completed", f)
				close(terminalSent)
				switch tc {
				case "partial-frame":
					fmt.Fprint(w, "event: response.completed\ndata: {\"type\":")
					w.(http.Flusher).Flush()
				case "extra-error":
					responseFixtureEvent(w, map[string]any{"type": "error", "message": "conflicting terminal tail"})
				}
				stop := time.NewTimer(4 * time.Second)
				defer stop.Stop()
				tick := time.NewTicker(100 * time.Millisecond)
				defer tick.Stop()
				for {
					select {
					case <-r.Context().Done():
						return
					case <-stop.C:
						return
					case <-tick.C:
						if tc == "heartbeats" {
							fmt.Fprint(w, ": still open\n\n")
							w.(http.Flusher).Flush()
						}
					}
				}
			}))
			defer up.Close()
			a := newApp()
			a.streamIdleTimeout = 200 * time.Millisecond
			workspace := t.TempDir()
			local := httptest.NewServer(a.handler())
			defer local.Close()
			cfg := testAgentConfig(up.URL, workspace, "native")
			cfg.Protocol = protocolResponses
			cfg.AllowEdits = true
			b, _ := json.Marshal(RunInput{Config: cfg, Prompt: "Create a.txt in workspace", RequestID: "tail-fixture"})
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "POST", local.URL+"/api/run", bytes.NewReader(b))
			req.Header.Set("X-Tiny-Token", a.token)
			start := time.Now()
			res, e := http.DefaultClient.Do(req)
			if e != nil {
				t.Fatal(e)
			}
			defer res.Body.Close()
			if res.StatusCode != 200 {
				t.Fatal(res.Status)
			}
			decoder := json.NewDecoder(res.Body)
			stopped, failed, changes := 0, 0, 0
			sentStop := false
			for {
				var event Event
				if e = decoder.Decode(&event); e != nil {
					break
				}
				if tc == "cancel" && !sentStop && event.Kind == "model_request" {
					sentStop = true
					select {
					case <-terminalSent:
					case <-time.After(time.Second):
						t.Fatal("terminal not sent")
					}
					stop := postLocal(t, local, a, "/api/stop", map[string]string{"requestID": "tail-fixture"})
					if stop.StatusCode != 200 {
						t.Fatal(stop.Status)
					}
					stop.Body.Close()
				}
				if event.Kind == "error" {
					failed++
				}
				if event.Text == "已停止" && event.Kind == "notice" {
					stopped++
				}
				if event.Kind == "file_change" {
					changes++
				}
			}
			elapsed := time.Since(start)
			t.Logf("actual /api/run terminal tail %s: %v, calls=%d, changes=%d errors=%d stops=%d", tc, elapsed, calls.Load(), changes, failed, stopped)
			if elapsed > 3500*time.Millisecond {
				t.Fatal("terminal still waited for gateway closure")
			}
			switch tc {
			case "clean-open", "heartbeats":
				raw, e := os.ReadFile(filepath.Join(workspace, "a.txt"))
				if e != nil || string(raw) != "exactly once" || changes != 1 || failed != 0 || stopped != 0 || calls.Load() != 2 {
					t.Fatalf("complete terminal did not execute exactly once: %q %v", raw, e)
				}
			case "cancel":
				if changes != 0 || failed != 0 || stopped != 1 || calls.Load() != 1 {
					t.Fatal("cancel misclassified or tool executed")
				}
			default:
				if changes != 0 || failed != 1 || stopped != 0 || calls.Load() != 1 {
					t.Fatal("malformed/error tail accepted")
				}
			}
			if tc != "clean-open" && tc != "heartbeats" {
				if _, e := os.Stat(filepath.Join(workspace, "a.txt")); !os.IsNotExist(e) {
					t.Fatal("unexpected file created")
				}
			}
			select {
			case <-providerClosed:
			case <-time.After(time.Second):
				t.Fatal("provider connection not released")
			}
		})
	}
}
