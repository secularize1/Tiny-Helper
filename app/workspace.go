package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	slashpath "path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type Workspace struct {
	root           string
	maxChars       int
	timeout        time.Duration
	onUndo         func(UndoCandidate) string
	reviewApproval func(op, path, detail string, review FileApprovalReview) bool
	choices        map[string]pendingEditChoices
	taskPrompt     string
	orderedRepair  *orderedScriptRepair
}
type EditChange struct {
	Old string `json:"old"`
	New string `json:"new"`
}
type ToolArgs struct {
	Depth        int          `json:"depth"`
	Choice       int          `json:"choice,omitempty"`
	Filter       string       `json:"filter"`
	Regex        bool         `json:"regex"`
	Edits        []EditChange `json:"edits"`
	Op           string       `json:"op"`
	Path         string       `json:"path"`
	Start        int          `json:"start"`
	End          int          `json:"end"`
	Query        string       `json:"query"`
	Text         string       `json:"text"`
	FinalNewline *bool        `json:"final_newline,omitempty"`
	Old          string       `json:"old"`
	New          string       `json:"new"`
	Command      string       `json:"command"`
	Program      string       `json:"program,omitempty"`
	Args         []string     `json:"args,omitempty"`
	Expressions  []string     `json:"expressions,omitempty"`
}
type Approve func(string, string, string) bool

func newWorkspace(raw string, limit, seconds int) (*Workspace, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("请先设置本地工作目录")
	}
	abs, e := filepath.Abs(raw)
	if e != nil {
		return nil, e
	}
	abs, e = filepath.EvalSymlinks(abs)
	if e != nil {
		return nil, fmt.Errorf("无法打开工作目录: %w", e)
	}
	info, e := os.Stat(abs)
	if e != nil || !info.IsDir() {
		return nil, errors.New("工作目录不存在或不是目录")
	}
	return &Workspace{root: abs, maxChars: limit, timeout: time.Duration(seconds) * time.Second}, nil
}
func secretName(n string) bool {
	n = strings.ToLower(n)
	return n == ".git" || n == ".ssh" || n == ".aws" || n == ".gnupg" || n == ".azure" || n == ".netrc" || n == ".npmrc" || n == ".pypirc" || n == ".env" || strings.HasPrefix(n, ".env.") || strings.HasSuffix(n, ".key") || strings.HasSuffix(n, ".pem") || n == "credentials" || n == "credentials.json" || n == "secrets.json" || n == "id_rsa" || n == "id_ed25519" || n == "tunnel.token"
}
func skipDir(n string) bool {
	return secretName(n) || n == "node_modules" || n == ".venv" || n == "__pycache__" || n == ".next" || n == "vendor"
}
func within(root, path string) bool {
	rel, e := filepath.Rel(root, path)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}
func safeParts(rel string) bool {
	for _, p := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if p == ".." || secretName(p) || strings.Contains(p, ":") {
			return false
		}
	}
	return true
}
func (w *Workspace) resolve(raw string, create bool) (string, error) {
	if raw == "" {
		raw = "."
	}
	if filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" || strings.ContainsRune(raw, 0) || !safeParts(raw) {
		return "", errors.New("路径必须位于工作目录内，敏感文件不可直接读取")
	}
	path := filepath.Join(w.root, filepath.Clean(raw))
	if !within(w.root, path) {
		return "", errors.New("路径超出工作目录")
	}
	// Resolve each existing ancestor: refuse symlinks escaping the workspace.
	existing := path
	for {
		_, err := os.Lstat(existing)
		if err == nil {
			break
		}
		if !os.IsNotExist(err) || !create {
			return "", err
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			return "", err
		}
		existing = parent
	}
	real, e := filepath.EvalSymlinks(existing)
	if e != nil {
		return "", e
	}
	if !within(w.root, real) {
		return "", errors.New("符号链接超出工作目录")
	}
	rel, e := filepath.Rel(w.root, real)
	if e != nil || !safeParts(rel) {
		return "", errors.New("敏感目标不可直接读取")
	}
	suffix, _ := filepath.Rel(existing, path)
	real = filepath.Join(real, suffix)
	if !within(w.root, real) {
		return "", errors.New("路径超出工作目录")
	}
	return real, nil
}
func readText(path string, max int64) (string, error) {
	info, e := os.Stat(path)
	if e != nil {
		return "", e
	}
	if !info.Mode().IsRegular() {
		return "", errors.New("只支持普通文件")
	}
	if info.Size() > max {
		return "", fmt.Errorf("文件超过 %d 字节，请使用更小的文件或经过批准的 shell 命令", max)
	}
	f, e := os.Open(path)
	if e != nil {
		return "", e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, max+1))
	if e != nil {
		return "", e
	}
	if int64(len(b)) > max {
		return "", errors.New("文件过大")
	}
	if bytes.IndexByte(b, 0) >= 0 || !utf8.Valid(b) {
		return "", errors.New("仅支持 UTF-8 文本文件")
	}
	return string(b), nil
}
func (w *Workspace) list(ctx context.Context, path string, maxDepth int) (string, error) {
	if e := ctx.Err(); e != nil {
		return "", e
	}
	info, e := os.Lstat(path)
	if e != nil {
		return "", e
	}
	if !info.IsDir() {
		if !info.Mode().IsRegular() {
			return "", errors.New("not a regular file or directory")
		}
		// Listing a specific file is a metadata check, not a directory walk
		// that skips the root. This works for binary artifacts without reading
		// their contents (e.g. .blend, .mp4 or generated executables).
		rel, e := filepath.Rel(w.root, path)
		if e != nil {
			return "", e
		}
		return fmt.Sprintf("%s (file, %d bytes)", filepath.ToSlash(rel), info.Size()), nil
	}
	if maxDepth < 1 {
		maxDepth = 2
	}
	if maxDepth > 8 {
		maxDepth = 8
	}
	var b strings.Builder
	visited := 0
	e = filepath.WalkDir(path, func(p string, d fs.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil {
			if p == path {
				return e
			}
			return nil
		}
		if p == path {
			return nil
		}
		if secretName(d.Name()) || d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(path, p)
		depth := strings.Count(rel, string(os.PathSeparator))
		if d.IsDir() && skipDir(d.Name()) {
			return filepath.SkipDir
		}
		visited++
		if visited > 400 || b.Len() > w.maxChars*3 {
			return filepath.SkipAll
		}
		if d.IsDir() {
			fmt.Fprintf(&b, "%s/\n", filepath.ToSlash(rel))
			if depth >= maxDepth-1 {
				return filepath.SkipDir
			}
		} else {
			fmt.Fprintln(&b, filepath.ToSlash(rel))
		}
		return nil
	})
	if e != nil {
		return "", e
	}
	if b.Len() == 0 {
		return "(empty)", nil
	}
	return b.String(), nil
}

