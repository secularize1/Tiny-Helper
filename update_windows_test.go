//go:build windows

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func TestUpdaterFixtureChild(t *testing.T) {
	for i, v := range os.Args {
		if v == "--tiny-update-hold" {
			time.Sleep(1700 * time.Millisecond)
			os.Exit(0)
		}
		if v == "--tiny-update-fail" {
			os.Exit(7)
		}
		if v == "--tiny-update-ready" && i+2 < len(os.Args) {
			if os.WriteFile(os.Args[i+1], []byte(os.Args[i+2]), 0600) != nil {
				os.Exit(8)
			}
			os.Exit(0)
		}
	}
}
func TestNativeUpdateReplaceAndRollback(t *testing.T) {
	self, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	old, e := os.ReadFile(self)
	if e != nil {
		t.Fatal(e)
	}
	updated := append(append([]byte(nil), old...), []byte("tiny update fixture overlay")...)
	for _, mode := range []string{"success", "rollback", "tampered"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "Tiny Helper & user's.exe")
			stage := filepath.Join(dir, "download.tmp")
			backup := filepath.Join(dir, "backup.tmp")
			receipt := filepath.Join(dir, "ready.txt")
			rollback := filepath.Join(dir, "restored.txt")
			if e = os.WriteFile(target, old, 0700); e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(stage, updated, 0700); e != nil {
				t.Fatal(e)
			}
			o, _ := fileSHA(target)
			n, _ := fileSHA(stage)
			if mode == "tampered" {
				if e = os.WriteFile(stage, old, 0700); e != nil {
					t.Fatal(e)
				}
			}
			holder := exec.Command(target, "-test.run=^TestUpdaterFixtureChild$", "--", "--tiny-update-hold")
			if e = holder.Start(); e != nil {
				t.Fatal(e)
			}
			defer holder.Wait()
			restart := winArgs("-test.run=^TestUpdaterFixtureChild$", "--", "--tiny-update-ready", receipt, "0.6.1")
			if mode == "rollback" {
				restart = winArgs("-test.run=^TestUpdaterFixtureChild$", "--", "--tiny-update-fail")
			}
			plan := updateHelperPlan{updatePlan: updatePlan{Target: target, Stage: stage, Backup: backup, Receipt: receipt, Expected: n, Original: o, Version: "0.6.1", DataDir: dir, ParentPID: holder.Process.Pid}, RestartArgs: restart, RollbackArgs: winArgs("-test.run=^TestUpdaterFixtureChild$", "--", "--tiny-update-ready", rollback, "restored"), Quiet: true}
			cmd, e := updaterCommand(plan)
			if e != nil {
				t.Fatal(e)
			}
			output, e := cmd.CombinedOutput()
			if (e == nil) != (mode == "success") {
				log, _ := os.ReadFile(filepath.Join(dir, "update.log"))
				t.Fatalf("helper result %v, %s %s", e, output, log)
			}
			got, e := os.ReadFile(target)
			if e != nil {
				t.Fatal(e)
			}
			want := old
			if mode == "success" {
				want = updated
			}
			if !bytes.Equal(got, want) {
				t.Fatal("wrong executable after "+mode, "size", strconv.Itoa(len(got)))
			}
			if mode != "success" {
				deadline := time.Now().Add(5 * time.Second)
				for {
					b, e := os.ReadFile(rollback)
					if e == nil && string(b) == "restored" {
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("old app not restarted")
					}
					time.Sleep(50 * time.Millisecond)
				}
			}
			time.Sleep(250 * time.Millisecond)
			for _, p := range []string{stage, backup, backup + ".failed", receipt} {
				if _, e = os.Stat(p); !os.IsNotExist(e) {
					t.Fatal("update temp file not cleaned", p, e)
				}
			}
		})
	}
}
