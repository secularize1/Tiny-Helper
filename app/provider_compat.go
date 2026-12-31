package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Compatibility is learned only from explicit pre-response validation errors.
// Never change model, reasoning effort, authentication, tools or user content.
// Scope it to one run: no probing or guessing based on provider/model names.
type requestOptions struct {
	noUsage, noParallel, noChoice, completionTokens, nonStreaming bool
	scope                                                         turnScope
	skillReference                                                bool
	outputCeiling                                                 int // learned once from an explicit pre-response validation rejection
	configuredOutput                                              int // desired budget attached to request metrics only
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

// A provider may omit capabilities in /models. Learn an output ceiling only
// from an explicit validation rejection of the exact field we sent. This is
// not a model capability claim or a persistent setting change. No guessing
// from a model name, context-window errors or arbitrary numbers in a message.
func (o requestOptions) effectiveConfig(c Config) Config {
	if o.outputCeiling > 0 && o.outputCeiling < c.Output {
		c.Output = o.outputCeiling
	}
	return c
}
func (o requestOptions) outputField() string {
	if o.completionTokens {
		return "max_completion_tokens"
	}
	return "max_tokens"
}
func (o requestOptions) outputRejection(err error) (*APIError, bool) {
	var e *APIError
	if !errors.As(err, &e) || (e.Status != 400 && e.Status != 422) || strings.ToLower(strings.TrimSpace(e.Param)) != o.outputField() {
		return nil, false
	}
	// These are separate failure categories, not an independent output cap.
	// Keep normal context handling (including context retry) separate.
	code := strings.ToLower(e.Code)
	detail := strings.ToLower(e.Detail)
	for _, bad := range []string{"context", "combined", "prompt", "input", "price", "cost", "billing", "quota", "credit", "balance", "auth", "permission", "api_key", "api key", "forbidden", "malformed", "rate limit", "total tokens", "tokens per minute", "request rate", "remaining", "available tokens", "usd", "rmb", "dollar", "$", "¥", "￥", "€", "must be greater than", "must be at least", "must be no less than", "below minimum", "below_min", "invalid type", "type_error", "not an integer", "must be an integer", "expected integer", "missing parameter", "required parameter", "[truncated"} {
		if strings.Contains(code, bad) || strings.Contains(detail, bad) {
			return nil, false
		}
	}
	// A rejected field itself (unsupported parameter/type) is not a
	// rejected output value. Leave the existing field-name compatibility
	// handling alone, and don't misleadingly tell users to lower a value.
	for _, bad := range []string{"unsupported_parameter", "unknown_parameter", "unrecognized_parameter"} {
		if strings.Contains(code, bad) {
			return nil, false
		}
	}
	for _, cue := range []string{"maximum", "max value", "max limit", "exceeds", "too large", "too high", "greater than", "less than", "<=", "no greater than", "at most", "supported limit", "allowed limit", "range", "between", "upper bound", "supports up to", "allows up to", "accepts up to", "above_max"} {
		if strings.Contains(code, cue) || strings.Contains(detail, cue) {
			return e, true
		}
	}
	return nil, false
}

// These forms express a ceiling, not the rejected value or a guessed number.
// Restrict to a standalone decimal integer; ambiguous, conflicting, range,
// fractional or formatted values are left to the user instead of retried.
var ambiguousCeilingTail = regexp.MustCompile(`(?i)^\s*(?:or|to|/|[-–—])\s*[0-9]`)
var explicitOutputCeiling = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:expected(?: a)? value|must be|needs to be|should be)\s*(?:<=|less than or equal to|no greater than|at most)\s*([0-9]+)\b`),
	regexp.MustCompile(`(?i)\b(?:maximum|max)(?: (?:allowed|supported))?(?: (?:output|completion))?(?: (?:tokens|value|length|limit))?\s*(?:is|of|:|=)\s*([0-9]+)\b`),
	regexp.MustCompile(`(?i)\b(?:allows|supports|accepts)(?: (?:a maximum of|up to|at most))\s+([0-9]+)\s+(?:output |completion )?tokens\b`),
}

func (o requestOptions) rejectedOutputCeiling(err error, c Config) int {
	e, ok := o.outputRejection(err)
	if !ok || o.outputCeiling != 0 {
		return 0
	}
	detail, code := strings.ToLower(e.Detail), strings.ToLower(e.Code)
	for _, bad := range []string{"range", "between", "minimum", "at least", "unsupported_parameter", "unknown_parameter", "unrecognized"} {
		if strings.Contains(detail, bad) || strings.Contains(code, bad) {
			return 0
		}
	}
	otherField := "max_completion_tokens"
	if o.completionTokens {
		otherField = "max_tokens"
	}
	if strings.Contains(detail, otherField) {
		return 0
	}
	var limit int
	matches := 0
	for _, pattern := range explicitOutputCeiling {
		for _, idx := range pattern.FindAllStringSubmatchIndex(e.Detail, -1) {
			// Do not mistake the first section of e.g. 32,768 or 32768.5 for a cap.
			end := idx[3]
			if end+1 < len(e.Detail) && (e.Detail[end] == '.' || e.Detail[end] == ',') && e.Detail[end+1] >= '0' && e.Detail[end+1] <= '9' {
				return 0
			}
			if end < len(e.Detail) && (e.Detail[end] == 'k' || e.Detail[end] == 'K' || e.Detail[end] == 'm' || e.Detail[end] == 'M') {
				return 0
			}
			if ambiguousCeilingTail.MatchString(e.Detail[end:]) {
				return 0
			}
			n, parseErr := strconv.Atoi(e.Detail[idx[2]:end])
			if parseErr != nil || n < minOutputTokens || n >= c.Output {
				return 0
			}
			matches++
			limit = n
		}
	}
	if matches != 1 {
		return 0
	}
	return limit
}

func (o *requestOptions) adapt(err error, c Config) string {
	var e *APIError
	if !errors.As(err, &e) || (e.Status != 400 && e.Status != 422) {
		return ""
	}
	if limit := o.rejectedOutputCeiling(err, c); limit > 0 {
		o.outputCeiling = limit
		return fmt.Sprintf("服务拒绝了设置值并报告单次输出上限 %d tokens；本次任务使用 %d（设置保留 %d）", limit, limit, c.Output)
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

type outputSettingsError struct{ cause error }

func (e *outputSettingsError) Error() string {
	return e.cause.Error() + "；请在设置 → 模型参数中降低单次输出上限后重试。"
}
func (e *outputSettingsError) Unwrap() error { return e.cause }

func (a *App) completionWithOptions(ctx context.Context, c Config, msgs []Message, emit func(Event), opts *requestOptions) (Message, *Usage, string, error) {
	for attempt := 0; ; attempt++ {
		// Keep the run's configured context reserve and saved budget untouched.
		// The actual request, metrics, response bounds and deadline all use
		// the learned effective output ceiling for this run only.
		effectiveOpts := *opts
		effectiveOpts.configuredOutput = c.Output
		reply, usage, finish, err := a.completeRequest(ctx, opts.effectiveConfig(c), msgs, emit, effectiveOpts)
		if err == nil || ctx.Err() != nil || reply.Role != "" {
			return reply, usage, finish, err
		}
		if attempt < 5 {
			if note := opts.adapt(err, c); note != "" {
				emit(Event{Kind: "status", Text: note})
				if ctx.Err() != nil {
					return reply, usage, finish, ctx.Err()
				}
				continue
			}
		}
		if _, ok := opts.outputRejection(err); ok {
			err = &outputSettingsError{cause: err}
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
