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

func TestPersistentConversationAndProfiles(t *testing.T) {
	dir := t.TempDir()
	a := newApp()
	if e := a.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-fixture-key" {
			t.Error("incorrect auth")
		}
		if r.URL.Path == "/v1/models" {
			writeJSON(w, 200, map[string]any{"data": []ModelInfo{{"model-a", 8192, 4096}}})
			return
		}
		sendSSE(w, `{"choices":[{"delta":{"content":"saved reply"},"finish_reason":"stop"}]}`)
	}))
	defer mock.Close()
	local := httptest.NewServer(a.handler())
	defer local.Close()
	res := postLocal(t, local, a, "/api/profile/save", map[string]string{"name": "Custom", "baseURL": mock.URL + "/v1", "key": "private-fixture-key"})
	defer res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	var state PublicState
	json.NewDecoder(res.Body).Decode(&state)
	if len(state.Profiles) != 2 || !state.Profiles[1].HasKey {
		t.Fatal("profile not added")
	}
	cfg := state.Config
	cfg.ChatID = state.Active
	cfg.Model = "model-a"
	cfg.Mode = "chat"
	cfg.Reasoning = "medium"
	cfg.Output = 512
	res = postLocal(t, local, a, "/api/chat/settings", cfg)
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	res.Body.Close()
	res = postLocal(t, local, a, "/api/models", cfg)
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	res.Body.Close()
	res = postLocal(t, local, a, "/api/run", RunInput{Config: cfg, Prompt: "remember this conversation"})
	if res.StatusCode != 200 {
		t.Fatal(res.Status)
	}
	var events strings.Builder
	buf := make([]byte, 2048)
	for {
		n, e := res.Body.Read(buf)
		events.Write(buf[:n])
		if e != nil {
			break
		}
	}
	res.Body.Close()
	if !strings.Contains(events.String(), "saved reply") {
		t.Fatal(events.String())
	}
	raw, e := os.ReadFile(filepath.Join(dir, "state.json"))
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(raw), "private-fixture-key") {
		t.Fatal("plaintext key saved")
	}
	b := newApp()
	if e = b.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	b.mu.Lock()
	restored := b.publicLocked()
	history := b.history
	b.mu.Unlock()
	if restored.Active != state.Active || restored.Config.Model != "model-a" || restored.Config.Reasoning != "medium" || restored.Config.Output != 512 || len(restored.Profiles) != 2 {
		t.Fatalf("bad restored state %+v", restored)
	}
	if len(restored.Events) < 2 || len(history) < 2 || history[1].Content != "saved reply" {
		t.Fatal("history not restored")
	}
	// Switch/new does not mix model history.
	next := httptest.NewServer(b.handler())
	defer next.Close()
	res = postLocal(t, next, b, "/api/chat/new", map[string]string{})
	json.NewDecoder(res.Body).Decode(&restored)
	res.Body.Close()
	if len(restored.Chats) != 2 || len(restored.Events) != 0 || len(b.history) != 0 {
		t.Fatal("new chat mixed history")
	}
	res = postLocal(t, next, b, "/api/chat/select", map[string]string{"id": state.Active})
	json.NewDecoder(res.Body).Decode(&restored)
	res.Body.Close()
	if len(restored.Events) < 2 || len(b.history) < 2 {
		t.Fatal("selection did not restore history")
	}
}
func TestReasoningModes(t *testing.T) {
	var efforts []string
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		v, _ := body["reasoning_effort"].(string)
		efforts = append(efforts, v)
		sendSSE(w, `{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`)
	}))
	defer mock.Close()
	a := newApp()
	for _, cfg := range []Config{{ProfileID: "zhiyin", Reasoning: "max"}, {ProfileID: "zhiyin", Reasoning: "light"}, {ProfileID: "custom", Reasoning: "light"}, {ProfileID: "custom", Reasoning: "high"}} {
		cfg.BaseURL = mock.URL
		cfg.Model = "m"
		cfg.Mode = "chat"
		cfg.Output = 128
		if _, _, _, e := a.completion(context.Background(), cfg, []Message{{Role: "user", Content: "hello"}}, func(Event) {}, false); e != nil {
			t.Fatal(e)
		}
	}
	if strings.Join(efforts, ",") != "max,none,,high" {
		t.Fatal(efforts)
	}
}
