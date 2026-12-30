package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

var (
	ownedStateTemp     = regexp.MustCompile(`^\.tiny-helper-[0-9]+$`)
	ownedReceipt       = regexp.MustCompile(`^\.tinyhelper-ready-[a-f0-9]{48}$`)
	ownedUpdaterTemp   = regexp.MustCompile(`^\.tinyhelper-update-[0-9]+\.tmp$`)
	ownedUpdaterBackup = regexp.MustCompile(`^\.tinyhelper-backup-[a-f0-9]{48}\.tmp(?:\.failed)?$`)
)

func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
func containedPath(root, p string) bool {
	r, e := filepath.Rel(root, p)
	return e == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) && !filepath.IsAbs(r)
}
func pathsOverlap(a, b string) bool { return containedPath(a, b) || containedPath(b, a) }

// Do not traverse a reparse point/symlink during cleanup, even when it
// happens to have the name of a WebView cache directory. Unlinking a child
// link does not touch its destination.
func removeOwnedTree(path string) error {
	info, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	link, e := isUninstallLink(path, info)
	if e != nil {
		return e
	}
	if link || !info.IsDir() {
		return os.Remove(path)
	}
	entries, e := os.ReadDir(path)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		if e = removeOwnedTree(filepath.Join(path, entry.Name())); e != nil {
			return e
		}
	}
	return os.Remove(path)
}
func safeCleanupRoot(path string) (bool, error) {
	info, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if !info.IsDir() {
		return false, errors.New("拒绝清理非目录的数据路径")
	}
	abs, e := filepath.Abs(path)
	if e != nil {
		return false, e
	}
	// Windows may spell an ordinary path using an 8.3 short name.
	// EvalSymlinks expands that spelling even when there is no link.
	// Inspect the actual entries instead, including every ancestor.
	for p := abs; ; p = filepath.Dir(p) {
		info, e := os.Lstat(p)
		if e != nil {
			return false, e
		}
		link, e := isUninstallLink(p, info)
		if e != nil {
			return false, e
		}
		if link || !info.IsDir() {
			return false, errors.New("拒绝递归清理经过链接重定向的目录")
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	return true, nil
}

// Read only the workspace metadata needed to protect project folders.
// A malformed state is never a reason to recurse into unknown user data.
func readUninstallWorkspaces(root, defaultWorkspace string) ([]string, error) {
	var paths []string
	add := func(p string) {
		if p != "" && filepath.IsAbs(p) {
			paths = append(paths, filepath.Clean(p))
			if resolved, e := filepath.EvalSymlinks(p); e == nil && !samePath(resolved, p) {
				paths = append(paths, resolved)
			}
		}
	}
	add(defaultWorkspace)
	path := filepath.Join(root, "state.json")
	info, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return paths, nil
	}
	if e != nil {
		return paths, e
	}
	link, e := isUninstallLink(path, info)
	if e != nil || link || !info.Mode().IsRegular() {
		return paths, errors.New("无法安全读取工作区记录")
	}
	f, e := os.Open(path)
	if e != nil {
		return paths, e
	}
	defer f.Close()
	const limit = 64 << 20
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if e != nil || len(b) > limit {
		return paths, errors.New("工作区记录无法安全读取")
	}
	var state struct {
		Chats []struct {
			Config struct {
				Workspace string `json:"workspace"`
			} `json:"config"`
		} `json:"chats"`
	}
	if e = json.Unmarshal(b, &state); e != nil {
		return paths, e
	}
	for _, c := range state.Chats {
		add(c.Config.Workspace)
	}
	return paths, nil
}
func protectOwnedCache(root, cache string, workspaces []string) bool {
	for _, p := range workspaces {
		// A broad parent project does not own the application's data. But an
		// explicitly selected folder inside the app data root can be a real
		// user project; never recurse into an overlapping cache.
		if containedPath(root, p) && pathsOverlap(cache, p) {
			return true
		}
	}
	return false
}
func removeManagedFile(path string) error {
	info, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	link, e := isUninstallLink(path, info)
	if e != nil {
		return e
	}
	if !link && !info.Mode().IsRegular() {
		return fmt.Errorf("保留非普通文件 %s", filepath.Base(path))
	}
	return os.Remove(path)
}

// Only recognized app-owned names may be removed. Unknown files and all
// workspaces survive. The caller holds the application data-directory lock.
func cleanOwnedAppData(root string, purge bool, defaultWorkspace string) error {
	ok, e := safeCleanupRoot(root)
	if e != nil || !ok {
		return e
	}
	// Normalize ordinary short-path aliases before comparing the cache with
	// user workspaces. The ancestry has already been checked for redirection.
	root, e = filepath.EvalSymlinks(root)
	if e != nil {
		return e
	}
	workspaces, workspaceErr := readUninstallWorkspaces(root, defaultWorkspace)
	var errs []error
	cache := filepath.Join(root, "WebView")
	if workspaceErr != nil || protectOwnedCache(root, cache, workspaces) {
		if _, e := os.Lstat(cache); e == nil {
			errs = append(errs, errors.New("工作区记录异常或与缓存重叠；已保留缓存，避免删除用户项目"))
		}
	} else {
		// The WebView child process may be closing shortly after the native
		// window exits. Retry only this app-owned cache, not any user path.
		for attempt := 0; attempt < 8; attempt++ {
			e = removeOwnedTree(cache)
			if e == nil {
				break
			}
			time.Sleep(250 * time.Millisecond)
		}
		if e != nil {
			errs = append(errs, e)
		}
	}
	entries, e := os.ReadDir(root)
	if e != nil {
		return errors.Join(append(errs, e)...)
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "update.log" || ownedReceipt.MatchString(name) || ownedStateTemp.MatchString(name) || (purge && name == "state.json") {
			path := filepath.Join(root, name)
			// A workspace may even have a file-like folder name. Do not
			// recursively delete such a directory.
			if e = removeManagedFile(path); e != nil {
				errs = append(errs, e)
			}
		}
	}
	return errors.Join(errs...)
}
func cleanOwnedUpdaterFiles(root string) error {
	ok, e := safeCleanupRoot(root)
	if e != nil || !ok {
		return e
	}
	entries, e := os.ReadDir(root)
	if e != nil {
		return e
	}
	var errs []error
	for _, entry := range entries {
		if ownedUpdaterTemp.MatchString(entry.Name()) || ownedUpdaterBackup.MatchString(entry.Name()) {
			if e = removeManagedFile(filepath.Join(root, entry.Name())); e != nil {
				errs = append(errs, e)
			}
		}
	}
	return errors.Join(errs...)
}
func removeEmptyDataRoot(root string) error {
	entries, e := os.ReadDir(root)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	if len(entries) == 0 {
		return os.Remove(root)
	}
	// Unknown files, preserved history or a protected workspace belong to
	// the user. Never remove the whole directory recursively.
	return nil
}
