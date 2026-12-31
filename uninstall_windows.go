//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func isUninstallLink(path string, info os.FileInfo) (bool, error) {
	name, e := windows.UTF16PtrFromString(path)
	if e != nil {
		return false, e
	}
	attrs, e := windows.GetFileAttributes(name)
	if e != nil {
		return false, e
	}
	return attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0, nil
}

// Only the installed executable can clean its own standard data directory;
// no arbitrary target paths, portable copies or elevated deletion are used.
func runUninstallCleanup(mode string) error {
	if mode != "keep" && mode != "purge" {
		return errors.New("invalid uninstall cleanup selection")
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	key, e := registry.OpenKey(registry.CURRENT_USER, installerUninstallKey, registry.QUERY_VALUE)
	if e != nil {
		return errors.New("安装登记不存在，拒绝清理")
	}
	location, _, e := key.GetStringValue("InstallLocation")
	name, _, e2 := key.GetStringValue("DisplayName")
	key.Close()
	if e != nil || e2 != nil || name != "Tiny Helper" || location == "" || !strings.EqualFold(filepath.Clean(exe), filepath.Clean(filepath.Join(location, "TinyHelper.exe"))) {
		return errors.New("安装路径不匹配，拒绝清理")
	}
	root, e := filepath.Abs(dataDir())
	if e != nil {
		return e
	}
	ok, e := safeCleanupRoot(root)
	if e != nil {
		return e
	}
	var dataErr error
	if ok {
		unlock, e := lockDataDir(root)
		if e != nil {
			return e
		}
		dataErr = cleanOwnedAppData(root, mode == "purge", registeredWorkspace())
		unlock()
		// A second instance that started after release locks the file on
		// Windows, so this fails safely rather than removing its lock.
		dataErr = errors.Join(dataErr, removeManagedFile(filepath.Join(root, "state.lock")), removeEmptyDataRoot(root))
		if mode == "purge" {
			if entries, e := os.ReadDir(root); e == nil && len(entries) > 0 {
				dataErr = errors.Join(dataErr, errors.New("数据目录中仍有用户文件或受保护的残留；已安全保留"))
			} else if e != nil && !os.IsNotExist(e) {
				dataErr = errors.Join(dataErr, e)
			}
		}
	}
	return errors.Join(dataErr, cleanOwnedUpdaterFiles(filepath.Dir(exe)))
}
