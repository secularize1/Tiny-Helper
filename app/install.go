package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func usableInstallWorkspace(path string) string {
	path = strings.TrimSpace(path)
	if path == "" || !filepath.IsAbs(path) {
		return ""
	}
	path = filepath.Clean(path)
	if filepath.Dir(path) == path {
		return ""
	}
	real, e := filepath.EvalSymlinks(path)
	if e != nil || !filepath.IsAbs(real) || filepath.Dir(real) == real {
		return ""
	}
	info, e := os.Stat(real)
	if e != nil || !info.IsDir() {
		return ""
	}
	return path
}

// Try the preferred default first. If the drive or folder is unavailable,
// leave any existing files untouched and try the next user's documents path.
func createDefaultWorkspace(candidates ...string) string {
	for _, path := range candidates {
		if !filepath.IsAbs(path) || filepath.Dir(filepath.Clean(path)) == filepath.Clean(path) {
			continue
		}
		if e := os.MkdirAll(path, 0700); e == nil {
			if usable := usableInstallWorkspace(path); usable != "" {
				return usable
			}
		}
	}
	return ""
}

// Identify a previous implicit shared root even if a Windows short path or
// junction gives the same directory a different spelling.
func sameDefaultDirectory(a, b string) bool {
	if samePath(a, b) {
		return true
	}
	x, e := os.Stat(a)
	if e != nil {
		return false
	}
	y, e := os.Stat(b)
	return e == nil && x.IsDir() && y.IsDir() && os.SameFile(x, y)
}

func unusedImplicitWorkspace(c *Chat) bool {
	return c != nil && !c.WorkspaceExplicit && len(c.Events) == 0 && len(c.History) == 0
}

// Each automatically selected workspace is a new directory under the app
// root, never the shared root or an existing folder owned by somebody else.
func createChatWorkspace(path, id string, updated int64) (string, error) {
	if id == "" || usableInstallWorkspace(path) == "" {
		return "", errors.New("默认目录不可用")
	}
	resolved, e := filepath.EvalSymlinks(path)
	if e != nil || !filepath.IsAbs(resolved) || filepath.Dir(resolved) == resolved {
		return "", errors.New("无法解析默认目录")
	}
	root, e := os.OpenRoot(resolved)
	if e != nil {
		return "", e
	}
	defer root.Close()
	created := time.Now()
	if updated > 0 {
		created = time.UnixMilli(updated).Local()
	}
	date := created.Format("2006-01-02")
	if e = root.Mkdir(date, 0700); e != nil && !os.IsExist(e) {
		return "", e
	}
	dateInfo, e := root.Lstat(date)
	if e != nil || !dateInfo.IsDir() {
		return "", errors.New("日期目录不是实体文件夹")
	}
	linked, e := isUninstallLink(filepath.Join(resolved, date), dateInfo)
	if e != nil || linked {
		return "", errors.New("日期目录是链接或重解析点")
	}
	day, e := root.OpenRoot(date)
	if e != nil {
		return "", e
	}
	defer day.Close()
	opened, e := day.Stat(".")
	if e != nil || !os.SameFile(dateInfo, opened) {
		return "", errors.New("日期目录已变更")
	}
	prefix := chatWorkspacePrefix(id)
	for attempt := 1; attempt <= 32; attempt++ {
		name := prefix
		if attempt > 1 {
			name += fmt.Sprintf("-%d", attempt)
		}
		if e = day.Mkdir(name, 0700); os.IsExist(e) {
			continue
		} else if e != nil {
			return "", e
		}
		// A pre-existing folder is never removed/reused. Confirm identity and
		// resolved path before committing the fresh directory to the chat.
		full := filepath.Join(resolved, date, name)
		info, e := day.Lstat(name)
		if e != nil || !info.IsDir() {
			return "", errors.New("新工作区不是实体文件夹")
		}
		linked, e := isUninstallLink(full, info)
		if e != nil || linked {
			return "", errors.New("新工作区是链接或重解析点")
		}
		real, e := filepath.EvalSymlinks(full)
		if e != nil || !samePath(full, real) || !containedPath(resolved, real) {
			return "", errors.New("新工作区超出默认目录")
		}
		actual, e := os.Stat(real)
		if e != nil || !os.SameFile(info, actual) {
			return "", errors.New("新工作区已变更")
		}
		finalDate, e := root.Lstat(date)
		if e != nil || !os.SameFile(dateInfo, finalDate) {
			return "", errors.New("日期目录已变更")
		}
		return real, nil
	}
	return "", errors.New("无法生成唯一工作区")
}

// This is presentation metadata only; it neither grants access nor creates
// or relocates a directory. Explicitly selected folders keep their own name.
func chatWorkspacePrefix(id string) string {
	hash := sha256.Sum256([]byte(id))
	return fmt.Sprintf("chat-%x", hash[:10])
}

func autoDialogueWorkspace(c *Chat) bool {
	if c == nil || c.WorkspaceExplicit || c.ID == "" || c.Config.Workspace == "" {
		return false
	}
	path := filepath.Clean(c.Config.Workspace)
	if _, err := time.Parse("2006-01-02", filepath.Base(filepath.Dir(path))); err != nil {
		return false
	}
	name, prefix := filepath.Base(path), chatWorkspacePrefix(c.ID)
	if name == prefix {
		return true
	}
	if !strings.HasPrefix(name, prefix+"-") {
		return false
	}
	suffix := strings.TrimPrefix(name, prefix+"-")
	n, err := strconv.Atoi(suffix)
	return err == nil && n >= 2 && n <= 32 && strconv.Itoa(n) == suffix
}

// Seed only unused and unselected conversations. An old implicit shared
// default may be migrated, but existing work and explicit choices
// are never moved or deleted. On failure leave the workspace unselected.
func seedInstallWorkspace(c *Chat, path string) {
	if !unusedImplicitWorkspace(c) || path == "" {
		return
	}
	if c.Config.Workspace != "" && !sameDefaultDirectory(c.Config.Workspace, path) {
		return
	}
	c.Config.Workspace = ""
	if selected, e := createChatWorkspace(path, c.ID, c.Updated); e == nil {
		c.Config.Workspace = selected
		c.WorkspaceError = ""
	} else {
		c.WorkspaceError = "无法自动创建独立工作区，请手动选择文件夹。"
	}
}

func (a *App) seedChatWorkspace(c *Chat) {
	seedInstallWorkspace(c, a.defaultWorkspace)
	if a.requireWorkspace && a.defaultWorkspace == "" && unusedImplicitWorkspace(c) && c.Config.Workspace == "" {
		c.WorkspaceError = "默认工作区目录不可用，请手动选择文件夹。"
	}
}