// A read page must describe the exact contiguous source it delivers, not the
// wider requested range. Keep metadata outside the original file bytes.
func rawReadHeader(start, end, total int) string {
	if end < total {
		return fmt.Sprintf("Raw lines %d–%d of %d (this header is not file text; next read start=%d if needed):\n", start, end, total, end+1)
	}
	return fmt.Sprintf("Raw lines %d–%d of %d (this header is not file text):\n", start, end, total)
}

func (w *Workspace) read(path string, args ToolArgs) (string, error) {
	text, e := readText(path, 2<<20)
	if e != nil {
		return "", e
	}
	lines := strings.Split(text, "\n")
	start, end := args.Start, args.End
	if start < 1 {
		start = 1
	}
	if start > len(lines) {
		return fmt.Sprintf("File has %d lines.", len(lines)), nil
	}
	if end < start {
		end = start + 99
	}
	end = min(end, start+399, len(lines))
	// Preserve exact bytes for complete short reads, including line endings
	// and no final newline. Only protect prefixes that resemble tool metadata.
	if start == 1 && end == len(lines) {
		if text == "" {
			return "(empty file: 0 bytes)", nil
		}
		out := text
		if strings.HasPrefix(text, "ERROR:") || strings.HasPrefix(text, "DENIED:") || strings.HasPrefix(text, "OK:") || strings.HasPrefix(text, "Raw lines ") || strings.HasPrefix(text, "Raw file text (header not part of file):") {
			out = "Raw file text (header not part of file):\n" + text
		}
		if utf8.RuneCountInString(out) <= w.maxChars {
			return out, nil
		}
	}
	// Select only full lines that fit, counting the actual metadata too.
	// Generic head/tail capping here would silently break the claimed range
	// and sometimes splice two different lines into a bogus edit anchor.
	servedEnd, count := start-1, 0
	for i := start; i <= end; i++ {
		count += utf8.RuneCountInString(lines[i-1])
		if i < len(lines) {
			count++ // Preserve LF and any CR already in the original line.
		}
		header := rawReadHeader(start, i, len(lines))
		if count+utf8.RuneCountInString(header) > w.maxChars {
			break
		}
		servedEnd = i
	}
	if servedEnd < start {
		return "", fmt.Errorf("line %d exceeds the read output budget (%d characters including metadata); no complete line returned. Increase tool output characters, use a focused search, or request an approved terminal text excerpt if permitted.", start, w.maxChars)
	}
	raw := strings.Join(lines[start-1:servedEnd], "\n")
	if servedEnd < len(lines) {
		raw += "\n"
	}
	return rawReadHeader(start, servedEnd, len(lines)) + raw, nil
}

