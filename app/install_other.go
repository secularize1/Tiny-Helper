//go:build !windows

package main

func ensureDefaultWorkspace()            {}
func installedWorkspace() string         { return "" }
func installerPresence() func()          { return func() {} }
func syncInstalledDisplayVersion() error { return nil }
