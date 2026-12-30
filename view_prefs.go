package main

import "net/http"

// Local presentation only: never included in model configuration or prompts.
type ViewPrefs struct {
	Theme string `json:"theme"`
	Panel string `json:"panel"`
}

func normalizeViewPrefs(p ViewPrefs) ViewPrefs {
	switch p.Theme {
	case "light", "dark", "system":
	default:
		p.Theme = "system"
	}
	switch p.Panel {
	case "open", "closed", "auto":
	default:
		p.Panel = "auto"
	}
	return p
}

func (a *App) viewPrefsAPI(w http.ResponseWriter, r *http.Request) {
	var p ViewPrefs
	if !decode(w, r, &p) {
		return
	}
	if normalizeViewPrefs(p) != p {
		writeJSON(w, 400, map[string]string{"error": "无效的界面设置"})
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closing {
		writeJSON(w, 409, map[string]string{"error": "应用正在关闭"})
		return
	}
	old := a.state.View
	if old != p {
		a.state.View = p
		if err := a.saveLocked(); err != nil {
			a.state.View = old
			writeJSON(w, 500, map[string]string{"error": "界面设置未保存"})
			return
		}
	}
	writeJSON(w, 200, p)
}