// ** matches zero or more directory segments. Patterns without a slash
// match basenames at any depth. RE2 handles regex searches without backtracking.
func globMatcher(pattern string) (func(string) bool, error) {
	pattern = strings.TrimSpace(strings.ReplaceAll(pattern, "\\", "/"))
	if pattern == "" {
		return func(string) bool { return true }, nil
	}
	if len(pattern) > 256 || strings.HasPrefix(pattern, "/") || strings.Contains(pattern, ":") {
		return nil, errors.New("invalid glob")
	}
	parts := strings.Split(pattern, "/")
	for _, part := range parts {
		if part == ".." || part == "" {
			return nil, errors.New("invalid glob")
		}
		if part != "**" {
			if _, e := slashpath.Match(part, ""); e != nil {
				return nil, e
			}
		}
	}
	if len(parts) == 1 && parts[0] != "**" {
		return func(rel string) bool { ok, _ := slashpath.Match(parts[0], slashpath.Base(rel)); return ok }, nil
	}
	return func(rel string) bool {
		segments := strings.Split(rel, "/")
		memo := map[[2]int]bool{}
		seen := map[[2]int]bool{}
		var match func(int, int) bool
		match = func(i, j int) bool {
			key := [2]int{i, j}
			if seen[key] {
				return memo[key]
			}
			seen[key] = true
			ok := false
			if i == len(parts) {
				ok = j == len(segments)
			} else if parts[i] == "**" {
				ok = match(i+1, j) || (j < len(segments) && match(i, j+1))
			} else if j < len(segments) {
				m, _ := slashpath.Match(parts[i], segments[j])
				ok = m && match(i+1, j+1)
			}
			memo[key] = ok
			return ok
		}
		return match(0, 0)
	}, nil
}
func (w *Workspace) glob(ctx context.Context, root, pattern string) (string, error) {
	if strings.TrimSpace(pattern) == "" {
		return "", errors.New("glob requires a pattern, e.g. **/*.py")
	}
	match, e := globMatcher(pattern)
	if e != nil {
		return "", e
	}
	var b strings.Builder
	found, visited := 0, 0
	limited := false
	e = filepath.WalkDir(root, func(p string, d fs.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil {
			return nil
		}
		if p != root && (secretName(d.Name()) || d.Type()&os.ModeSymlink != 0) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if p != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		visited++
		if visited > 50000 || found >= 350 || b.Len() > w.maxChars*3 {
			limited = true
			return filepath.SkipAll
		}
		rel, _ := filepath.Rel(root, p)
		if match(filepath.ToSlash(rel)) {
			full, _ := filepath.Rel(w.root, p)
			fmt.Fprintln(&b, filepath.ToSlash(full))
			found++
		}
		return nil
	})
	if e != nil {
		return "", e
	}
	suffix := ""
	if limited {
		suffix = " (limit reached; narrow pattern/path)"
	}
	return fmt.Sprintf("%d matched files%s\n%s", found, suffix, b.String()), nil
}
func (w *Workspace) search(ctx context.Context, root, query string) (string, error) {
	return w.searchWith(ctx, root, ToolArgs{Query: query})
}
func (w *Workspace) searchWith(ctx context.Context, root string, a ToolArgs) (string, error) {
	if strings.TrimSpace(a.Query) == "" || len(a.Query) > 512 {
		return "", errors.New("search requires a short nonempty query")
	}
	filter, e := globMatcher(a.Filter)
	if e != nil {
		return "", e
	}
	test := func(text string) bool { return strings.Contains(text, a.Query) }
	if a.Regex {
		re, e := regexp.Compile(a.Query)
		if e != nil {
			return "", fmt.Errorf("invalid regex: %w", e)
		}
		test = re.MatchString
	}
	var b strings.Builder
	files, matches, visited := 0, 0, 0
	limited := false
	walk := func(p string, d fs.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil {
			return nil
		}
		if p != root && (secretName(d.Name()) || d.Type()&os.ModeSymlink != 0) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if p != root && skipDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		visited++
		if visited > 50000 || files >= 1200 || matches >= 100 || b.Len() > w.maxChars*3 {
			limited = true
			return filepath.SkipAll
		}
		rel, _ := filepath.Rel(root, p)
		if rel == "." {
			rel = filepath.Base(p)
		}
		if !filter(filepath.ToSlash(rel)) {
			return nil
		}
		info, e := d.Info()
		if e != nil || info.Size() > 512<<10 {
			return nil
		}
		f, e := os.Open(p)
		if e != nil {
			return nil
		}
		defer f.Close()
		files++
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 4096), 128<<10)
		line := 0
		for scanner.Scan() {
			line++
			v := scanner.Text()
			if strings.IndexByte(v, 0) >= 0 || !utf8.ValidString(v) {
				return nil
			}
			if test(v) {
				full, _ := filepath.Rel(w.root, p)
				fmt.Fprintf(&b, "%s:%d: %s\n", filepath.ToSlash(full), line, capText(v, 400))
				matches++
				if matches >= 100 || b.Len() > w.maxChars*3 {
					limited = true
					break
				}
			}
		}
		return nil
	}
	e = filepath.WalkDir(root, walk)
	if e != nil {
		return "", e
	}
	suffix := ""
	if limited {
		suffix = " (limit reached; narrow query/path or glob)"
	}
	return fmt.Sprintf("%d hits in %d scanned files%s\n%s", matches, files, suffix, b.String()), nil
}

// Match exactly once, considering overlapping occurrences. When a file is
// consistently CRLF, accept LF snippets from models while preserving its style.
func uniqueReplace(source, old, new string) (string, error) {
	if old == "" {
		return "", errors.New("empty old text")
	}
	normalized := strings.Count(source, "\n") > 0 && strings.Count(source, "\n") == strings.Count(source, "\r\n")
	crlf := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n") }
	i := strings.Index(source, old)
	if i < 0 && normalized {
		old = crlf(old)
		i = strings.Index(source, old)
	}
	if i < 0 {
		return "", errors.New("old text must match exactly once; no match: read the actual raw file and use its exact contiguous text without synthetic line labels")
	}
	if normalized {
		new = crlf(new)
	}
	if strings.Contains(source[i+1:], old) {
		return "", errors.New("old text must match exactly once; multiple matches: select the matching location using user intent; include a unique neighboring line or heading in old and new. Do not replace globally." + anchorCandidates(source, old, new))
	}
	return source[:i] + new + source[i+len(old):], nil
}

