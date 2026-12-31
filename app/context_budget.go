package main

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

func messageEstimate(m Message) int {
	b, _ := json.Marshal(m)
	n := len(b)
	for _, block := range m.AnthropicBlocks {
		n += len(block) + 1
	}
	return (n+2)/3 + 12
}
func estimateOverhead(mode string) int {
	n := 32
	if mode == "native" {
		n += (len(toolSchema)+2)/3 + 32
	}
	return n
}
func estimate(messages []Message, mode string) int {
	n := estimateOverhead(mode)
	for _, m := range messages {
		n += messageEstimate(m)
	}
	return n
}

// Budget calibration is scoped to a single task and endpoint/model. A model
// reporting more prompt tokens than our inexpensive estimate can only tighten
// the budget, never silently increase it or take space from requested output.
type contextBudget struct {
	window int
	limit  int
	scale  int // thousandths, >= 1000
}

func newContextBudget(c Config) contextBudget {
	target := c.Context - c.Output - 128
	return contextBudget{window: target, limit: target, scale: 1000}
}
func (b contextBudget) target() int {
	return min(b.limit, b.window*1000/b.scale)
}
func (b contextBudget) adjusted(estimated int) int {
	return int((int64(estimated)*int64(b.scale) + 999) / 1000)
}
func (b *contextBudget) observe(estimated int, u *Usage) {
	if u == nil || estimated <= 0 || u.Prompt <= estimated {
		return
	}
	// Bound arithmetic even for a malformed usage field; a very large ratio
	// makes the following preflight stop rather than send an oversized request.
	actual := min(u.Prompt, estimated*8)
	ratio := int((int64(actual)*1000 + int64(estimated) - 1) / int64(estimated))
	b.scale = max(b.scale, ratio)
}
func (b *contextBudget) tighten(rejectedEstimate int) {
	// The retry must actually be smaller than the rejected request, even if
	// the first request was already far below the configured context window.
	b.limit = min(b.target()*3/4, rejectedEstimate*7/8)
}

// A textual tool result looks like a user message to Chat Completions.
// Distinguish it from a new turn using the actual preceding protocol message.
func textResult(messages []Message, i int) bool {
	if i >= 1 && messages[i].Role == "user" && strings.HasPrefix(messages[i].Content, runtimeReadbackPrefix) {
		return true
	}
	if i < 1 || messages[i].Role != "user" || !strings.HasPrefix(messages[i].Content, "TOOL RESULT\n") || messages[i-1].Role != "assistant" {
		return false
	}
	_, matched, _ := parseTextTool(messages[i-1].Content)
	return matched
}
func nextTurn(messages []Message, start int) int {
	for i := start + 1; i < len(messages); i++ {
		if messages[i].Role == "user" && !textResult(messages, i) {
			return i
		}
	}
	return len(messages)
}
func groupEnd(messages []Message, start int) int {
	end := start + 1
	for end < len(messages) && (messages[end].Role == "tool" || textResult(messages, end)) {
		end++
	}
	return end
}

// A completed single mutation can be represented by its actual outcome
// instead of replaying a giant write_file payload. Only do this as a last
// resort; do not drop reads, failed/unknown actions or mixed tool batches.
func compactableMutation(group []Message) bool {
	if len(group) != 2 || group[0].Role != "assistant" || len(group[0].ResponsesItems) > 0 || len(group[0].AnthropicBlocks) > 0 {
		return false
	}
	var args ToolArgs
	var err error
	if len(group[0].ToolCalls) == 1 && group[0].Content == "" && group[1].Role == "tool" && group[1].ToolID == group[0].ToolCalls[0].ID {
		args, err = decodeNativeCall(group[0].ToolCalls[0])
	} else if textResult(group, 1) {
		args, _, err = parseTextTool(group[0].Content)
	} else {
		return false
	}
	result := strings.TrimPrefix(group[1].Content, "TOOL RESULT\n")
	return err == nil && (args.Op == "write" || args.Op == "edit") && strings.HasPrefix(result, "OK:") && len(toolLedger(group)) == 1
}

// Context pruning may shorten even an originally exact read page. Never
// retain its old range header while splicing the contents. The actual result
// in the visible transcript/checkpoint remains unchanged.
func compactToolResult(s string, limit int) string {
	prefix := ""
	body := s
	if strings.HasPrefix(body, "TOOL RESULT\n") {
		prefix = "TOOL RESULT\n"
		body = strings.TrimPrefix(body, prefix)
	} else if strings.HasPrefix(body, runtimeReadbackPrefix) {
		// Preserve the special prefix used by textResult; don't let a
		// compacted runtime result look like a fresh user instruction.
		if meta, raw, ok := strings.Cut(body, "Actual read result:\n"); ok {
			prefix, body = meta+"Actual read result:\n", raw
		}
	}
	header, raw, ok := strings.Cut(body, "\n")
	if !ok || !strings.HasPrefix(header, "Raw lines ") || !strings.Contains(header, "(this header is not file text") {
		return capText(s, limit)
	}
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	marker := prefix + "[File read truncated by context; original range omitted. Re-read if exact lines needed.]\n"
	if utf8.RuneCountInString(marker) >= limit {
		if strings.HasPrefix(prefix, runtimeReadbackPrefix) {
			marker = runtimeReadbackPrefix + "[File read truncated; re-read if needed.]"
		}
		return capText(marker, limit)
	}
	return marker + capText(raw, limit-utf8.RuneCountInString(marker))
}

