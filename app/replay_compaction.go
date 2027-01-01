package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// This is replay-only compaction, independent of the emergency request budget
// guard. The original Chat.History, visible events, tool outcomes and undo
// data remain unchanged. A local marker identifies an exact completed tool
// group, never a new instruction or an executable/replayed tool call.
const replayMinimumSaving = 256
const replayMaxMarkers = 4096

type compactResult struct {
	Before  int  `json:"before"`
	After   int  `json:"after"`
	Removed int  `json:"removed"`
	Changed bool `json:"changed"`
}

type replayOutcome struct{ Operation, Path string }

type replayCandidate struct {
	key         string
	replacement Message
	saving      int
	count       int
}

func replayMutation(group []Message) (replayCandidate, bool) {
	// Deliberately restrict to an exact single completed write/edit group.
	// Keep multi-call groups intact, every read/search, commands (including
	// test output), failed/unknown/denied effects, user prompts and prose.
	if len(group) != 2 || group[0].Role != "assistant" || len(group[0].ResponsesItems) > 0 || len(group[0].AnthropicBlocks) > 0 {
		return replayCandidate{}, false
	}
	var args ToolArgs
	var err error
	if len(group[0].ToolCalls) == 1 && group[0].Content == "" && group[1].Role == "tool" && group[1].ToolID == group[0].ToolCalls[0].ID {
		args, err = decodeNativeCall(group[0].ToolCalls[0])
	} else if len(group[0].ToolCalls) == 0 && textResult(group, 1) {
		args, _, err = parseTextTool(group[0].Content)
	} else {
		return replayCandidate{}, false
	}
	if err != nil || (args.Op != "write" && args.Op != "edit") || args.Path == "" || strings.ContainsAny(args.Path, "\r\n\x00") {
		return replayCandidate{}, false
	}
	// Require the actual workspace success format, not a generic OK-looking
	// message. Repeated/no-op/partial/unknown results are preserved verbatim.
	out := strings.TrimPrefix(group[1].Content, "TOOL RESULT\n")
	if strings.ContainsAny(out, "\r\n") || !strings.HasPrefix(out, "OK: "+args.Path+" updated (") || !strings.HasSuffix(out, "; read-back verified).") {
		return replayCandidate{}, false
	}
	// Keep exact path and verified historical outcome. Do not copy file text,
	// terminal output, raw edit anchors or tool-generated instructions into a
	// system message. Hash identifies the original snapshot, not current disk.
	data, _ := json.Marshal(struct {
		Operation string `json:"operation"`
		Path      string `json:"path"`
		Outcome   string `json:"outcome"`
	}{args.Op, args.Path, out})
	replacement := Message{Role: "assistant", ReplayCheckpoint: &replayOutcome{args.Op, args.Path}, Content: "[Historical framework checkpoint: earlier verified file mutation; not current file state. Exact original payload remains in local history. Re-read the file for current contents or exact edit anchors; do not repeat a completed mutation merely because its payload was compacted.] " + string(data)}
	saving := messageEstimate(group[0]) + messageEstimate(group[1]) - messageEstimate(replacement)
	if saving < replayMinimumSaving {
		return replayCandidate{}, false
	}
	raw, _ := json.Marshal(group)
	fingerprint := sha256.Sum256(raw)
	return replayCandidate{hex.EncodeToString(fingerprint[:]), replacement, saving, len(group) - 1}, true
}
func replayMarkSet(keys []string) map[string]bool {
	m := make(map[string]bool, len(keys))
	for _, key := range keys {
		m[key] = true
	}
	return m
}
func replayKeys(m map[string]bool) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
func replayProjection(history []Message, markers map[string]bool) ([]Message, int) {
	if len(markers) == 0 {
		return history, 0
	}
	result := make([]Message, 0, len(history))
	removed := 0
	for i := 0; i < len(history); {
		end := groupEnd(history, i)
		if candidate, ok := replayMutation(history[i:end]); ok && markers[candidate.key] {
			result = append(result, candidate.replacement)
			removed += candidate.count
		} else {
			result = append(result, history[i:end]...)
		}
		i = end
	}
	return result, removed
}
func replayEstimate(history []Message, c Config, hint string) int {
	total := estimateOverhead(c.Mode) + messageEstimate(Message{Role: "system", Content: promptFor(c) + hint})
	for _, m := range history {
		total += messageEstimate(m)
	}
	return total
}

