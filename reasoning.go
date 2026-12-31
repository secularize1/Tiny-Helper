package main

import (
	"encoding/json"
	"strings"
	"unicode"
)

// Wire-only fields deliberately do not enter Message or the next request.
// The UI may display text actually supplied by the configured provider,
// but must not fabricate a trace when the provider doesn't return one.
type WireMessage struct {
	Message
	ReasoningContent json.RawMessage `json:"reasoning_content,omitempty"`
	Reasoning        json.RawMessage `json:"reasoning,omitempty"`
}

func wireText(raw json.RawMessage) string {
	var text string
	if len(raw) > 0 && json.Unmarshal(raw, &text) == nil {
		return text
	}
	return ""
}
func (w WireMessage) reasoningText() string {
	if text := wireText(w.ReasoningContent); text != "" {
		return text
	}
	return wireText(w.Reasoning)
}
func (w WireMessage) empty() bool {
	return w.Role == "" && w.Content == "" && len(w.ToolCalls) == 0 && w.reasoningText() == ""
}

// Only the observed empty assistant envelope is harmless after finish.
// Unknown reasoning payloads are not considered empty metadata.
func (w WireMessage) footerMetadataOnly() bool {
	emptyRaw := func(raw json.RawMessage) bool {
		s := strings.TrimSpace(string(raw))
		return s == "" || s == "null" || s == `""`
	}
	return (w.Role == "" || w.Role == "assistant") && w.Content == "" &&
		w.ToolID == "" && len(w.ToolCalls) == 0 &&
		emptyRaw(w.ReasoningContent) && emptyRaw(w.Reasoning)
}

// Some compatible providers put the literal <think> section in content
// instead of a separate field. Only interpret it at the start of a response,
// not later in prose or code. Tags may be split across network chunks.
type thinkSplitter struct {
	mode    int // 0=prefix, 1=thought, 2=answer
	pending string
}

func (s *thinkSplitter) feed(chunk string, explicit bool, thought, answer func(string)) {
	if s.mode == 2 {
		answer(chunk)
		return
	}
	if s.mode == 0 {
		s.pending += chunk
		if explicit {
			s.mode = 2
			answer(s.pending)
			s.pending = ""
			return
		}
		h := strings.TrimLeftFunc(s.pending, unicode.IsSpace)
		if strings.HasPrefix(h, "<think>") {
			s.mode = 1
			s.pending = strings.TrimPrefix(h, "<think>")
		} else if strings.HasPrefix("<think>", h) && len(s.pending) < 128 {
			return
		} else {
			s.mode = 2
			answer(s.pending)
			s.pending = ""
			return
		}
	} else {
		s.pending += chunk
	}
	const end = "</think>"
	if i := strings.Index(s.pending, end); i >= 0 {
		thought(s.pending[:i])
		answer(s.pending[i+len(end):])
		s.pending = ""
		s.mode = 2
		return
	}
	// Retain a suffix that might be the start of a closing delimiter.
	keep := 0
	for i := 1; i < len(end) && i <= len(s.pending); i++ {
		if strings.HasSuffix(s.pending, end[:i]) {
			keep = i
		}
	}
	thought(s.pending[:len(s.pending)-keep])
	s.pending = s.pending[len(s.pending)-keep:]
}
func (s *thinkSplitter) flush(thought, answer func(string)) {
	if s.pending == "" {
		return
	}
	if s.mode == 1 {
		thought(s.pending)
	} else {
		answer(s.pending)
	}
	s.pending = ""
}

// In textual-tool mode only stream ordinary prose after it can no longer
// be the strict TOOL envelope. Fenced responses stay buffered until the
// complete envelope is known, so tool JSON never appears as an answer.
func mightBeTextTool(s string) bool {
	s = strings.TrimLeftFunc(s, unicode.IsSpace)
	if s == "" {
		return true
	}
	for _, prefix := range []string{"TOOL ", "TOOL\n", "TOOL\t", "```"} {
		if strings.HasPrefix(s, prefix) || strings.HasPrefix(prefix, s) {
			return true
		}
	}
	return false
}
