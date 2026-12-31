//go:build windows

package main

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func TestWindowsJobTerminatesActualDescendant(t *testing.T) {
	w, err := newWorkspace(t.TempDir(), 2000, 60)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var process windows.Handle
	var openErr error
	command := `$exe=(Get-Process -Id $PID).Path; $p=Start-Process -FilePath $exe -ArgumentList '-NoProfile -NonInteractive -Command "Start-Sleep -Seconds 45"' -PassThru; Write-Output ("CHILD_PID=" + $p.Id); Start-Sleep -Seconds 45`
	out, err := w.run(ctx, command, func(s string) {
		lines := strings.Split(s, "\n")
		for _, line := range lines[:len(lines)-1] {
			if !strings.HasPrefix(line, "CHILD_PID=") {
				continue
			}
			pid, e := strconv.ParseUint(strings.TrimSpace(strings.TrimPrefix(line, "CHILD_PID=")), 10, 32)
			if e != nil {
				continue
			}
			process, openErr = windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
			cancel()
			return
		}
	})
	if process != 0 {
		defer windows.CloseHandle(process)
	}
	if openErr != nil || process == 0 {
		t.Fatalf("no live child handle, %v, output %q", openErr, out)
	}
	if err == nil {
		t.Fatal("cancelled command returned success")
	}
	state, waitErr := windows.WaitForSingleObject(process, 3000)
	if waitErr != nil || state != windows.WAIT_OBJECT_0 {
		t.Fatalf("descendant remained alive: %d %v", state, waitErr)
	}
}
