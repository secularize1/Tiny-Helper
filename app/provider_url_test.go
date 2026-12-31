package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProviderEndpointNormalization(t *testing.T) {
	for _, tc := range []struct{ raw, base, prefix string }{
		{"  https://proxy.test/  ", "https://proxy.test", "https://proxy.test"},
		{"https://proxy.test/v1/", "https://proxy.test/v1", "https://proxy.test/v1"},
		{"https://proxy.test/api/v1/chat/completions/", "https://proxy.test/api/v1/chat/completions", "https://proxy.test/api/v1"},
		{"https://proxy.test/api/v1/models", "https://proxy.test/api/v1/models", "https://proxy.test/api/v1"},
		{"https://generativelanguage.googleapis.com/v1beta/openai/", "https://generativelanguage.googleapis.com/v1beta/openai", "https://generativelanguage.googleapis.com/v1beta/openai"},
		{"https://proxy.test/models/tenant", "https://proxy.test/models/tenant", "https://proxy.test/models/tenant"},
		{"https://proxy.test/chat%2Fcompletions", "https://proxy.test/chat%2Fcompletions", "https://proxy.test/chat%2Fcompletions"},
		{"https://proxy.test/a%23b/v1/models", "https://proxy.test/a%23b/v1/models", "https://proxy.test/a%23b/v1"},
		{"http://127.0.0.1:8787/v1", "http://127.0.0.1:8787/v1", "http://127.0.0.1:8787/v1"},
		{"http://[::1]:8787/v1", "http://[::1]:8787/v1", "http://[::1]:8787/v1"},
		{"http://localhost:1234/", "http://localhost:1234", "http://localhost:1234"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			c, err := cleanConfig(Config{BaseURL: tc.raw})
			if err != nil || c.BaseURL != tc.base {
				t.Fatalf("stored identity unexpectedly changed: %q, %v", c.BaseURL, err)
			}
			for _, route := range []string{"/models", "/chat/completions"} {
				got, err := providerEndpoint(c.BaseURL, route)
				if err != nil || got != tc.prefix+route {
					t.Fatalf("endpoint=%q want=%q, err=%v", got, tc.prefix+route, err)
				}
			}
		})
	}
}

func TestProviderEndpointRejectsUnsafeOrDifferentProtocols(t *testing.T) {
	for _, tc := range []struct{ raw, contains string }{
		{"proxy.test/v1", "完整 API Base URL"},
		{"http://proxy.test/v1", "HTTPS"},
		{"http://localhost.proxy.test/v1", "HTTPS"},
		{"http://LOCALHOST:1234/", "HTTPS"},
		{"http://[::2]/v1", "HTTPS"},
		{"https://:443/v1", "完整 API Base URL"},
		{"https://name:key@proxy.test/v1", "完整 API Base URL"},
		{"https://proxy.test/v1?secret=fixture", "查询参数"},
		{"https://proxy.test/v1?", "查询参数"},
		{"https://proxy.test/v1#", "片段"},
		{"https://proxy.test/v1#tail", "片段"},
		{"https://api.openai.com/v1/responses/", "Responses API"},
		{"https://api.anthropic.com/v1/messages", "Messages API"},
		{"https://generativelanguage.googleapis.com/v1beta/models/model:generateContent", "GenerateContent"},
		{"https://generativelanguage.googleapis.com/v1beta/models/model:streamGenerateContent", "GenerateContent"},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			if _, err := cleanConfig(Config{BaseURL: tc.raw}); err == nil || !strings.Contains(err.Error(), tc.contains) {
				t.Fatalf("wrong validation error: %v", err)
			}
			if _, err := providerEndpoint(tc.raw, "/models"); err == nil || !strings.Contains(err.Error(), tc.contains) {
				t.Fatalf("request construction bypassed validation: %v", err)
			}
		})
	}
}

