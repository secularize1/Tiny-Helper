//go:build !windows

package main

import (
	"errors"
	"os"
)

func isUninstallLink(path string, info os.FileInfo) (bool, error) {
	return info.Mode()&os.ModeSymlink != 0, nil
}
func runUninstallCleanup(mode string) error { return errors.New("Windows installer cleanup only") }
