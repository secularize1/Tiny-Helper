package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

type Profile struct {
	ID             string                 `json:"id"`
	Name           string                 `json:"name"`
	BaseURL        string                 `json:"baseURL"`
	Protocol       string                 `json:"protocol"`
	KeyCipher      []byte                 `json:"keyCipher,omitempty"`
	Models         []ModelInfo            `json:"models,omitempty"`
	SelectedModels []string               `json:"selectedModels,omitempty"`
	ModelBudgets   map[string]ModelBudget `json:"modelBudgets"`
}
type Chat struct {
	ID                string    `json:"id"`
	Title             string    `json:"title"`
	Updated           int64     `json:"updated"`
	Config            Config    `json:"config"`
	WorkspaceExplicit bool      `json:"workspaceExplicit,omitempty"` // includes an intentional empty selection
	WorkspaceError    string    `json:"-"`                           // runtime status, not history
	Events            []Event   `json:"events"`
	History           []Message `json:"history,omitempty"`
	CompactedGroups   []string  `json:"compactedGroups,omitempty"`
	Project           string    `json:"project,omitempty"`
	Provider          string    `json:"provider,omitempty"`
	Mode              string    `json:"mode,omitempty"`
	InFlight          bool      `json:"inFlight,omitempty"`
	Recovery          []string  `json:"recovery,omitempty"`
}
type DiskState struct {
	OnboardingPending bool       `json:"onboardingPending"`
	Profiles          []*Profile `json:"profiles"`
	Chats             []*Chat    `json:"chats"`
	Active            string     `json:"active"`
	View              ViewPrefs  `json:"view"`
	Skills            SkillPrefs `json:"skills,omitempty"`
}
type PublicProfile struct {
	ID             string                 `json:"id"`
	Name           string                 `json:"name"`
	BaseURL        string                 `json:"baseURL"`
	Protocol       string                 `json:"protocol"`
	HasKey         bool                   `json:"hasKey"`
	KeySaved       bool                   `json:"keySaved"`
	Models         []ModelInfo            `json:"models,omitempty"`
	SelectedModels []string               `json:"selectedModels,omitempty"`
	ModelBudgets   map[string]ModelBudget `json:"modelBudgets,omitempty"`
}
type ChatSummary struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Updated int64  `json:"updated"`
}
type PublicState struct {
	OnboardingPending bool            `json:"onboardingPending"`
	Profiles          []PublicProfile `json:"profiles"`
	Chats             []ChatSummary   `json:"chats"`
	Active            string          `json:"active"`
	Config            Config          `json:"config"`
	WorkspaceError    string          `json:"workspaceError,omitempty"`
	WorkspaceAuto     bool            `json:"workspaceAuto,omitempty"`
	Events            []Event         `json:"events"`
	Busy              bool            `json:"busy"`
	RunID             string          `json:"runID,omitempty"`
	RunChatID         string          `json:"runChatID,omitempty"`
	UndoIDs           []string        `json:"undoIDs,omitempty"`
	View              ViewPrefs       `json:"view"`
}

