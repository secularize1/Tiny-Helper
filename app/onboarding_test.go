package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func onboardPost(t *testing.T, s *httptest.Server, a *App, path string, body any, status int, out any) string {
	t.Helper()
	r := postLocal(t, s, a, path, body)
	defer r.Body.Close()
	raw, e := io.ReadAll(r.Body)
	if e != nil {
		t.Fatal(e)
	}
	if r.StatusCode != status {
		t.Fatalf("%s: %d want %d: %s", path, r.StatusCode, status, raw)
	}
	if out != nil {
		if e := json.Unmarshal(raw, out); e != nil {
			t.Fatal(e)
		}
	}
	return string(raw)
}
func onboardApp(t *testing.T) (*App, *httptest.Server, string) {
	t.Helper()
	a := newApp()
	dir := t.TempDir()
	if e := a.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	s := httptest.NewServer(a.handler())
	t.Cleanup(s.Close)
	t.Cleanup(func() { a.mu.Lock(); a.invalidateOnboardingLocked(); a.mu.Unlock() })
	return a, s, dir
}
func onboardDisk(t *testing.T, dir string) string {
	t.Helper()
	b, e := os.ReadFile(filepath.Join(dir, "state.json"))
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func TestOnboardingTransactionalDiscoveryCommit(t *testing.T) {
	a, s, dir := onboardApp(t)
	var calls atomic.Int32
	const key = "onboarding-secret-fixture-0123456789"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/models" || r.Method != "GET" || r.Header.Get("Authorization") != "Bearer "+key {
			t.Errorf("unexpected upstream: %s %s", r.Method, r.URL.Path)
		}
		io.WriteString(w, `{"data":[{"id":"wide","context_length":2097152,"max_output_tokens":200000},{"id":"small","context_window":16000,"top_provider":{"max_completion_tokens":1000}},{"id":"unknown"},{"id":"small","context_length":12000},{"id":"`+key+`"},{"id":""}]}`)
	}))
	defer up.Close()
	before := onboardDisk(t, dir)
	if !a.state.OnboardingPending {
		t.Fatal("new state not pending")
	}
	conn := onboardingConnection{Name: "Test", BaseURL: up.URL + "/v1", Key: key}
	var d struct {
		DraftID string      `json:"draftID"`
		Models  []ModelInfo `json:"models"`
	}
	body := onboardPost(t, s, a, "/api/onboarding/discover", conn, 200, &d)
	if len(d.Models) != 3 || d.DraftID == "" || strings.Contains(body, key) || d.Models[1].Context != 12000 || d.Models[1].Output != 1000 {
		t.Fatalf("discovery: %+v", d)
	}
	if onboardDisk(t, dir) != before || len(a.vault) != 0 || len(a.state.Profiles) != 0 {
		t.Fatal("discovery persisted state or credential")
	}
	onboardPost(t, s, a, "/api/onboarding/finish", map[string]any{"draftID": "wrong", "selected": []string{"wide"}}, 409, nil)
	onboardPost(t, s, a, "/api/onboarding/finish", map[string]any{"draftID": d.DraftID, "selected": []string{"not-listed"}}, 400, nil)
	onboardPost(t, s, a, "/api/onboarding/finish", map[string]any{"draftID": d.DraftID, "selected": []string{"wide"}, "activeModel": "small"}, 400, nil)
	var state PublicState
	req := map[string]any{"draftID": d.DraftID, "selected": []string{"wide", "small", "unknown", "wide"}, "activeModel": "small"}
	// Failure to save must roll the whole transaction back, keeping the draft retryable.
	oldPath := a.storePath
	a.storePath = dir
	onboardPost(t, s, a, "/api/onboarding/finish", req, 500, nil)
	a.storePath = oldPath
	if len(a.state.Profiles) != 0 || len(a.vault) != 0 || !a.state.OnboardingPending || a.activeLocked().Config.ProfileID != "" {
		t.Fatal("commit failed to roll back")
	}
	body = onboardPost(t, s, a, "/api/onboarding/finish", req, 200, &state)
	p := state.Profiles[0]
	if state.OnboardingPending || !p.HasKey || len(p.SelectedModels) != 3 || state.Config.Model != "small" || state.Config.Context != 12000 || state.Config.Output != 1000 || p.ModelBudgets["wide"] != (ModelBudget{1048576, 131072}) || p.ModelBudgets["unknown"] != (ModelBudget{1048576, 131072}) || a.onboarding != nil || calls.Load() != 1 {
		t.Fatalf("commit failed: %+v %+v calls=%d", state, p, calls.Load())
	}
	if strings.Contains(body, key) || strings.Contains(onboardDisk(t, dir), key) {
		t.Fatal("credential exposed")
	}
	onboardPost(t, s, a, "/api/onboarding/finish", req, 409, nil)
	cfg := state.Config
	cfg.Context = 8192
	cfg.Output = 512
	cfg.ChatID = state.Active
	onboardPost(t, s, a, "/api/chat/settings", cfg, 200, &state)
	if state.Profiles[0].ModelBudgets["small"] != (ModelBudget{8192, 512}) || state.Profiles[0].ModelBudgets["wide"] != (ModelBudget{1048576, 131072}) {
		t.Fatal("independent budget lost")
	}
	onboardPost(t, s, a, "/api/profile/models/select", map[string]any{"id": p.ID, "selected": []string{"wide"}}, 200, &state)
	if state.Config.Model != "wide" || state.Config.Context != 1048576 || state.Config.Output != 131072 || state.Profiles[0].ModelBudgets["small"] != (ModelBudget{8192, 512}) {
		t.Fatal("switch or retained budget wrong")
	}
	b := newApp()
	if e := b.loadStore(dir); e != nil {
		t.Fatal(e)
	}
	restored := b.publicLocked()
	if restored.OnboardingPending || len(restored.Profiles[0].SelectedModels) != 1 || restored.Profiles[0].ModelBudgets["small"] != (ModelBudget{8192, 512}) {
		t.Fatal("restore failed")
	}
	// Endpoint identity must not carry prior key or selection/caps.
	state = PublicState{}
	onboardPost(t, s, a, "/api/profile/save", map[string]any{"id": p.ID, "name": "Changed", "baseURL": "https://new.example.test/v1"}, 200, &state)
	if state.Profiles[0].HasKey || len(state.Profiles[0].SelectedModels) != 0 || len(state.Profiles[0].ModelBudgets) != 0 || state.Config.Model != "" {
		t.Fatal("stale endpoint data retained")
	}
}
func TestOnboardingManualFailureAndSkip(t *testing.T) {
	const key = "failing-secret-fixture"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(405)
		io.WriteString(w, `{"error":{"message":"`+key+`"}}`)
	}))
	defer up.Close()
	t.Run("manual requires exact failed connection", func(t *testing.T) {
		a, s, dir := onboardApp(t)
		conn := onboardingConnection{Name: "Manual", BaseURL: up.URL, Key: key}
		manual := map[string]string{"name": conn.Name, "baseURL": conn.BaseURL, "key": conn.Key, "model": "manual-id"}
		onboardPost(t, s, a, "/api/onboarding/manual", manual, 409, nil)
		before := onboardDisk(t, dir)
		body := onboardPost(t, s, a, "/api/onboarding/discover", conn, 502, nil)
		if strings.Contains(body, key) || !strings.Contains(body, `"manualAvailable":true`) || onboardDisk(t, dir) != before {
			t.Fatal("failure exposed key or persisted")
		}
		manual["key"] = "changed"
		onboardPost(t, s, a, "/api/onboarding/manual", manual, 409, nil)
		manual["key"] = key
		var st PublicState
		onboardPost(t, s, a, "/api/onboarding/manual", manual, 200, &st)
		if st.OnboardingPending || st.Config.Model != "manual-id" || st.Profiles[0].Models[0].Context != 0 || st.Config.Context != maxContextTokens || st.Config.Output != maxOutputTokens {
			t.Fatal("manual unknown caps state wrong")
		}
	})
	t.Run("skip and old state", func(t *testing.T) {
		a, s, dir := onboardApp(t)
		var st PublicState
		onboardPost(t, s, a, "/api/onboarding/skip", map[string]any{}, 200, &st)
		if st.OnboardingPending {
			t.Fatal("skip pending")
		}
		onboardPost(t, s, a, "/api/onboarding/discover", onboardingConnection{Name: "No", BaseURL: up.URL}, 409, nil)
		b := newApp()
		if e := b.loadStore(dir); e != nil || b.state.OnboardingPending {
			t.Fatal("skip not durable")
		}
		legacy := strings.ReplaceAll(onboardDisk(t, dir), `"onboardingPending":false,`, "")
		if e := os.WriteFile(filepath.Join(dir, "state.json"), []byte(legacy), 0600); e != nil {
			t.Fatal(e)
		}
		c := newApp()
		if e := c.loadStore(dir); e != nil || c.state.OnboardingPending || c.activeLocked().Config.Context != 8192 || c.activeLocked().Config.Output != 1024 {
			t.Fatal("legacy state migrated unexpectedly")
		}
	})
}
func TestOnboardingExpiryAuthorizationAndRedirect(t *testing.T) {
	a, s, _ := onboardApp(t)
	var received atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Store(true)
		t.Error("redirected credential request")
	}))
	defer target.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer up.Close()
	r, e := http.Post(s.URL+"/api/onboarding/discover", "application/json", strings.NewReader(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	r.Body.Close()
	if r.StatusCode != 401 {
		t.Fatal(r.StatusCode)
	}
	onboardPost(t, s, a, "/api/onboarding/discover", onboardingConnection{Name: "Redirect", BaseURL: up.URL, Key: "redirect-fixture-secret"}, 502, nil)
	if received.Load() {
		t.Fatal("redirect followed")
	}
	a.mu.Lock()
	a.invalidateOnboardingLocked()
	a.storeDraftLocked(&onboardingDraft{expires: time.Now().Add(25 * time.Millisecond)})
	a.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for {
		a.mu.Lock()
		gone := a.onboarding == nil
		a.mu.Unlock()
		if gone {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expired draft retained")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestOnboardingAuthFailuresCannotBeManuallyCommitted(t *testing.T) {
	for _, status := range []int{401, 403, 500, 302} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			a, s, dir := onboardApp(t)
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(status)
				io.WriteString(w, `{"error":{"message":"private-fixture"}}`)
			}))
			defer up.Close()
			conn := onboardingConnection{Name: "Failed", BaseURL: up.URL, Key: "private-fixture"}
			before := onboardDisk(t, dir)
			got := onboardPost(t, s, a, "/api/onboarding/discover", conn, 502, nil)
			if strings.Contains(got, conn.Key) || !strings.Contains(got, `"manualAvailable":false`) {
				t.Fatal(got)
			}
			onboardPost(t, s, a, "/api/onboarding/manual", map[string]string{"name": conn.Name, "baseURL": conn.BaseURL, "key": conn.Key, "model": "fake"}, 409, nil)
			if a.onboarding != nil || len(a.vault) != 0 || onboardDisk(t, dir) != before {
				t.Fatal("failed credentials retained")
			}
		})
	}
}

