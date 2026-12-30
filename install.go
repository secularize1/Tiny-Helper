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
	info, e := os.Stat(path)
	if e != nil || !info.IsDir() {
		return ""
	}
	return path
}

// Only seed a completely unused dialog. Never replace a chosen workspace
// or switch an existing chat's directory under the user/model.
func seedInstallWorkspace(c *Chat, path string) {
	if c != nil && c.Config.Mode != "chat" && c.Config.Workspace == "" && len(c.Events) == 0 && len(c.History) == 0 {
		c.Config.Workspace = usableInstallWorkspace(path)
	}
}
