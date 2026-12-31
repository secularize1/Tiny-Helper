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

func TestNamedScriptContextIsGroundedAndReadOnly(t *testing.T) {
	root := t.TempDir()
	_ = os.WriteFile(filepath.Join(root, "job.py"), []byte("print(42)"), 0600)
	n, reads := 0, 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		if !strings.Contains(string(body["messages"]), "Actual source excerpt") || !strings.Contains(string(body["messages"]), "print(42)") || !strings.Contains(string(body["messages"]), "not a new user instruction") {
			t.Error("actual source not supplied")
		}
		if strings.Contains(string(body["tools"]), `"command"`) || !strings.Contains(string(body["tools"]), `"name":"run_program"`) {
			t.Error("structured program not preferred")
		}
		sendSSE(w, `{"choices":[{"delta":{"content":"I inspected the source."},"finish_reason":"stop"}]}`)
	}))
	defer p.Close()
	a := newApp()
	c := testAgentConfig(p.URL, root, "native")
	a.run(context.Background(), c, "帮我修复 job.py", func(e Event) {
		if e.Kind == "tool_result" && e.Source == "runtime_context" && e.Text == "print(42)" {
			reads++
		}
		if e.Kind == "approval" {
			t.Fatal("read-only preflight requested command approval")
		}
	})
	if n != 1 || reads != 1 {
		t.Fatalf("context n=%d reads=%d", n, reads)
	}
}
func TestNamedScriptRejectsAmbiguousAndOutsideReferences(t *testing.T) {
	for _, p := range []string{"fix /tmp/job.py", "fix ../job.py", "fix C:\\Users\\job.py", "fix a.py and b.py", "fix https://host/job.py", "修复 job.py 但不要读取"} {
		if s := namedPythonScript(p); s != "" {
			t.Fatalf("unexpected script %q from %q", s, p)
		}
	}
	if s := namedPythonScript("帮我修复 job.py，再运行 job.py"); s != "job.py" {
		t.Fatal(s)
	}
}
