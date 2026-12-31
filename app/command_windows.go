//go:build windows

package main

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"syscall"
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

// Use the already gated PowerShell parent to start a native executable in
// its Job Object, but never evaluate model arguments as PowerShell source.
// ProcessStartInfo receives literal executable and CRT-compatible argv.
func programCommand(ctx context.Context, program string, args []string) (*exec.Cmd, string) {
	escaped := make([]string, len(args))
	for i, arg := range args {
		escaped[i] = syscall.EscapeArg(arg)
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	script := "$ErrorActionPreference='Stop'\n" +
		"$psi=[Diagnostics.ProcessStartInfo]::new()\n" +
		"$psi.FileName=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + b64(program) + "'))\n" +
		"$psi.Arguments=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + b64(strings.Join(escaped, " ")) + "'))\n" +
		"$psi.WorkingDirectory=(Get-Location).ProviderPath\n$psi.UseShellExecute=$false\n$psi.CreateNoWindow=$true\n" +
		// CREATE_NO_WINDOW does not reliably inherit the parent's pipes.
		// Drain both child pipes concurrently, preserving raw stdout/stderr
		// and allowing progress-based cancellation before the child exits.
		"$psi.RedirectStandardInput=$true\n$psi.RedirectStandardOutput=$true\n$psi.RedirectStandardError=$true\n" +
		"$p=[Diagnostics.Process]::Start($psi)\nif ($null -eq $p) { throw 'program did not start' }\n" +
		"try {\n$p.StandardInput.Close()\n$stdout=[Console]::OpenStandardOutput()\n$stderr=[Console]::OpenStandardError()\n" +
		"$outTask=$p.StandardOutput.BaseStream.CopyToAsync($stdout)\n$errTask=$p.StandardError.BaseStream.CopyToAsync($stderr)\n" +
		"$p.WaitForExit()\n$outTask.GetAwaiter().GetResult()\n$errTask.GetAwaiter().GetResult()\n$stdout.Flush()\n$stderr.Flush()\n$exitCode=$p.ExitCode\n" +
		"} finally { $p.Dispose() }\nexit $exitCode"
	return shellCommand(ctx, script), script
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
