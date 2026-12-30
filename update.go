package main

import (
	"context"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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
func updateClient() *http.Client {
	return &http.Client{Timeout: 120 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !allowedUpdateURL(req.URL) {
			return errors.New("更新下载重定向不可信")
		}
		return nil
	}}
}
func updateGET(ctx context.Context, c *http.Client, source string) (*http.Response, error) {
	u, e := url.Parse(source)
	if e != nil || !allowedUpdateURL(u) {
		return nil, errors.New("更新地址不可信")
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, source, nil)
	if e != nil {
		return nil, e
	}
	req.Header.Set("User-Agent", "Tiny-Helper/"+version)
	if u.Hostname() == "api.github.com" {
		req.Header.Set("Accept", "application/vnd.github+json")
	} else {
		req.Header.Set("Accept", "application/octet-stream")
	}
	r, e := c.Do(req)
	if e != nil {
		return nil, e
	}
	if r.StatusCode != http.StatusOK {
		r.Body.Close()
		return nil, fmt.Errorf("GitHub 更新请求 HTTP %d", r.StatusCode)
	}
	return r, nil
}
func fetchLatestUpdate(ctx context.Context, c *http.Client) (updateInfo, error) {
	r, e := updateGET(ctx, c, releaseAPI)
	if e != nil {
		return updateInfo{}, e
	}
	defer r.Body.Close()
	b, e := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
	if e != nil || len(b) > 1<<20 {
		return updateInfo{}, errors.New("更新元数据无效")
	}
	var release githubRelease
	if e = json.Unmarshal(b, &release); e != nil {
		return updateInfo{}, e
	}
	return releaseInfo(release, version)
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
func stageUpdate(ctx context.Context, c *http.Client, target string, u updateInfo) (name string, err error) {
	if !u.Available || u.Size < 1024 || u.Size > maxUpdateBytes || len(u.SHA256) != 64 {
		return "", errors.New("更新信息无效")
	}
	r, e := updateGET(ctx, c, assetURL(u.Latest))
	if e != nil {
		return "", e
	}
	defer r.Body.Close()
	if r.ContentLength >= 0 && r.ContentLength != u.Size {
		return "", errors.New("更新下载大小不符")
	}
	f, e := os.CreateTemp(filepath.Dir(target), ".tinyhelper-update-*.tmp")
	if e != nil {
		return "", fmt.Errorf("无法写入当前 EXE 所在目录：%w", e)
	}
	name = f.Name()
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(name)
		}
	}()
	_, e = io.Copy(f, io.LimitReader(r.Body, u.Size+1))
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return name, e
	}
	if closeErr != nil {
		return name, closeErr
	}
	if e = validateDownloadedUpdate(name, u); e != nil {
		return name, e
	}
	return name, nil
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
func (a *App) updateAPI(mux *http.ServeMux) {
	mux.HandleFunc("/api/update/check", func(w http.ResponseWriter, r *http.Request) {
		if !a.canUpdate {
			writeJSON(w, 200, updateInfo{Current: version, Supported: false})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		u, e := fetchLatestUpdate(ctx, updateClient())
		if e != nil {
			writeJSON(w, 502, map[string]string{"error": e.Error()})
			return
		}
		writeJSON(w, 200, u)
	})
	mux.HandleFunc("/api/update/apply", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Confirm bool   `json:"confirm"`
			Version string `json:"version"`
			SHA256  string `json:"sha256"`
		}
		if !decode(w, r, &req) {
			return
		}
		if !a.canUpdate || !req.Confirm {
			writeJSON(w, 400, map[string]string{"error": "仅 Windows 桌面应用可在确认后更新"})
			return
		}
		a.mu.Lock()
		if a.busy || a.closing || a.storePath == "" {
			a.mu.Unlock()
			writeJSON(w, 409, map[string]string{"error": "请先完成当前任务"})
			return
		}
		a.busy = true
		dir := filepath.Dir(a.storePath)
		e := a.saveLocked()
		a.mu.Unlock()
		success := false
		defer func() {
			if !success {
				a.mu.Lock()
				a.busy = false
				a.mu.Unlock()
			}
		}()
		fail := func(e error) { writeJSON(w, 400, map[string]string{"error": e.Error()}) }
		if e != nil {
			fail(e)
			return
		}
		c := updateClient()
		u, e := fetchLatestUpdate(r.Context(), c)
		if e != nil {
			fail(e)
			return
		}
		if !u.Available || u.Latest != req.Version || u.SHA256 != req.SHA256 {
			fail(errors.New("更新版本已变化，请重新检查"))
			return
		}
		target, e := os.Executable()
		if e != nil {
			fail(e)
			return
		}
		target, e = filepath.EvalSymlinks(target)
		if e != nil || !strings.EqualFold(filepath.Ext(target), ".exe") {
			fail(errors.New("无法确认当前 EXE 路径"))
			return
		}
		before, e := fileSHA(target)
		if e != nil {
			fail(e)
			return
		}
		stage, e := stageUpdate(r.Context(), c, target, u)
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
		if e = startNativeUpdate(plan); e != nil {
			fail(e)
			return
		}
		success = true
		a.mu.Lock()
		a.closing = true
		a.mu.Unlock()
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
