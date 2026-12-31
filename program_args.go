package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
)

func validateProgramArgs(a ToolArgs) error {
	if strings.TrimSpace(a.Program) == "" || len(a.Program) > 1024 || strings.HasPrefix(a.Program, "-") || strings.IndexFunc(a.Program, unicode.IsControl) >= 0 {
		return errors.New("program must be a literal executable name or path")
	}
	if a.Args == nil || len(a.Args) > 64 || a.Command != "" {
		return errors.New("run_program requires an explicit args array; do not combine with command")
	}
	total := len(a.Program)
	for _, arg := range a.Args {
		total += len(arg)
		if strings.ContainsRune(arg, 0) {
			return errors.New("program arguments cannot contain NUL")
		}
	}
	// A common model error copies argv[0] into args again. For Python
	// followed by a .py file or interpreter option, reject before approval;
	// never silently alter arguments or execute a different command.
	if len(a.Args) >= 2 {
		base := func(x string) string {
			return strings.ToLower(strings.TrimSuffix(filepath.Base(strings.ReplaceAll(x, "\\", "/")), ".exe"))
		}
		program, first := base(a.Program), base(a.Args[0])
		next := strings.ToLower(a.Args[1])
		if strings.HasPrefix(program, "python") && program == first && (strings.HasSuffix(next, ".py") || next == "-c" || next == "-m") {
			fixed, _ := json.Marshal(a.Args[1:])
			return fmt.Errorf("duplicate Python interpreter as first args entry; nothing ran. program already names the executable; submit a new call with args %s (literal values, approval still required)", capText(string(fixed), 500))
		}
	}
	if total > 12000 {
		return errors.New("program arguments are too long")
	}
	return nil
}
func programDetail(program string, args []string) string {
	// JSON preserves argument boundaries; keep URL ampersands readable.
	encode := func(v any) string {
		var buf bytes.Buffer
		e := json.NewEncoder(&buf)
		e.SetEscapeHTML(false)
		_ = e.Encode(v)
		return strings.TrimSuffix(buf.String(), "\n")
	}
	return "Program: " + encode(program) + "\nArgs: " + encode(args)
}

// Resolve the literal executable before approval. Relative paths are based on
// the workspace, not Tiny Helper's own directory. PATH lookup refuses ErrDot.
func resolveProgram(root, program string) (string, os.FileInfo, error) {
	name := program
	if !filepath.IsAbs(name) && (strings.ContainsAny(name, "/\\") || filepath.VolumeName(name) != "") {
		if filepath.VolumeName(name) != "" {
			return "", nil, errors.New("use an absolute executable path instead of drive-relative path")
		}
		name = filepath.Join(root, name)
		rel, e := filepath.Rel(root, name)
		if e != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", nil, errors.New("relative executable must stay in workspace; use explicit absolute path")
		}
	}
	resolved, e := exec.LookPath(name)
	if e != nil && errors.Is(e, exec.ErrNotFound) && filepath.Base(name) == name {
		// Registered Windows desktop programs are often not on PATH.
		// Keep ErrDot and explicit-path failures strict; the resolved program
		// still goes through the same approval and revalidation before launch.
		if found := installedProgramFallback(name); found != "" {
			resolved, e = found, nil
		}
	}
	if e != nil {
		return "", nil, fmt.Errorf("executable lookup: %w; use an explicit installed executable path if it is not on PATH", e)
	}
	resolved, e = filepath.Abs(resolved)
	if e != nil {
		return "", nil, e
	}
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(resolved))
		if ext != ".exe" && ext != ".com" {
			return "", nil, errors.New("run_program needs a native Windows executable; use shell mode for batch scripts")
		}
	}
	info, e := os.Stat(resolved)
	if e != nil {
		return "", nil, e
	}
	if !info.Mode().IsRegular() {
		return "", nil, errors.New("program is not a regular executable file")
	}
	return resolved, info, nil
}
func sameResolvedProgram(a, b string, first, second os.FileInfo) bool {
	samePath := a == b
	if runtime.GOOS == "windows" {
		samePath = strings.EqualFold(a, b)
	}
	return samePath && first != nil && second != nil && os.SameFile(first, second) && first.Size() == second.Size() && first.ModTime().Equal(second.ModTime())
}
