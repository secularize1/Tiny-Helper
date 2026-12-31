package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

var errDataDirBusy = errors.New("Tiny Helper 已在使用此数据目录。请切换到已打开的窗口；关闭后可以重新启动。")

// The OS owns the lock lifetime. Do not unlink the lock file: a second
// process could otherwise lock a different inode while the first still runs.
func lockDataDir(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "state.lock")
	release, err := lockFile(path)
	if err != nil && !errors.Is(err, errDataDirBusy) {
		return nil, fmt.Errorf("无法锁定本地数据目录：%w", err)
	}
	return release, err
}
