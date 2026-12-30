package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestCommandProgress(t *testing.T) {
	w, err := newWorkspace(t.TempDir(), 2000, 60)
	if err != nil {
		t.Fatal(err)
	}
	command := "printf 'early\\n'; sleep 1; printf 'late\\n'"
	if runtime.GOOS == "windows" {
		command = "Write-Output 'early'; Start-Sleep -Seconds 2; Write-Output 'late'"
	}
	var snapshots []string
	out, err := w.run(context.Background(), command, func(s string) { snapshots = append(snapshots, s) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "early") || !strings.Contains(out, "late") {
		t.Fatalf("final output: %q", out)
	}
	for _, snap := range snapshots {
		if strings.Contains(snap, "early") && !strings.Contains(snap, "late") {
			return
		}
	}
	t.Fatalf("early output never streamed before completion: %q", snapshots)
}

func TestCommandCancellationStopsChild(t *testing.T) {
	dir := t.TempDir()
	w, err := newWorkspace(dir, 2000, 60)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The descendant would leave a marker after cancellation if it survived.
	command := "(sleep 5; echo orphan > sentinel.txt) & echo ready; wait"
	if runtime.GOOS == "windows" {
		command = `$exe=(Get-Process -Id $PID).Path; Start-Process -FilePath $exe -ArgumentList '-NoProfile -NonInteractive -Command "Start-Sleep -Seconds 5; Set-Content sentinel.txt orphan"' -WorkingDirectory (Get-Location).Path; Write-Output 'ready'; Start-Sleep -Seconds 30`
	}
	ready := false
	out, err := w.run(ctx, command, func(s string) {
		if strings.Contains(s, "ready") {
			ready = true
			cancel()
		}
	})
	if !ready || err == nil || !strings.Contains(err.Error(), "command stopped") {
		t.Fatalf("didn't cancel active shell: %v %v %q", ready, err, out)
	}
	time.Sleep(6 * time.Second)
	if _, err := os.Stat(filepath.Join(dir, "sentinel.txt")); !os.IsNotExist(err) {
		t.Fatalf("descendant survived: %v", err)
	}
}

func TestLiveProgressNotPersisted(t *testing.T) {
	a := newApp()
	a.record(Event{Kind: "tool", Op: "run", Text: "command"})
	for i := 0; i < 100; i++ {
		a.record(Event{Kind: "tool_progress", Text: "snapshot"})
	}
	a.record(Event{Kind: "tool_result", Op: "run", Text: "final"})
	a.mu.Lock()
	defer a.mu.Unlock()
	events := a.activeLocked().Events
	if len(events) != 2 || events[1].Text != "final" {
		t.Fatalf("unexpected persisted events: %#v", events)
	}
}

func TestCommandNonzeroExit(t *testing.T) {
	w, err := newWorkspace(t.TempDir(), 1000, 60)
	if err != nil {
		t.Fatal(err)
	}
	out, err := w.run(context.Background(), "exit 7", nil)
	if err == nil || strings.HasPrefix(out, "Exit 0") {
		t.Fatalf("failed command reported success: %v %q", err, out)
	}
}
