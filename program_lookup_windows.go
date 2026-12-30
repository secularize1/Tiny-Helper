//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// Only consult registrations for the exact requested program and a bounded
// conventional Blender installation folder. Never scan disks or launch an
// installer. The resolved absolute executable is shown before approval.
func installedProgramFallback(name string) string {
	if filename := filepath.Base(name); filename != name || filepath.VolumeName(name) != "" {
		return ""
	}
	name = strings.ToLower(name)
	if filepath.Ext(name) == "" {
		name += ".exe"
	}
	if filepath.Ext(name) != ".exe" {
		return ""
	}
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
			k, e := registry.OpenKey(root, `Software\Microsoft\Windows\CurrentVersion\App Paths\`+name, registry.QUERY_VALUE|view)
			if e != nil {
				continue
			}
			p, kind, e := k.GetStringValue("")
			k.Close()
			if e != nil {
				continue
			}
			if kind == registry.EXPAND_SZ {
				p, e = registry.ExpandString(p)
				if e != nil {
					continue
				}
			}
			p = strings.Trim(strings.TrimSpace(p), "\"")
			if localNativeExecutable(p) {
				return filepath.Clean(p)
			}
		}
	}
	if name == "blender.exe" {
		for _, root := range []string{os.Getenv("ProgramW6432"), os.Getenv("ProgramFiles")} {
			if p := blenderProgramIn(root); p != "" {
				return p
			}
		}
	}
	return ""
}
func localNativeExecutable(p string) bool {
	if !filepath.IsAbs(p) || strings.HasPrefix(p, `\\`) || !strings.EqualFold(filepath.Ext(p), ".exe") {
		return false
	}
	info, e := os.Stat(p)
	return e == nil && info.Mode().IsRegular()
}
func blenderVersion(name string) []int {
	if !strings.HasPrefix(strings.ToLower(name), "blender ") {
		return nil
	}
	s := name[len("Blender "):]
	parts := strings.Split(s, ".")
	var nums []int
	for _, part := range parts {
		n, e := strconv.Atoi(part)
		if e != nil || n < 0 {
			return nil
		}
		nums = append(nums, n)
	}
	return nums
}
func versionNewer(a, b []int) bool {
	for i := 0; i < max(len(a), len(b)); i++ {
		x, y := 0, 0
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return x > y
		}
	}
	return false
}
func blenderProgramIn(root string) string {
	if !filepath.IsAbs(root) || strings.HasPrefix(root, `\\`) {
		return ""
	}
	base := filepath.Join(root, "Blender Foundation")
	entries, e := os.ReadDir(base)
	if e != nil {
		return ""
	}
	var best string
	var bestVersion []int
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		version := blenderVersion(entry.Name())
		if version == nil {
			continue
		}
		path := filepath.Join(base, entry.Name(), "blender.exe")
		if localNativeExecutable(path) && (best == "" || versionNewer(version, bestVersion)) {
			best, bestVersion = path, version
		}
	}
	return best
}
