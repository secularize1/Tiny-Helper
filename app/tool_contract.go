package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// Only explicit, well-typed edits can reach the filesystem. In particular a
// missing new/text is not an accidental deletion/empty overwrite.
func decodeWorkspaceArgs(raw []byte) (ToolArgs, error) { return decodeToolArgs(raw, "") }
func decodeNativeCall(call Call) (ToolArgs, error) {
	switch call.Function.Name {
	case "read_skill_reference":
		return decodeToolArgs([]byte(call.Function.Arguments), "skill_read")
	case "calculate":
		return decodeToolArgs([]byte(call.Function.Arguments), "calc")
	case "workspace":
		return decodeWorkspaceArgs([]byte(call.Function.Arguments))
	case "edit_file":
		return decodeToolArgs([]byte(call.Function.Arguments), "edit")
	case "choose_edit":
		a, e := decodeToolArgs([]byte(call.Function.Arguments), "edit")
		if e == nil && a.Choice <= 0 {
			return a, errors.New("choose_edit requires path and a positive candidate choice")
		}
		return a, e
	case "write_file":
		return decodeToolArgs([]byte(call.Function.Arguments), "write")
	case "run_program":
		a, e := decodeToolArgs([]byte(call.Function.Arguments), "run")
		if e != nil {
			return a, e
		}
		if a.Program == "" {
			return a, errors.New("run_program requires program and args")
		}
		return a, nil
	default:
		return ToolArgs{}, errors.New("unknown workspace function")
	}
}
func decodeToolArgs(raw []byte, forced string) (ToolArgs, error) {
	var a ToolArgs
	if err := json.Unmarshal(raw, &a); err != nil {
		a = ToolArgs{Op: forced}
		return a, errors.New("invalid workspace JSON object")
	}
	if err := uniqueToolKeys(raw); err != nil {
		if forced != "" {
			a.Op = forced
		}
		return a, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return a, errors.New("invalid workspace JSON object")
	}
	if forced != "" {
		if a.Op != "" && a.Op != forced {
			return a, errors.New("function operation does not match the tool name")
		}
		a.Op = forced
	}
	if _, present := fields["choice"]; present {
		if a.Op != "edit" || a.Choice < 1 || a.Choice > 4 || strings.TrimSpace(a.Path) == "" {
			return a, errors.New("choice must be a positive numbered edit candidate with path")
		}
		for _, field := range []string{"old", "new", "edits", "text", "command", "program", "args", "final_newline"} {
			if _, found := fields[field]; found {
				return a, errors.New("candidate choice cannot be mixed with replacement text or commands")
			}
		}
		return a, nil
	}
	if a.Op == "skill_read" {
		for k := range fields {
			if k != "op" && k != "path" {
				return a, errors.New("read_skill_reference accepts only relative path")
			}
		}
		if v := fields["path"]; len(v) == 0 || v[0] != '"' || strings.TrimSpace(a.Path) == "" {
			return a, errors.New("read_skill_reference requires path")
		}
		return a, nil
	}
	hasString := func(m map[string]json.RawMessage, k string) bool {
		v := m[k]
		return len(v) > 0 && v[0] == '"'
	}
	if value, present := fields["final_newline"]; present {
		if a.Op != "write" || (string(value) != "true" && string(value) != "false") {
			return a, errors.New("final_newline must be an explicit boolean for write_file only; no changes written")
		}
	}
	pairOK := func(m map[string]json.RawMessage, old string) bool {
		return hasString(m, "old") && old != "" && hasString(m, "new")
	}
	if _, present := fields["expressions"]; present && a.Op != "calc" {
		return a, errors.New("expressions are for calculate only")
	}
	if a.Op == "calc" {
		for key := range fields {
			if key != "op" && key != "expressions" {
				return a, errors.New("calculate accepts only numeric expressions")
			}
		}
		var expressions []json.RawMessage
		if json.Unmarshal(fields["expressions"], &expressions) != nil || len(expressions) < 1 || len(expressions) > 16 || len(expressions) != len(a.Expressions) {
			return a, errors.New("calculate needs 1–16 expressions")
		}
		for _, expr := range expressions {
			if len(expr) == 0 || expr[0] != '"' {
				return a, errors.New("each expression must be a string")
			}
		}
		return a, nil
	}
	_, programPresent := fields["program"]
	_, argsPresent := fields["args"]
	if (programPresent || argsPresent) && a.Op != "run" {
		return a, errors.New("program and args are for run_program only")
	}
	switch a.Op {
	case "run":
		if programPresent || argsPresent {
			var args []json.RawMessage
			if !hasString(fields, "program") || !argsPresent || json.Unmarshal(fields["args"], &args) != nil || args == nil || a.Args == nil {
				return a, errors.New("run_program requires a program string and args array")
			}
			for _, raw := range args {
				if len(raw) == 0 || raw[0] != '"' {
					return a, errors.New("every program argument must be a string")
				}
			}
			if _, present := fields["command"]; present {
				return a, errors.New("literal program and shell command cannot be mixed")
			}
			return a, validateProgramArgs(a)
		}
		if !hasString(fields, "command") || strings.TrimSpace(a.Command) == "" {
			return a, errors.New("run requires command or program,args")
		}
		return a, nil
	case "read":
		if !hasString(fields, "path") || strings.TrimSpace(a.Path) == "" {
			return a, errors.New("read requires a file path")
		}
		return a, nil
	case "search":
		if !hasString(fields, "query") || strings.TrimSpace(a.Query) == "" {
			return a, errors.New("search requires a nonempty query")
		}
		return a, nil
	case "list", "glob":
		return a, nil
	case "write":
		if strings.TrimSpace(a.Path) == "" || !hasString(fields, "text") {
			return a, errors.New("write requires path and explicit text (full raw file content); no changes written")
		}
	case "edit":
		invalid := errors.New(`edit requires path, nonempty old and explicit new (or edits:[{"old":"...","new":"..."}]); text is WRITE only. Use exact raw text without read line numbers. No changes written.`)
		if strings.TrimSpace(a.Path) == "" || a.Text != "" {
			return a, invalid
		}
		if arr, ok := fields["edits"]; ok && string(arr) != "null" {
			var pairs []map[string]json.RawMessage
			if err := json.Unmarshal(arr, &pairs); err != nil || len(pairs) == 0 || len(pairs) > 20 || len(pairs) != len(a.Edits) || a.Old != "" || a.New != "" {
				return a, invalid
			}
			for i, p := range pairs {
				if !pairOK(p, a.Edits[i].Old) {
					return a, invalid
				}
			}
		} else if !pairOK(fields, a.Old) {
			return a, invalid
		}
	default:
		return a, errors.New("unknown workspace operation")
	}
	return a, nil
}