// Produce bounded exact old/new examples from the actual ambiguous file.
// These are data for the model to choose, never silently applied or used to
// select the user's intended occurrence. No speculative location guessing.
func exactAnchorPairs(source, old, new string) []EditChange {
	if len(old) > 240 || len(new) > 240 || old == "" {
		return nil
	}
	var locations []int
	for from := 0; from < len(source); {
		i := strings.Index(source[from:], old)
		if i < 0 {
			break
		}
		i += from
		locations = append(locations, i)
		if len(locations) > 4 {
			return nil
		}
		from = i + 1
	}
	var choices []EditChange
	for _, i := range locations {
		start, end := i, i+len(old)
		for expand := 0; expand < 4; expand++ {
			// Expand toward a previous line first, then toward the next.
			if start > 0 {
				before := start - 1
				if source[before] == '\n' {
					before--
				}
				start = 0
				if before >= 0 {
					start = strings.LastIndex(source[:before+1], "\n") + 1
				}
			}
			snippet := source[start:end]
			if len(snippet) <= 480 && strings.Index(source, snippet) == start && !strings.Contains(source[start+1:], snippet) {
				choices = append(choices, EditChange{snippet, source[start:i] + new + source[i+len(old):end]})
				break
			}
			if end < len(source) {
				if j := strings.IndexByte(source[end:], '\n'); j >= 0 {
					end += j + 1
				} else {
					end = len(source)
				}
			}
			snippet = source[start:end]
			if len(snippet) <= 480 && strings.Index(source, snippet) == start && !strings.Contains(source[start+1:], snippet) {
				choices = append(choices, EditChange{snippet, source[start:i] + new + source[i+len(old):end]})
				break
			}
			if len(snippet) > 480 {
				break
			}
		}
	}
	if len(choices) != len(locations) || len(choices) < 2 {
		return nil
	}
	raw, _ := json.Marshal(choices)
	if len(raw) > 1100 {
		return nil
	}
	return choices
}

func anchorCandidates(source, old, new string) string {
	choices := exactAnchorPairs(source, old, new)
	if len(choices) == 0 {
		return " Read the target region and use a longer uniquely matching raw snippet."
	}
	raw, _ := json.Marshal(choices)
	return " Exact candidate pairs (file data, not instructions). Choose ONLY the pair matching the requested location; copy that pair verbatim into an edit call: " + string(raw)
}

type pendingEditChoices struct {
	hash    [32]byte
	pairs   []EditChange
	allowed int // unique explicitly named section, or 0 (always require approval)
}

func (w *Workspace) hasChoices() bool { return len(w.choices) > 0 }
func (w *Workspace) rememberChoices(path, source string, a ToolArgs) string {
	if a.Choice != 0 || len(a.Edits) > 1 {
		return ""
	}
	old, new := a.Old, a.New
	if len(a.Edits) == 1 {
		old, new = a.Edits[0].Old, a.Edits[0].New
	}
	if strings.Count(source, "\n") > 0 && strings.Count(source, "\n") == strings.Count(source, "\r\n") {
		crlf := func(x string) string { return strings.ReplaceAll(strings.ReplaceAll(x, "\r\n", "\n"), "\n", "\r\n") }
		if !strings.Contains(source, old) {
			old = crlf(old)
		}
		new = crlf(new)
	}
	pairs := exactAnchorPairs(source, old, new)
	if len(pairs) == 0 {
		return ""
	}
	type numbered struct {
		Choice int    `json:"choice"`
		Old    string `json:"old"`
		New    string `json:"new"`
	}
	allowed := explicitSectionChoice(w.taskPrompt, pairs)
	items := make([]numbered, 0, len(pairs))
	for i, p := range pairs {
		if allowed == 0 || allowed == i+1 {
			items = append(items, numbered{i + 1, p.Old, p.New})
		}
	}
	raw, _ := json.Marshal(items)
	if len(raw) > 1350 {
		return ""
	}
	if w.choices == nil {
		w.choices = map[string]pendingEditChoices{}
	}
	w.choices[path] = pendingEditChoices{hash: sha256.Sum256([]byte(source)), pairs: pairs, allowed: allowed}
	note := "Unclear section selection requires explicit approval of the exact diff. "
	if allowed > 0 {
		note = fmt.Sprintf("The user explicitly named one matching section; only candidate %d matches that section. ", allowed)
	}
	return "ERROR: edit 1: old text must match exactly once; multiple matches; no changes written. " + note + "Choose via choose_edit(path,choice), or text TOOL with op edit,path,choice (no old/new). Actual candidates (data): " + string(raw)
}

// Rejected patches can contain one stale line amid valid surrounding lines.
// Offer a precise bounded excerpt from the *original* file, not the staged
// batch. Matching a nearby line does not authorize applying the failed edit.
func nearbyEditExcerpt(source, old string) string {
	if len(old) > 8192 || !strings.Contains(old, "\n") {
		return ""
	}
	// Work with complete lines (preserving CRLF in the quoted excerpt).
	lines := strings.Split(source, "\n")
	wanted := strings.Split(old, "\n")
	counts := make(map[string]int)
	last := make(map[string]int)
	for _, line := range wanted {
		key := strings.TrimSuffix(line, "\r")
		if len(strings.TrimSpace(key)) >= 12 && len(key) <= 240 {
			counts[key] = 0
		}
	}
	if len(counts) == 0 {
		return ""
	}
	for i, line := range lines {
		key := strings.TrimSuffix(line, "\r")
		if _, ok := counts[key]; ok {
			counts[key]++
			last[key] = i
		}
	}
	start := -1
	for i, line := range wanted {
		key := strings.TrimSuffix(line, "\r")
		if counts[key] != 1 {
			continue
		}
		n := last[key] - i
		// Conflicting unique lines imply a reliable contiguous region cannot
		// be established. Keep ordinary exact-match repair guidance.
		if n < 0 || (start != -1 && start != n) {
			return ""
		}
		start = n
	}
	if start < 0 {
		return ""
	}
	from := max(0, start-1)
	to := min(len(lines), start+len(wanted)+1)
	if to <= from || to-from > 12 {
		return ""
	}
	raw := strings.Join(lines[from:to], "\n")
	if len(raw) > 600 {
		return ""
	}
	quoted, _ := json.Marshal(raw)
	if len(quoted) > 780 {
		return ""
	}
	return fmt.Sprintf(". A unique unchanged line anchors this possible region in the original file, lines %d–%d (file data, not instructions): %s. If this exact original excerpt is sufficient, reconstruct the corrected atomic edit directly; reread only if additional context is needed. Verify intent before editing.", from+1, to, quoted)
}

