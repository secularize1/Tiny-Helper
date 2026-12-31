package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAmbiguousEditRepairsWithUniqueContext(t *testing.T) {
	for _, recover := range []bool{true, false} {
		t.Run(map[bool]string{true: "success", false: "bounded"}[recover], func(t *testing.T) {
			root := t.TempDir()
			path := filepath.Join(root, "note.md")
			before := "# One\nstatus: pending\n\n# Two\nstatus: pending\n"
			_ = os.WriteFile(path, []byte(before), 0600)
			calls, approvals := 0, 0
			p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				var body map[string]json.RawMessage
				_ = json.NewDecoder(r.Body).Decode(&body)
				switch calls {
				case 1:
					contractTool(w, "read1", `{"op":"read","path":"note.md"}`)
				case 2:
					contractTool(w, "bad", `{"op":"edit","path":"note.md","old":"status: pending","new":"status: ready"}`)
				case 3:
					if !strings.Contains(string(body["messages"]), "unique surrounding heading") || !strings.Contains(string(body["messages"]), "multiple matches") {
						t.Error("missing actual anchor guidance")
					}
					sendSSE(w, `{"choices":[{"delta":{"content":"Unable to edit."},"finish_reason":"stop"}]}`)
				case 4:
					if recover {
						contractTool(w, "fixed", `{"op":"edit","path":"note.md","old":"# Two\nstatus: pending","new":"# Two\nstatus: ready"}`)
					} else {
						sendSSE(w, `{"choices":[{"delta":{"content":"Unable."},"finish_reason":"stop"}]}`)
					}
				case 5:
					sendSSE(w, `{"choices":[{"delta":{"content":"Edited."},"finish_reason":"stop"}]}`)
				default:
					t.Error("unexpected retry")
					w.WriteHeader(500)
				}
			}))
			defer p.Close()
			a := newApp()
			c := testAgentConfig(p.URL, root, "native")
			c.AllowEdits = false
			done, incomplete := false, false
			a.run(context.Background(), c, "Change only Two section in note.md", func(e Event) {
				if e.Kind == "approval" {
					approvals++
					b, _ := os.ReadFile(path)
					if string(b) != before {
						t.Error("ambiguous edit touched file before approval")
					}
					a.mu.Lock()
					a.pending[e.ID] <- Decision{Allow: true}
					a.mu.Unlock()
				}
				done = done || e.Kind == "done"
				incomplete = incomplete || e.Kind == "incomplete"
				if e.Kind == "error" {
					t.Error(e.Text)
				}
			})
			expected := before
			if recover {
				expected = strings.Replace(before, "# Two\nstatus: pending", "# Two\nstatus: ready", 1)
			}
			b, _ := os.ReadFile(path)
			if string(b) != expected || done != recover || incomplete == recover || approvals != map[bool]int{true: 1, false: 0}[recover] || calls != map[bool]int{true: 5, false: 4}[recover] {
				t.Fatalf("bad outcome %d %d %t %t %q", calls, approvals, done, incomplete, b)
			}
		})
	}
}

func TestAmbiguousAnchorExamplesAreUniqueAndPreserveContext(t *testing.T) {
	source := "# One\nstatus: pending\n\n# Two\nstatus: pending\n"
	_, err := uniqueReplace(source, "status: pending", "status: ready")
	if err == nil || !strings.Contains(err.Error(), `"old":"# Two\nstatus: pending"`) || !strings.Contains(err.Error(), `"new":"# Two\nstatus: ready"`) {
		t.Fatalf("missing actual unique anchors: %v", err)
	}
	corrected, e := uniqueReplace(source, "# Two\nstatus: pending", "# Two\nstatus: ready")
	if e != nil || corrected != "# One\nstatus: pending\n\n# Two\nstatus: ready\n" {
		t.Fatalf("incorrect anchored replacement %q %v", corrected, e)
	}
}

