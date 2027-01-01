//go:build !windows

package main

import (
	"os"
	"path/filepath"
)

// The Linux preview follows the same first-start behavior when launched
// with its standard isolated profile. Custom test profiles remain blank.
func ensureDefaultWorkspace() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return createDefaultWorkspace(filepath.Join(home, "Documents", "Tiny Helper"))
}
func installedWorkspace() string         { return "" }
func installerPresence() func()          { return func() {} }
func syncInstalledDisplayVersion() error { return nil }
