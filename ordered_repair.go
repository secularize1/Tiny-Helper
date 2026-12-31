package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// An explicitly requested run -> repair -> rerun sequence is not satisfied
// by a correct edit alone. Track real, completed process invocations for the
// single user's named existing Python file, without auto-running anything.
type orderedScriptRepair struct {
	path       string
	script     string
	initialRan bool
	needsRun   bool
}

func explicitOrderedRepair(prompt, script string) bool {
	if script == "" {
		return false
	}
	p := strings.ToLower(prompt)
	name := regexp.QuoteMeta(strings.ToLower(script))
	// Restrict to the named file in an explicit ordered request. Do not apply
	// to examples, requests to repair before running, or ambiguous prose.
	for _, re := range []string{
		`(?:运行|执行)\s*[\x60"']?` + name + `[\x60"']?[^。；\n]{0,100}(?:修复|修正|改正)[^。；\n]{0,100}(?:再运行|再次运行|重新运行|再执行|再次执行|重新执行)`,
		`\b(?:run|execute)\s+[\x60"']?` + name + `[\x60"']?[^.;\n]{0,120}(?:\bfix\b|\brepair\b|\bcorrect\b)[^.;\n]{0,120}(?:rerun|re-run|run (?:it )?again|execute (?:it )?again)`,
	} {
		if regexp.MustCompile(re).MatchString(p) {
			for _, negation := range []string{"不要先运行", "不必先运行", "先不要运行", "不要运行", "禁止运行", "无需运行", "不要执行", "do not run", "don't run", "without running", "no need to run", "do not execute"} {
				if strings.Contains(p, negation) {
					return false
				}
			}
			return true
		}
	}
	return false
}

var pythonInterpreter = regexp.MustCompile(`(?i)^(?:python(?:[23](?:\.[0-9]+)?)?|py)(?:\.exe)?$`)

func (o *orderedScriptRepair) matches(w *Workspace, a ToolArgs) bool {
	if o == nil {
		return false
	}
	program, args := a.Program, a.Args
	if program == "" {
		parts := strings.Fields(strings.TrimSpace(a.Command))
		if len(parts) < 2 {
			return false
		}
		program = strings.Trim(parts[0], "\"'")
		args = append([]string(nil), parts[1:]...)
		for i := range args {
			args[i] = strings.Trim(args[i], "\"'")
		}
	}
	base := filepath.Base(strings.ReplaceAll(program, "\\", "/"))
	if !pythonInterpreter.MatchString(base) {
		return false
	}
	if len(args) == 2 && (args[0] == "-u" || args[0] == "-B" || ((strings.EqualFold(base, "py") || strings.EqualFold(base, "py.exe")) && args[0] == "-3")) {
		args = args[1:]
	}
	if len(args) != 1 {
		return false
	}
	p, err := w.resolve(args[0], false)
	return err == nil && mutationKey(p) == mutationKey(o.path)
}

func (o *orderedScriptRepair) beforeEdit(path string) string {
	if o != nil && mutationKey(path) == mutationKey(o.path) && !o.initialRan {
		return "ERROR: user explicitly requested an actual initial run of the named script before repair. No changes written. Request the approved interpreter invocation first and inspect its exit result."
	}
	return ""
}

func (o *orderedScriptRepair) changed(path string) {
	if o != nil && mutationKey(path) == mutationKey(o.path) {
		o.needsRun = true
	}
}

func (o *orderedScriptRepair) ran(w *Workspace, args ToolArgs, ok, traceback bool) {
	// A shell can fail before the interpreter starts. Only a successful exact
	// invocation or a real Python traceback counts as shell evidence.
	if args.Program == "" && !ok && !traceback {
		return
	}
	if !o.matches(w, args) {
		return
	}
	o.initialRan = true
	o.needsRun = !ok
}
func (o *orderedScriptRepair) pending() bool { return o != nil && (!o.initialRan || o.needsRun) }
func (o *orderedScriptRepair) hint() string {
	if o == nil {
		return ""
	}
	if !o.initialRan {
		return fmt.Sprintf(" User explicitly ordered run before repair: request actual approved execution of %q first, without editing it. Read its exit result, then repair and rerun.", o.script)
	}
	if o.needsRun {
		return fmt.Sprintf(" The ordered repair remains unverified: get an actual successful approved rerun of %q after repairing it. Do not claim completion without the exit result.", o.script)
	}
	return ""
}