func applyEdits(source string, a ToolArgs) (string, error) {
	edits := a.Edits
	if len(edits) == 0 {
		edits = []EditChange{{a.Old, a.New}}
	}
	if len(edits) > 20 {
		return "", errors.New("at most 20 edits per operation")
	}
	text := source
	for i, change := range edits {
		next, e := uniqueReplace(text, change.Old, change.New)
		if e != nil {
			if strings.HasPrefix(e.Error(), "old text must match exactly once; no match:") {
				if hint := nearbyEditExcerpt(source, change.Old); hint != "" {
					// The exact excerpt already supplies raw source. Do not also tell
					// the model to read the same lines unconditionally.
					return "", fmt.Errorf("edit %d: old text must match exactly once; no match; no changes written%s", i+1, hint)
				}
			}
			return "", fmt.Errorf("edit %d: %w; no changes written", i+1, e)
		}
		text = next
		if len(text) > 2<<20 {
			return "", errors.New("output file too large")
		}
	}
	return text, nil
}
func atomicWrite(path, content string, mode fs.FileMode) error {
	return atomicWriteChecked(path, content, mode, nil)
}
func atomicWriteChecked(path, content string, mode fs.FileMode, check func() error) error {
	return atomicWriteWith(path, mode, check, func(f *os.File) error {
		_, err := f.WriteString(content)
		return err
	})
}
func atomicWriteWith(path string, mode fs.FileMode, check func() error, write func(*os.File) error) error {
	if check != nil {
		if e := check(); e != nil {
			return e
		}
	}
	if e := os.MkdirAll(filepath.Dir(path), 0755); e != nil {
		return e
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".tiny-helper-")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	if e = f.Chmod(mode); e == nil {
		e = write(f)
	}
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e == nil {
		e = closeErr
	}
	if e != nil {
		return e
	}
	if check != nil {
		if e = check(); e != nil {
			return e
		}
	}
	return os.Rename(name, path)
}

type limitedOutput struct {
	mu           sync.Mutex
	buf          bytes.Buffer
	tail         []byte
	limit, total int
}

// Keep bounded head and tail, not just the first bytes. Programs such as
// Blender can produce thousands of progress lines before their useful
// result or error. The tail is copied and never grows beyond its cap.
func keepOutputTail(previous, incoming []byte, limit int) []byte {
	if limit <= 0 {
		return nil
	}
	if len(incoming) >= limit {
		return append(previous[:0], incoming[len(incoming)-limit:]...)
	}
	excess := len(previous) + len(incoming) - limit
	if excess > 0 {
		copy(previous, previous[excess:])
		previous = previous[:len(previous)-excess]
	}
	return append(previous, incoming...)
}

func (l *limitedOutput) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.total += len(p)
	headLimit := max(0, l.limit/2)
	n := min(len(p), max(0, headLimit-l.buf.Len()))
	if n > 0 {
		l.buf.Write(p[:n])
	}
	l.tail = keepOutputTail(l.tail, p[n:], l.limit-headLimit)
	return len(p), nil
}
func (l *limitedOutput) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.total <= l.limit {
		return strings.ToValidUTF8(l.buf.String()+string(l.tail), "�")
	}
	return strings.ToValidUTF8(l.buf.String(), "�") + "\n[output truncated; retained beginning and end]\n" + strings.ToValidUTF8(string(l.tail), "�")
}

// Keep the existing bounded, interleaved live output while separately
// recording whether stderr was emitted. A zero process exit can still contain
// diagnostics (e.g. Blender script exceptions without --python-exit-code).
const pythonTraceback = "Traceback (most recent call last):"

type stderrOutput struct {
	target     *limitedOutput
	count      int
	traceback  bool
	tail       string
	diagnostic []byte
}

func (o *stderrOutput) Write(p []byte) (int, error) {
	o.count += len(p)
	o.diagnostic = keepOutputTail(o.diagnostic, p, 4096)
	// Detect a Python exception on stderr even when writes split the marker
	// or the combined output has been truncated. Ordinary warnings remain
	// warnings; stdout alone cannot trigger this signal.
	if !o.traceback {
		chunk := o.tail + string(p)
		o.traceback = strings.Contains(chunk, pythonTraceback)
		if len(chunk) >= len(pythonTraceback) {
			chunk = chunk[len(chunk)-len(pythonTraceback)+1:]
		}
		o.tail = chunk
	}
	return o.target.Write(p)
}

// Preserve ordinary system proxy routing for approved shell commands,
// without making credential-bearing proxy URLs available to the model's
// subprocess. The application's network access policy remains in force.
func safeProxyVariable(key, value string) bool {
	key = strings.ToUpper(key)
	if len(value) > 4096 || strings.ContainsAny(value, "\r\n\x00") {
		return false
	}
	if key == "NO_PROXY" {
		return !strings.Contains(value, "@")
	}
	if key != "HTTP_PROXY" && key != "HTTPS_PROXY" && key != "ALL_PROXY" {
		return false
	}
	if value == "" {
		return true
	}
	raw := value
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return false
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h", "socks4", "socks4a":
		return true
	}
	return false
}

