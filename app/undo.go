package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Undo backups are intentionally memory-only, bounded across all chats.
const maxUndoBytes = 8 << 20
const maxUndoEntries = 12

type UndoCandidate struct {
	Root, Path, Before string
	AfterHash          [32]byte
	AfterInfo          os.FileInfo
	BeforeMode         fs.FileMode
	Existed            bool
}
type undoEntry struct {
	ID, ChatID, Workspace string
	UndoCandidate
}

func undoPathKey(root, path string) string {
	p := filepath.Clean(filepath.Join(root, filepath.FromSlash(path)))
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}
func (a *App) registerUndo(workspace string, c UndoCandidate) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	// Later successful writes invalidate earlier backups of that actual path.
	key := undoPathKey(c.Root, c.Path)
	for i := len(a.undoEntries) - 1; i >= 0; i-- {
		if undoPathKey(a.undoEntries[i].Root, a.undoEntries[i].Path) == key {
			a.removeUndoLocked(i)
		}
	}
	if !c.Existed || c.AfterInfo == nil || !c.AfterInfo.Mode().IsRegular() || len(c.Before) > maxUndoBytes {
		return ""
	}
	chat := a.workingChatLocked()
	if chat == nil {
		return ""
	}
	for len(a.undoEntries) >= maxUndoEntries || a.undoBytes+len(c.Before) > maxUndoBytes {
		a.removeUndoLocked(0)
	}
	id := randomToken()
	a.undoEntries = append(a.undoEntries, undoEntry{ID: id, ChatID: chat.ID, Workspace: workspace, UndoCandidate: c})
	a.undoBytes += len(c.Before)
	return id
}
func (a *App) removeUndoLocked(i int) {
	a.undoBytes -= len(a.undoEntries[i].Before)
	copy(a.undoEntries[i:], a.undoEntries[i+1:])
	a.undoEntries[len(a.undoEntries)-1] = undoEntry{}
	a.undoEntries = a.undoEntries[:len(a.undoEntries)-1]
}
func (a *App) clearChatUndoLocked(id string) {
	for i := len(a.undoEntries) - 1; i >= 0; i-- {
		if a.undoEntries[i].ChatID == id {
			a.removeUndoLocked(i)
		}
	}
}
func (a *App) undoIDsLocked(chat *Chat) []string {
	var ids []string
	if chat == nil || chat.Config.Mode == "chat" {
		return ids
	}
	for _, e := range a.undoEntries {
		if e.ChatID == chat.ID && e.Workspace == chat.Config.Workspace {
			ids = append(ids, e.ID)
		}
	}
	return ids
}

// File.Stat captures the Windows file ID from an open handle rather than
// lazily resolving a pathname when SameFile is first called.
func snapshotFileInfo(path string) (os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

// Compare identity, metadata and bytes before writing, then again immediately
// before the temp file replaces the target. No rollback of shell side effects,
// deleted files, newly created files, or later user modifications.
func verifyUndoTarget(ctx context.Context, w *Workspace, e undoEntry) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if w.root != e.Root {
		return "", "", errors.New("工作区已变更")
	}
	path, err := w.resolve(e.Path, false)
	if err != nil || undoPathKey(w.root, e.Path) != undoPathKey(w.root, relativePath(w.root, path)) {
		return "", "", errors.New("文件路径已变更，无法撤销")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || e.AfterInfo == nil {
		return "", "", errors.New("文件已被修改或替换，未进行撤销")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	info, err = f.Stat()
	unchanged := func(info os.FileInfo) bool {
		return info != nil && info.Mode().IsRegular() && os.SameFile(info, e.AfterInfo) && info.Mode().Perm() == e.AfterInfo.Mode().Perm() && info.ModTime().Equal(e.AfterInfo.ModTime())
	}
	if err != nil || !unchanged(info) {
		return "", "", errors.New("文件已被修改、替换或权限变化，未进行撤销")
	}
	const maxSize = 2 << 20
	b, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil || len(b) > maxSize || sha256.Sum256(b) != e.AfterHash {
		return "", "", errors.New("文件内容已变化，未进行撤销")
	}
	after, err := f.Stat()
	if err != nil || !unchanged(after) {
		return "", "", errors.New("文件读取时发生变化，未进行撤销")
	}
	current := string(b)
	return path, current, nil
}
func relativePath(root, path string) string {
	p, e := filepath.Rel(root, path)
	if e != nil {
		return ""
	}
	return p
}

func (a *App) undoAPI(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChatID  string `json:"chatID"`
		UndoID  string `json:"undoID"`
		Confirm bool   `json:"confirm"`
	}
	if !decode(w, r, &req) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	chat := a.activeLocked()
	if !req.Confirm || a.busy || a.closing || chat == nil || chat.ID != req.ChatID || chat.Config.Mode == "chat" {
		writeJSON(w, 409, map[string]string{"error": "请在空闲的当前 Agent 对话中确认撤销"})
		return
	}
	index := -1
	for i, e := range a.undoEntries {
		if e.ID == req.UndoID && e.ChatID == chat.ID && e.Workspace == chat.Config.Workspace {
			index = i
			break
		}
	}
	if index < 0 {
		writeJSON(w, 409, map[string]string{"error": "撤销已失效：仅支持本次应用会话的最近文件修改"})
		return
	}
	entry := a.undoEntries[index]
	ws, err := newWorkspace(chat.Config.Workspace, 5000, 5)
	if err != nil {
		writeJSON(w, 409, map[string]string{"error": "工作区不可用，未进行撤销"})
		return
	}
	path, current, err := verifyUndoTarget(r.Context(), ws, entry)
	if err != nil {
		a.removeUndoLocked(index)
		writeJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	// Do not modify a file if the local audit store is already unavailable.
	if err = a.saveLocked(); err != nil {
		writeJSON(w, 500, map[string]string{"error": "无法保存本地记录，未进行撤销"})
		return
	}
	change, diff := describeChange(current, entry.Before, false)
	if err = atomicWriteChecked(path, entry.Before, entry.BeforeMode, func() error { _, _, e := verifyUndoTarget(r.Context(), ws, entry); return e }); err != nil {
		writeJSON(w, 409, map[string]string{"error": "撤销失败：" + err.Error()})
		return
	}
	a.removeUndoLocked(index)
	label := entry.Path
	for _, key := range a.vault {
		if key != "" {
			diff = strings.ReplaceAll(diff, key, "[key]")
			label = strings.ReplaceAll(label, key, "[key]")
		}
	}
	chat.Events = append(chat.Events, Event{Kind: "file_undo", Path: label, Text: diff, Change: &change, ID: entry.ID})
	chat.Updated = time.Now().UnixMilli()
	if a.project == ws.root {
		a.history = trimOldTurns(append(a.history, Message{Role: "user", Content: fmt.Sprintf("[本地用户操作] 已撤销 %q 的最近文件修改；继续任务前重新读取，不要自动重做。", label)}, Message{Role: "assistant", Content: "已记录本地撤销。"}), chat.Config.Context)
		a.syncChatLocked()
	}
	warning := ""
	if err = a.saveLocked(); err != nil {
		warning = "文件已恢复，但本地历史保存失败，请检查存储"
	}
	writeJSON(w, 200, map[string]any{"state": a.publicLocked(), "warning": warning})
}
