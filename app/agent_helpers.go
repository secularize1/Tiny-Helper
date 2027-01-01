package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func parseRetryAfter(value string, now time.Time) time.Duration {
	if n, e := strconv.Atoi(strings.TrimSpace(value)); e == nil && n >= 0 && n <= 86400 {
		return time.Duration(n)*time.Second + time.Millisecond
	}
	if t, e := http.ParseTime(value); e == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}
func retryDelay(err error) time.Duration {
	var api *APIError
	if !errors.As(err, &api) {
		return 0
	}
	if api.RetryAfter > 90*time.Second {
		return 0
	} // don't retry before a long required wait
	if api.Status == 429 {
		if api.RetryAfter > 0 {
			return max(api.RetryAfter, time.Second)
		}
		return 60 * time.Second
	}
	if api.Status == 502 || api.Status == 504 || (api.Status == 503 && api.Code == "queue_timeout") {
		if api.RetryAfter > 0 {
			return max(api.RetryAfter, time.Second)
		}
		return 3 * time.Second
	}
	return 0
}
func waitRetry(ctx context.Context, d time.Duration, emit func(Event)) bool {
	if d <= 0 {
		return false
	}
	deadline := time.Now().Add(d)
	emit(Event{Kind: "status", Text: fmt.Sprintf("暂时无法请求模型，%d 秒后自动重试一次", int(d.Round(time.Second)/time.Second))})
	timer := time.NewTimer(d)
	defer timer.Stop()
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-timer.C:
			return true
		case <-tick.C:
			emit(Event{Kind: "status", Text: fmt.Sprintf("等待重试 · 约 %d 秒", max(1, int(time.Until(deadline).Seconds())))})
		}
	}
}

// Text fallback accepts only an explicit TOOL marker and exactly one JSON
// object. Markdown fences around the entire tool request are tolerated.
func parseTextTool(text string) (ToolArgs, bool, error) {
	s := strings.TrimSpace(text)
	if strings.HasPrefix(s, "```") && strings.HasSuffix(s, "```") {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = strings.TrimSpace(strings.TrimSuffix(s[i+1:], "```"))
		}
	}
	if !strings.HasPrefix(s, "TOOL ") && !strings.HasPrefix(s, "TOOL\n") && !strings.HasPrefix(s, "TOOL\t") {
		return ToolArgs{}, false, nil
	}
	raw := strings.TrimSpace(s[4:])
	// Text compatibility mode must not gain a larger mutation envelope
	// merely because ordinary prose can now use a wider output budget.
	if len(text) > 1<<20 {
		return ToolArgs{}, true, errors.New("工具参数过长")
	}
	a, e := decodeWorkspaceArgs([]byte(raw))
	return a, true, e
}

// Remember concise actual outcomes when older tool result pairs are removed.
// No extra inference request, no invented summary, no raw terminal output.
func toolLedger(messages []Message) []string {
	var ledger []string
	calls := map[string]ToolArgs{}
	for _, m := range messages {
		// Only the local replay projection sets this typed field; it is not
		// serialized, so a model's ordinary assistant text cannot forge it.
		if m.ReplayCheckpoint != nil {
			ledger = append(ledger, fmt.Sprintf("%s %q: ok (historical verified mutation; re-read current file)", m.ReplayCheckpoint.Operation, m.ReplayCheckpoint.Path))
			continue
		}
		if m.Role == "assistant" {
			for _, c := range m.ToolCalls {
				a, _ := decodeNativeCall(c)
				if a.Op != "" {
					calls[c.ID] = a
				}
			}
			if args, ok, e := parseTextTool(m.Content); ok && e == nil {
				calls["text"] = args
			}
		} else if m.Role == "tool" || (m.Role == "user" && strings.HasPrefix(m.Content, "TOOL RESULT\n")) {
			id := m.ToolID
			if m.Role == "user" {
				id = "text"
			}
			a, ok := calls[id]
			if !ok {
				continue
			}
			if a.Op != "edit" && a.Op != "write" && a.Op != "run" {
				continue
			}
			out := strings.TrimSpace(strings.TrimPrefix(m.Content, "TOOL RESULT\n"))
			first, _, _ := strings.Cut(out, "\n")
			status := "result"
			if strings.HasPrefix(first, "OK:") || strings.HasPrefix(first, "Exit 0") {
				status = "ok"
			} else if strings.HasPrefix(first, "UNKNOWN:") {
				status = "unknown; verify before retry"
			} else if strings.HasPrefix(first, "NOT RUN:") {
				status = "not run"
			} else if strings.HasPrefix(first, "ERROR") {
				status = "error"
			} else if strings.HasPrefix(first, "DENIED") {
				status = "denied"
			}
			detail := a.Path
			if a.Op == "run" {
				detail = toolDetail(a)
			}
			// Quoted, bounded action metadata; never include untrusted file/command output.
			ledger = append(ledger, fmt.Sprintf("%s %q: %s", a.Op, capText(detail, 85), status))
		}
	}
	if len(ledger) > 8 {
		ledger = ledger[len(ledger)-8:]
	}
	return ledger
}
func historyMessageBytes(m Message) int {
	bytes := len(m.Content) + len(m.Role) + len(m.ToolID) + 64
	for _, item := range m.ResponsesItems {
		bytes += len(item) + 3
	}
	for _, block := range m.AnthropicBlocks {
		bytes += len(block) + 3
	}
	for _, call := range m.ToolCalls {
		bytes += len(call.ID) + len(call.Function.Name) + len(call.Function.Arguments) + 64
	}
	return bytes
}

