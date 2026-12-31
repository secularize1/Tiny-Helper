package main

import (
	"context"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	releaseAPI     = "https://api.github.com/repos/secularize1/Tiny-Helper/releases/latest"
	releaseBase    = "https://github.com/secularize1/Tiny-Helper/releases/"
	maxUpdateBytes = 32 << 20
)

type releaseAsset struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	URL    string `json:"browser_download_url"`
	Digest string `json:"digest"`
}
type githubRelease struct {
	Tag        string         `json:"tag_name"`
	Draft      bool           `json:"draft"`
	Prerelease bool           `json:"prerelease"`
	Assets     []releaseAsset `json:"assets"`
}
type updateInfo struct {
	Current   string `json:"current"`
	Latest    string `json:"latest"`
	Available bool   `json:"available"`
	Supported bool   `json:"supported"`
	Size      int64  `json:"size,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Link      string `json:"link,omitempty"`
}

func versionParts(v string) ([3]int, bool) {
	var out [3]int
	p := strings.Split(v, ".")
	if len(p) != 3 {
		return out, false
	}
	for i, part := range p {
		if part == "" || len(part) > 6 || (len(part) > 1 && part[0] == '0') {
			return out, false
		}
		for _, c := range part {
			if c < '0' || c > '9' {
				return out, false
			}
		}
		n, e := strconv.Atoi(part)
		if e != nil {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
func newerVersion(new, old string) (bool, error) {
	n, ok := versionParts(new)
	o, ok2 := versionParts(old)
	if !ok || !ok2 {
		return false, errors.New("版本号不合法")
	}
	for i := range n {
		if n[i] != o[i] {
			return n[i] > o[i], nil
		}
	}
	return false, nil
}
func assetURL(v string) string { return releaseBase + "download/v" + v + "/TinyHelper.exe" }
func releaseInfo(r githubRelease, current string) (updateInfo, error) {
	u := updateInfo{Current: current, Supported: true}
	if r.Draft || r.Prerelease || !strings.HasPrefix(r.Tag, "v") {
		return u, errors.New("未发现可验证的公开开发版本")
	}
	u.Latest = strings.TrimPrefix(r.Tag, "v")
	newer, e := newerVersion(u.Latest, current)
	if e != nil {
		return u, e
	}
	u.Available = newer
	u.Link = releaseBase + "tag/" + r.Tag
	if !newer {
		return u, nil
	}
	for _, a := range r.Assets {
		if a.Name != "TinyHelper.exe" {
			continue
		}
		if u.SHA256 != "" {
			return u, errors.New("发布文件重复")
		}
		hash := strings.TrimPrefix(a.Digest, "sha256:")
		if a.Digest == hash || len(hash) != 64 || a.URL != assetURL(u.Latest) || a.Size < 1024 || a.Size > maxUpdateBytes {
			return u, errors.New("官方发布缺少有效的 EXE 校验信息")
		}
		if _, e = hex.DecodeString(hash); e != nil {
			return u, e
		}
		u.SHA256 = strings.ToLower(hash)
		u.Size = a.Size
	}
	if u.SHA256 == "" {
		return u, errors.New("最新发布尚无可验证的 Windows EXE")
	}
	return u, nil
}
func allowedUpdateURL(u *url.URL) bool {
	if u == nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Port() != "" {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "api.github.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
		return true
	}
	return false
}
func fileSHA(path string) (string, error) {
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func validateDownloadedUpdate(path string, u updateInfo) error {
	info, e := os.Stat(path)
	if e != nil || !info.Mode().IsRegular() || info.Size() != u.Size {
		return errors.New("更新文件大小不符")
	}
	hash, e := fileSHA(path)
	if e != nil || hash != u.SHA256 {
		return errors.New("更新 SHA256 校验失败")
	}
	f, e := pe.Open(path)
	if e != nil {
		return errors.New("更新文件不是有效的 Windows EXE")
	}
	defer f.Close()
	if f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 {
		return errors.New("更新文件不是 Windows x64")
	}
	h, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok || h.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		return errors.New("更新文件不是桌面应用")
	}
	return nil
}
func validateReceipt(dir, path string) error {
	if path == "" {
		return nil
	}
	d, e := filepath.Abs(dir)
	if e != nil {
		return e
	}
	p, e := filepath.Abs(path)
	if e != nil {
		return e
	}
	if !strings.EqualFold(filepath.Dir(p), d) || !strings.HasPrefix(filepath.Base(p), ".tinyhelper-ready-") || len(filepath.Base(p)) != len(".tinyhelper-ready-")+48 {
		return errors.New("无效更新回执路径")
	}
	if _, e = hex.DecodeString(strings.TrimPrefix(filepath.Base(p), ".tinyhelper-ready-")); e != nil {
		return e
	}
	return nil
}
func writeUpdateReceipt(path string) error {
	if path == "" {
		return nil
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	_, e = f.WriteString(version)
	ce := f.Close()
	if e != nil {
		return e
	}
	return ce
}

// Only official verified metadata is cached in memory, for the exact version
// and SHA256 the user confirmed. Nothing partial is persisted between runs.
// Internal dependency seam for actual local HTTP updater tests. Production
// never receives these operations from API input; nil uses native behavior.
type updateRuntime struct {
	Client func() *http.Client
	Target func() (string, error)
	Launch func(updatePlan) error
}

func (a *App) updaterClient() *http.Client {
	if a.updateRuntime != nil && a.updateRuntime.Client != nil {
		return a.updateRuntime.Client()
	}
	return updateClient()
}
func (a *App) updaterTarget() (string, error) {
	if a.updateRuntime != nil && a.updateRuntime.Target != nil {
		return a.updateRuntime.Target()
	}
	return os.Executable()
}
func (a *App) launchUpdate(plan updatePlan) error {
	if a.updateRuntime != nil && a.updateRuntime.Launch != nil {
		return a.updateRuntime.Launch(plan)
	}
	return startNativeUpdate(plan)
}

type cachedUpdate struct {
	Info    updateInfo
	Checked time.Time
}
type updateProgress struct {
	RequestID   string `json:"requestID,omitempty"`
	Active      bool   `json:"active"`
	Cancellable bool   `json:"cancellable"`
	Phase       string `json:"phase"`
	Received    int64  `json:"received"`
	Total       int64  `json:"total"`
	Attempt     int    `json:"attempt"`
	MaxAttempts int    `json:"maxAttempts"`
	Resuming    bool   `json:"resuming"`
	RetryInMS   int64  `json:"retryInMS"`
	Message     string `json:"message"`
	Code        string `json:"code,omitempty"`
}

func updateFailure(w http.ResponseWriter, err error) {
	e := updateErrorInfo(err)
	status := 400
	switch e.code {
	case "network", "rate_limited", "http":
		status = 502
	case "cancelled", "release_changed":
		status = 409
	}
	payload := map[string]any{"error": e.Error(), "code": e.code}
	if e.retryAfter > 0 {
		payload["retryAfter"] = int64((e.retryAfter + time.Second - 1) / time.Second)
	}
	writeJSON(w, status, payload)
}
func (a *App) updateAPI(mux *http.ServeMux) {
	mux.HandleFunc("/api/update/check", func(w http.ResponseWriter, r *http.Request) {
		if !a.canUpdate {
			writeJSON(w, 200, updateInfo{Current: version, Supported: false})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		client := a.updaterClient()
		defer client.CloseIdleConnections()
		u, e := fetchLatestUpdate(ctx, client)
		if e != nil {
			updateFailure(w, e)
			return
		}
		a.mu.Lock()
		a.updateCache = &cachedUpdate{Info: u, Checked: time.Now()}
		a.mu.Unlock()
		writeJSON(w, 200, u)
	})
	mux.HandleFunc("/api/update/progress", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		p := a.updateProgress
		a.mu.Unlock()
		if p.Phase == "" {
			p.Phase = "idle"
		}
		writeJSON(w, 200, p)
	})
	mux.HandleFunc("/api/update/cancel", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			RequestID string `json:"requestID"`
		}
		if !decode(w, r, &req) {
			return
		}
		a.mu.Lock()
		can := a.updateCancel != nil && a.updateProgress.Active && a.updateProgress.Cancellable && req.RequestID != "" && req.RequestID == a.updateProgress.RequestID
		if can {
			a.updateProgress.Cancellable = false
			a.updateProgress.Message = "正在取消更新"
			a.updateCancel()
		}
		a.mu.Unlock()
		writeJSON(w, 200, map[string]bool{"cancelled": can})
	})
	mux.HandleFunc("/api/update/apply", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Confirm   bool   `json:"confirm"`
			Version   string `json:"version"`
			SHA256    string `json:"sha256"`
			RequestID string `json:"requestID"`
		}
		if !decode(w, r, &req) {
			return
		}
		if !a.canUpdate || !req.Confirm {
			updateFailure(w, updateProblem("unsupported", "仅 Windows 桌面应用可在确认后更新"))
			return
		}
		if req.RequestID == "" {
			req.RequestID = randomToken()
		}
		if len(req.RequestID) > 128 || strings.ContainsAny(req.RequestID, "\r\n\x00") {
			updateFailure(w, updateProblem("invalid_request", "更新任务编号无效"))
			return
		}
		if newer, e := newerVersion(req.Version, version); e != nil || !newer || len(req.SHA256) != 64 || strings.ToLower(req.SHA256) != req.SHA256 {
			updateFailure(w, updateProblem("release_changed", "更新版本已变化，请重新检查"))
			return
		}
		if _, e := hex.DecodeString(req.SHA256); e != nil {
			updateFailure(w, updateProblem("release_changed", "更新校验信息无效，请重新检查"))
			return
		}
		a.mu.Lock()
		if a.busy || a.closing || a.storePath == "" {
			a.mu.Unlock()
			writeJSON(w, 409, map[string]string{"error": "请先完成当前任务", "code": "busy"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), updateTotalTimeout)
		defer cancel()
		a.busy = true
		a.updateCancel = cancel
		a.updateProgress = updateProgress{RequestID: req.RequestID, Active: true, Cancellable: true, Phase: "checking", Message: "正在确认官方更新版本"}
		dir := filepath.Dir(a.storePath)
		var u updateInfo
		if cache := a.updateCache; cache != nil && time.Since(cache.Checked) >= 0 && time.Since(cache.Checked) <= metadataFreshness && cache.Info.Current == version && cache.Info.Available && cache.Info.Latest == req.Version && cache.Info.SHA256 == req.SHA256 {
			u = cache.Info
		}
		e := a.saveLocked()
		a.mu.Unlock()
		success := false
		defer func() {
			a.mu.Lock()
			a.updateCancel = nil
			if !success {
				a.busy = false
			}
			a.mu.Unlock()
		}()
		report := func(p updateProgress) {
			a.mu.Lock()
			defer a.mu.Unlock()
			if ctx.Err() != nil {
				return
			}
			p.RequestID = req.RequestID
			p.Active = true
			p.Cancellable = true
			a.updateProgress = p
		}
		fail := func(err error) {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			ue := updateErrorInfo(err)
			a.mu.Lock()
			a.updateProgress.Active = false
			a.updateProgress.Cancellable = false
			a.updateProgress.Phase = "error"
			if ue.code == "cancelled" {
				a.updateProgress.Phase = "cancelled"
			}
			a.updateProgress.Message = ue.Error()
			a.updateProgress.Code = ue.code
			a.mu.Unlock()
			updateFailure(w, ue)
		}
		if e != nil {
			fail(e)
			return
		}
		client := a.updaterClient()
		defer client.CloseIdleConnections()
		if !u.Available {
			u, e = fetchLatestUpdateProgress(ctx, client, report)
			if e != nil {
				fail(e)
				return
			}
		}
		if !u.Available || u.Latest != req.Version || u.SHA256 != req.SHA256 {
			fail(updateProblem("release_changed", "更新版本已变化，请重新检查"))
			return
		}
		target, e := a.updaterTarget()
		if e != nil {
			fail(e)
			return
		}
		target, e = filepath.EvalSymlinks(target)
		if e != nil || !strings.EqualFold(filepath.Ext(target), ".exe") {
			fail(updateProblem("local_io", "无法确认当前 EXE 路径"))
			return
		}
		before, e := fileSHA(target)
		if e != nil {
			fail(e)
			return
		}
		stage, e := stageUpdateProgress(ctx, client, target, u, report)
		if e != nil {
			fail(e)
			return
		}
		defer func() {
			if !success {
				_ = os.Remove(stage)
			}
		}()
		nonce := randomToken()
		plan := updatePlan{Target: target, Stage: stage, Backup: filepath.Join(filepath.Dir(target), ".tinyhelper-backup-"+nonce+".tmp"), Receipt: filepath.Join(dir, ".tinyhelper-ready-"+nonce), Expected: u.SHA256, Original: before, Version: u.Latest, DataDir: dir, ParentPID: os.Getpid()}
		// Cancel and native handoff are serialized under the same lock. After the
		// native process is started the user-confirmed update is committed; an
		// HTTP disconnect must not delete the verified stage or interrupt rollback.
		a.mu.Lock()
		if ctx.Err() != nil || a.closing {
			a.mu.Unlock()
			fail(context.Canceled)
			return
		}
		a.updateProgress.Phase = "restarting"
		a.updateProgress.Cancellable = false
		a.updateProgress.Message = "校验完成，正在启动安全更新"
		e = a.launchUpdate(plan)
		if e == nil {
			success = true
			a.closing = true
		}
		a.mu.Unlock()
		if e != nil {
			fail(e)
			return
		}
		writeJSON(w, 200, map[string]bool{"restarting": true})
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
		go func() { time.Sleep(700 * time.Millisecond); close(a.updateExit) }()
	})
}

type updatePlan struct {
	Target, Stage, Backup, Receipt, Expected, Original, Version, DataDir string
	ParentPID                                                            int
}
