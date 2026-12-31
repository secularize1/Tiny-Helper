package main

import (
	"strings"
	"testing"
)

func TestRepeatedNoOpScriptRepairsBounded(t *testing.T) {
	var w workflowEvidence
	run := ToolArgs{Op: "run", Program: "blender", Args: []string{"--python", "scene.py"}}
	edit := ToolArgs{Op: "edit", Path: "scene.py"}
	w.record(run, "ERROR: exit status 1; Python traceback on stderr")
	for i := 0; i < 3; i++ {
		w.record(edit, "OK: scene.py unchanged (already matches requested content; ends with newline).")
		if i < 2 && w.stuck() {
			t.Fatal("ordinary single no-op was treated as repeated failure")
		}
	}
	if !w.stuck() || !strings.Contains(w.stuckSummary(), "无实际变化") {
		t.Fatal("repeated no-op edits not stopped")
	}
	w.record(edit, "OK: scene.py updated (80 bytes; read-back verified).")
	if w.stuck() || w.unchangedScriptRetry(run) {
		t.Fatal("actual repair did not clear no-op guard")
	}
	var normal workflowEvidence
	for i := 0; i < 5; i++ {
		normal.record(edit, "OK: scene.py unchanged (already matches requested content).")
	}
	if normal.stuck() {
		t.Fatal("ordinary idempotent operations constrained")
	}
}