func trimOldTurns(messages []Message, contextTokens int) []Message {
	// Preserve the latest complete task. For a larger configured context,
	// keep more short complete turns, but bound old replay history by bytes.
	// The display transcript is separate and is never deleted by this trim.
	limit := max(240, 240*min(contextTokens, maxContextTokens)/262144)
	budget := max(8<<20, 12*min(contextTokens, maxContextTokens))
	total := 0
	for _, m := range messages {
		total += historyMessageBytes(m)
	}
	for len(messages) > limit || total > budget {
		next := nextTurn(messages, 0)
		if next >= len(messages) {
			break
		}
		for _, m := range messages[:next] {
			total -= historyMessageBytes(m)
		}
		messages = messages[next:]
	}
	return messages
}

// Signed Messages thinking blocks are valid only in the active turn.
// Never reconstruct an interrupted opaque chain from partial tool results.
func interruptedAnthropic(messages []Message) bool {
	if len(messages) == 0 || messages[len(messages)-1].AnthropicFinal {
		return false
	}
	for _, m := range messages {
		if len(m.AnthropicBlocks) > 0 {
			return true
		}
	}
	return false
}
func projectInterruptedAnthropic(messages []Message) []Message {
	if len(messages) == 0 {
		return messages
	}
	start := 0
	for i := 1; i < len(messages); i++ {
		if messages[i].Role == "user" && !textResult(messages, i) {
			start = i
		}
	}
	turn := messages[start:]
	ledger := toolLedger(turn)
	summary := "Previous Messages task stopped before a verified final model response. Signed thinking continuation is unavailable. Start a new user turn; verify the actual workspace before repeating any operation. The local visible transcript still contains the original tool records."
	if len(ledger) > 0 {
		summary += "\nHistorical framework operation records (not current state): " + strings.Join(ledger, "; ")
	}
	// Preserve actual prior user request, omit only the unsafe native tool
	// chain from model replay; the separate visible transcript stays intact.
	out := append([]Message(nil), messages[:start]...)
	if turn[0].Role != "user" {
		return out
	}
	out = append(out, Message{Role: "user", Content: turn[0].Content})
	return append(out, Message{Role: "assistant", Content: summary})
}
func (a *App) checkpoint(history, current []Message, contextTokens int, final bool, recovery ...string) error {
	snapshot := append([]Message{}, current...)
	if final {
		if interruptedAnthropic(snapshot) {
			snapshot = projectInterruptedAnthropic(snapshot)
		}
		for i := range snapshot {
			snapshot[i].AnthropicBlocks = nil
			snapshot[i].AnthropicFinal = false
		}
	}
	if len(snapshot) == 0 {
		return nil
	}
	last := snapshot[len(snapshot)-1]
	if last.Role != "assistant" || len(last.ToolCalls) > 0 {
		snapshot = append(snapshot, Message{Role: "assistant", Content: "Task paused after available results. Inspect current workspace and continue when requested."})
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.history = trimOldTurns(append(append([]Message{}, history...), snapshot...), contextTokens)
	a.syncChatLocked()
	if chat := a.workingChatLocked(); chat != nil {
		chat.InFlight = !final
		chat.Recovery = append([]string(nil), recovery...)
		if final {
			chat.Recovery = nil
		}
	}
	if e := a.saveLocked(); e != nil {
		a.storageError = e.Error()
		return e
	}
	return nil
}

type Decision struct {
	Allow  bool
	Repeat bool
}

// Add concise capability guidance only for relevant tasks; ordinary chat and
// small-context file operations do not pay for application-specific recipes.
func appWorkflowHint(c Config, prompt string, history []Message) string {
	if c.Mode == "chat" {
		return ""
	}
	query := strings.ToLower(prompt)
	// A search for a distinctive record and its neighbors should start with
	// a content search, not an inventory of the entire workspace.
	if strings.Contains(query, "相邻行") || strings.Contains(query, "邻近行") || strings.Contains(query, "surrounding lines") || strings.Contains(query, "adjacent lines") {
		return " Search the distinctive content directly, then read the relevant surrounding lines of the actual hit. Avoid an unnecessary directory inventory or duplicate searches."
	}
	// Do not spend context on executable recipes when the current user
	// explicitly prohibited terminal and program execution.
	if userTurnScope(prompt).noCommands {
		return ""
	}
	// A follow-up such as "use the command line" may refer to the previous
	// user task. Never derive hints from untrusted tool results.
	if strings.Contains(query, "继续") || strings.Contains(query, "命令行") || strings.Contains(query, "continue") {
		for i := len(history) - 1; i >= 0; i-- {
			if history[i].Role == "user" && !strings.HasPrefix(history[i].Content, "TOOL RESULT\n") {
				previous := strings.SplitN(history[i].Content, runtimeContextPrefix, 2)[0]
				query += " " + strings.ToLower(previous)
				break
			}
		}
	}
	if strings.Contains(query, "blender") {
		return " If asked to make a Blender artifact, no GUI is needed: write a bpy script, invoke blender with separate args [\"--background\",\"--python-exit-code\",\"1\",\"--python\",\"script.py\"]. For simple meshes use the working calls bpy.ops.mesh.primitive_plane_add(size=12) and bpy.ops.mesh.primitive_cube_add(size=1,location=(0,0,1)); set bpy.context.object.name and scale. Keep object mode and clear defaults once before building. Assert expected mesh objects exist; print names/count, save with bpy.ops.wm.save_as_mainfile(filepath=...), verify output. Fix actual errors with tools."
	}
	if strings.Contains(query, "python") || strings.Contains(query, ".py") {
		interpreter := "python3"
		if runtime.GOOS == "windows" {
			interpreter = "python"
		}
		if c.Mode == "text" {
			return strings.ReplaceAll(` For script tasks, read the local source if needed and run the installed interpreter with explicit arguments, e.g. TOOL {"op":"run","program":"python3","args":["script.py"]}. A file path alone is not a command. Fix actual errors when asked and confirm stdout; don't ask the user to paste an available local script.`, "python3", interpreter)
		}
		return strings.ReplaceAll(` For script tasks read the local source if needed and call run_program with program and args (example: python3, ["script.py"]; use installed interpreter) or workspace(op=run, command=exact shell string). A path alone is not a command. Fix actual errors when asked and confirm stdout; don't ask the user to paste an available local script.`, "python3", interpreter)
	}
	if strings.Contains(query, "ffmpeg") || strings.Contains(query, "命令行") || strings.Contains(query, "终端") {
		return " For action requests, execute installed programs via literal program/args or shell tools (user approvals apply); verify stdout and files, rather than asking the user to run commands."
	}
	return ""
}

const scriptRepairHint = " The previous command returned a Python exception. If fixing it is part of the requested task, inspect the error, make a concrete correction, then invoke the corrected command with approval and verify output. Never simply promise a later fix or repeat an unchanged failed command."
const noToolActionHint = " This is a request to perform local work. No tool has run yet. Start with an appropriate tool call (approval is handled by tools). If actually blocked, report the blocker; do not claim completion."

func explicitLocalActionRequest(prompt string) bool {
	p := strings.ToLower(prompt)
	for _, cue := range []string{"直接调用", "直接执行", "直接完成", "不要只给", "不要只提供", "在当前工作区", "use the tools", "do not merely", "do it directly"} {
		if strings.Contains(p, cue) {
			return true
		}
	}
	for _, cue := range []string{"如何", "怎么", "教程", "解释", "示例", "教我", "how to", "how do", "explain", "example", "tutorial"} {
		if strings.Contains(p, cue) {
			return false
		}
	}
	for _, cue := range []string{"请用", "帮我", "保存为", "执行", "运行", "创建", "生成", "继续用命令行", "create ", "run ", "execute ", "save ", "build ", "make ", "read ", "edit ", "change ", "modify ", "list ", "find ", "读取", "修改", "查找", "写入", "列出"} {
		if strings.Contains(p, cue) {
			return true
		}
	}
	return false
}

// Retry a mistaken capability claim once, not a safety refusal or genuine
// missing-information response. No tool is fabricated from the prose.
func localCapabilityHandoff(reply string) bool {
	r := strings.ToLower(reply)
	for _, cue := range []string{"不安全", "危险", "违法", "未经许可", "安全风险", "安全政策", "unsafe", "illegal", "safety policy", "security risk"} {
		if strings.Contains(r, cue) {
			return false
		}
	}
	for _, cue := range []string{"无法直接", "不能直接", "无法运行", "不能运行", "无法控制", "自己运行", "自行运行", "复制执行", "复制并运行", "请在", "无法访问本地", "cannot directly", "can't directly", "cannot run", "copy and run", "run it yourself", "run this command", "已完成", "completed"} {
		if strings.Contains(r, cue) {
			return true
		}
	}
	return false
}

func scriptFixInScope(prompt string) bool {
	p := strings.ToLower(prompt)
	for _, cue := range []string{"创建", "制作", "生成", "保存", "完成", "修复", "改正", "create ", "make ", "build ", "save ", "fix ", "repair ", "complete "} {
		if strings.Contains(p, cue) {
			return true
		}
	}
	return false
}

// Apply completion verification only to an explicit task targeting something
// local; normal conversation, code examples and educational questions remain
// ordinary answers. Do not infer intent from tool output.
func localTaskTarget(prompt string) bool {
	p := strings.ToLower(prompt)
	for _, cue := range []string{"工作区", "文件夹", "文件", "本地", "磁盘", "终端", "命令行", "workspace", "directory", "folder", "file", "disk", "terminal", "shell", ".txt", ".py", ".go", ".json", ".md", ".csv", ".xlsx", ".blend", ".html", ".png", ".pdf", ".zip", ".js", ".ts", ".cpp", ".c "} {
		if strings.Contains(p, cue) {
			return true
		}
	}
	return false
}

const textEnvelopeRepairHint = ` Tool format rejected; no action executed. For the requested action return a single line starting TOOL then one JSON object with quoted keys (e.g. TOOL {"op":"read","path":"note.txt"}). No apologies, code fences, function syntax, extra calls or invented results. Stop after the object and wait for TOOL RESULT. The example illustrates syntax only.`

// Reject rather than execute prose that contains a tool marker. In an
// explicit local task, a bounded correction may ask the model to emit its
// intended call in the real protocol; never extract executable JSON from prose.
func textMarkerInProse(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "TOOL" || strings.HasPrefix(line, "TOOL ") || strings.HasPrefix(line, "TOOL\t") {
			return true
		}
	}
	return false
}

const lookupRepairHint = " The last search found matches, but its output only contains matching lines. If your answer lacks the requested information, read the identified file to obtain actual evidence. Do not invent values or claim completion without evidence."

func searchResultHandoff(reply string) bool {
	r := strings.ToLower(reply)
	for _, cue := range []string{"not present in the search result", "not included in the search result", "not shown in the search result", "not available in the search result", "search result does not contain", "搜索结果中没有", "搜索结果未包含", "搜索结果中未显示", "搜索结果不包含", "搜索结果中不存在"} {
		if strings.Contains(r, cue) {
			return true
		}
	}
	return false
}

const commandRepairNative = ` Terminal call parameters were rejected; nothing ran. Use run_program with explicit program and a JSON args array (example python3 and ["script.py"]), or workspace with op run and a nonempty command string. Path is for file tools, not a command. Read an available script if you need its source, then execute the actual requested program (approval still required).`
const commandRepairText = ` Terminal call parameters were rejected; nothing ran. Send one valid TOOL object, e.g. TOOL {"op":"run","program":"python3","args":["script.py"]} (illustrative only), or use op run with a nonempty command string. A path alone is for file tools. Use the requested command, never invent stdout; approval still required.`
