package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
)

// Discovery is a bounded, process-local transaction. A draft is never a saved
// profile, nor a credential used by /api/run. Only the most recent draft can
// finish; starting again, skipping or saving a profile invalidates it.
const onboardingDraftTTL = 15 * time.Minute
const onboardingDiscoveryTimeout = 30 * time.Second
const onboardingCatalogLimit = 4096

type ModelBudget struct {
	Context int `json:"context"`
	Output  int `json:"output"`
}
type onboardingConnection struct {
	Name     string `json:"name"`
	BaseURL  string `json:"baseURL"`
	Protocol string `json:"protocol"`
	Key      string `json:"key"`
}
type onboardingDraft struct {
	id         string
	connection onboardingConnection
	models     []ModelInfo
	expires    time.Time
	failed     bool
}

func validOnboardingConnection(in onboardingConnection) (onboardingConnection, error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Key = strings.TrimSpace(in.Key)
	if in.Name == "" || len([]rune(in.Name)) > 80 {
		return in, errors.New("连接名称需为 1–80 个字符")
	}
	if len(in.Key) > 4096 || strings.ContainsAny(in.Key, "\r\n") {
		return in, errors.New("API 密钥格式无效")
	}
	c, err := cleanConfig(Config{BaseURL: in.BaseURL, Protocol: in.Protocol})
	in.BaseURL = c.BaseURL
	in.Protocol = c.Protocol
	return in, err
}
func sanitizeCatalog(raw []ModelInfo, key string) []ModelInfo {
	result := make([]ModelInfo, 0, min(len(raw), onboardingCatalogLimit))
	seen := map[string]int{}
	for _, m := range raw {
		m.ID = strings.TrimSpace(m.ID)
		if m.ID == "" || len(m.ID) > 512 || strings.ContainsAny(m.ID, "\r\n\x00") || (key != "" && strings.Contains(m.ID, key)) {
			continue
		}
		if i, ok := seen[m.ID]; ok {
			result[i].Context = positiveMin(result[i].Context, m.Context)
			result[i].Output = positiveMin(result[i].Output, m.Output)
			continue
		}
		if len(result) >= onboardingCatalogLimit {
			break
		}
		seen[m.ID] = len(result)
		m.Context = max(0, m.Context)
		m.Output = max(0, m.Output)
		result = append(result, m)
	}
	return result
}
func modelSelection(models []ModelInfo, ids []string) ([]string, error) {
	if len(ids) == 0 || len(ids) > onboardingCatalogLimit {
		return nil, errors.New("请至少选择一个模型")
	}
	available := make(map[string]bool, len(models))
	for _, m := range models {
		available[m.ID] = true
	}
	selected := []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		if !available[id] {
			return nil, errors.New("所选模型不在已读取的目录中")
		}
		if !seen[id] {
			selected = append(selected, id)
			seen[id] = true
		}
	}
	return selected, nil
}
func includesModel(ids []string, id string) bool {
	for _, s := range ids {
		if s == id {
			return true
		}
	}
	return false
}
func catalogHas(models []ModelInfo, id string) bool {
	for _, m := range models {
		if m.ID == id {
			return true
		}
	}
	return false
}
func modelBudgetFor(id string, models []ModelInfo, large bool) (ModelBudget, error) {
	c := defaultConfig()
	c.Model = id
	if large {
		c.Context = maxContextTokens
		c.Output = maxOutputTokens
	}
	c, err := applyModelCaps(c, models)
	return ModelBudget{c.Context, c.Output}, err
}
func cloneBudgets(old map[string]ModelBudget) map[string]ModelBudget {
	m := make(map[string]ModelBudget, len(old))
	for k, v := range old {
		m[k] = v
	}
	return m
}
func applySavedBudget(c Config, p *Profile) Config {
	c.Protocol = effectiveProtocol(p.Protocol)
	if b, ok := p.ModelBudgets[c.Model]; ok {
		c.Context = b.Context
		c.Output = b.Output
	}
	if n, e := applyModelCaps(normalizeConfig(c), p.Models); e == nil {
		return n
	}
	return normalizeConfig(c)
}
func (a *App) onboardingReadyLocked() bool {
	return a.state.OnboardingPending && len(a.state.Profiles) == 0 && !a.busy && !a.closing
}
func (a *App) invalidateOnboardingLocked() {
	if a.onboardingExpiry != nil {
		a.onboardingExpiry.Stop()
		a.onboardingExpiry = nil
	}
	a.onboarding = nil
	a.onboardingGeneration++
}
func (a *App) storeDraftLocked(d *onboardingDraft) {
	a.onboarding = d
	generation := a.onboardingGeneration
	a.onboardingExpiry = time.AfterFunc(time.Until(d.expires), func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.onboardingGeneration == generation {
			a.invalidateOnboardingLocked()
		}
	})
}
func onboardingError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
func (a *App) onboardingAPI(mux *http.ServeMux) {
	mux.HandleFunc("/api/onboarding/discover", a.discoverOnboarding)
	mux.HandleFunc("/api/onboarding/finish", a.finishOnboarding)
	mux.HandleFunc("/api/onboarding/manual", a.manualOnboarding)
	mux.HandleFunc("/api/onboarding/skip", a.skipOnboarding)
	mux.HandleFunc("/api/profile/models/select", a.selectProfileModels)
}
func (a *App) discoverOnboarding(w http.ResponseWriter, r *http.Request) {
	var in onboardingConnection
	if !decode(w, r, &in) {
		return
	}
	in, e := validOnboardingConnection(in)
	if e != nil {
		onboardingError(w, 400, e.Error())
		return
	}
	a.mu.Lock()
	if !a.onboardingReadyLocked() {
		a.mu.Unlock()
		onboardingError(w, 409, "首次设置已结束或任务进行中")
		return
	}
	a.invalidateOnboardingLocked()
	generation := a.onboardingGeneration
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), onboardingDiscoveryTimeout)
	defer cancel()
	raw, e := a.models(ctx, Config{BaseURL: in.BaseURL, APIKey: in.Key, Protocol: in.Protocol})
	models := sanitizeCatalog(raw, in.Key)
	failed := e != nil || len(models) == 0
	// Manual entry is an explicit compatibility fallback, not a way to
	// store a key that has just failed authentication or a broken URL.
	// Only a valid empty list or an endpoint reporting unsupported listing
	// can enable it; network, auth, malformed and other failures cannot.
	manualAvailable := e == nil && raw != nil && len(raw) == 0
	var apiErr *APIError
	if errors.As(e, &apiErr) {
		manualAvailable = apiErr.Status == 404 || apiErr.Status == 405 || apiErr.Status == 501
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.onboardingReadyLocked() || generation != a.onboardingGeneration || r.Context().Err() != nil {
		onboardingError(w, 409, "设置已变更，请重新读取模型")
		return
	}
	// Providers may echo credentials, URLs or arbitrary errors. Do not relay
	// their response body or unsafe model IDs from a failed discovery.
	if failed && !manualAvailable {
		writeJSON(w, 502, map[string]any{"error": "未能读取模型目录，请核对地址和密钥后重试", "manualAvailable": false})
		return
	}
	d := &onboardingDraft{id: randomToken(), connection: in, models: models, expires: time.Now().Add(onboardingDraftTTL), failed: failed}
	a.storeDraftLocked(d)
	if failed {
		writeJSON(w, 502, map[string]any{"error": "此连接未提供模型目录，可明确选择手动输入模型", "manualAvailable": true})
		return
	}
	writeJSON(w, 200, map[string]any{"draftID": d.id, "models": models})
}
func (a *App) currentDraftLocked() *onboardingDraft {
	if a.onboarding != nil && time.Now().After(a.onboarding.expires) {
		a.invalidateOnboardingLocked()
	}
	return a.onboarding
}
func (a *App) finishOnboarding(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DraftID  string   `json:"draftID"`
		Selected []string `json:"selected"`
		Active   string   `json:"activeModel"`
	}
	if !decode(w, r, &in) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.currentDraftLocked()
	if !a.onboardingReadyLocked() || d == nil || d.failed || in.DraftID != d.id {
		onboardingError(w, 409, "模型目录已失效，请重新读取")
		return
	}
	selected, e := modelSelection(d.models, in.Selected)
	if e != nil {
		onboardingError(w, 400, e.Error())
		return
	}
	if in.Active == "" {
		in.Active = selected[0]
	}
	if !includesModel(selected, in.Active) {
		onboardingError(w, 400, "默认模型必须来自已选择的模型")
		return
	}
	a.commitOnboardingLocked(w, d.connection, d.models, selected, in.Active)
}
func (a *App) manualOnboarding(w http.ResponseWriter, r *http.Request) {
	var in struct {
		onboardingConnection
		Model string `json:"model"`
	}
	if !decode(w, r, &in) {
		return
	}
	conn, e := validOnboardingConnection(in.onboardingConnection)
	if e != nil {
		onboardingError(w, 400, e.Error())
		return
	}
	model := strings.TrimSpace(in.Model)
	if len(model) == 0 || len(model) > 512 || strings.ContainsAny(model, "\r\n\x00") || (conn.Key != "" && strings.Contains(model, conn.Key)) {
		onboardingError(w, 400, "模型 ID 无效")
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.currentDraftLocked()
	if !a.onboardingReadyLocked() || d == nil || !d.failed || d.connection != conn {
		onboardingError(w, 409, "请先尝试读取该连接的模型目录")
		return
	}
	a.commitOnboardingLocked(w, conn, []ModelInfo{{ID: model}}, []string{model}, model)
}
func (a *App) commitOnboardingLocked(w http.ResponseWriter, in onboardingConnection, models []ModelInfo, selected []string, active string) {
	budgets := map[string]ModelBudget{}
	for _, id := range selected {
		b, e := modelBudgetFor(id, models, true)
		if e != nil {
			onboardingError(w, 400, e.Error())
			return
		}
		budgets[id] = b
	}
	p := &Profile{ID: randomToken(), Name: in.Name, BaseURL: in.BaseURL, Protocol: in.Protocol, Models: models, SelectedModels: selected, ModelBudgets: budgets}
	if in.Key != "" {
		if cipher, e := protectKey(in.Key); e == nil {
			p.KeyCipher = cipher
		}
		a.vault[p.ID] = in.Key
	}
	oldProfiles := a.state.Profiles
	oldPending := a.state.OnboardingPending
	chat := a.activeLocked()
	oldConfig := chat.Config
	chat.Config.ProfileID = p.ID
	chat.Config.Model = active
	chat.Config = applySavedBudget(chat.Config, p)
	a.state.Profiles = append(a.state.Profiles, p)
	a.state.OnboardingPending = false
	if e := a.saveLocked(); e != nil {
		a.state.Profiles = oldProfiles
		a.state.OnboardingPending = oldPending
		chat.Config = oldConfig
		delete(a.vault, p.ID)
		onboardingError(w, 500, "本地保存失败")
		return
	}
	a.invalidateOnboardingLocked()
	writeJSON(w, 200, a.publicLocked())
}
func (a *App) skipOnboarding(w http.ResponseWriter, r *http.Request) {
	var in struct{}
	if !decode(w, r, &in) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy || a.closing {
		onboardingError(w, 409, "任务进行中")
		return
	}
	old := a.state.OnboardingPending
	a.state.OnboardingPending = false
	if e := a.saveLocked(); e != nil {
		a.state.OnboardingPending = old
		onboardingError(w, 500, "本地保存失败")
		return
	}
	a.invalidateOnboardingLocked()
	writeJSON(w, 200, a.publicLocked())
}
func (a *App) selectProfileModels(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID       string   `json:"id"`
		Selected []string `json:"selected"`
	}
	if !decode(w, r, &in) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy || a.closing {
		onboardingError(w, 409, "任务进行中")
		return
	}
	p := a.profileLocked(in.ID)
	if p == nil {
		onboardingError(w, 404, "连接不存在")
		return
	}
	ids, e := modelSelection(p.Models, in.Selected)
	if e != nil {
		onboardingError(w, 400, e.Error())
		return
	}
	oldSelected, oldBudgets := p.SelectedModels, p.ModelBudgets
	budgets := cloneBudgets(oldBudgets)
	chat := a.activeLocked()
	oldConfig := chat.Config
	for _, id := range ids {
		if _, ok := budgets[id]; !ok {
			b, e := modelBudgetFor(id, p.Models, false)
			if e != nil {
				onboardingError(w, 400, e.Error())
				return
			}
			if chat.Config.ProfileID == p.ID && chat.Config.Model == id {
				c, e := applyModelCaps(normalizeConfig(chat.Config), p.Models)
				if e != nil {
					onboardingError(w, 400, e.Error())
					return
				}
				b = ModelBudget{c.Context, c.Output}
			}
			budgets[id] = b
		}
	}
	p.SelectedModels = ids
	p.ModelBudgets = budgets
	if chat.Config.ProfileID == p.ID && (chat.Config.Model == "" || (catalogHas(p.Models, chat.Config.Model) && !includesModel(ids, chat.Config.Model))) {
		chat.Config.Model = ids[0]
		chat.Config = applySavedBudget(chat.Config, p)
	}
	if e := a.saveLocked(); e != nil {
		p.SelectedModels = oldSelected
		p.ModelBudgets = oldBudgets
		chat.Config = oldConfig
		onboardingError(w, 500, "本地保存失败")
		return
	}
	writeJSON(w, 200, a.publicLocked())
}
