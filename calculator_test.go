package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExactCalculatorArithmeticAndBounds(t *testing.T) {
	for expr, want := range map[string]string{
		"3*13+2*13+1*13+10":  "88",
		"2*8+3*13+6*8":       "103",
		"5*10+6*13+2*10+6*8": "196",
		"88+103+196":         "387",
		"0.1+0.2":            "0.3",
		"-(1/8)":             "-0.125",
		"1/3":                "1/3",
		"1/(2+3)":            "0.2",
	} {
		v, e := exactExpression(expr)
		if e != nil {
			t.Fatalf("%s: %v", expr, e)
		}
		if got := exactResult(v); got != want {
			t.Fatalf("%s = %s, want %s", expr, got, want)
		}
	}
	for _, expr := range []string{"1/0", "readFile(\"/tmp/a\")", "x+1", "1<<3", "func() int{return 4}()", "1; 2", "1e10000", "1**2", "0xAA", strings.Repeat("9", 65), strings.Repeat("(", 300) + "1" + strings.Repeat(")", 300)} {
		if _, e := exactExpression(expr); e == nil {
			t.Fatalf("accepted non-bounded arithmetic %q", expr)
		}
	}
	if !strings.HasPrefix(calculateExpressions([]string{"1+2", "1/0"}), "ERROR: expression 2") {
		t.Fatal("partial invalid batch accepted")
	}
}
func TestConditionalCalculatorToolsAndNoCommands(t *testing.T) {
	base := string(userTurnScope("读取 note.txt").schema())
	if base != string(toolSchema) {
		t.Fatal("non-arithmetic task gained tools")
	}
	scope := userTurnScope("读取 sales.csv，计算总金额。只分析，不修改文件，不执行终端。")
	if !scope.calculator || !scope.noWrites || !scope.noCommands || !strings.Contains(string(scope.schema()), `"name":"calculate"`) || strings.Contains(string(scope.schema()), `"name":"run_program"`) {
		t.Fatal("conditional schema wrong")
	}
	if scope.block(ToolArgs{Op: "calc"}) != "" || scope.block(ToolArgs{Op: "run"}) == "" || scope.block(ToolArgs{Op: "write"}) == "" {
		t.Fatal("calculator changed file/terminal permission")
	}
	if userTurnScope("计算总金额，不使用计算器").calculator {
		t.Fatal("user calculator refusal ignored")
	}
	if userTurnScope("读取 note.txt").block(ToolArgs{Op: "calc"}) == "" {
		t.Fatal("unsolicited calculator accepted")
	}
	for _, raw := range []string{`{"expressions":[1]}`, `{"expressions":["1+2"],"command":"whoami"}`, `{"expressions":["1+2"],"path":"a"}`, `{"expressions":["1"],"expressions":["2"]}`, `{"expressions":[]}`} {
		if _, e := decodeNativeCall(Call{Function: Function{Name: "calculate", Arguments: raw}}); e == nil {
			t.Fatalf("malformed calculator call accepted %s", raw)
		}
	}
}
func TestCalculateActualToolNativeAndText(t *testing.T) {
	for _, mode := range []string{"native", "text"} {
		t.Run(mode, func(t *testing.T) {
			root := t.TempDir()
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				bytes, _ := io.ReadAll(r.Body)
				body := string(bytes)
				if strings.Contains(body, "OK: exact arithmetic") {
					if !strings.Contains(body, "387") {
						t.Error("real result omitted")
					}
					sendSSE(w, `{"choices":[{"delta":{"content":"总金额 387"},"finish_reason":"stop"}]}`)
					return
				}
				if mode == "native" {
					sendSSE(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c","type":"function","function":{"name":"calculate","arguments":"{\"expressions\":[\"88+103+196\"]}"}}]},"finish_reason":"tool_calls"}]}`)
				} else {
					sendSSE(w, `{"choices":[{"delta":{"content":"TOOL {\"op\":\"calc\",\"expressions\":[\"88+103+196\"]}"},"finish_reason":"stop"}]}`)
				}
			}))
			defer p.Close()
			_ = os.WriteFile(filepath.Join(root, "prices.csv"), []byte("88,103,196"), 0600)
			var got, done bool
			a := newApp()
			a.run(context.Background(), testAgentConfig(p.URL, root, mode), "分析 prices.csv，计算总金额，不修改文件，不执行终端。", func(e Event) {
				if e.Kind == "approval" {
					t.Fatal("pure calculation requested approval")
				}
				if e.Kind == "tool_result" && e.Op == "calc" && strings.Contains(e.Text, "387") {
					got = true
				}
				if e.Kind == "done" {
					done = true
				}
			})
			actual, _ := os.ReadFile(filepath.Join(root, "prices.csv"))
			if !got || !done || string(actual) != "88,103,196" {
				t.Fatal("actual calculation not returned or file changed")
			}
		})
	}
}
