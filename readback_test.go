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

func TestRequiredReadbackAfterMutation(t *testing.T) {
	for _, mode := range []string{"native", "text"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			n := 0
			done := false
			runtimeReads := 0
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n++
				var body map[string]json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&body)
				switch n {
				case 1:
					args := `{"op":"write","path":"record.txt","text":"actual"}`
					if mode == "native" {
						contractTool(w, "write1", args)
					} else {
						b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"delta": map[string]string{"content": "TOOL " + args}, "finish_reason": "stop"}}})
						sendSSE(w, string(b))
					}
				case 2:
					sendSSE(w, `{"choices":[{"delta":{"content":"Written."},"finish_reason":"stop"}]}`)
				case 3:
					if !strings.Contains(string(body["messages"]), "TINY HELPER RUNTIME VERIFICATION") || !strings.Contains(string(body["messages"]), "Actual read result") || !strings.Contains(string(body["messages"]), "actual") {
						t.Error("actual runtime data missing")
					}
					sendSSE(w, `{"choices":[{"delta":{"content":"Actual content: actual"},"finish_reason":"stop"}]}`)
				default:
					t.Error("unbounded correction")
					w.WriteHeader(500)
				}
			}))
			defer p.Close()
			newApp().run(context.Background(), testAgentConfig(p.URL, root, mode), "请创建 record.txt，写完重新读取确认", func(e Event) {
				done = done || e.Kind == "done"
				if e.Kind == "tool_result" && e.Op == "read" && e.Source == "runtime" && e.Text == "actual" {
					runtimeReads++
				}
				if e.Kind == "error" || e.Kind == "incomplete" {
					t.Error(e.Text)
				}
			})
			b, _ := os.ReadFile(filepath.Join(root, "record.txt"))
			if string(b) != "actual" || !done || runtimeReads != 1 || n != 3 {
				t.Fatalf("result %d %t %d %q", n, done, runtimeReads, b)
			}
		})
	}
}

func TestRuntimeReadbackDoesNotExpandScope(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "included.txt"), []byte("actual"), 0600)
	_ = os.WriteFile(filepath.Join(root, "other.txt"), []byte("do not read"), 0600)
	w, err := newWorkspace(root, 2000, 10)
	if err != nil {
		t.Fatal(err)
	}
	var v readbackEvidence
	v.record(ToolArgs{Op: "write", Path: "included.txt"}, "OK: updated")
	results := v.verify(context.Background(), w, func(e Event) {
		if e.Path != "included.txt" || e.Source != "runtime" {
			t.Fatal("scope expanded")
		}
	})
	if len(results) != 1 || !strings.Contains(results[0].Content, "actual") || strings.Contains(results[0].Content, "do not read") || len(v.pending) != 0 {
		t.Fatalf("bad verification %+v", results)
	}
}
func TestReadbackRequiresExplicitInstructionAndSuccessfulRead(t *testing.T) {
	if requestedReadback("创建文件即可，无需读回") || requestedReadback("创建文件，不要读回") || requestedReadback("Create file, do not reread") || requestedReadback("Create file and report success") {
		t.Fatal("unrequested reread")
	}
	if !requestedReadback("写完重新读取文件") || !requestedReadback("Read the file again to verify") {
		t.Fatal("missed request")
	}
	var v readbackEvidence
	v.record(ToolArgs{Op: "write", Path: "a.txt"}, "OK: updated")
	v.record(ToolArgs{Op: "read", Path: "a.txt"}, "ERROR: missing")
	if len(v.pending) != 1 {
		t.Fatal("failed read cleared verification")
	}
	v.record(ToolArgs{Op: "read", Path: "./a.txt"}, "actual")
	if len(v.pending) != 0 {
		t.Fatal("actual read didn't clear")
	}
	v.record(ToolArgs{Op: "edit", Path: "a.txt"}, "OK: updated")
	if len(v.pending) != 1 {
		t.Fatal("subsequent mutation needs fresh read")
	}
}
