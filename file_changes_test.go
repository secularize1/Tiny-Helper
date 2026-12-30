package main

import (
	"context"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBoundedDiffReconstructsAndIsMinimal(t *testing.T) {
	rng := rand.New(rand.NewSource(27))
	pool := []string{"a\n", "b\n", "c\n", "d\n", "e\n"}
	for test := 0; test < 300; test++ {
		a, b := make([]string, rng.Intn(20)), make([]string, rng.Intn(20))
		for i := range a {
			a[i] = pool[rng.Intn(len(pool))]
		}
		for i := range b {
			b[i] = pool[rng.Intn(len(pool))]
		}
		d, ok := boundedDiff(a, b)
		if !ok {
			t.Fatal("small diff failed")
		}
		var old, new []string
		edits := 0
		for _, line := range d {
			switch line.kind {
			case ' ':
				old = append(old, line.text)
				new = append(new, line.text)
			case '-':
				old = append(old, line.text)
				edits++
			case '+':
				new = append(new, line.text)
				edits++
			default:
				t.Fatal("invalid operation")
			}
		}
		if strings.Join(old, "") != strings.Join(a, "") || strings.Join(new, "") != strings.Join(b, "") {
			t.Fatalf("bad reconstruction: %v %v %v", a, b, d)
		}
		// Small dynamic-programming reference for the optimal insertion/deletion distance.
		dp := make([][]int, len(a)+1)
		for i := range dp {
			dp[i] = make([]int, len(b)+1)
		}
		for i := 1; i <= len(a); i++ {
			for j := 1; j <= len(b); j++ {
				if a[i-1] == b[j-1] {
					dp[i][j] = dp[i-1][j-1] + 1
				} else {
					dp[i][j] = max(dp[i-1][j], dp[i][j-1])
				}
			}
		}
		if edits != len(a)+len(b)-2*dp[len(a)][len(b)] {
			t.Fatalf("nonminimal: %v %v %v", a, b, d)
		}
	}
}
func TestChangePreviewSeparatedEditsAndBound(t *testing.T) {
	old := "first\n" + strings.Repeat("same\n", 4000) + "last\n"
	new := "changed\n" + strings.Repeat("same\n", 4000) + "final\n"
	c, preview := describeChange(old, new, false)
	if !c.Exact || c.Added != 2 || c.Removed != 2 || !strings.Contains(preview, "原第 4002 行") || strings.Contains(preview, strings.Repeat("same\n", 4)) {
		t.Fatalf("bad separated diff: %#v %q", c, preview)
	}
	c, preview = describeChange("", strings.Repeat("new line\n", 2000), true)
	if !c.Exact || c.Added != 2000 || c.Removed != 0 || !c.Created || !c.Truncated || len(preview) > 15000 {
		t.Fatalf("large creation: %#v len=%d", c, len(preview))
	}
	c, preview = describeChange(strings.Repeat("a\n", 400), strings.Repeat("b\n", 400), false)
	if c.Exact || !c.Truncated || !strings.Contains(preview, "未计算精确增删") {
		t.Fatalf("large replacement misrepresented: %#v %q", c, preview)
	}
	c, preview = describeChange("x\r\n", "x\n", false)
	if !c.Exact || c.Added != 1 || c.Removed != 1 || !strings.Contains(preview, "[CRLF]") {
		t.Fatalf("newline diff: %#v %q", c, preview)
	}
	c, preview = describeChange("x", "x\n", false)
	if c.Added != 1 || c.Removed != 1 || !strings.Contains(preview, "无末尾换行") {
		t.Fatalf("newline EOF diff: %#v %q", c, preview)
	}
}
func TestOnlyAppliedWritesProduceAudit(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "note.txt")
	if e := os.WriteFile(path, []byte("old\n"), 0600); e != nil {
		t.Fatal(e)
	}
	w, e := newWorkspace(root, 1000, 60)
	if e != nil {
		t.Fatal(e)
	}
	count := 0
	onChange := func(p string, c FileChange, d string) {
		count++
		if p != "note.txt" || !c.Exact || c.Added != 1 || c.Removed != 1 || !strings.Contains(d, "+ new") {
			t.Errorf("incorrect audit: %q %#v %q", p, c, d)
		}
	}
	yes := func(op, path, detail string) bool { return true }
	no := func(op, path, detail string) bool { return false }
	edit := ToolArgs{Op: "edit", Path: "note.txt", Old: "old", New: "new"}
	if out := w.executeWithProgress(context.Background(), edit, false, no, nil, onChange); !strings.HasPrefix(out, "DENIED") {
		t.Fatal(out)
	}
	if count != 0 {
		t.Fatal("denied edit audited")
	}
	if out := w.executeWithProgress(context.Background(), edit, true, yes, nil, onChange); !strings.HasPrefix(out, "OK") {
		t.Fatal(out)
	}
	if count != 1 {
		t.Fatal("successful edit not audited")
	}
	if out := w.executeWithProgress(context.Background(), ToolArgs{Op: "write", Path: "note.txt", Text: "new\n"}, true, yes, nil, onChange); !strings.Contains(out, "unchanged") {
		t.Fatal(out)
	}
	if count != 1 {
		t.Fatal("unchanged file audited")
	}
	if out := w.executeWithProgress(context.Background(), edit, true, yes, nil, onChange); !strings.HasPrefix(out, "ERROR") {
		t.Fatal(out)
	}
	if count != 1 {
		t.Fatal("failed edit audited")
	}
}