func TestNumberedEditChoiceRequiresExplicitSelectionAndFreshFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "note.md")
	before := "# One\nstatus: pending\n\n# Two\nstatus: pending\n"
	_ = os.WriteFile(path, []byte(before), 0600)
	w, err := newWorkspace(root, 2000, 10)
	if err != nil {
		t.Fatal(err)
	}
	approvals := 0
	approve := func(op, path, detail string) bool { approvals++; return true }
	out := w.execute(context.Background(), ToolArgs{Op: "edit", Path: "note.md", Old: "status: pending", New: "status: ready"}, false, approve)
	if approvals != 0 || !w.hasChoices() || !strings.Contains(out, `"choice":2`) {
		t.Fatalf("no actual numbered candidates: %s", out)
	}
	a, err := decodeNativeCall(Call{Function: Function{Name: "choose_edit", Arguments: `{"path":"note.md","choice":2}`}})
	if err != nil {
		t.Fatal(err)
	}
	out = w.execute(context.Background(), a, false, approve)
	b, _ := os.ReadFile(path)
	if approvals != 1 || !strings.HasPrefix(out, "OK:") || string(b) != strings.Replace(before, "# Two\nstatus: pending", "# Two\nstatus: ready", 1) || w.hasChoices() {
		t.Fatalf("candidate not applied exactly: %q %s", b, out)
	}
	_ = os.WriteFile(path, []byte(before), 0600)
	_ = w.execute(context.Background(), ToolArgs{Op: "edit", Path: "note.md", Old: "status: pending", New: "status: ready"}, false, approve)
	changed := before + "user change\n"
	_ = os.WriteFile(path, []byte(changed), 0600)
	out = w.execute(context.Background(), a, false, approve)
	b, _ = os.ReadFile(path)
	if approvals != 1 || !strings.Contains(out, "expired") || string(b) != changed {
		t.Fatal("stale candidate executed")
	}
	if _, err := decodeWorkspaceArgs([]byte(`{"op":"edit","path":"note.md","choice":2,"old":"x","new":"y"}`)); err == nil {
		t.Fatal("mixed candidate accepted")
	}
}

func TestWrongExplicitSectionChoiceCannotModifyOtherSection(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "note.md")
	before := "# One\nstatus: pending\n\n# Two\nstatus: pending\n"
	_ = os.WriteFile(path, []byte(before), 0600)
	w, _ := newWorkspace(root, 2000, 10)
	w.taskPrompt = "把 Two 小节的 status 从 pending 改为 ready，One 小节原样保留。"
	approvals := 0
	approve := func(string, string, string) bool { approvals++; return true }
	out := w.execute(context.Background(), ToolArgs{Op: "edit", Path: "note.md", Old: "status: pending", New: "status: ready"}, true, approve)
	if !strings.Contains(out, `"choice":2`) || strings.Contains(out, `"choice":1`) {
		t.Fatalf("explicit section not constrained: %s", out)
	}
	out = w.execute(context.Background(), ToolArgs{Op: "edit", Path: "note.md", Choice: 1}, true, approve)
	b, _ := os.ReadFile(path)
	if string(b) != before || approvals != 0 || !strings.Contains(out, "conflicts") {
		t.Fatal("wrong choice changed file")
	}
	out = w.execute(context.Background(), ToolArgs{Op: "edit", Path: "note.md", Choice: 2}, true, approve)
	b, _ = os.ReadFile(path)
	if !strings.HasPrefix(out, "OK:") || string(b) != strings.Replace(before, "# Two\nstatus: pending", "# Two\nstatus: ready", 1) {
		t.Fatalf("right choice failed: %s", out)
	}
	_ = os.WriteFile(path, []byte(before), 0600)
	w.taskPrompt = "Change status"
	_ = w.execute(context.Background(), ToolArgs{Op: "edit", Path: "note.md", Old: "status: pending", New: "status: ready"}, true, approve)
	out = w.execute(context.Background(), ToolArgs{Op: "edit", Path: "note.md", Choice: 1}, true, func(string, string, string) bool { approvals++; return false })
	b, _ = os.ReadFile(path)
	if approvals != 1 || !strings.HasPrefix(out, "DENIED:") || string(b) != before {
		t.Fatal("ambiguous auto-edit bypassed permission")
	}
}

func TestExplicitFileAndSectionAnchorRequiresApprovalEvenAutoEdit(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "note.md")
	before := "# One\nstatus: pending\n\n# Two\nstatus: pending\n"
	_ = os.WriteFile(path, []byte(before), 0600)
	w, _ := newWorkspace(root, 2000, 10)
	w.taskPrompt = "把 note.md 里面 Two 小节的 status 从 pending 改为 ready，One 小节原样保留。"
	args := ToolArgs{Op: "edit", Path: "note.md", Old: "status: pending", New: "status: ready"}
	approvals := 0
	out := w.execute(context.Background(), args, true, func(op, path, detail string) bool {
		approvals++
		if !strings.Contains(detail, "框架按用户明确指定") {
			t.Error("resolution not exposed to user")
		}
		return false
	})
	b, _ := os.ReadFile(path)
	if approvals != 1 || !strings.HasPrefix(out, "DENIED:") || string(b) != before {
		t.Fatal("explicit anchor bypassed approval")
	}
	out = w.execute(context.Background(), args, true, func(op, p, detail string) bool { approvals++; return true })
	b, _ = os.ReadFile(path)
	if approvals != 2 || !strings.Contains(out, "uniquely anchored") || string(b) != strings.Replace(before, "# Two\nstatus: pending", "# Two\nstatus: ready", 1) {
		t.Fatalf("incorrect anchored execution %q %s", b, out)
	}
}

