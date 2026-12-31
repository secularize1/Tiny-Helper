package main

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Tighten tools only for explicit, whole-turn user restrictions. Never infer
// permission to execute from tool output, and never auto-authorize a command.
type turnScope struct{ noWrites, noCommands, preferProgram, choiceAvailable, calculator bool }

var globalFileRestriction = regexp.MustCompile(`(?:不改变文件|不要修改文件|不修改文件|不要改变文件|不更改文件|不要改文件)(?:$|[\s，。；、,;.!！?？])`)

func userTurnScope(prompt string) turnScope {
	p := strings.ToLower(prompt)
	has := func(phrases ...string) bool {
		for _, phrase := range phrases {
			if strings.Contains(p, phrase) {
				return true
			}
		}
		return false
	}
	noWrites := globalFileRestriction.MatchString(p) || has("不修改任何文件", "不要修改任何文件", "不要改变任何文件", "只读不改", "do not modify files", "do not change any files", "do not change files", "do not write files", "read-only access")
	if has("do not modify files except", "do not modify files other than", "do not change files except", "do not change any files except", "do not write files except", "除了目标文件", "除目标文件外") {
		noWrites = false
	}
	return turnScope{
		noWrites:   noWrites,
		calculator: wantsCalculator(prompt),
		noCommands: has("不要用终端", "不使用终端", "不执行终端", "不要运行终端", "不要执行终端", "不要运行命令", "不执行命令", "不要用 shell", "不用终端", "不使用命令行", "do not run shell commands", "do not use shell commands", "do not run commands", "no shell commands"),
	}
}
func (s turnScope) block(a ToolArgs) string {
	if a.Op == "calc" && !s.calculator {
		return "DENIED: numeric calculator not enabled for this turn; follow the user task."
	}
	if s.noWrites && (a.Op == "write" || a.Op == "edit") {
		return "DENIED: user explicitly prohibited file changes this turn; use read/search evidence and answer without writing."
	}
	if s.noCommands && a.Op == "run" {
		return "DENIED: user explicitly prohibited terminal/program execution this turn; use permitted workspace tools only."
	}
	return ""
}
func (s turnScope) hint() string {
	h := ""
	if s.noWrites {
		h += " User explicitly requested no file changes. Read/analyze only, do not create scripts or write/edit files. Answer from actual data."
	}
	if s.noCommands {
		h += " User explicitly prohibited terminal/program execution. Do not call run or run_program; use the allowed workspace file tools."
	}
	if s.calculator {
		h += " Use the exact calculator for numerical totals. Batch group and grand-total formulas from actual rows together (e.g. 2*3+4*5); avoid separate per-row calculations unless requested. No command execution."
	}
	return h
}

// Native tool menus mirror user-specified restrictions. The dispatch guard is
// still authoritative because an endpoint/model may ignore the schema.
func (s turnScope) schema() json.RawMessage {
	if !s.noWrites && !s.noCommands && !s.preferProgram && !s.choiceAvailable && !s.calculator {
		return toolSchema
	}
	var entries []map[string]any
	if json.Unmarshal(toolSchema, &entries) != nil {
		return toolSchema
	}
	out := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		f, _ := entry["function"].(map[string]any)
		name, _ := f["name"].(string)
		if (s.noWrites && (name == "edit_file" || name == "write_file")) || (s.noCommands && name == "run_program") {
			continue
		}
		if (s.noCommands || s.preferProgram) && name == "workspace" {
			if s.noCommands {
				f["description"] = "Read-only workspace inspection (no terminal or programs this turn)."
			} else {
				f["description"] = "Workspace files; use run_program for installed executable and literal args."
			}
			if params, ok := f["parameters"].(map[string]any); ok {
				if props, ok := params["properties"].(map[string]any); ok {
					delete(props, "command")
					if op, ok := props["op"].(map[string]any); ok {
						op["enum"] = []string{"list", "glob", "read", "search"}
					}
				}
			}
		}
		out = append(out, entry)
	}
	if s.choiceAvailable && !s.noWrites {
		var choiceTool map[string]any
		if json.Unmarshal([]byte(`{"type":"function","function":{"name":"choose_edit","description":"Select a numbered unique replacement candidate from an actual ambiguous edit result for the same unchanged file. Choose only the requested location; no guessing.","parameters":{"type":"object","properties":{"path":{"type":"string"},"choice":{"type":"integer","minimum":1,"maximum":4}},"required":["path","choice"],"additionalProperties":false}}}`), &choiceTool) == nil {
			out = append(out, choiceTool)
		}
	}
	if s.calculator {
		var calc map[string]any
		if json.Unmarshal([]byte(calculatorSchema), &calc) == nil {
			out = append(out, calc)
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return toolSchema
	}
	return b
}