// Reject ambiguous duplicate keys (including case aliases accepted by
// encoding/json) before a file or command argument is interpreted. Keep
// nesting bounded; raw file contents are JSON strings, not parsed as objects.
func uniqueToolKeys(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var visit func(int) error
	visit = func(depth int) error {
		if depth > 32 {
			return errors.New("tool JSON nesting too deep")
		}
		t, err := dec.Token()
		if err != nil {
			return err
		}
		d, ok := t.(json.Delim)
		if !ok {
			return nil
		}
		switch d {
		case '{':
			keys := map[string]bool{}
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return err
				}
				name, ok := key.(string)
				if !ok {
					return errors.New("invalid tool JSON key")
				}
				name = strings.ToLower(name)
				if keys[name] {
					return errors.New("duplicate tool JSON key; no action executed")
				}
				keys[name] = true
				if err := visit(depth + 1); err != nil {
					return err
				}
			}
		case '[':
			for dec.More() {
				if err := visit(depth + 1); err != nil {
					return err
				}
			}
		default:
			return errors.New("invalid tool JSON")
		}
		_, err = dec.Token()
		return err
	}
	if err := visit(0); err != nil {
		return errors.New("invalid or ambiguous workspace JSON object: " + err.Error())
	}
	return nil
}

type fileIssue struct {
	path               string
	repairable, denied bool
	anchorFailure      bool
	invalidAttempts    int
}
type mutationEvidence struct{ issues map[string]fileIssue }

