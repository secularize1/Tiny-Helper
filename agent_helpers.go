package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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
	var a ToolArgs
	if e := json.Unmarshal([]byte(raw), &a); e != nil {
		return a, true, errors.New("use TOOL followed by a single valid JSON object")
	}
	switch a.Op {
	case "list", "glob", "read", "search", "write", "edit", "run":
		return a, true, nil
	}
	return a, true, errors.New("unknown workspace operation")
}

// Remember concise actual outcomes when older tool result pairs are removed.
// No extra inference request, no invented summary, no raw terminal output.
func toolLedger(messages []Message) []string {
	var ledger []string
	calls := map[string]ToolArgs{}
	for _, m := range messages {
		if m.Role == "assistant" {
			for _, c := range m.ToolCalls {
				var a ToolArgs
				if json.Unmarshal([]byte(c.Function.Arguments), &a) == nil {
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
				detail = a.Command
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
func trimOldTurns(messages []Message) []Message {
	// Keep the most recent complete turns. Never discard the entire latest
	// task merely because a long agent run reached 240 message entries.
	for len(messages) > 240 {
		next := 1
		for next < len(messages) && (messages[next].Role != "user" || strings.HasPrefix(messages[next].Content, "TOOL RESULT\n")) {
			next++
		}
		if next >= len(messages) {
			break
		}
		messages = messages[next:]
	}
	return messages
}
func (a *App) checkpoint(history, current []Message, final bool, recovery ...string) error {
	snapshot := append([]Message{}, current...)
	if len(snapshot) == 0 {
		return nil
	}
	last := snapshot[len(snapshot)-1]
	if last.Role != "assistant" || len(last.ToolCalls) > 0 {
		snapshot = append(snapshot, Message{Role: "assistant", Content: "Task paused after available results. Inspect current workspace and continue when requested."})
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.history = trimOldTurns(append(append([]Message{}, history...), snapshot...))
	a.syncChatLocked()
	if chat := a.activeLocked(); chat != nil {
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
