package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestUsageCachePresenceAndRoundTrip(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		want   string
		absent string
	}{
		{`{"prompt_tokens":100,"completion_tokens":0,"total_tokens":100,"prompt_tokens_details":{"cached_tokens":0}}`, `"cached_tokens":0`, ""},
		{`{"prompt_tokens":100,"completion_tokens":4,"prompt_cache_hit_tokens":88}`, `"cached_tokens":88`, `"total_tokens"`},
		{`{"prompt_tokens":100,"completion_tokens":4,"prompt_tokens_details":{"cached_tokens":101}}`, `"prompt_tokens":100`, `"cached_tokens"`},
		{`{"total_tokens":17,"prompt_tokens_details":{"cached_tokens":"n/a"}}`, `"total_tokens":17`, `"prompt_tokens"`},
	} {
		var u Usage
		if err := json.Unmarshal([]byte(tc.raw), &u); err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(u)
		if err != nil || !strings.Contains(string(b), tc.want) || (tc.absent != "" && strings.Contains(string(b), tc.absent)) {
			t.Fatalf("%s -> %s %v", tc.raw, b, err)
		}
		var restored Usage
		if err = json.Unmarshal(b, &restored); err != nil {
			t.Fatal(err)
		}
		b2, _ := json.Marshal(restored)
		if string(b) != string(b2) {
			t.Fatalf("round trip %s -> %s", b, b2)
		}
	}
}
func TestActualRequestMetricEvents(t *testing.T) {
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(12 * time.Millisecond)
		sendSSE(w, `{"choices":[{"delta":{"content":"answer"},"finish_reason":"stop"}]}`, `{"choices":[],"usage":{"prompt_tokens":100,"completion_tokens":6,"prompt_tokens_details":{"cached_tokens":70}}}`)
	}))
	defer p.Close()
	var events []Event
	_, _, _, err := newApp().completion(context.Background(), Config{BaseURL: p.URL, Model: "fixture", Mode: "chat", Context: 8192, Output: 512}, []Message{{Role: "user", Content: "hello"}}, func(e Event) { events = append(events, e) })
	if err != nil {
		t.Fatal(err)
	}
	if events[0].Kind != "model_request" || events[0].Estimate <= 0 || events[0].Metrics.Context != 8192 || events[0].Metrics.Output != 512 {
		t.Fatalf("request metric missing %+v", events[0])
	}
	last := events[len(events)-1]
	if last.Kind != "usage" || last.Usage.Cached == nil || *last.Usage.Cached != 70 || last.Metrics == nil || last.Metrics.ElapsedMS < 10 || last.Metrics.FirstMS == nil || *last.Metrics.FirstMS > last.Metrics.ElapsedMS {
		t.Fatalf("actual result metric missing %+v", last)
	}
}
func TestMissingUsageNotFabricated(t *testing.T) {
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sendSSE(w, `{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer p.Close()
	var last Event
	_, _, _, err := newApp().completion(context.Background(), Config{BaseURL: p.URL, Model: "fixture", Mode: "chat", Context: 8192, Output: 512}, []Message{{Role: "user", Content: "hello"}}, func(e Event) { last = e })
	if err != nil || last.Kind != "model_result" || last.Usage != nil || last.Metrics == nil {
		t.Fatalf("missing usage fabricated %+v %v", last, err)
	}
}
