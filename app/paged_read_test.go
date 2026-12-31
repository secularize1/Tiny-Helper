package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func pagedReadFixture() string {
	var b strings.Builder
	for i := 1; i <= 800; i++ {
		fmt.Fprintf(&b, "row_%03d = \"scene fixture 中文 sample\"\r\n", i)
	}
	return strings.TrimSuffix(b.String(), "\r\n")
}

var pagedHeaderPattern = regexp.MustCompile(`^Raw lines ([0-9]+)–([0-9]+) of ([0-9]+) \(this header is not file text(?:; next read start=([0-9]+) if needed)?\):$`)

func parsePagedFixture(t *testing.T, result string) (start, end, total, next int, raw string) {
	t.Helper()
	header, raw, ok := strings.Cut(result, "\n")
	matches := pagedHeaderPattern.FindStringSubmatch(header)
	if !ok || matches == nil {
		t.Fatalf("unexpected read metadata: %q", header)
	}
	start, _ = strconv.Atoi(matches[1])
	end, _ = strconv.Atoi(matches[2])
	total, _ = strconv.Atoi(matches[3])
	next, _ = strconv.Atoi(matches[4])
	return start, end, total, next, raw
}

func TestLongFileReadsHaveContiguousAccurateRanges(t *testing.T) {
	root := t.TempDir()
	source := pagedReadFixture()
	lines := strings.Split(source, "\n")
	path := filepath.Join(root, "scene.py")
	if err := os.WriteFile(path, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	ws, err := newWorkspace(root, 500, 10)
	if err != nil {
		t.Fatal(err)
	}
	var combined strings.Builder
	for cursor, pages := 1, 0; cursor <= len(lines); pages++ {
		if pages > 800 {
			t.Fatal("pagination did not progress")
		}
		result := ws.execute(context.Background(), ToolArgs{Op: "read", Path: "scene.py", Start: cursor, End: cursor + 399}, false, func(string, string, string) bool { return false })
		start, end, total, next, raw := parsePagedFixture(t, result)
		if start != cursor || end < start || end > len(lines) || total != len(lines) {
			t.Fatalf("incorrect range %d-%d of %d at %d", start, end, total, cursor)
		}
		expected := strings.Join(lines[start-1:end], "\n")
		if end < len(lines) {
			expected += "\n"
		}
		if raw != expected {
			t.Fatalf("nominal %d–%d is not its actual contiguous source: %q", start, end, result)
		}
		if utf8.RuneCountInString(result) > 500 {
			t.Fatalf("tool budget exceeded")
		}
		combined.WriteString(raw)
		if end < len(lines) && next != end+1 {
			t.Fatalf("missing exact next read cursor: %d, want %d", next, end+1)
		}
		if end == len(lines) && next != 0 {
			t.Fatalf("spurious next cursor")
		}
		cursor = end + 1
	}
	if combined.String() != source {
		t.Fatal("page assembly lost exact bytes")
	}
}

func TestLongReadSingleLineCannotMasqueradeAsExactRange(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "large.txt"), []byte(strings.Repeat("中", 800)+"\nlast"), 0600); err != nil {
		t.Fatal(err)
	}
	ws, _ := newWorkspace(root, 500, 10)
	got := ws.execute(context.Background(), ToolArgs{Op: "read", Path: "large.txt", Start: 1, End: 1}, false, func(string, string, string) bool { return false })
	if !strings.HasPrefix(got, "ERROR:") || !strings.Contains(got, "line 1") || strings.Contains(got, "Raw lines") {
		t.Fatalf("oversized line looked like successful exact source: %q", got)
	}
	got = ws.execute(context.Background(), ToolArgs{Op: "read", Path: "large.txt", Start: 2, End: 2}, false, func(string, string, string) bool { return false })
	if !strings.HasSuffix(got, "\nlast") {
		t.Fatalf("neighboring short line unreadable: %q", got)
	}
}

