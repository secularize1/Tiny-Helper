package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyModelBudgetMigrationPreservesExplicitConflicts(t *testing.T) {
	dir := t.TempDir()
	disk := newState()
	p := &Profile{ID: "legacy", Name: "Old profile", BaseURL: "http://127.0.0.1:1234/v1", Models: []ModelInfo{{ID: "shared"}, {ID: "unique"}, {ID: "new", Context: 32768, Output: 8192}}}
	disk.Profiles = []*Profile{p}
	chat := func(id, model string, context, output int) *Chat {
		c := defaultConfig()
		c.ProfileID, c.Model, c.Context, c.Output = p.ID, model, context, output
		return &Chat{ID: id, Config: c, Events: []Event{}}
	}
	disk.Chats = []*Chat{chat("first", "shared", 8192, 512), chat("second", "shared", 16384, 2048), chat("third", "unique", 65536, 4096)}
	disk.Active = "first"
	raw, err := json.Marshal(disk)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "state.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	a := newApp()
	if err = a.loadStore(dir); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(a.handler())
	defer s.Close()
	state := a.publicLocked()
	if _, ok := state.Profiles[0].ModelBudgets["shared"]; ok {
		t.Fatal("conflicting legacy budgets were merged")
	}
	if state.Profiles[0].ModelBudgets["unique"] != (ModelBudget{65536, 4096}) || state.Config.Context != 8192 || state.Config.Output != 512 {
		t.Fatalf("legacy values changed: %+v", state.Config)
	}
	// Selecting favorites initializes only genuinely unseen models and
	// must not collapse conflicting historical configurations.
	onboardPost(t, s, a, "/api/profile/models/select", map[string]any{"id": p.ID, "selected": []string{"shared", "unique", "new"}}, 200, &state)
	if _, ok := state.Profiles[0].ModelBudgets["shared"]; ok {
		t.Fatal("favorite selection overwrote legacy conflict")
	}
	if state.Profiles[0].ModelBudgets["new"] != (ModelBudget{32768, 8192}) {
		t.Fatal("new favorite did not get default target")
	}
	next := state.Config
	next.ChatID = "first"
	next.Context, next.Output = 1048576, 131072
	onboardPost(t, s, a, "/api/chat/settings", next, 200, &state)
	if _, ok := state.Profiles[0].ModelBudgets["shared"]; ok || state.Config.Context != maxContextTokens || state.Config.Output != maxOutputTokens {
		t.Fatal("explicit default reset should change only conflicting active chat")
	}
	onboardPost(t, s, a, "/api/chat/select", map[string]string{"id": "second"}, 200, &state)
	if state.Config.Context != 16384 || state.Config.Output != 2048 {
		t.Fatal("inactive legacy setting overwritten")
	}
	b := newApp()
	if err = b.loadStore(dir); err != nil {
		t.Fatal(err)
	}
	if current := b.publicLocked(); current.Config.Context != 16384 || current.Config.Output != 2048 || current.Profiles[0].ModelBudgets["new"] != (ModelBudget{32768, 8192}) {
		t.Fatal("model defaults or legacy conflict lost on process restart")
	}
}
