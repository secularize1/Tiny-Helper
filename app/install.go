package main

import (
	"os"
	"path/filepath"
	"strings"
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

// Only seed a completely unused dialog. Never replace a chosen workspace
// or switch an existing chat's directory under the user/model.
func seedInstallWorkspace(c *Chat, path string) {
	if c != nil && c.Config.Workspace == "" && !c.WorkspaceExplicit && len(c.Events) == 0 && len(c.History) == 0 {
		c.Config.Workspace = usableInstallWorkspace(path)
	}
}
