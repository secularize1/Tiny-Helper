//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const installerSettingsKey = `Software\secularize1\TinyHelper`
const installerUninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\secularize1.TinyHelper_is1`

func registeredWorkspace() string {
	key, e := registry.OpenKey(registry.CURRENT_USER, installerSettingsKey, registry.QUERY_VALUE)
	if e != nil {
		return ""
	}
	defer key.Close()
	path, _, e := key.GetStringValue("DefaultWorkspace")
	if e != nil {
		return ""
	}
	return usableInstallWorkspace(path)
}

// A portable release or an in-place upgrade may have no installation
// preference. Use the actual Windows Documents known folder for fallback.
func defaultWorkspaceCandidates() []string {
	paths := []string{`D:\Documents\Tiny Helper`}
	if docs, e := windows.KnownFolderPath(windows.FOLDERID_Documents, windows.KF_FLAG_DONT_VERIFY); e == nil && docs != "" {
		paths = append(paths, filepath.Join(docs, "Tiny Helper"))
	}
	if home, e := os.UserHomeDir(); e == nil && home != "" {
		paths = append(paths, filepath.Join(home, "Documents", "Tiny Helper"))
	}
	return paths
}

// No filesystem creation from config reads, unit tests or uninstall.
func installedWorkspace() string {
	if path := registeredWorkspace(); path != "" {
		return path
	}
	for _, path := range defaultWorkspaceCandidates() {
		if usable := usableInstallWorkspace(path); usable != "" {
			return usable
		}
	}
	return ""
}

// Run only during normal application startup (not uninstall or unit tests).
func ensureDefaultWorkspace() string {
	if path := registeredWorkspace(); path != "" {
		return path
	}
	return createDefaultWorkspace(defaultWorkspaceCandidates()...)
}

// The installer/uninstaller uses this presence mutex to request that the
// person close Tiny Helper, rather than forcibly stopping a running Agent.
func installerPresence() func() {
	name, _ := windows.UTF16PtrFromString(`Local\secularize1.TinyHelper.Running`)
	h, _ := windows.CreateMutex(nil, false, name)
	if h == 0 {
		return func() {}
	}
	return func() { _ = windows.CloseHandle(h) }
}

// In-place updates preserve the uninstall entry. Refresh only this app's
// registered display version and only when the current EXE matches its
// registered installation path (a portable copy never modifies it).
func syncInstalledDisplayVersion() error {
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	key, e := registry.OpenKey(registry.CURRENT_USER, installerUninstallKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if e != nil {
		return nil
	}
	defer key.Close()
	location, _, e := key.GetStringValue("InstallLocation")
	if e != nil || location == "" {
		return nil
	}
	name, _, e := key.GetStringValue("DisplayName")
	if e != nil || name != "Tiny Helper" {
		return nil
	}
	current, e := filepath.Abs(exe)
	if e != nil {
		return e
	}
	target, e := filepath.Abs(filepath.Join(location, "TinyHelper.exe"))
	if e != nil {
		return e
	}
	if !strings.EqualFold(filepath.Clean(current), filepath.Clean(target)) {
		return nil
	}
	return key.SetStringValue("DisplayVersion", version)
}
