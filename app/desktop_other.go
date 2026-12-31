//go:build !windows

package main

import (
	"fmt"
	"os/exec"
	"runtime"
)

func launchUI(url, dir string, smoke bool, updateExit <-chan struct{}, receipt string) error {
	fmt.Println(url)
	var cmd *exec.Cmd
	if runtime.GOOS == "darwin" {
		cmd = exec.Command("open", url)
	} else {
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	select {}
}
func showFatal(text string)          { fmt.Println(text) }
func configureCommand(cmd *exec.Cmd) {}
