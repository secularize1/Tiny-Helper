package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStopDuringApprovalIsOneCancellationNotDenial(t *testing.T) {
	for _, tc := range []string{"native-program-stop", "native-shell-denied", "text-write-stop"} {
		t.Run(tc, func(t *testing.T) {
			root := t.TempDir()
			mode := "native"
			name := "workspace"
			arg := `{"op":"run","command":"echo never > never.txt"}`
			if tc == "native-program-stop" {
				name = "run_program"
				program, argv := "sh", []string{"-c", "echo never > never.txt"}
				if runtime.GOOS == "windows" {
					program, argv = "cmd.exe", []string{"/c", "echo never > never.txt"}
				}
				raw, _ := json.Marshal(map[string]any{"program": program, "args": argv})
				arg = string(raw)
			}
			if tc == "text-write-stop" {
				mode = "text"
				arg = `{"op":"write","path":"never.txt","text":"never"}`
			}
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) == 1 {
					if mode == "text" {
						chunk, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": "TOOL " + arg}, "finish_reason": "stop"}}})
						sendSSE(w, string(chunk))
					} else {
						contractTool(w, "pending", arg, name)
					}
					return
				}
				sendSSE(w, `{"choices":[{"delta":{"content":"Acknowledged."},"finish_reason":"stop"}]}`)
			}))
			defer provider.Close()
			a := newApp()
			if e := a.loadStore(filepath.Join(root, "app-data")); e != nil {
				t.Fatal(e)
			}
			local := httptest.NewServer(a.handler())
			defer local.Close()
			cfg := testAgentConfig(provider.URL, root, mode)
			cfg.AllowEdits = false
			body, _ := json.Marshal(RunInput{Config: cfg, Prompt: "Execute local task.", RequestID: "fixture-stopped"})
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, local.URL+"/api/run", bytes.NewReader(body))
			req.Header.Set("X-Tiny-Token", a.token)
			res, e := http.DefaultClient.Do(req)
			if e != nil {
				t.Fatal(e)
			}
			defer res.Body.Close()
			if res.StatusCode != 200 {
				t.Fatal(res.Status)
			}
			scan := bufio.NewScanner(res.Body)
			liveStops, approvals := 0, 0
			denied := tc == "native-shell-denied"
			for scan.Scan() {
				var event Event
				if e = json.Unmarshal(scan.Bytes(), &event); e != nil {
					t.Fatal(e)
				}
				if event.Text == "已停止" {
					liveStops++
					if event.Kind != "notice" {
						t.Fatal("stop rendered as error")
					}
				}
				if event.Kind == "approval" {
					approvals++
					var response *http.Response
					if denied {
						response = postLocal(t, local, a, "/api/approve", map[string]any{"id": event.ID, "allow": false})
					} else {
						response = postLocal(t, local, a, "/api/stop", map[string]string{"requestID": "fixture-stopped"})
					}
					if response.StatusCode != 200 {
						t.Fatal(response.Status)
					}
					response.Body.Close()
				}
			}
			if e = scan.Err(); e != nil {
				t.Fatal(e)
			}
			if approvals != 1 {
				t.Fatalf("approval count %d", approvals)
			}
			if _, e = os.Stat(filepath.Join(root, "never.txt")); !os.IsNotExist(e) {
				t.Fatal("unapproved tool executed")
			}
			a.mu.Lock()
			events := append([]Event(nil), a.activeLocked().Events...)
			storePath := a.storePath
			a.mu.Unlock()
			stops, cancelled, rejected := 0, 0, 0
			for _, event := range events {
				if event.Text == "已停止" {
					stops++
					if event.Kind != "notice" {
						t.Fatal("stored stop classified as error")
					}
				}
				if event.Kind == "tool_result" {
					if event.Text == "ERROR: cancelled before approval" {
						cancelled++
					}
					if strings.HasPrefix(event.Text, "DENIED:") {
						rejected++
					}
				}
			}
			if denied {
				if stops != 0 || liveStops != 0 || cancelled != 0 || rejected != 1 || calls.Load() != 2 {
					t.Fatalf("explicit denial changed: stops=%d live=%d cancel=%d deny=%d calls=%d", stops, liveStops, cancelled, rejected, calls.Load())
				}
			} else {
				if stops != 1 || liveStops != 1 || cancelled != 1 || rejected != 0 || calls.Load() != 1 {
					t.Fatalf("stop misclassified or extra call: stops=%d live=%d cancel=%d deny=%d calls=%d", stops, liveStops, cancelled, rejected, calls.Load())
				}
				raw, _ := os.ReadFile(storePath)
				var persisted DiskState
				if e = json.Unmarshal(raw, &persisted); e != nil {
					t.Fatal(e)
				}
				n := 0
				for _, chat := range persisted.Chats {
					for _, event := range chat.Events {
						if event.Text == "已停止" {
							n++
							if event.Kind != "notice" {
								t.Fatal("disk stop kind")
							}
						}
					}
				}
				if n != 1 {
					t.Fatalf("persisted stop entries=%d", n)
				}
			}
		})
	}
}
