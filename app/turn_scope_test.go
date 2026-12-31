package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExplicitReadOnlyTaskNeverRequestsApproval(t *testing.T) {
	for _, mode := range []string{"native", "text"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			_ = os.WriteFile(filepath.Join(root, "data.txt"), []byte("actual"), 0600)
			n, approvals := 0, 0
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n++
				var body map[string]json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&body)
				if mode == "native" && (strings.Contains(string(body["tools"]), `"name":"write_file"`) || strings.Contains(string(body["tools"]), `"name":"edit_file"`) || strings.Contains(string(body["tools"]), `"name":"run_program"`) || strings.Contains(string(body["tools"]), `"command"`)) {
					t.Error("forbidden tools exposed")
				}
				tool := func(id, args string) {
					if mode == "native" {
						contractTool(w, id, args)
						return
					}
					b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": "TOOL " + args}, "finish_reason": "stop"}}})
					sendSSE(w, string(b))
				}
				switch n {
				case 1:
					tool("read1", `{"op":"read","path":"data.txt"}`)
				case 2:
					tool("write1", `{"op":"write","path":"data.txt","text":"oops"}`)
				case 3:
					tool("run1", `{"op":"run","command":"echo nope"}`)
				case 4:
					sendSSE(w, `{"choices":[{"delta":{"content":"actual"},"finish_reason":"stop"}]}`)
				default:
					t.Error("unexpected requests")
					w.WriteHeader(500)
				}
			}))
			defer provider.Close()
			done := false
			a := newApp()
			c := testAgentConfig(provider.URL, root, mode)
			a.run(context.Background(), c, "帮我读取 data.txt，不改变文件，不执行终端", func(e Event) {
				if e.Kind == "approval" {
					approvals++
					a.mu.Lock()
					a.pending[e.ID] <- Decision{Allow: false}
					a.mu.Unlock()
				}
				done = done || e.Kind == "done"
				if e.Kind == "error" || e.Kind == "incomplete" {
					t.Error(e.Text)
				}
			})
			actual, _ := os.ReadFile(filepath.Join(root, "data.txt"))
			if !done || n != 4 || approvals != 0 || string(actual) != "actual" {
				t.Fatalf("scope failure %t %d %d %q", done, n, approvals, actual)
			}
		})
	}
	if s := userTurnScope("不要修改文件名，只修改文件内容"); s.noWrites {
		t.Fatal("file name restriction mistaken for no writes")
	}
	if s := userTurnScope("Edit a.txt; do not modify files other than a.txt"); s.noWrites {
		t.Fatal("explicit target exception lost")
	}
	if s := userTurnScope("Create summary.json, do not run shell commands"); s.noWrites || !s.noCommands {
		t.Fatal("scope too broad")
	}
	if s := userTurnScope("Run git hash-object, do not modify files"); !s.noWrites || s.noCommands {
		t.Fatal("scope disabled requested terminal")
	}
}
