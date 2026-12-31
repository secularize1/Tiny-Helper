package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// Compatibility is learned only from explicit pre-response validation errors.
// Never change model, reasoning effort, authentication, tools or user content.
// Scope it to one run: no probing or guessing based on provider/model names.
type requestOptions struct {
	noUsage, noParallel, noChoice, completionTokens, nonStreaming bool
	scope                                                         turnScope
	skillReference                                                bool
}

func (o requestOptions) body(c Config, msgs []Message) map[string]any {
	b := map[string]any{"model": c.Model, "messages": msgs, "stream": !o.nonStreaming}
	if o.completionTokens {
		b["max_completion_tokens"] = c.Output
	} else {
		b["max_tokens"] = c.Output
	}
	if !o.noUsage && !o.nonStreaming {
		b["stream_options"] = map[string]bool{"include_usage": true}
	}
	if c.Reasoning == "medium" || c.Reasoning == "high" {
		b["reasoning_effort"] = c.Reasoning
	} else if c.Reasoning == "max" {
		b["reasoning_effort"] = "xhigh"
	}
	if c.Mode == "native" {
		schema := o.scope.schema()
		if o.skillReference && len(schema) > 1 {
			// Keep the ordinary tool surface unchanged unless a trusted
			// Skill was actually activated for this task.
			merged := append([]byte{}, schema[:len(schema)-1]...)
			merged = append(merged, ',')
			merged = append(merged, skillReferenceSchema...)
			merged = append(merged, ']')
			schema = json.RawMessage(merged)
		}
		b["tools"] = schema
		if !o.noChoice {
			b["tool_choice"] = "auto"
		}
		if !o.noParallel {
			b["parallel_tool_calls"] = false
		}
	}
	return b
}

func (o *requestOptions) adapt(err error, c Config) string {
	var e *APIError
	if !errors.As(err, &e) || (e.Status != 400 && e.Status != 422) {
		return ""
	}
	detail := strings.ToLower(e.Detail)
	code := strings.ToLower(e.Code)
	param := strings.ToLower(e.Param)
	// Require an explicit unsupported/unknown parameter indication. Invalid
	// values, authentication, model availability, context errors and 5xx
	// are not a signal to modify a request.
	unsupported := strings.Contains(code, "unsupported") || strings.Contains(code, "unknown_parameter") ||
		strings.Contains(code, "unrecognized") || strings.Contains(detail, "not supported") ||
		strings.Contains(detail, "unsupported") || strings.Contains(detail, "unknown parameter") ||
		strings.Contains(detail, "unexpected keyword") || strings.Contains(detail, "extra inputs are not permitted") ||
		strings.Contains(detail, "unrecognized")
	if !unsupported {
		return ""
	}
	has := func(name string) bool {
		if param != "" {
			return param == name
		}
		return strings.Contains(detail, name)
	}
	switch {
	case !o.noUsage && !o.nonStreaming && has("stream_options"):
		o.noUsage = true
		return "兼容模式：服务不接收流式用量参数"
	case !o.noParallel && c.Mode == "native" && has("parallel_tool_calls"):
		o.noParallel = true
		return "兼容模式：服务不接收并行调用参数（仍逐个执行）"
	case !o.noChoice && c.Mode == "native" && has("tool_choice"):
		o.noChoice = true
		return "兼容模式：使用服务默认工具选择"
	case !o.completionTokens && has("max_tokens") && strings.Contains(detail, "max_completion_tokens"):
		o.completionTokens = true
		return "兼容模式：使用服务支持的输出预算字段"
	case !o.nonStreaming && (param == "stream" || (param == "" && (strings.Contains(detail, "streaming is not supported") || strings.Contains(detail, "streaming not supported") || strings.Contains(detail, "stream=false")))):
		o.nonStreaming = true
		return "兼容模式：服务仅支持非流式回答"
	}
	return ""
}

func (a *App) completionWithOptions(ctx context.Context, c Config, msgs []Message, emit func(Event), opts *requestOptions) (Message, *Usage, string, error) {
	for attempt := 0; ; attempt++ {
		reply, usage, finish, err := a.completeRequest(ctx, c, msgs, emit, *opts)
		if err == nil || attempt >= 5 || ctx.Err() != nil || reply.Role != "" {
			return reply, usage, finish, err
		}
		if note := opts.adapt(err, c); note != "" {
			emit(Event{Kind: "status", Text: note})
			continue
		}
		return reply, usage, finish, err
	}
}

// Providers return strings, numeric codes, or no code at all. Do not lose
// the useful message merely because a code or parameter has a different type.
type wireError struct {
	Message string          `json:"message"`
	Code    json.RawMessage `json:"code"`
	Param   json.RawMessage `json:"param"`
}

func (w wireError) code() string {
	if s := wireText(w.Code); s != "" {
		return s
	}
	return strings.TrimSpace(string(w.Code))
}

// A provider that explicitly rejects tools can still be useful in Agent
// mode with our strict textual tool protocol. Only switch before executing
// any tools in the turn, and never send native tool history without tools.
func nativeToolsUnsupported(err error) bool {
	var e *APIError
	if !errors.As(err, &e) || (e.Status != 400 && e.Status != 422) {
		return false
	}
	d := strings.ToLower(e.Detail)
	code := strings.ToLower(e.Code)
	param := strings.ToLower(e.Param)
	return (param == "tools" && (strings.Contains(code, "unsupported") || strings.Contains(code, "unknown_parameter") || strings.Contains(d, "not supported") || strings.Contains(d, "unsupported"))) ||
		strings.Contains(d, "does not support tool calling") ||
		strings.Contains(d, "tool calling is not supported") ||
		strings.Contains(d, "tools are not supported") ||
		strings.Contains(d, "does not support tools")
}

func hasNativeHistory(history []Message) bool {
	for _, m := range history {
		if len(m.ToolCalls) > 0 || m.Role == "tool" {
			return true
		}
	}
	return false
}
