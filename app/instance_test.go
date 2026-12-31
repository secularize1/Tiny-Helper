package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestInstanceLockChild(t *testing.T) {
	dir := os.Getenv("TINY_INSTANCE_FIXTURE")
	if dir == "" {
		return
	}
	release, err := lockDataDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	fmt.Println("LOCK_READY")
	time.Sleep(60 * time.Second)
}

func TestInstanceLockAcrossProcessesAndHardExit(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state.json")
	if err := os.WriteFile(state, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestInstanceLockChild$")
	cmd.Env = append(os.Environ(), "TINY_INSTANCE_FIXTURE="+dir)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()
	ready := make(chan bool, 1)
	go func() {
		scanner := bufio.NewScanner(pipe)
		for scanner.Scan() {
			if scanner.Text() == "LOCK_READY" {
				ready <- true
				return
			}
		}
		ready <- false
	}()
	select {
	case ok := <-ready:
		if !ok {
			t.Fatal("child failed to acquire lock")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("child startup timed out")
	}
	if release, err := lockDataDir(dir); !errors.Is(err, errDataDirBusy) {
		if release != nil {
			release()
		}
		t.Fatalf("second process not rejected: %v", err)
	}
	// Another independent data folder remains usable.
	other, err := lockDataDir(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	other()
	// No normal release or deferred cleanup happens in the child.
	if err = cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	release, err := lockDataDir(dir)
	if err != nil {
		t.Fatalf("OS did not release lock on exit: %v", err)
	}
	release()
	release, err = lockDataDir(dir)
	if err != nil {
		t.Fatalf("normal close did not release lock: %v", err)
	}
	release()
	b, err := os.ReadFile(state)
	if err != nil || string(b) != "original" {
		t.Fatalf("state was changed: %q %v", b, err)
	}
}