func TestPagedReadMockEditAvoidsRedundantRequest(t *testing.T) {
	root := t.TempDir()
	raw := pagedReadFixture()
	path := filepath.Join(root, "scene.py")
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	anchor := "row_206 = \"scene fixture 中文 sample\""
	replacement := "row_206 = \"updated scene fixture\""
	calls, estimates, narrow, edits, approvals := 0, 0, 0, 0, 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []Message `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		calls++
		estimates += estimate(body.Messages, "native")
		if calls == 1 {
			contractTool(w, "broad", `{"op":"read","path":"scene.py","start":200,"end":399}`)
			return
		}
		last := body.Messages[len(body.Messages)-1].Content
		if strings.HasPrefix(last, "OK:") {
			sendSSE(w, `{"choices":[{"delta":{"content":"Edited."},"finish_reason":"stop"}]}`)
			return
		}
		if strings.Contains(last, anchor) {
			args, _ := json.Marshal(map[string]string{"op": "edit", "path": "scene.py", "old": anchor, "new": replacement})
			edits++
			contractTool(w, "edit", string(args))
			return
		}
		if narrow == 0 {
			narrow++
			contractTool(w, "narrow", `{"op":"read","path":"scene.py","start":206,"end":206}`)
			return
		}
		t.Error("could not locate anchor after narrow read")
		w.WriteHeader(500)
	}))
	defer provider.Close()
	a := newApp()
	c := testAgentConfig(provider.URL, root, "native")
	c.AllowEdits = false
	c.ToolChars = 500
	done := false
	a.run(context.Background(), c, "Change the scene row 206 in scene.py only.", func(e Event) {
		if e.Kind == "approval" {
			approvals++
			verify, _ := os.ReadFile(path)
			if string(verify) != raw {
				t.Error("write before approval")
			}
			a.mu.Lock()
			a.pending[e.ID] <- Decision{Allow: true}
			a.mu.Unlock()
		}
		if e.Kind == "done" {
			done = true
		}
		if e.Kind == "error" {
			t.Error(e.Text)
		}
	})
	actual, _ := os.ReadFile(path)
	t.Logf("provider requests=%d, estimated prompt-token sum=%d, narrow rereads=%d, approvals=%d", calls, estimates, narrow, approvals)
	if !done || string(actual) != strings.Replace(raw, anchor, replacement, 1) || edits != 1 || approvals != 1 {
		t.Fatalf("correct edit missing, done=%t edits=%d approvals=%d", done, edits, approvals)
	}
	if calls != 3 || narrow != 0 {
		t.Fatalf("unnecessary narrow reread: %d requests", calls)
	}
}

func TestCompactedReadMetadataDoesNotClaimOriginalRange(t *testing.T) {
	page := rawReadHeader(21, 40, 80) + strings.Repeat("raw scene line\r\n", 20)
	for _, prefix := range []string{"", "TOOL RESULT\n", runtimeReadbackPrefix + "Path (data): \"test.py\"\nActual read result:\n"} {
		original := prefix + page
		if got := compactToolResult(original, 1000); got != original {
			t.Fatalf("short untrimmed result changed")
		}
		got := compactToolResult(original, 160)
		if strings.Contains(got, "Raw lines 21–40") || !strings.Contains(got, "truncated") || utf8.RuneCountInString(got) > 160 {
			t.Fatalf("stale original source range after compaction: %q", got)
		}
		if strings.HasPrefix(prefix, "TOOL RESULT\n") && !strings.HasPrefix(got, "TOOL RESULT\n") {
			t.Fatal("text protocol marker lost")
		}
		if strings.HasPrefix(prefix, runtimeReadbackPrefix) && !strings.HasPrefix(got, runtimeReadbackPrefix) {
			t.Fatal("runtime result marker lost")
		}
	}
	command := "Exit 0\n" + strings.Repeat("log output\n", 50)
	if got, want := compactToolResult(command, 160), capText(command, 160); got != want {
		t.Fatal("command capping unexpectedly changed")
	}
}

func TestNamedScriptPreflightReturnsSameContiguousPageAsVisibleEvent(t *testing.T) {
	root := t.TempDir()
	source := pagedReadFixture()
	if err := os.WriteFile(filepath.Join(root, "job.py"), []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	w, _ := newWorkspace(root, 5000, 10)
	var displayed string
	actual := readScriptContext(context.Background(), w, "job.py", func(e Event) {
		if e.Kind == "tool_result" {
			displayed = e.Text
		}
	})
	if displayed == "" || !strings.HasSuffix(actual, displayed) || utf8.RuneCountInString(displayed) > 1800 {
		t.Fatalf("preflight transformed actual tool result")
	}
	start, end, total, next, raw := parsePagedFixture(t, displayed)
	lines := strings.Split(source, "\n")
	if start != 1 || end >= len(lines) || total != len(lines) || next != end+1 || raw != strings.Join(lines[:end], "\n")+"\n" {
		t.Fatalf("source preflight was not exact contiguous page")
	}
}