func TestProviderRoutesThroughDiscoveryAndCompletion(t *testing.T) {
	for _, tc := range []struct{ input, prefix string }{
		{"", ""},
		{"/v1/", "/v1"},
		{"/tenant/api/v1/chat/completions", "/tenant/api/v1"},
		{"/tenant/api/v1/models", "/tenant/api/v1"},
		{"/v1beta/openai/", "/v1beta/openai"},
	} {
		t.Run(tc.input, func(t *testing.T) {
			var gets, posts atomic.Int32
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer fixture-only" || r.URL.RawQuery != "" {
					t.Errorf("incorrect authorization/route query")
				}
				switch {
				case r.Method == "GET" && r.URL.Path == tc.prefix+"/models":
					gets.Add(1)
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, `{"data":[{"id":"fixture","context_length":16384}]}`)
				case r.Method == "POST" && r.URL.Path == tc.prefix+"/chat/completions":
					posts.Add(1)
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["model"] != "fixture" || body["stream"] != true {
						t.Errorf("invalid request semantics: %v", err)
					}
					sendSSE(w, `{"choices":[{"index":0,"delta":{"content":"works"},"finish_reason":"stop"}]}`)
				default:
					t.Errorf("wrong provider route: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer p.Close()
			a := newApp()
			c := Config{BaseURL: p.URL + tc.input, APIKey: "fixture-only", Model: "fixture", Mode: "chat", Context: 8192, Output: 128}
			app := httptest.NewServer(a.handler())
			defer app.Close()
			res := postLocal(t, app, a, "/api/models", c)
			defer res.Body.Close()
			var catalog struct {
				Models []ModelInfo `json:"models"`
			}
			if err := json.NewDecoder(res.Body).Decode(&catalog); err != nil || res.StatusCode != 200 || len(catalog.Models) != 1 || catalog.Models[0].ID != "fixture" {
				t.Fatalf("discovery failed: status=%d catalog=%+v err=%v", res.StatusCode, catalog, err)
			}
			result, _, _, err := a.completion(context.Background(), c, []Message{{Role: "user", Content: "test"}}, func(Event) {})
			if err != nil || result.Content != "works" || gets.Load() != 1 || posts.Load() != 1 {
				t.Fatalf("completion failed: %q, calls %d/%d, err=%v", result.Content, gets.Load(), posts.Load(), err)
			}
		})
	}
}

func TestProviderNoRedirectOrProtocolFallback(t *testing.T) {
	var leaked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Add(1)
		t.Error("redirect was followed")
	}))
	defer other.Close()
	var hits atomic.Int32
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, other.URL+"/models", http.StatusTemporaryRedirect)
	}))
	defer p.Close()
	a := newApp()
	c := Config{BaseURL: p.URL + "/v1/chat/completions", APIKey: "fixture-only", Model: "fixture", Mode: "chat", Context: 8192, Output: 128}
	if _, err := a.models(context.Background(), c); err == nil {
		t.Fatal("redirect accepted")
	}
	if _, _, _, err := a.completion(context.Background(), c, []Message{{Role: "user", Content: "test"}}, func(Event) {}); err == nil {
		t.Fatal("completion redirect accepted")
	}
	if hits.Load() != 2 || leaked.Load() != 0 {
		t.Fatalf("unexpected calls %d leaked %d", hits.Load(), leaked.Load())
	}
}

func TestProviderCatalogRequiresOpenAIEnvelope(t *testing.T) {
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{`{"data":[{"id":"fixture"}]}`, true},
		{`{"data":[]}`, true},
		{`{"models":[{"name":"models/example"}]}`, false},
		{`{"data":null}`, false},
		{`{"error":{"message":"unavailable"}}`, false},
		{`{"data":[]} {}`, false},
		{`{"data":[],"padding":"` + strings.Repeat("x", 2<<20) + `"}`, false},
	} {
		p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, tc.body) }))
		a := newApp()
		_, err := a.models(context.Background(), Config{BaseURL: p.URL})
		p.Close()
		if (err == nil) != tc.valid {
			t.Errorf("catalog validity=%v err=%v, expected %v", err == nil, err, tc.valid)
		}
	}
}
