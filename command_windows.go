//go:build windows

package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"os/exec"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The shell waits for a one-line gate before evaluating the approved script.
// This prevents it from starting user commands before assignment to the job.
func shellCommand(ctx context.Context, command string) *exec.Cmd {
	script := "if ([Console]::ReadLine() -ne 'tiny-start') { exit 1 }\n[Console]::OutputEncoding = [Text.UTF8Encoding]::new($false)\ntry { $source = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadToEnd())); $code = [ScriptBlock]::Create($source) } catch { Write-Error $_; exit 1 }\n& $code\nif (-not $?) { exit 1 }"
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, v := range u {
		binary.LittleEndian.PutUint16(b[i*2:], v)
	}
	cmd := exec.CommandContext(ctx, powerShellPath(), "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(b))
	configureCommand(cmd)
	return cmd
}

func startContained(ctx context.Context, cmd *exec.Cmd, command string) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create command job: %w", err)
	}
	closeJob := func() { _ = windows.CloseHandle(job) }
	limit := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limit.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limit)), uint32(unsafe.Sizeof(limit))); err != nil {
		closeJob()
		return nil, fmt.Errorf("configure command job: %w", err)
	}
	gate, err := cmd.StdinPipe()
	if err != nil {
		closeJob()
		return nil, err
	}
	// Cancel the entire private job, not just the PowerShell parent.
	cmd.Cancel = func() error { return windows.TerminateJobObject(job, 1) }
	if err = cmd.Start(); err != nil {
		gate.Close()
		closeJob()
		return nil, err
	}
	fail := func(e error) (func(), error) {
		_ = gate.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		closeJob()
		return nil, e
	}
	p, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		return fail(fmt.Errorf("open command process: %w", err))
	}
	err = windows.AssignProcessToJobObject(job, p)
	_ = windows.CloseHandle(p)
	if err != nil {
		return fail(fmt.Errorf("assign command job; command not started: %w", err))
	}
	if err = ctx.Err(); err != nil {
		return fail(err)
	}
	_, err = io.WriteString(gate, "tiny-start\n"+base64.StdEncoding.EncodeToString([]byte(command)))
	_ = gate.Close()
	if err != nil {
		return fail(fmt.Errorf("start command: %w", err))
	}
	return closeJob, nil
}