func TestOnboardingLatestDraftWinsAndSkipInvalidates(t *testing.T) {
	a, s, dir := onboardApp(t)
	firstStarted, releaseFirst := make(chan struct{}), make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer first-fixture" {
			close(firstStarted)
			<-releaseFirst
		}
		io.WriteString(w, `{"data":[{"id":"m"}]}`)
	}))
	defer up.Close()
	conn := onboardingConnection{Name: "A", BaseURL: up.URL, Key: "first-fixture"}
	done := make(chan int, 1)
	go func() {
		r := postLocal(t, s, a, "/api/onboarding/discover", conn)
		done <- r.StatusCode
		r.Body.Close()
	}()
	<-firstStarted
	var d struct {
		DraftID string `json:"draftID"`
	}
	second := conn
	second.Key = "second-fixture"
	onboardPost(t, s, a, "/api/onboarding/discover", second, 200, &d)
	close(releaseFirst)
	if status := <-done; status != 409 {
		t.Fatalf("stale discovery status %d", status)
	}
	if a.onboarding == nil || a.onboarding.connection.Key != second.Key {
		t.Fatal("stale draft overwrote new draft")
	}
	onboardPost(t, s, a, "/api/onboarding/skip", map[string]any{}, 200, nil)
	onboardPost(t, s, a, "/api/onboarding/finish", map[string]any{"draftID": d.DraftID, "selected": []string{"m"}}, 409, nil)
	if a.onboarding != nil || len(a.vault) != 0 || strings.Contains(onboardDisk(t, dir), "fixture") {
		t.Fatal("skip retained draft or credentials")
	}
}

func TestOnboardingValidEmptyCatalogAllowsManual(t *testing.T) {
	a, s, _ := onboardApp(t)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{"data":[]}`) }))
	defer up.Close()
	conn := onboardingConnection{Name: "Empty", BaseURL: up.URL}
	body := onboardPost(t, s, a, "/api/onboarding/discover", conn, 502, nil)
	if !strings.Contains(body, `"manualAvailable":true`) {
		t.Fatal(body)
	}
	onboardPost(t, s, a, "/api/onboarding/manual", map[string]string{"name": conn.Name, "baseURL": conn.BaseURL, "model": "manual"}, 200, nil)
}
