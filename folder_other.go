//go:build !windows

package main

import "errors"

func selectFolder() (string, error) {
	return "", errors.New("预览环境请直接填写工作目录路径")
}