// Keep the exact current user request and the newest complete tool group.
// Trim older results selectively before touching the newest result. Every
// retained call keeps its own result and verbatim function arguments.
func compact(history, current []Message, c Config, target int, hint ...string) ([]Message, int, error) {
	if len(current) == 0 {
		return nil, 0, errors.New("没有当前任务")
	}
	base := Message{Role: "system", Content: promptFor(c) + strings.Join(hint, "")}
	cur := append([]Message(nil), current...)
	opaqueCurrent := false
	for _, m := range cur {
		if len(m.ResponsesItems) > 0 || len(m.AnthropicBlocks) > 0 {
			opaqueCurrent = true
			break
		}
	}
	hc, cc := make([]int, len(history)), make([]int, len(cur))
	total := estimateOverhead(c.Mode) + messageEstimate(base)
	for i, m := range history {
		hc[i] = messageEstimate(m)
		total += hc[i]
	}
	for i, m := range cur {
		cc[i] = messageEstimate(m)
		total += cc[i]
	}
	hStart, curStart := 0, 1
	var omitted []Message
	for total > target && hStart < len(history) {
		end := nextTurn(history, hStart)
		for i := hStart; i < end; i++ {
			total -= hc[i]
		}
		omitted = append(omitted, history[hStart:end]...)
		hStart = end
	}
	newest := 1
	for i := 1; i < len(cur); i++ {
		if cur[i].Role == "assistant" {
			newest = i
		}
	}
	trimmed := make([]bool, len(cur))
	trim := func(start, end, limit, budget int) {
		if opaqueCurrent {
			return
		}
		for i := start; i < end && total > budget; i++ {
			if cur[i].Role != "tool" && !textResult(current, i) {
				continue
			}
			if utf8.RuneCountInString(cur[i].Content) <= limit {
				continue
			}
			cur[i].Content = compactToolResult(cur[i].Content, limit)
			next := messageEstimate(cur[i])
			total += next - cc[i]
			cc[i] = next
			trimmed[i] = true
		}
	}
	for _, limit := range []int{1800, 600, 160} {
		trim(curStart, newest, limit, target)
	}
	// Drop whole early groups only if the older payload caps weren't enough.
	// Reserve room for an explicit ledger before dropping anything in this
	// task; never hide earlier mutations and then pretend the model is current.
	currentOmitted := false
	var omittedCurrent []Message
	effective := target
	for total > effective && curStart < newest && !opaqueCurrent {
		end := groupEnd(current, curStart)
		if end > newest {
			break
		}
		for i := curStart; i < end; i++ {
			total -= cc[i]
		}
		omitted = append(omitted, current[curStart:end]...)
		omittedCurrent = append(omittedCurrent, current[curStart:end]...)
		curStart = end
		currentOmitted = true
		effective = target - 128
	}
	for _, limit := range []int{1800, 600, 160} {
		trim(newest, len(cur), limit, effective)
	}
	if total > effective && curStart == newest && !opaqueCurrent && compactableMutation(current[newest:]) {
		for i := newest; i < len(cur); i++ {
			total -= cc[i]
		}
		omitted = append(omitted, current[newest:]...)
		omittedCurrent = append(omittedCurrent, current[newest:]...)
		curStart = len(cur)
		currentOmitted = true
		effective = target - 128
	}
	removed := hStart + curStart - 1
	for i := curStart; i < len(trimmed); i++ {
		if trimmed[i] {
			removed++
		}
	}
	if total > effective {
		return nil, removed, errors.New("请求超出上下文预算：缩短任务或降低单次输出/工具内容")
	}
	result := []Message{base}
	result = append(result, history[hStart:]...)
	result = append(result, cur[0])
	result = append(result, cur[curStart:]...)
	if removed > 0 {
		original := base.Content
		note := " Earlier context was compacted; inspect workspace if needed."
		if currentOmitted {
			note = " Earlier tool groups in this task were compacted. Verify workspace before repeating actions."
		}
		ledger := toolLedger(omitted)
		requireLedger := len(toolLedger(omittedCurrent)) > 0
		// Keep complete recent records, not a truncated half-status. Paths/commands
		// are quoted data, never file contents or model-generated summaries.
		for start := 0; start <= len(ledger); start++ {
			if requireLedger && start == len(ledger) {
				break
			}
			suffix := note
			if start < len(ledger) {
				suffix += " Omitted tool outcomes (data): " + strings.Join(ledger[start:], "; ")
			}
			result[0].Content = original + suffix
			if estimate(result, c.Mode) <= target {
				return result, removed, nil
			}
		}
		if currentOmitted {
			return nil, removed, errors.New("上下文不足以保留本轮操作记录，请缩小任务后继续")
		}
		result[0].Content = original
	}
	return result, removed, nil
}
