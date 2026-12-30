package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type FileReference struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}
type FilePickerResults struct {
	Files   []FileReference `json:"files"`
	Limited bool            `json:"limited"`
}

func pickerSkipDir(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case ".cache", ".codex", ".agents", ".tox", ".mypy_cache", ".pytest_cache", ".pnpm-store", "dist", "build", "obj":
		return true
	}
	return skipDir(name)
}

// Only collect names and sizes. No contents, no model calls, no traversal of
// dependency or sensitive directories, and no following symlinks.
func (w *Workspace) pickFiles(ctx context.Context, query string, limit, maxVisited int) (FilePickerResults, error) {
	out := FilePickerResults{Files: []FileReference{}}
	if len(query) > 256 {
		return out, errors.New("搜索词过长")
	}
	if secretName(filepath.Base(w.root)) {
		return out, errors.New("不能列出敏感目录")
	}
	query = strings.ToLower(strings.ReplaceAll(strings.TrimSpace(query), "\\", "/"))
	visited := 0
	dirs := []string{w.root}
	sortResults := func() { sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Path < out.Files[j].Path }) }
	for len(dirs) > 0 {
		dir := dirs[0]
		dirs = dirs[1:]
		if dir != w.root {
			rel, e := filepath.Rel(w.root, dir)
			if e != nil {
				continue
			}
			resolved, e := w.resolve(rel, false)
			if e != nil || resolved != dir {
				continue
			}
		}
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				out.Limited = true
				sortResults()
				return out, nil
			}
			return out, err
		}
		f, err := os.Open(dir)
		if err != nil {
			if dir == w.root {
				return out, err
			}
			continue
		}
		// Read in small batches instead of WalkDir's full sorted directory
		// listings. The queue and memory use are bounded by maxVisited.
		for {
			entries, readErr := f.ReadDir(128)
			for _, d := range entries {
				if err := ctx.Err(); err != nil {
					_ = f.Close()
					if errors.Is(err, context.DeadlineExceeded) {
						out.Limited = true
						sortResults()
						return out, nil
					}
					return out, err
				}
				visited++
				if visited > maxVisited {
					_ = f.Close()
					out.Limited = true
					sortResults()
					return out, nil
				}
				if secretName(d.Name()) || d.Type()&os.ModeSymlink != 0 {
					continue
				}
				p := filepath.Join(dir, d.Name())
				rel, e := filepath.Rel(w.root, p)
				if e != nil || !safeParts(rel) {
					continue
				}
				if d.IsDir() {
					if !pickerSkipDir(d.Name()) {
						dirs = append(dirs, p)
					}
					continue
				}
				path := filepath.ToSlash(rel)
				if !d.Type().IsRegular() || len(path) > 1024 || !strings.Contains(strings.ToLower(path), query) {
					continue
				}
				resolved, e := w.resolve(rel, false)
				if e != nil || resolved != p {
					continue
				}
				info, e := d.Info()
				if e != nil || !info.Mode().IsRegular() {
					continue
				}
				if len(out.Files) >= limit {
					_ = f.Close()
					out.Limited = true
					sortResults()
					return out, nil
				}
				out.Files = append(out.Files, FileReference{Path: path, Size: info.Size()})
			}
			if readErr != nil {
				if dir == w.root && !errors.Is(readErr, io.EOF) {
					_ = f.Close()
					return out, readErr
				}
				break
			}
			// Avoid spinning on a filesystem which returns no entries.
			if len(entries) == 0 {
				break
			}
		}
		_ = f.Close()
	}
	sortResults()
	return out, nil
}

func (a *App) filePickerAPI(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChatID string `json:"chatID"`
		Query  string `json:"query"`
	}
	if !decode(w, r, &req) {
		return
	}
	a.mu.Lock()
	chat := a.activeLocked()
	if a.busy || a.closing || chat == nil || req.ChatID == "" || chat.ID != req.ChatID || chat.Config.Mode == "chat" {
		a.mu.Unlock()
		writeJSON(w, 409, map[string]string{"error": "请在空闲的 Agent 对话中选择文件"})
		return
	}
	root := chat.Config.Workspace
	a.mu.Unlock()
	ws, e := newWorkspace(root, 5000, 5)
	if e != nil {
		writeJSON(w, 400, map[string]string{"error": e.Error()})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	result, e := ws.pickFiles(ctx, req.Query, 200, 20000)
	if e != nil {
		writeJSON(w, 400, map[string]string{"error": e.Error()})
		return
	}
	a.mu.Lock()
	current := a.activeLocked()
	valid := !a.busy && !a.closing && current != nil && current.ID == req.ChatID && current.Config.Workspace == root && current.Config.Mode != "chat"
	a.mu.Unlock()
	if !valid {
		writeJSON(w, 409, map[string]string{"error": "工作区或对话已变更，请重新选择"})
		return
	}
	writeJSON(w, 200, result)
}