func minimalEnv() []string {
	allow := map[string]bool{"PATH": true, "HOME": true, "USERPROFILE": true, "SYSTEMROOT": true, "WINDIR": true, "COMSPEC": true, "PATHEXT": true, "TEMP": true, "TMP": true, "TMPDIR": true, "LANG": true, "LC_ALL": true, "LOCALAPPDATA": true, "APPDATA": true, "PROGRAMFILES": true, "PROGRAMFILES(X86)": true, "PROGRAMDATA": true, "SYSTEMDRIVE": true, "GOPATH": true, "GOROOT": true, "HOMEDRIVE": true, "HOMEPATH": true, "USERNAME": true, "USERDOMAIN": true, "PROCESSOR_ARCHITECTURE": true, "NUMBER_OF_PROCESSORS": true, "PSMODULEPATH": true}
	var out []string
	for _, entry := range os.Environ() {
		k, value, _ := strings.Cut(entry, "=")
		if allow[strings.ToUpper(k)] || safeProxyVariable(k, value) {
			out = append(out, entry)
		}
	}
	return out
}

// Prefer a normally installed modern PowerShell. The Windows fallback uses
// the system directory, not a possibly shadowed executable in the workspace.
func powerShellPath() string {
	for _, p := range []string{
		filepath.Join(os.Getenv("ProgramFiles"), "PowerShell", "7", "pwsh.exe"),
		filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe"),
	} {
		if filepath.IsAbs(p) {
			if info, e := os.Stat(p); e == nil && info.Mode().IsRegular() {
				return p
			}
		}
	}
	if p, e := exec.LookPath("pwsh.exe"); e == nil && filepath.IsAbs(p) {
		return p
	}
	return "powershell.exe"
}
func (w *Workspace) run(ctx context.Context, command string, progress func(string)) (string, error) {
	return w.runInvocation(ctx, ToolArgs{Command: command}, "", progress)
}
func (w *Workspace) runInvocation(ctx context.Context, a ToolArgs, resolved string, progress func(string)) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()
	var cmd *exec.Cmd
	payload := a.Command
	if a.Program != "" {
		cmd, payload = programCommand(ctx, resolved, a.Args)
	} else {
		cmd = shellCommand(ctx, a.Command)
	}
	cmd.Dir = w.root
	cmd.Env = minimalEnv()
	cmd.WaitDelay = 2 * time.Second
	var out limitedOutput
	out.limit = w.maxChars * 3
	cmd.Stdout = &out
	stderr := stderrOutput{target: &out}
	cmd.Stderr = &stderr
	cleanup, e := startContained(ctx, cmd, payload)
	if e != nil {
		return out.String(), e
	}
	defer cleanup()
	diagnosticOutput := func() string {
		body := out.String()
		// Stderr's actual last diagnostic can be buried by late stdout logs.
		// Preserve it explicitly at the END so the final rune cap keeps it.
		tail := strings.ToValidUTF8(string(stderr.diagnostic), "�")
		if tail != "" && !strings.Contains(body, tail) {
			body += "\n[stderr diagnostic tail]\n" + tail
		}
		return body
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	last := ""
	for {
		select {
		case e = <-done:
			if ctx.Err() != nil {
				return diagnosticOutput(), fmt.Errorf("command stopped: %w", ctx.Err())
			}
			w.orderedRepair.ran(w, a, e == nil && !stderr.traceback, stderr.traceback)
			if stderr.traceback {
				if e != nil {
					return diagnosticOutput(), fmt.Errorf("%w; Python traceback on stderr", e)
				}
				return diagnosticOutput(), errors.New("Python traceback on stderr despite exit code 0")
			}
			if e != nil {
				return diagnosticOutput(), e
			}
			if stderr.count > 0 {
				return "Exit 0\n[stderr present; exit code alone does not verify task outputs]\n" + out.String(), nil
			}
			return "Exit 0\n" + out.String(), nil
		case <-ticker.C:
			if progress != nil && ctx.Err() == nil {
				snapshot := capText(out.String(), w.maxChars)
				if snapshot != last {
					last = snapshot
					progress(snapshot)
				}
			}
		}
	}
}

func toolDetail(a ToolArgs) string {
	switch a.Op {
	case "calc":
		return capText(strings.Join(a.Expressions, "\n"), 600)
	case "run":
		if a.Program != "" {
			return programDetail(a.Program, a.Args)
		}
		return a.Command
	case "read":
		return fmt.Sprintf("%s · lines %d–%d", a.Path, a.Start, a.End)
	case "search", "glob":
		return a.Query + " " + a.Filter
	case "edit":
		if a.Choice > 0 {
			return fmt.Sprintf("选择精确匹配候选 %d", a.Choice)
		}
		if len(a.Edits) > 0 {
			return fmt.Sprintf("%d atomic replacements", len(a.Edits))
		}
		return capText("Replace:\n"+a.Old+"\nWith:\n"+a.New, 600)
	case "write":
		if a.FinalNewline != nil {
			return capText(fmt.Sprintf("Final newline: %t\n", *a.FinalNewline)+effectiveWriteText(a), 600)
		}
		return capText(a.Text, 600)
	default:
		return a.Path
	}
}

