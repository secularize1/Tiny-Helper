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
	if len(state.Profiles) != 1 || !state.Profiles[0].HasKey {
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
	if restored.Active != state.Active || restored.Config.Model != "model-a" || restored.Config.Reasoning != "medium" || restored.Config.Output != 512 || len(restored.Profiles) != 1 {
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
	for _, cfg := range []Config{{ProfileID: "provider-a", Reasoning: "max"}, {ProfileID: "provider-b", Reasoning: "max"}, {ProfileID: "provider-a", Reasoning: "light"}, {ProfileID: "provider-b", Reasoning: "light"}, {ProfileID: "provider-a", Reasoning: "medium"}, {ProfileID: "provider-b", Reasoning: "high"}} {
		cfg.BaseURL = mock.URL
		cfg.Model = "m"
		cfg.Mode = "chat"
		cfg.Output = 128
		if _, _, _, e := a.completion(context.Background(), cfg, []Message{{Role: "user", Content: "hello"}}, func(Event) {}); e != nil {
			t.Fatal(e)
		}
	}
	if strings.Join(efforts, ",") != "xhigh,xhigh,,,medium,high" {
		t.Fatal(efforts)
	}
}

func TestBlankInstallationAndSettingsWithoutConnection(t *testing.T) {
	dir := t.TempDir()
	a := newApp()
	if e := a.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	initial := a.publicLocked()
	if len(initial.Profiles) != 0 || initial.Config.ProfileID != "" || initial.Config.Model != "" {
		t.Fatal("fresh app has preconfigured provider/model")
	}
	s := httptest.NewServer(a.handler())
	defer s.Close()
	cfg := initial.Config
	cfg.ChatID = initial.Active
	cfg.Context = 4096
	cfg.Output = 512
	cfg.Steps = 9
	r := postLocal(t, s, a, "/api/chat/settings", cfg)
	r.Body.Close()
	if r.StatusCode != 200 || a.publicLocked().Config.Context != 4096 || a.publicLocked().Config.Steps != 9 {
		t.Fatal("unconfigured settings failed")
	}
	r = postLocal(t, s, a, "/api/run", RunInput{Config: cfg, Prompt: "local work"})
	r.Body.Close()
	if r.StatusCode != 400 {
		t.Fatal("unconfigured request was accepted")
	}
	b := newApp()
	if e := b.loadStore(dir); e != nil {
		t.Fatal("blank persisted install cannot reload", e)
	}
	if len(b.publicLocked().Profiles) != 0 || b.publicLocked().Config.Context != 4096 {
		t.Fatal("blank reloaded state differs")
	}
}

func TestExistingConnectionsAreOrdinaryEditableProfiles(t *testing.T) {
	dir := t.TempDir()
	state := newState()
	state.Profiles = []*Profile{{ID: "user-saved-connection", Name: "Existing connection", BaseURL: "https://example.test/v1", Models: []ModelInfo{{"custom-model", 16384, 2048}}}}
	state.Chats[0].Config.ProfileID = state.Profiles[0].ID
	state.Chats[0].Config.Model = "manual-model"
	state.Chats[0].Config.Context = 16384
	state.Chats[0].Events = []Event{{Kind: "text", Text: "preserve this history"}}
	state.Chats[0].History = []Message{{Role: "assistant", Content: "preserve this history"}}
	raw, e := json.Marshal(state)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "state.json"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	a := newApp()
	if e = a.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	before := a.publicLocked()
	if before.Config.ProfileID != "user-saved-connection" || before.Config.Model != "manual-model" || len(before.Events) != 1 || before.Profiles[0].Name != "Existing connection" {
		t.Fatal("upgrade altered existing settings")
	}
	s := httptest.NewServer(a.handler())
	defer s.Close()
	r := postLocal(t, s, a, "/api/profile/save", map[string]string{"id": "user-saved-connection", "name": "Renamed", "baseURL": "https://example.test/v1"})
	r.Body.Close()
	if r.StatusCode != 200 || a.publicLocked().Profiles[0].Name != "Renamed" || a.publicLocked().Config.Model != "manual-model" {
		t.Fatal("rename changed model or was blocked")
	}
	r = postLocal(t, s, a, "/api/profile/delete", map[string]any{"id": "user-saved-connection", "confirm": false})
	r.Body.Close()
	if r.StatusCode != 409 || len(a.publicLocked().Profiles) != 1 {
		t.Fatal("unconfirmed deletion")
	}
	// Explicit deletion must roll back if durable storage is unavailable.
	storePath := a.storePath
	blocked := filepath.Join(dir, "blocked")
	if e := os.WriteFile(blocked, []byte("fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	a.storePath = filepath.Join(blocked, "state.json")
	r = postLocal(t, s, a, "/api/profile/delete", map[string]any{"id": "user-saved-connection", "confirm": true})
	r.Body.Close()
	if r.StatusCode != 500 || len(a.publicLocked().Profiles) != 1 || a.publicLocked().Config.Model != "manual-model" || len(a.history) != 1 {
		t.Fatal("failed deletion changed local state")
	}
	a.storePath = storePath
	r = postLocal(t, s, a, "/api/profile/delete", map[string]any{"id": "user-saved-connection", "confirm": true})
	r.Body.Close()
	after := a.publicLocked()
	if r.StatusCode != 200 || len(after.Profiles) != 0 || after.Config.ProfileID != "" || after.Config.Model != "" || len(after.Events) != 1 || len(a.history) != 1 {
		t.Fatal("delete affected history or left a stale selection")
	}
	b := newApp()
	if e = b.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	if len(b.publicLocked().Profiles) != 0 || len(b.publicLocked().Events) != 1 {
		t.Fatal("empty connections failed to persist")
	}
}