func defaultConfig() Config {
	// Only fresh state defaults to automatic ordinary file edits. Stored
	// settings are decoded as-is, so explicit/legacy false remains false.
	return Config{Protocol: protocolChat, Reasoning: "light", Context: 8192, Output: 1024, Steps: defaultToolCallLimit, ToolChars: 5000, Timeout: 120, Mode: "native", AllowEdits: true}
}
func safeConfig(c Config) Config { c.APIKey = ""; c.BaseURL = ""; c.ChatID = ""; return c }
func newState() *DiskState {
	chat := &Chat{ID: randomToken(), Title: "新对话", Updated: time.Now().UnixMilli(), Config: defaultConfig(), Events: []Event{}}
	return &DiskState{OnboardingPending: true, Profiles: []*Profile{}, Chats: []*Chat{chat}, Active: chat.ID}
}
func dataDir() string {
	if runtime.GOOS == "windows" {
		if v := os.Getenv("LOCALAPPDATA"); v != "" {
			return filepath.Join(v, "TinyHelper")
		}
	}
	dir, e := os.UserConfigDir()
	if e != nil {
		return filepath.Join(os.TempDir(), "TinyHelper")
	}
	return filepath.Join(dir, "TinyHelper")
}
func (a *App) loadStore(dir string) error {
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.storePath = filepath.Join(dir, "state.json")
	b, e := os.ReadFile(a.storePath)
	if e == nil {
		var state DiskState
		if e = json.Unmarshal(b, &state); e != nil {
			return fmt.Errorf("无法读取本地历史（原文件未修改）：%w", e)
		}
		if state.Profiles == nil || len(state.Chats) == 0 {
			return errors.New("本地历史格式无效（原文件未修改）")
		}
		a.state = &state
		if len(state.Profiles) > 0 {
			a.state.OnboardingPending = false
		}
	} else if !os.IsNotExist(e) {
		return e
	}
	for _, p := range a.state.Profiles {
		if p.Protocol == "" {
			p.Protocol = protocolChat
		}
		if len(p.KeyCipher) > 0 {
			if key, err := unprotectKey(p.KeyCipher); err == nil {
				a.vault[p.ID] = key
			}
		}
	}
	// A process exit can leave a durable checkpoint marked in-flight. No
	// command is automatically replayed. The complete staged tool group is
	// already present in History, including explicitly unknown outcomes.
	for _, chat := range a.state.Chats {
		if chat.Config.ProfileID == "" || a.profileLocked(chat.Config.ProfileID) == nil {
			chat.Config.ProfileID = ""
			chat.Config.Model = ""
			chat.Config.Protocol = protocolChat
		} else {
			chat.Config.Protocol = effectiveProtocol(a.profileLocked(chat.Config.ProfileID).Protocol)
		}
		if chat.InFlight {
			text := "上次任务意外中断。已保留最近的本地检查点；继续前请核对工作区，不会自动重复执行操作。"
			if chat.Config.Protocol == protocolAnthropic || strings.Contains(chat.Provider, "|"+protocolAnthropic+"|") {
				chat.History = projectInterruptedAnthropic(chat.History)
				chat.CompactedGroups = nil
				text += " Messages 签名推理不能在重启后恢复；已保留可见记录与文件，下次以新任务核验当前工作区，不重放中断的工具链。"
			}
			if len(chat.Recovery) > 0 {
				text += "\n" + strings.Join(chat.Recovery, "\n")
			}
			chat.Events = append(chat.Events, Event{Kind: "recovery", Text: text})
			chat.InFlight = false
			chat.Recovery = nil
		}
	}
	a.initializeLegacyBudgetsLocked()
	if a.chatLocked(a.state.Active) == nil {
		a.state.Active = a.state.Chats[0].ID
	}
	for _, chat := range a.state.Chats {
		a.seedChatWorkspace(chat)
	}
	a.loadChatLocked(a.state.Active)
	return a.saveLocked()
}
func (a *App) activeLocked() *Chat { return a.chatLocked(a.state.Active) }

// UI selection is not run ownership. All working history/checkpoint/undo and
// approval mutations during a run must target the pinned originating chat.
func (a *App) workingChatIDLocked() string {
	if a.runChatID != "" {
		return a.runChatID
	}
	return a.state.Active
}
func (a *App) workingChatLocked() *Chat { return a.chatLocked(a.workingChatIDLocked()) }
func (a *App) navigationLocked() bool   { return a.closing || (a.busy && a.runChatID == "") }