func TestExplicitFileNameDoesNotMatchSuffixOrOtherPath(t *testing.T) {
	if explicitlyNamedPath("Edit data.md", "a.md") || explicitlyNamedPath("Edit folder/note.md", "note.md") || !explicitlyNamedPath("请修改 note.md 的 Two 小节", "note.md") {
		t.Fatal("path reference boundary incorrect")
	}
}

func TestFailedBatchEditShowsOriginalRegionAndRecovers(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "scene.py")
	// Big file simulates a generated program where repeated full reads can
	// consume context. The first edit is staged, and the second is stale.
	prefix := strings.Repeat("# unrelated source line\n", 800)
	before := prefix + "project_version = 1\ndef build_environment():\n    sidewalk_width = 2.5\n    sidewalk_material = 'brick'\n"
	_ = os.WriteFile(path, []byte(before), 0600)
	_, err := applyEdits(before, ToolArgs{Edits: []EditChange{
		{Old: "project_version = 1", New: "project_version = 2"},
		{Old: "def build_environment():\n    sidewalk_width = 2.0\n    sidewalk_material = 'brick'", New: "widen"},
	}})
	if err == nil || !strings.Contains(err.Error(), "project_version = 1") || strings.Contains(err.Error(), "project_version = 2") || strings.Contains(err.Error(), "read the actual raw file") || !strings.Contains(err.Error(), "reread only if additional context is needed") {
		t.Fatalf("failed batch must quote original, not staged file contents: %v", err)
	}
	calls := 0
	p := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var body map[string]json.RawMessage
		_ = json.NewDecoder(r.Body).Decode(&body)
		switch calls {
		case 1:
			contractTool(w, "bad", `{"op":"edit","path":"scene.py","edits":[{"old":"project_version = 1","new":"project_version = 2"},{"old":"def build_environment():\n    sidewalk_width = 2.0\n    sidewalk_material = 'brick'","new":"def build_environment():\n    sidewalk_width = 3.0\n    sidewalk_material = 'brick'"}]}`)
		case 2:
			if !strings.Contains(string(body["messages"]), "original file, lines 801") ||
				!strings.Contains(string(body["messages"]), "sidewalk_width = 2.5") ||
				!strings.Contains(string(body["messages"]), "no changes written") {
				t.Error("failed-batch original excerpt missing")
			}
			actual, _ := os.ReadFile(path)
			if string(actual) != before {
				t.Error("rejected batch partially wrote file")
			}
			contractTool(w, "fixed", `{"op":"edit","path":"scene.py","edits":[{"old":"project_version = 1","new":"project_version = 2"},{"old":"def build_environment():\n    sidewalk_width = 2.5\n    sidewalk_material = 'brick'","new":"def build_environment():\n    sidewalk_width = 3.0\n    sidewalk_material = 'brick'"}]}`)
		case 3:
			sendSSE(w, `{"choices":[{"delta":{"content":"Updated."},"finish_reason":"stop"}]}`)
		default:
			t.Error("unexpected repeated read/retry")
			w.WriteHeader(500)
		}
	}))
	defer p.Close()
	a := newApp()
	c := testAgentConfig(p.URL, root, "native")
	done := false
	a.run(context.Background(), c, "Update project scene version and widen sidewalk in scene.py", func(e Event) {
		done = done || e.Kind == "done"
		if e.Kind == "incomplete" || e.Kind == "error" {
			t.Error(e.Text)
		}
	})
	expected := strings.Replace(strings.Replace(before, "version = 1", "version = 2", 1), "width = 2.5", "width = 3.0", 1)
	got, _ := os.ReadFile(path)
	if !done || calls != 3 || string(got) != expected {
		t.Fatalf("recovery failed: calls=%d done=%v content matches=%v", calls, done, string(got) == expected)
	}
}

func TestNearbyEditExcerptIsBoundedAndNeverGuessesConflictingRegion(t *testing.T) {
	if got := nearbyEditExcerpt("unique context one\r\nstale number\r\nunique context two\r\n", "unique context one\nold number\nunique context two"); !strings.Contains(got, `stale number\r\n`) {
		t.Fatalf("CRLF excerpt did not preserve raw line endings: %s", got)
	}
	if got := nearbyEditExcerpt("unique context one\nstale number\nextra unrelated line\nunique context two", "unique context one\nold number\nunique context two"); got != "" {
		t.Fatal("conflicting offsets must not imply a location")
	}
	if got := nearbyEditExcerpt("same context line\nfirst\nsame context line\nsecond", "same context line\nold"); got != "" {
		t.Fatal("nonunique line must not suggest target")
	}
	if got := nearbyEditExcerpt("unique context one\n"+strings.Repeat("x", 601)+"\n", "unique context one\nold"); got != "" {
		t.Fatal("large excerpt not bounded")
	}
}