func mutationKey(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	k := filepath.ToSlash(filepath.Clean(path))
	if runtime.GOOS == "windows" {
		k = strings.ToLower(k)
	}
	return k
}
func (m *mutationEvidence) record(a ToolArgs, result string, invalid bool) {
	if a.Op != "edit" && a.Op != "write" {
		return
	}
	if m.issues == nil {
		m.issues = map[string]fileIssue{}
	}
	key := mutationKey(a.Path)
	if strings.HasPrefix(result, "OK:") {
		delete(m.issues, key)
		return
	}
	prior := m.issues[key]
	denied := prior.denied || strings.HasPrefix(result, "DENIED:")
	path := a.Path
	if key == "" {
		path = "未指定文件"
	}
	attempts := prior.invalidAttempts
	if invalid {
		attempts++
	} else {
		attempts = 0
	}
	anchor := a.Op == "edit" && strings.HasPrefix(result, "ERROR: edit ") && strings.Contains(result, "old text must match exactly once") && strings.Contains(result, "no changes written")
	m.issues[key] = fileIssue{path: path, repairable: (invalid || anchor) && key != "" && !denied, denied: denied, anchorFailure: anchor, invalidAttempts: attempts}
}
func (m *mutationEvidence) pending() bool { return len(m.issues) > 0 }
func (m *mutationEvidence) repeatedInvalid() bool {
	for _, issue := range m.issues {
		if issue.invalidAttempts >= 3 {
			return true
		}
	}
	return false
}
func (m *mutationEvidence) canRepair() bool {
	repair := false
	for _, issue := range m.issues {
		if issue.denied {
			return false
		}
		repair = repair || issue.repairable
	}
	return repair
}
func (m *mutationEvidence) anchorFailure() bool {
	for _, issue := range m.issues {
		if issue.anchorFailure && issue.repairable {
			return true
		}
	}
	return false
}
func (m *mutationEvidence) argumentFailure() bool {
	for _, issue := range m.issues {
		if !issue.anchorFailure && issue.repairable {
			return true
		}
	}
	return false
}
func (m *mutationEvidence) summary() string {
	paths := make([]string, 0, len(m.issues))
	for _, issue := range m.issues {
		paths = append(paths, capText(issue.path, 80))
	}
	sort.Strings(paths)
	if len(paths) > 5 {
		paths = append(paths[:5], "…")
	}
	return "文件操作尚未成功：" + strings.Join(paths, "、") + "。请以工具结果和磁盘变更为准。"
}

const repairInstruction = " A file tool rejected malformed arguments. Use edit_file(path,old,new) or edits pairs for exact replacement; text is only for write_file. No change occurred on rejection. Correct the requested action before answering; never claim a failed tool succeeded."

const anchorRepairInstruction = " A precise edit was rejected because old must match exactly once. No bytes changed. This is not a global replacement limitation: if numbered candidates exist, select the matching number using choose_edit(path,choice), or text TOOL with op edit,path,choice. Otherwise read the raw target region and include a unique surrounding heading or neighboring line in both old and new, and preserve those context lines unchanged. Edit only the requested occurrence, never guess or replace every match. Correct the failed edit with the actual tool before answering."

const repairTextInstruction = " A file tool rejected malformed arguments. Send TOOL with op edit, path, old and new (or edits pairs); text is only for write. No change occurred on rejection. Correct the requested action before answering; never claim a failed tool succeeded."

// Repeating an unchanged missing-file read wastes model calls, not disk I/O.
// A different tool or successful read resets the counter. Track the last
// terminal command separately; never mark its nonzero exit as success.
type workflowEvidence struct {
	missing                string
	misses                 int
	commandFailed          bool
	commandArgumentFailure bool
	scriptException        bool
	calls                  int
	succeeded              int
	failed                 int
	lastFailed             bool
	searchNeedsFollowup    bool
	failedSignatures       map[string]int
	deniedSignatures       map[string]bool
	repeatedFailure        bool
	failedInvocation       string
	changedAfterException  bool
	unchangedRetries       int
	unchangedEdits         int
}

const unchangedScriptFailure = "ERROR: unchanged command after Python traceback on stderr; correct the script before requesting another execution."