// Preserve the newest two complete tool groups even on manual action. Every
// user and assistant prose message is untouched. Older successful writes may
// be compacted without changing the latest read/verification evidence.
func planReplay(history []Message, old map[string]bool, c Config, hint string) (map[string]bool, compactResult) {
	prior, _ := replayProjection(history, old)
	before := replayEstimate(prior, c, hint)
	next := make(map[string]bool)
	var toolStarts []int
	for i := 0; i < len(history); {
		end := groupEnd(history, i)
		if history[i].Role == "assistant" && end > i+1 {
			toolStarts = append(toolStarts, i)
		}
		if v, ok := replayMutation(history[i:end]); ok && old[v.key] {
			next[v.key] = true
		}
		i = end
	}
	protected := len(history)
	if len(toolStarts) > 2 {
		protected = toolStarts[len(toolStarts)-2]
	} else if len(toolStarts) > 0 {
		protected = toolStarts[0]
	}
	for i := 0; i < protected && len(next) < replayMaxMarkers; {
		end := groupEnd(history, i)
		if v, ok := replayMutation(history[i:end]); ok {
			next[v.key] = true
		}
		i = end
	}
	projected, removed := replayProjection(history, next)
	after := replayEstimate(projected, c, hint)
	_, previousRemoved := replayProjection(history, old)
	if before-after < replayMinimumSaving {
		return old, compactResult{Before: before, After: before}
	}
	return next, compactResult{Before: before, After: after, Removed: removed - previousRemoved, Changed: true}
}

// Auto selection is local, cache-aware and conservative. No speculative
// summarizer call. A stable marker set leaves the same prefix on subsequent
// requests; only a real high-water crossing with meaningful savings changes
// it. After an attempt, require new growth and at least 3 tool steps before
// reconsidering, whether or not that attempt found eligible history.
type replayAuto struct {
	lastStep, lastEstimate int
	attempted              bool
}

func (s *replayAuto) consider(history, current []Message, marks map[string]bool, c Config, budget contextBudget, hint string, step int) (map[string]bool, compactResult) {
	h, _ := replayProjection(history, marks)
	cur, _ := replayProjection(current, marks)
	n := replayEstimate(append(append([]Message(nil), h...), cur...), c, hint)
	high := budget.target() * 4 / 5
	if high <= 0 || n < high {
		return marks, compactResult{}
	}
	if s.attempted && (step-s.lastStep < 3 || n < s.lastEstimate+max(512, budget.target()/12)) {
		return marks, compactResult{}
	}
	s.attempted = true
	s.lastStep = step
	s.lastEstimate = n
	all := append(append([]Message(nil), history...), current...)
	next, result := planReplay(all, marks, c, hint)
	if result.Changed {
		s.lastEstimate = result.After
	}
	return next, result
}
func (a *App) compactContextAPI(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ChatID string `json:"chatID"`
	}
	if !decode(w, r, &req) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	chat := a.activeLocked()
	if chat == nil || a.busy || a.closing || chat.InFlight || len(a.pending) > 0 || (req.ChatID != "" && req.ChatID != chat.ID) {
		writeJSON(w, 409, map[string]string{"error": "任务进行中或对话已切换"})
		return
	}
	c := normalizeConfig(chat.Config)
	if p := a.profileLocked(c.ProfileID); p != nil {
		c = applySavedBudget(c, p)
	}
	next, result := planReplay(skillReplayHistory(a.history), replayMarkSet(chat.CompactedGroups), c, "")
	if result.Changed {
		old := chat.CompactedGroups
		chat.CompactedGroups = replayKeys(next)
		if e := a.saveLocked(); e != nil {
			chat.CompactedGroups = old
			writeJSON(w, 500, map[string]string{"error": "本地保存失败，未压缩上下文"})
			return
		}
	}
	writeJSON(w, 200, struct {
		compactResult
		State PublicState `json:"state"`
	}{result, a.publicLocked()})
}
func (a *App) saveReplayMarkers(m map[string]bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	chat := a.workingChatLocked()
	if chat == nil {
		return fmt.Errorf("对话不存在")
	}
	old := chat.CompactedGroups
	chat.CompactedGroups = replayKeys(m)
	if e := a.saveLocked(); e != nil {
		chat.CompactedGroups = old
		return e
	}
	return nil
}
