package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProviderReasoningStreamsSeparately(t *testing.T) {
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sendSSE(w,
			`{"choices":[{"delta":{"reasoning_content":"Reason A"},"finish_reason":null}]}`,
			`{"choices":[{"delta":{"reasoning_content":" and B"},"finish_reason":null}]}`,
			`{"choices":[{"delta":{"content":"Final answer"},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":40,"completion_tokens":20,"total_tokens":60}}`)
	}))
	defer p.Close()
	a := newApp()
	c := Config{BaseURL: p.URL, Model: "m", Mode: "chat", Reasoning: "high", Output: 128}
	var reasoning, answer strings.Builder
	ended := false
	m, u, _, e := a.completion(context.Background(), c, []Message{{Role: "user", Content: "x"}}, func(ev Event) {
		if ev.Kind == "reasoning" {
			reasoning.WriteString(ev.Text)
		}
		if ev.Kind == "text" {
			answer.WriteString(ev.Text)
		}
		if ev.Kind == "reasoning_end" {
			ended = true
		}
	}, false)
	if e != nil || !ended || reasoning.String() != "Reason A and B" || answer.String() != "Final answer" || m.Content != "Final answer" || u.Completion != 20 {
		t.Fatalf("%v %v %q %q %+v", e, ended, reasoning.String(), answer.String(), m)
	}
}
func TestReasoningNonStreamAndAlias(t *testing.T) {
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","reasoning":"provider text","content":"Answer"},"finish_reason":"stop"}]}`))
	}))
	defer p.Close()
	a := newApp()
	c := Config{BaseURL: p.URL, Model: "m", Mode: "chat", Output: 128}
	var reasoning string
	m, _, _, e := a.completion(context.Background(), c, []Message{{Role: "user", Content: "x"}}, func(ev Event) {
		if ev.Kind == "reasoning" {
			reasoning += ev.Text
		}
	}, false)
	if e != nil || reasoning != "provider text" || m.Content != "Answer" {
		t.Fatalf("%v %q %+v", e, reasoning, m)
	}
}
func TestSplitLiteralThinkTags(t *testing.T) {
	for _, tc := range []struct {
		input           []string
		thought, answer string
	}{
		{[]string{"<thi", "nk>first", " sec</th", "ink>Answer"}, "first sec", "Answer"},
		{[]string{"  <think>", "thought</think>", "Answer"}, "thought", "Answer"},
		{[]string{"Text containing <think> literal"}, "", "Text containing <think> literal"},
		{[]string{"<think>partial"}, "partial", ""},
		{[]string{"<thi"}, "", "<thi"},
	} {
		var s thinkSplitter
		var thought, answer strings.Builder
		for _, part := range tc.input {
			s.feed(part, false, func(x string) { thought.WriteString(x) }, func(x string) { answer.WriteString(x) })
		}
		s.flush(func(x string) { thought.WriteString(x) }, func(x string) { answer.WriteString(x) })
		if thought.String() != tc.thought || answer.String() != tc.answer {
			t.Fatalf("%q got %q/%q", tc.input, thought.String(), answer.String())
		}
	}
}
func TestOnlyReasoningExhausted(t *testing.T) {
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sendSSE(w, `{"choices":[{"delta":{"reasoning_content":"Only thought"},"finish_reason":"length"}]}`)
	}))
	defer p.Close()
	a := newApp()
	c := Config{BaseURL: p.URL, Model: "m", Mode: "chat", Output: 128}
	_, _, _, e := a.completion(context.Background(), c, []Message{{Role: "user", Content: "x"}}, func(ev Event) {}, false)
	if e == nil || !strings.Contains(e.Error(), "输出预算") {
		t.Fatal(e)
	}
}