func (w workflowEvidence) unchangedScriptRetry(a ToolArgs) bool {
	return a.Op == "run" && w.scriptException && !w.changedAfterException && w.failedInvocation == toolDetail(a)
}

func actionSignature(a ToolArgs) string {
	if a.Op != "run" {
		a.Path = mutationKey(a.Path)
	}
	raw, _ := json.Marshal(a)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

func (w workflowEvidence) deniedBefore(a ToolArgs) bool {
	return w.deniedSignatures[actionSignature(a)]
}

func (w *workflowEvidence) record(a ToolArgs, result string, invalid ...bool) {
	w.calls++
	failed := strings.HasPrefix(result, "ERROR:") || strings.HasPrefix(result, "DENIED:") || (a.Op == "run" && !strings.HasPrefix(result, "Exit 0"))
	w.lastFailed = failed
	w.searchNeedsFollowup = a.Op == "search" && !failed && strings.Contains(result, " hits in ") && !strings.HasPrefix(result, "0 hits")

	if failed {
		w.failed++
		if w.failedSignatures == nil {
			w.failedSignatures = map[string]int{}
		}
		key := actionSignature(a)
		if strings.HasPrefix(result, "DENIED:") {
			if w.deniedSignatures == nil {
				w.deniedSignatures = map[string]bool{}
			}
			w.deniedSignatures[key] = true
		}
		w.failedSignatures[key]++
		if w.failedSignatures[key] >= 3 {
			w.repeatedFailure = true
		}
	} else {
		w.succeeded++
		if a.Op == "write" || a.Op == "edit" || a.Op == "run" {
			w.failedSignatures = nil
		}
	}
	if a.Op == "read" && strings.HasPrefix(result, "ERROR: file not found.") {
		key := mutationKey(a.Path)
		if key == w.missing {
			w.misses++
		} else {
			w.missing = key
			w.misses = 1
		}
	} else {
		w.missing = ""
		w.misses = 0
	}
	if (a.Op == "write" || a.Op == "edit") && strings.HasPrefix(result, "OK:") {
		if strings.Contains(result, " updated (") {
			w.changedAfterException = true
			w.unchangedRetries = 0
			w.unchangedEdits = 0
		} else if w.scriptException && !w.changedAfterException && strings.Contains(result, " unchanged (") {
			// A no-op edit is not a script repair. Bound repeated attempts
			// rather than allowing a model to spend the entire step budget.
			w.unchangedEdits++
		}
	}
	if a.Op == "run" {
		w.commandFailed = !strings.HasPrefix(result, "Exit 0")
		w.commandArgumentFailure = len(invalid) > 0 && invalid[0]
		if result == unchangedScriptFailure {
			w.unchangedRetries++
			return
		}
		w.scriptException = strings.HasPrefix(result, "ERROR:") && strings.Contains(result, "Python traceback on stderr")
		w.failedInvocation = toolDetail(a)
		w.changedAfterException = false
		w.unchangedRetries = 0
		w.unchangedEdits = 0
	}
}
func (w workflowEvidence) stuck() bool {
	return w.misses >= 3 || w.unchangedRetries >= 2 || w.unchangedEdits >= 3 || w.repeatedFailure
}
func (w workflowEvidence) stuckSummary() string {
	if w.unchangedEdits >= 3 {
		return "脚本异常后连续三次请求的文件修改均无实际变化，已暂停；请依据真实错误修正。"
	}
	if w.unchangedRetries >= 2 {
		return "脚本异常后连续请求未修改的相同命令，已暂停重复执行；请先修正脚本。"
	}
	if w.repeatedFailure && w.misses < 3 {
		return "相同工具操作多次失败，已暂停重复执行；请先检查实际错误结果。"
	}
	return "同一文件连续不存在：" + capText(w.missing, 120) + "。已暂停重复读取；如需新建，请使用写入工具。"
}

func recoverableProgramLookup(a ToolArgs, result string) bool {
	return a.Op == "run" && strings.HasPrefix(result, "ERROR:") && strings.Contains(result, "a Python source file is not an executable program")
}
