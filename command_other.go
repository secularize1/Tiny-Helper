//go:build !windows

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
)

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	return configureUnixGroup(exec.CommandContext(ctx, "/bin/sh", "-c", command))
}

func programCommand(ctx context.Context, program string, args []string) (*exec.Cmd, string) {
	return configureUnixGroup(exec.CommandContext(ctx, program, args...)), ""
}

func configureUnixGroup(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	return cmd
}

func startContained(ctx context.Context, cmd *exec.Cmd, command string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() {}, nil
}
