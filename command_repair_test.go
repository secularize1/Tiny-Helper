package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
)

func TestMalformedCommandCanRepairWithApproval(t *testing.T) {
	for _, mode := range []string{"native", "text"} {
		t.Run(mode, func(t *testing.T) {
			n, approvals := 0, 0
			cmd := "printf '42'"
			if runtime.GOOS == "windows" {
				cmd = "Write-Output 42"
			}
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n++
				var body map[string]json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&body)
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
					tool("bad", `{"op":"run","path":"script.py"}`)
				case 2:
					if !strings.Contains(string(body["messages"]), "nothing ran") {
						t.Error("no concrete invocation guidance")
					}
					sendSSE(w, `{"choices":[{"delta":{"content":"Please run it yourself."},"finish_reason":"stop"}]}`)
				case 3:
					raw, _ := json.Marshal(map[string]string{"op": "run", "command": cmd})
					tool("fixed", string(raw))
				case 4:
					if !strings.Contains(string(body["messages"]), "Exit 0") {
						t.Error("actual stdout absent")
					}
					sendSSE(w, `{"choices":[{"delta":{"content":"42"},"finish_reason":"stop"}]}`)
				default:
					t.Error("unbounded correction")
					w.WriteHeader(500)
				}
			}))
			defer p.Close()
			a := newApp()
			c := testAgentConfig(p.URL, t.TempDir(), mode)
			done := false
			a.run(context.Background(), c, "请运行终端命令并告诉我实际结果", func(e Event) {
				if e.Kind == "approval" {
					approvals++
					if e.Text != cmd {
						t.Errorf("incorrect approval: %s", e.Text)
					}
					a.mu.Lock()
					a.pending[e.ID] <- Decision{Allow: true}
					a.mu.Unlock()
				}
				done = done || e.Kind == "done"
				if e.Kind == "error" || e.Kind == "incomplete" {
					t.Error(e.Text)
				}
			})
			if !done || approvals != 1 || n != 4 {
				t.Fatalf("result %t %d %d", done, approvals, n)
			}
		})
	}
}

func TestDuplicatePythonArgvIsRejectedBeforeApproval(t *testing.T) {
	a, err := decodeNativeCall(Call{Function: Function{Name: "run_program", Arguments: `{"program":"python3","args":["python3","rectangle.py"]}`}})
	if err == nil || a.Op != "run" || !strings.Contains(err.Error(), `["rectangle.py"]`) {
		t.Fatalf("duplicate argv accepted: %+v %v", a, err)
	}
	if err := validateProgramArgs(ToolArgs{Program: "python3", Args: []string{"rectangle.py"}}); err != nil {
		t.Fatal(err)
	}
	if err := validateProgramArgs(ToolArgs{Program: "python3", Args: []string{"-c", "print(42)"}}); err != nil {
		t.Fatal(err)
	}
}