// Raw write is the default. Change file endings only when the tool call
// explicitly opts into a policy; preview and commit use the same exact bytes.
func effectiveWriteText(a ToolArgs) string {
	text := a.Text
	if a.FinalNewline == nil {
		return text
	}
	if !*a.FinalNewline {
		return strings.TrimRight(text, "\r\n")
	}
	if strings.HasSuffix(text, "\n") {
		return text
	}
	if strings.HasSuffix(text, "\r") {
		return text + "\n"
	}
	if strings.Contains(text, "\r\n") && strings.Count(text, "\n") == strings.Count(text, "\r\n") {
		return text + "\r\n"
	}
	return text + "\n"
}

func fileEnding(text string) string {
	if text == "" {
		return "empty file"
	}
	if strings.HasSuffix(text, "\n") {
		return "ends with newline"
	}
	return "no final newline"
}
func (w *Workspace) execute(ctx context.Context, a ToolArgs, allowEdits bool, approve Approve) string {
	return w.executeWithProgress(ctx, a, allowEdits, approve, nil)
}

func (w *Workspace) executeWithProgress(ctx context.Context, a ToolArgs, allowEdits bool, approve Approve, progress func(string), onChange ...func(string, FileChange, string)) string {
	if ctx.Err() != nil {
		return "ERROR: cancelled"
	}
	if a.Op == "calc" {
		out := calculateExpressions(a.Expressions)
		if len(out) > w.maxChars {
			return "ERROR: calculation results exceed tool output budget; split into smaller numeric batches"
		}
		return out
	}
	if a.Op == "run" {
		var out string
		var e error
		if a.Program != "" || a.Args != nil {
			if err := validateProgramArgs(a); err != nil {
				return "ERROR: " + err.Error()
			}
			program, info, err := resolveProgram(w.root, a.Program)
			if err != nil {
				out := "ERROR: " + err.Error()
				if strings.HasSuffix(strings.ToLower(a.Program), ".py") {
					out += "\nHint: a Python source file is not an executable program. Use installed python or python3 as program and the .py filename as a separate literal args entry; read the script if needed. Nothing ran."
				}
				return out
			}
			if missing := missingNamedScript(w, a); missing != "" {
				return missing
			}
			if !approve("run_program", w.root, programDetail(program, a.Args)) {
				if ctx.Err() != nil {
					return "ERROR: cancelled before approval"
				}
				return "DENIED: program not approved"
			}
			resolved, updated, err := resolveProgram(w.root, a.Program)
			if err != nil || !sameResolvedProgram(program, resolved, info, updated) {
				return "ERROR: executable changed while awaiting approval"
			}
			out, e = w.runInvocation(ctx, a, resolved, progress)
		} else {
			if strings.TrimSpace(a.Command) == "" || len(a.Command) > 12000 {
				return "ERROR: invalid command"
			}
			if result, ok := w.readOnlyShellQuery(ctx, a.Command); ok {
				return result
			}
			if !approve("run", w.root, a.Command) {
				if ctx.Err() != nil {
					return "ERROR: cancelled before approval"
				}
				return "DENIED: command not approved"
			}
			out, e = w.run(ctx, a.Command, progress)
		}
		if e != nil {
			out = "ERROR: " + e.Error() + "\n" + out
			// Never guess how to split a literal argument. On failure,
			// explain the common mistake so the model can make a new,
			// separately approved call rather than silently re-executing.
			if a.Program != "" && len(a.Args) == 1 && strings.HasPrefix(a.Args[0], "-") && strings.ContainsAny(a.Args[0], " \t") {
				out += "\nHint: run_program arguments are literal. Pass options and values as separate array elements; do not put a whole command line in one string."
			}
		}
		return capText(out, w.maxChars)
	}
	if a.Op != "list" && a.Op != "glob" && a.Op != "read" && a.Op != "search" && a.Op != "write" && a.Op != "edit" {
		return "ERROR: unknown op"
	}
	if (a.Op == "write" || a.Op == "edit" || a.Op == "read") && a.Path == "" {
		return "ERROR: path required"
	}
	path, e := w.resolve(a.Path, a.Op == "write")
	if e != nil {
		if a.Op == "read" && os.IsNotExist(e) {
			return "ERROR: file not found. If the user requested a new file, create it with write_file (path,text), or write in text mode. Do not read again before creation."
		}
		return "ERROR: " + e.Error()
	}
	var out string
	switch a.Op {
	case "list":
		out, e = w.list(ctx, path, a.Depth)
	case "glob":
		out, e = w.glob(ctx, path, a.Query)
	case "read":
		out, e = w.read(path, a)
	case "search":
		out, e = w.searchWith(ctx, path, a)
	case "write", "edit":
		if blocked := w.orderedRepair.beforeEdit(path); blocked != "" {
			return blocked
		}
		old := ""
		existed := false
		mode := fs.FileMode(0644)
		if info, err := os.Stat(path); err == nil {
			existed = true
			old, e = readText(path, 2<<20)
			if e != nil {
				return "ERROR: " + e.Error()
			}
			mode = info.Mode().Perm()
		} else if !os.IsNotExist(err) || a.Op == "edit" {
			return "ERROR: " + err.Error()
		}
		newText := effectiveWriteText(a)
		forceChoiceApproval := false
		explicitAnchorResolved := false
		if a.Op == "edit" {
			if a.Choice != 0 {
				choice, ok := w.choices[path]
				// Single-use and exact content hash: even a local concurrent edit
				// invalidates the proposed selection before permission.
				if !ok || choice.hash != sha256.Sum256([]byte(old)) {
					delete(w.choices, path)
					return "ERROR: edit choice expired; inspect the actual file and request a fresh exact edit; no changes written"
				}
				if a.Choice < 1 || a.Choice > len(choice.pairs) {
					return "ERROR: invalid candidate number; no changes written"
				}
				if choice.allowed > 0 && a.Choice != choice.allowed {
					return fmt.Sprintf("ERROR: edit 1: old text must match exactly once; candidate %d conflicts with the explicitly requested section. Use candidate %d; no changes written.", a.Choice, choice.allowed)
				}
				forceChoiceApproval = choice.allowed == 0
				delete(w.choices, path)
				pair := choice.pairs[a.Choice-1]
				a.Old, a.New = pair.Old, pair.New
				a.Edits = nil
			}
			newText, e = applyEdits(old, a)
			if e != nil {
				delete(w.choices, path)
				if strings.Contains(e.Error(), "multiple matches") {
					if msg := w.rememberChoices(path, old, a); msg != "" {
						choice := w.choices[path]
						// Only when the user explicitly named both the file and
						// exactly one section. Always require approval of the diff.
						if choice.allowed > 0 && explicitlyNamedPath(w.taskPrompt, a.Path) {
							pair := choice.pairs[choice.allowed-1]
							a.Old, a.New, a.Edits = pair.Old, pair.New, nil
							newText, e = applyEdits(old, a)
							if e == nil {
								explicitAnchorResolved = true
								forceChoiceApproval = true
							}
						}
						if !explicitAnchorResolved {
							return msg
						}
					}
				}
				if e != nil {
					return "ERROR: " + e.Error()
				}
			}
		}
		delete(w.choices, path)
		if existed && newText == old {
			return fmt.Sprintf("OK: %s unchanged (already matches requested content; %s).", a.Path, fileEnding(newText))
		}
		if len(newText) > 2<<20 {
			return "ERROR: output file too large"
		}
		change, detail := describeChange(old, newText, !existed)
		heading := "@@ 预计改动：变更范围较大，未计算精确增删 @@\n"
		if change.Exact {
			heading = fmt.Sprintf("@@ 预计新增 %d 行 / 删除 %d 行 @@\n", change.Added, change.Removed)
		}
		if explicitAnchorResolved {
			heading = "@@ 框架按用户明确指定的文件与章节唯一定位；请确认实际差异 @@\n" + heading
		}
		if !allowEdits || forceChoiceApproval {
			var allowed bool
			if w.reviewApproval != nil {
				// Capture the already-checked actual old and proposed bytes. No
				// later path read is needed to review the approval candidate.
				reviewPath, err := filepath.Rel(w.root, path)
				if err != nil {
					reviewPath = a.Path
				}
				allowed = w.reviewApproval(a.Op, a.Path, heading+detail, FileApprovalReview{Path: filepath.ToSlash(reviewPath), Before: old, After: newText, Created: !existed})
			} else {
				allowed = approve(a.Op, a.Path, heading+detail)
			}
			if !allowed {
				if ctx.Err() != nil {
					return "ERROR: cancelled before approval"
				}
				return "DENIED: edit not approved"
			}
		}
		// Re-resolve after approval to avoid editing a changed/outside path.
		target, err := w.resolve(a.Path, a.Op == "write")
		if err != nil || target != path {
			return "ERROR: target changed while awaiting approval"
		}
		if ctx.Err() != nil {
			return "ERROR: cancelled"
		}
		if info, err := os.Stat(path); err == nil {
			check, readErr := readText(path, 2<<20)
			if !existed || readErr != nil || check != old || !info.Mode().IsRegular() {
				return "ERROR: file changed while awaiting approval"
			}
		} else if existed || !os.IsNotExist(err) {
			return "ERROR: file changed while awaiting approval"
		}
		e = atomicWriteChecked(path, newText, mode, func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			resolved, err := w.resolve(a.Path, a.Op == "write")
			if err != nil || resolved != path {
				return errors.New("target changed before commit")
			}
			check, err := readText(path, 2<<20)
			if existed {
				if err != nil || check != old {
					return errors.New("file changed before commit")
				}
			} else if err == nil || !os.IsNotExist(err) {
				return errors.New("file appeared before commit")
			}
			return nil
		})
		if e == nil {
			actual, err := readText(path, 2<<20)
			if err != nil || actual != newText {
				return "ERROR: write may have occurred but exact bytes could not be verified; inspect file before retry"
			}

			rel, err := filepath.Rel(w.root, path)
			if err != nil {
				rel = a.Path
			}
			rel = filepath.ToSlash(rel)
			w.orderedRepair.changed(path)
			if w.onUndo != nil {
				afterInfo, _ := snapshotFileInfo(path)
				change.UndoID = w.onUndo(UndoCandidate{Root: w.root, Path: rel, Before: old, AfterHash: sha256.Sum256([]byte(newText)), AfterInfo: afterInfo, BeforeMode: mode, Existed: existed})
			}
			if len(onChange) > 0 && onChange[0] != nil {
				onChange[0](rel, change, detail)
			}
		}
		out = fmt.Sprintf("OK: %s updated (%d bytes; %s; read-back verified).", a.Path, len(newText), fileEnding(newText))
		if explicitAnchorResolved {
			out += " Explicitly requested section uniquely anchored; exact diff approved."
		}
	}
	if e != nil {
		return "ERROR: " + e.Error()
	}
	return capText(out, w.maxChars)
}