func (a *App) chatLocked(id string) *Chat {
	for _, c := range a.state.Chats {
		if c.ID == id {
			return c
		}
	}
	return nil
}
func (a *App) profileLocked(id string) *Profile {
	for _, p := range a.state.Profiles {
		if p.ID == id {
			return p
		}
	}
	return nil
}
func (a *App) loadChatLocked(id string) {
	c := a.chatLocked(id)
	if c == nil {
		return
	}
	a.state.Active = id
	if a.runChatID != "" {
		// The single execution slot retains its private working history even
		// while the user browses another conversation.
		return
	}
	a.streamText.Reset()
	a.streamChat, a.streamKind = "", ""
	a.history = append([]Message(nil), c.History...)
	a.project = c.Project
	a.provider = c.Provider
	a.mode = c.Mode
}
func (a *App) syncChatLocked() {
	c := a.workingChatLocked()
	if c == nil {
		return
	}
	c.History = append([]Message(nil), a.history...)
	c.Project = a.project
	c.Provider = a.provider
	c.Mode = a.mode
}
func (a *App) saveLocked() error {
	if a.storePath == "" {
		return nil
	}
	var bytesWritten int64
	e := atomicWriteWith(a.storePath, 0600, nil, func(f *os.File) error {
		if err := json.NewEncoder(f).Encode(a.state); err != nil {
			return err
		}
		info, err := f.Stat()
		if err == nil {
			bytesWritten = info.Size()
		}
		return err
	})
	if e == nil {
		a.lastSave = time.Now()
		a.lastSaveSize = bytesWritten
	}
	return e
}
func (a *App) publicLocked() PublicState {
	p := PublicState{OnboardingPending: a.state.OnboardingPending, Profiles: []PublicProfile{}, Chats: []ChatSummary{}, Active: a.state.Active, Events: []Event{}, Busy: a.busy, RunID: a.runID, RunChatID: a.runChatID, View: normalizeViewPrefs(a.state.View)}
	for _, r := range a.state.Profiles {
		p.Profiles = append(p.Profiles, PublicProfile{ID: r.ID, Name: r.Name, BaseURL: r.BaseURL, Protocol: effectiveProtocol(r.Protocol), HasKey: a.vault[r.ID] != "", KeySaved: len(r.KeyCipher) > 0 && a.vault[r.ID] != "", Models: r.Models, SelectedModels: r.SelectedModels, ModelBudgets: r.ModelBudgets})
	}
	for _, c := range a.state.Chats {
		p.Chats = append(p.Chats, ChatSummary{c.ID, c.Title, c.Updated})
	}
	sort.SliceStable(p.Chats, func(i, j int) bool { return p.Chats[i].Updated > p.Chats[j].Updated })
	if c := a.activeLocked(); c != nil {
		p.Config = safeConfig(normalizeConfig(c.Config))
		p.WorkspaceError = c.WorkspaceError
		p.WorkspaceAuto = autoDialogueWorkspace(c)
		if profile := a.profileLocked(p.Config.ProfileID); profile != nil {
			// Managed budgets belong to the connection+model, not a stale
			// snapshot in an older conversation. Conflicting legacy budgets
			// remain chat-specific and have no shared entry.
			p.Config = applySavedBudget(p.Config, profile)
		}
		p.Events = append(p.Events, c.Events...)
		p.UndoIDs = a.undoIDsLocked(c)
	}
	return p
}
func (a *App) resolveConfig(c Config, enforceCaps bool) (Config, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	var models []ModelInfo
	if c.ProfileID != "" {
		p := a.profileLocked(c.ProfileID)
		if p == nil {
			return c, errors.New("选择的连接不存在")
		}
		c.BaseURL = p.BaseURL
		c.Protocol = effectiveProtocol(p.Protocol)
		c.APIKey = a.vault[p.ID]
		models = p.Models
	}
	c, err := cleanConfig(c)
	if err == nil && enforceCaps {
		c, err = applyModelCaps(c, models)
	}
	return c, err
}
func (a *App) resolveSettingsConfig(c Config) (Config, error) {
	if c.ProfileID == "" && strings.TrimSpace(c.BaseURL) == "" {
		c.Model = ""
		c.Protocol = protocolChat
		return normalizeConfig(c), nil
	}
	return a.resolveConfig(c, true)
}
func (a *App) record(e Event) {
	// Live streaming text stays in memory. Small histories are checkpointed
	// at most twice per second; large history snapshots are less frequent.
	// Every tool/turn boundary is still immediately persisted.
	if e.Kind == "status" || e.Kind == "tool_progress" {
		return
	}
	if e.Kind == "approval" {
		e.Kind = "approval_history"
		e.ID = ""
		e.ReviewAvailable = false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.workingChatLocked()
	if c == nil {
		return
	}
	stream := e.Kind == "text" || e.Kind == "reasoning"
	if stream {
		i := len(c.Events) - 1
		if i >= 0 && c.Events[i].Kind == e.Kind {
			// Builder.String is a read-only prefix; appending does not rewrite
			// previously emitted bytes. Avoid quadratic per-token concatenation.
			if a.streamChat != c.ID || a.streamIndex != i || a.streamKind != e.Kind {
				a.streamText.Reset()
				a.streamText.WriteString(c.Events[i].Text)
			}
			a.streamText.WriteString(e.Text)
			c.Events[i].Text = a.streamText.String()
		} else {
			a.streamText.Reset()
			a.streamText.WriteString(e.Text)
			e.Text = a.streamText.String()
			c.Events = append(c.Events, e)
			i++
		}
		a.streamChat, a.streamIndex, a.streamKind = c.ID, i, e.Kind
	} else {
		a.streamText.Reset()
		a.streamChat, a.streamKind = "", ""
		c.Events = append(c.Events, e)
	}
	c.Updated = time.Now().UnixMilli()
	interval := 500 * time.Millisecond
	if a.lastSaveSize >= 8<<20 {
		interval = 2 * time.Second
	}
	if a.lastSaveSize >= 32<<20 {
		interval = 5 * time.Second
	}
	if !stream || time.Since(a.lastSave) > interval {
		if err := a.saveLocked(); err != nil {
			a.storageError = err.Error()
		}
	}
}

func (a *App) stateAPI(mux *http.ServeMux) {
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		writeJSON(w, 200, a.publicLocked())
	})
	mux.HandleFunc("/api/chat/new", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.navigationLocked() {
			writeJSON(w, 409, map[string]string{"error": "任务进行中"})
			return
		}
		a.syncChatLocked()
		cfg := defaultConfig()
		if c := a.activeLocked(); c != nil {
			cfg = safeConfig(c.Config)
		}
		cfg.Workspace = "" // inherit model settings, not the prior project directory
		chat := &Chat{ID: randomToken(), Title: "新对话", Updated: time.Now().UnixMilli(), Config: cfg, Events: []Event{}}
		a.seedChatWorkspace(chat)
		a.state.Chats = append(a.state.Chats, chat)
		a.loadChatLocked(chat.ID)
		a.saveResponse(w)
	})
	mux.HandleFunc("/api/chat/select", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.navigationLocked() {
			writeJSON(w, 409, map[string]string{"error": "任务进行中"})
			return
		}
		if a.chatLocked(req.ID) == nil {
			writeJSON(w, 404, map[string]string{"error": "对话不存在"})
			return
		}
		a.syncChatLocked()
		a.loadChatLocked(req.ID)
		a.saveResponse(w)
	})
	mux.HandleFunc("/api/chat/rename", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		}
		if !decode(w, r, &req) {
			return
		}
		title := strings.Join(strings.Fields(req.Title), " ")
		if title == "" || len([]rune(title)) > 80 {
			writeJSON(w, 400, map[string]string{"error": "对话名称需为 1–80 个字符"})
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.busy {
			writeJSON(w, 409, map[string]string{"error": "任务进行中"})
			return
		}
		chat := a.chatLocked(req.ID)
		if chat == nil {
			writeJSON(w, 404, map[string]string{"error": "对话不存在"})
			return
		}
		if chat.Title != title {
			old := chat.Title
			chat.Title = title
			if err := a.saveLocked(); err != nil {
				chat.Title = old
				writeJSON(w, 500, map[string]string{"error": "本地保存失败：" + err.Error()})
				return
			}
		}
		writeJSON(w, 200, a.publicLocked())
	})
	mux.HandleFunc("/api/chat/delete", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.busy {
			writeJSON(w, 409, map[string]string{"error": "任务进行中"})
			return
		}
		if a.chatLocked(req.ID) == nil {
			writeJSON(w, 404, map[string]string{"error": "对话不存在"})
			return
		}
		a.syncChatLocked()
		// If deleting the last chat creates a replacement blank, preserve
		// its deliberate edit permission rather than silently granting more.
		allowEdits := a.activeLocked().Config.AllowEdits
		a.clearChatUndoLocked(req.ID)
		for i, c := range a.state.Chats {
			if c.ID == req.ID {
				a.state.Chats = append(a.state.Chats[:i], a.state.Chats[i+1:]...)
				break
			}
		}
		if len(a.state.Chats) == 0 {
			cfg := defaultConfig()
			cfg.AllowEdits = allowEdits
			chat := &Chat{ID: randomToken(), Title: "新对话", Config: cfg, Updated: time.Now().UnixMilli(), Events: []Event{}}
			a.seedChatWorkspace(chat)
			a.state.Chats = append(a.state.Chats, chat)
		}
		if a.state.Active == req.ID {
			a.loadChatLocked(a.state.Chats[0].ID)
		}
		a.saveResponse(w)
	})
	mux.HandleFunc("/api/chat/settings", func(w http.ResponseWriter, r *http.Request) {
		var cfg Config
		if !decode(w, r, &cfg) {
			return
		}
		c, e := a.resolveSettingsConfig(cfg)
		if e != nil {
			writeJSON(w, 400, map[string]string{"error": e.Error()})
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.navigationLocked() || (cfg.ChatID != "" && cfg.ChatID != a.state.Active) {
			writeJSON(w, 409, map[string]string{"error": "任务进行中或对话已切换"})
			return
		}
		if chat := a.activeLocked(); chat != nil {
			next := safeConfig(c)
			// The active request has already captured Config. Workspace
			// changes still require the dedicated, idle-only selection route.
			if a.busy && next.Workspace != chat.Config.Workspace {
				writeJSON(w, 409, map[string]string{"error": "请在任务结束后修改工作区"})
				return
			}
			p := a.profileLocked(next.ProfileID)
			var oldBudgets map[string]ModelBudget
			budgetChanged := false
			if p != nil && p.ModelBudgets != nil && next.Model != "" {
				b := ModelBudget{next.Context, next.Output}
				old, ok := p.ModelBudgets[next.Model]
				changed := ok && old != b
				if !ok {
					other, found, conflict := a.savedModelBudgetLocked(p.ID, next.Model, chat)
					// Preserve legacy chat-local settings that disagreed at
					// migration. Explicit updates to an already managed model
					// still update its shared model budget.
					changed = !conflict && (!found || other == b)
				}
				if changed {
					oldBudgets = p.ModelBudgets
					p.ModelBudgets = cloneBudgets(oldBudgets)
					p.ModelBudgets[next.Model] = b
					budgetChanged = true
				}
			}
			if next != chat.Config || budgetChanged {
				old := chat.Config
				oldExplicit := chat.WorkspaceExplicit
				oldWorkspaceError := chat.WorkspaceError
				if next.Workspace != old.Workspace {
					chat.WorkspaceExplicit = true
					chat.WorkspaceError = ""
				}
				chat.Config = next
				if err := a.saveLocked(); err != nil {
					chat.Config = old
					chat.WorkspaceExplicit = oldExplicit
					chat.WorkspaceError = oldWorkspaceError
					if budgetChanged {
						p.ModelBudgets = oldBudgets
					}
					writeJSON(w, 500, map[string]string{"error": "本地保存失败：" + err.Error()})
					return
				}
			}
		}
		writeJSON(w, 200, a.publicLocked())
	})
	mux.HandleFunc("/api/profile/save", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			BaseURL  string `json:"baseURL"`
			Protocol string `json:"protocol"`
			Key      string `json:"key"`
			Clear    bool   `json:"clear"`
		}
		if !decode(w, r, &req) {
			return
		}
		key := strings.TrimSpace(req.Key)
		if len(key) > 4096 && !req.Clear {
			writeJSON(w, 400, map[string]string{"error": "密钥过长"})
			return
		}
		name := strings.TrimSpace(req.Name)
		if name == "" {
			writeJSON(w, 400, map[string]string{"error": "请输入连接名称"})
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.busy {
			writeJSON(w, 409, map[string]string{"error": "任务进行中"})
			return
		}
		var p *Profile
		oldCount := len(a.state.Profiles)
		if req.ID != "" {
			p = a.profileLocked(req.ID)
			if p == nil {
				writeJSON(w, 404, map[string]string{"error": "连接不存在"})
				return
			}
		}
		protocol := req.Protocol
		if protocol == "" && p != nil {
			protocol = effectiveProtocol(p.Protocol)
		}
		cc, e := cleanConfig(Config{BaseURL: req.BaseURL, Protocol: protocol})
		if e != nil {
			writeJSON(w, 400, map[string]string{"error": e.Error()})
			return
		}
		if p == nil {
			p = &Profile{ID: randomToken(), ModelBudgets: map[string]ModelBudget{}}
			a.state.Profiles = append(a.state.Profiles, p)
		}
		oldProfile := *p
		oldPending := a.state.OnboardingPending
		oldKey, hadKey := a.vault[p.ID]
		chat := a.activeLocked()
		var oldConfig Config
		if chat != nil {
			oldConfig = chat.Config
		}
		// Changing the endpoint must not carry an old credential or managed
		// model selection/budget to a new server, including inactive chats.
		changedEndpoint := p.BaseURL != "" && (p.BaseURL != cc.BaseURL || effectiveProtocol(p.Protocol) != cc.Protocol)
		oldOtherConfigs := map[*Chat]Config{}
		if changedEndpoint {
			for _, other := range a.state.Chats {
				if other != chat && other.Config.ProfileID == p.ID {
					oldOtherConfigs[other] = other.Config
					other.Config.Model = ""
					other.Config.Protocol = cc.Protocol
					if len(oldProfile.ModelBudgets) > 0 {
						other.Config.Context = defaultConfig().Context
						other.Config.Output = defaultConfig().Output
					}
				}
			}
			if chat != nil && chat.Config.ProfileID == p.ID && len(oldProfile.ModelBudgets) > 0 {
				chat.Config.Context = defaultConfig().Context
				chat.Config.Output = defaultConfig().Output
			}
			p.KeyCipher = nil
			delete(a.vault, p.ID)
			p.Models = nil
			p.SelectedModels = nil
			p.ModelBudgets = map[string]ModelBudget{}
		}
		p.Name = name
		p.BaseURL = cc.BaseURL
		p.Protocol = cc.Protocol
		if req.Clear {
			p.KeyCipher = nil
			delete(a.vault, p.ID)
		}
		if req.Key != "" && !req.Clear {
			a.vault[p.ID] = key
			ciphertext, err := protectKey(key)
			if err == nil {
				p.KeyCipher = ciphertext
			} else {
				p.KeyCipher = nil
			}
		}
		if chat != nil {
			if chat.Config.ProfileID != p.ID || changedEndpoint {
				chat.Config.Model = ""
			}
			chat.Config.ProfileID = p.ID
			chat.Config.Protocol = p.Protocol
			if chat.Config.Model == "" && len(p.SelectedModels) > 0 {
				chat.Config = applyNewModelBudget(chat.Config, p, p.SelectedModels[0])
			} else if chat.Config.Model == "" && len(p.Models) > 0 {
				chat.Config = applyNewModelBudget(chat.Config, p, p.Models[0].ID)
			}
		}
		a.state.OnboardingPending = false
		if err := a.saveLocked(); err != nil {
			a.state.OnboardingPending = oldPending
			*p = oldProfile
			a.state.Profiles = a.state.Profiles[:oldCount]
			if hadKey {
				a.vault[p.ID] = oldKey
			} else {
				delete(a.vault, p.ID)
			}
			if chat != nil {
				chat.Config = oldConfig
			}
			for other, old := range oldOtherConfigs {
				other.Config = old
			}
			writeJSON(w, 500, map[string]string{"error": "本地保存失败：" + err.Error()})
			return
		}
		a.invalidateOnboardingLocked()
		writeJSON(w, 200, a.publicLocked())
	})
	mux.HandleFunc("/api/profile/delete", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID      string `json:"id"`
			Confirm bool   `json:"confirm"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if !req.Confirm || a.busy || a.closing {
			writeJSON(w, 409, map[string]string{"error": "请在空闲时确认删除连接"})
			return
		}
		p := a.profileLocked(req.ID)
		if p == nil {
			writeJSON(w, 404, map[string]string{"error": "连接不存在"})
			return
		}
		oldProfiles := a.state.Profiles
		oldKey, hadKey := a.vault[p.ID]
		next := make([]*Profile, 0, len(oldProfiles)-1)
		for _, item := range oldProfiles {
			if item.ID != req.ID {
				next = append(next, item)
			}
		}
		oldConfigs := make(map[*Chat]Config)
		for _, chat := range a.state.Chats {
			if chat.Config.ProfileID == req.ID {
				oldConfigs[chat] = chat.Config
				chat.Config.ProfileID, chat.Config.Model = "", ""
				chat.Config.Protocol = protocolChat
			}
		}
		a.state.Profiles = next
		delete(a.vault, p.ID)
		if err := a.saveLocked(); err != nil {
			a.state.Profiles = oldProfiles
			if hadKey {
				a.vault[p.ID] = oldKey
			}
			for chat, cfg := range oldConfigs {
				chat.Config = cfg
			}
			writeJSON(w, 500, map[string]string{"error": "本地保存失败：" + err.Error()})
			return
		}
		writeJSON(w, 200, a.publicLocked())
	})
}
func (a *App) saveResponse(w http.ResponseWriter) {
	if e := a.saveLocked(); e != nil {
		writeJSON(w, 500, map[string]string{"error": "本地保存失败：" + e.Error()})
		return
	}
	writeJSON(w, 200, a.publicLocked())
}
