package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
)

// Native Anthropic Messages uses typed content blocks instead of Chat
// Completions message/tool roles. All local tools still pass through the
// existing scope, validation, approval and workspace execution loop.
type anthropicMessage struct {
	Role    string            `json:"role"`
	Content []json.RawMessage `json:"content"`
}

func anthropicObject(raw []byte) bool {
	raw = []byte(strings.TrimSpace(string(raw)))
	return len(raw) > 1 && raw[0] == '{' && json.Valid(raw)
}
func anthropicRaw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
func anthropicText(text string) json.RawMessage {
	return anthropicRaw(map[string]any{"type": "text", "text": text})
}

func anthropicBody(c Config, msgs []Message, opts requestOptions) (map[string]any, error) {
	var system []string
	var out []anthropicMessage
	add := func(role string, blocks []json.RawMessage) {
		if len(blocks) == 0 {
			return
		}
		if len(out) > 0 && out[len(out)-1].Role == role {
			out[len(out)-1].Content = append(out[len(out)-1].Content, blocks...)
			return
		}
		out = append(out, anthropicMessage{role, blocks})
	}
	var pending []string
	seen := map[string]bool{}
	// Signed thinking blocks are necessary only for an in-flight tool
	// continuation, not historical completed turns. Identify the last
	// ordinary user request; text-mode TOOL RESULT messages are not turns.
	activeStart := 0
	for i, m := range msgs {
		if m.Role == "user" && !strings.HasPrefix(m.Content, "TOOL RESULT\n") {
			activeStart = i
		}
	}
	for i, m := range msgs {
		if len(pending) > 0 && m.Role != "tool" {
			return nil, errors.New("Anthropic 工具历史缺少对应结果，请新建对话")
		}
		switch m.Role {
		case "system":
			if m.Content != "" {
				system = append(system, m.Content)
			}
		case "user":
			if m.Content != "" {
				add("user", []json.RawMessage{anthropicText(m.Content)})
			}
		case "assistant":
			var blocks []json.RawMessage
			if m.Content != "" {
				blocks = append(blocks, anthropicText(m.Content))
			}
			for _, call := range m.ToolCalls {
				if call.ID == "" || call.Function.Name == "" || seen[call.ID] || !anthropicObject([]byte(call.Function.Arguments)) {
					return nil, errors.New("Anthropic 工具历史的标识或参数不完整")
				}
				seen[call.ID] = true
				pending = append(pending, call.ID)
				blocks = append(blocks, anthropicRaw(map[string]any{"type": "tool_use", "id": call.ID, "name": call.Function.Name, "input": json.RawMessage(call.Function.Arguments)}))
			}
			if i >= activeStart && len(m.AnthropicBlocks) > 0 && len(m.ToolCalls) > 0 {
				// These blocks are only created from a completely validated
				// response by this adapter; the field is never deserialized.
				blocks = append([]json.RawMessage(nil), m.AnthropicBlocks...)
			}
			add("assistant", blocks)
		case "tool":
			if len(pending) == 0 || m.ToolID != pending[0] {
				return nil, errors.New("Anthropic 工具结果标识或顺序不匹配")
			}
			pending = pending[1:]
			add("user", []json.RawMessage{anthropicRaw(map[string]any{"type": "tool_result", "tool_use_id": m.ToolID, "content": m.Content, "is_error": strings.HasPrefix(m.Content, "ERROR:") || strings.HasPrefix(m.Content, "DENIED:") || strings.HasPrefix(m.Content, "NOT RUN:")})})
		default:
			return nil, errors.New("Anthropic 消息角色不受支持")
		}
	}
	if len(pending) > 0 || len(out) == 0 || out[0].Role != "user" {
		return nil, errors.New("Anthropic 消息历史不完整，请新建对话")
	}
	b := map[string]any{"model": c.Model, "messages": out, "max_tokens": c.Output, "stream": !opts.nonStreaming}
	if len(system) > 0 {
		b["system"] = strings.Join(system, "\n\n")
	}
	if c.Mode == "native" {
		// Reuse the exact scoped schema including any activated Skill tools,
		// but not Chat-specific transport parameters.
		schema := opts.body(c, nil)["tools"]
		wire, err := json.Marshal(schema)
		if err != nil {
			return nil, err
		}
		var source []struct {
			Type     string `json:"type"`
			Function struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				Parameters  json.RawMessage `json:"parameters"`
			} `json:"function"`
		}
		if err := json.Unmarshal(wire, &source); err != nil {
			return nil, err
		}
		var tools []map[string]any
		for _, v := range source {
			if v.Type != "function" || v.Function.Name == "" || !anthropicObject(v.Function.Parameters) {
				return nil, errors.New("无效本地工具定义")
			}
			tools = append(tools, map[string]any{"name": v.Function.Name, "description": v.Function.Description, "input_schema": v.Function.Parameters})
		}
		if len(tools) > 0 {
			b["tools"] = tools
		}
	}
	// Effort and thinking controls differ across model versions. Leave
	// provider defaults intact instead of guessing capabilities or claiming
	// an unsupported setting took effect.
	return b, nil
}

type anthropicUsage struct {
	Input    *int `json:"input_tokens"`
	Creation *int `json:"cache_creation_input_tokens"`
	Read     *int `json:"cache_read_input_tokens"`
	Output   *int `json:"output_tokens"`
}

func (u *anthropicUsage) merge(v *anthropicUsage) {
	if v == nil {
		return
	}
	if v.Input != nil {
		u.Input = v.Input
	}
	if v.Creation != nil {
		u.Creation = v.Creation
	}
	if v.Read != nil {
		u.Read = v.Read
	}
	if v.Output != nil {
		u.Output = v.Output
	}
}
func (u anthropicUsage) canonical() *Usage {
	if u.Input == nil && u.Creation == nil && u.Read == nil && u.Output == nil {
		return nil
	}
	p := &Usage{missingPrompt: !validCount(u.Input), missingCompletion: !validCount(u.Output)}
	if !p.missingPrompt {
		p.Prompt = *u.Input
		for _, v := range []*int{u.Creation, u.Read} {
			if v != nil {
				if !validCount(v) {
					p.missingPrompt = true
				} else {
					p.Prompt += *v
				}
			}
		}
		if p.Prompt > 1_000_000_000 {
			p.missingPrompt = true
		}
	}
	if !p.missingCompletion {
		p.Completion = *u.Output
	}
	if validCount(u.Creation) {
		p.CacheCreation = u.Creation
	}
	if validCount(u.Read) {
		p.Cached = u.Read
	}
	p.missingTotal = p.missingPrompt || p.missingCompletion
	if !p.missingTotal {
		p.Total = p.Prompt + p.Completion
		if p.Total > 1_000_000_000 {
			p.missingTotal = true
		}
	}
	return p
}

type anthropicWireMessage struct {
	Type    string              `json:"type"`
	ID      string              `json:"id"`
	Role    string              `json:"role"`
	Content []json.RawMessage   `json:"content"`
	Stop    string              `json:"stop_reason"`
	Usage   *anthropicUsage     `json:"usage"`
	Error   *anthropicWireError `json:"error"`
}
type anthropicWireError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}
type anthropicEvent struct {
	Type       string                `json:"type"`
	Index      *int                  `json:"index"`
	Message    *anthropicWireMessage `json:"message"`
	Block      json.RawMessage       `json:"content_block"`
	Incomplete bool                  `json:"incomplete"`
	Delta      struct {
		Type      string  `json:"type"`
		Text      string  `json:"text"`
		Partial   *string `json:"partial_json"`
		Thinking  *string `json:"thinking"`
		Signature *string `json:"signature"`
		Stop      string  `json:"stop_reason"`
	} `json:"delta"`
	Usage *anthropicUsage     `json:"usage"`
	Error *anthropicWireError `json:"error"`
}
type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	Thinking  string          `json:"thinking"`
	Signature string          `json:"signature"`
	Data      string          `json:"data"`
}
type anthropicParser struct {
	outputFinal                                         bool
	requiresReplay                                      bool
	retainedBytes                                       int
	reply                                               Message
	started, delta, stopped                             bool
	count                                               int
	block                                               *anthropicBlock
	rawBlock                                            json.RawMessage
	blockText, blockJSON, blockThinking, blockSignature strings.Builder
	wireUsage                                           anthropicUsage
	calls                                               []Call
	blocks                                              []json.RawMessage
	ids                                                 map[string]bool
	stop                                                string
	text                                                *providerStreamText
	allowed                                             map[string]bool
	byteCount                                           int
	bounds                                              completionBounds
	mode, key                                           string
	emit                                                func(Event)
	first                                               func()
}

func (p *anthropicParser) fail(msg string) error { return errors.New("Anthropic Messages: " + msg) }
func (p *anthropicParser) providerError(e *anthropicWireError) error {
	if e == nil {
		return p.fail("服务错误")
	}
	s := e.Type + ": " + e.Message
	if p.key != "" {
		s = strings.ReplaceAll(s, p.key, "[key]")
	}
	// A streaming error is not a pre-response typed HTTP error, so the
	// general agent retry logic cannot replay it automatically.
	return p.fail(capText(s, 400))
}
func (p *anthropicParser) take(n int) error {
	if n < 0 || n > p.bounds.combined-p.byteCount {
		return p.fail("响应超过本地字节上限")
	}
	p.byteCount += n
	return nil
}
func (p *anthropicParser) appendText(s string) error {
	if s == "" {
		return nil
	}
	if err := p.bounds.check(p.text.raw.Len(), 0, len(s), false); err != nil {
		return err
	}
	if err := p.take(len(s)); err != nil {
		return err
	}
	p.first()
	p.text.push(s)
	p.reply.Content = p.text.visible.String()
	return nil
}
func (p *anthropicParser) startBlock(raw json.RawMessage) error {
	if p.block != nil || p.count >= 128 {
		return p.fail("内容块顺序错误或过多")
	}
	var b anthropicBlock
	if err := json.Unmarshal(raw, &b); err != nil {
		return p.fail("内容块格式错误")
	}
	p.block = &b
	p.rawBlock = append(json.RawMessage(nil), raw...)
	p.blockText.Reset()
	p.blockJSON.Reset()
	p.blockThinking.Reset()
	p.blockSignature.Reset()
	switch b.Type {
	case "text":
		if len(p.calls) > 0 {
			p.requiresReplay = true
		}
		p.blockText.WriteString(b.Text)
		return p.appendText(b.Text)
	case "tool_use":
		if p.mode != "native" || len(p.calls) >= 8 || b.ID == "" || len(b.ID) > 4096 || b.Name == "" || len(b.Name) > 256 || !p.allowed[b.Name] || p.ids[b.ID] || strings.ContainsAny(b.ID, "\r\n\t\x00") || responseHasSecret(b.ID, p.key) || responseHasSecret(b.Name, p.key) || !anthropicObject(b.Input) {
			return p.fail("无效、重复或不允许的工具调用")
		}
		p.first()
		return p.take(len(b.ID) + len(b.Name) + len(b.Input))
	case "thinking":
		p.requiresReplay = true
		// Keep private reasoning in memory only. Never emit it or persist
		// it in canonical Message JSON; replay exact signed blocks only
		// when the provider asks for a local tool continuation.
		p.first()
		p.blockThinking.WriteString(b.Thinking)
		p.blockSignature.WriteString(b.Signature)
		return p.take(len(b.Thinking) + len(b.Signature))
	case "redacted_thinking":
		p.requiresReplay = true
		if b.Data == "" {
			return p.fail("缺少不透明 thinking 数据")
		}
		p.first()
		return p.take(len(b.Data))
	default:
		return p.fail("不支持的内容块类型；未执行工具")
	}
}
func (p *anthropicParser) finishBlock() error {
	if p.block == nil {
		return p.fail("缺少已开始的内容块")
	}
	b := p.block
	var raw json.RawMessage
	switch b.Type {
	case "text":
		raw = anthropicText(responseSecret(p.blockText.String(), p.key))
	case "tool_use":
		input := b.Input
		if p.blockJSON.Len() > 0 {
			var initial map[string]json.RawMessage
			if json.Unmarshal(b.Input, &initial) != nil || len(initial) != 0 {
				return p.fail("工具参数同时包含完整对象和片段")
			}
			input = json.RawMessage(p.blockJSON.String())
		}
		if len(input) > 200000 || !anthropicObject(input) || providerJSONContainsSecret(input, p.key) {
			return p.fail("工具参数 JSON 未完整结束")
		}
		p.ids[b.ID] = true
		p.calls = append(p.calls, Call{ID: b.ID, Type: "function", Function: Function{Name: b.Name, Arguments: string(input)}})
		raw = anthropicRaw(map[string]any{"type": "tool_use", "id": b.ID, "name": b.Name, "input": input})
	case "thinking":
		if p.blockSignature.Len() == 0 {
			return p.fail("thinking 签名缺失")
		}
		var opaque map[string]json.RawMessage
		if err := json.Unmarshal(p.rawBlock, &opaque); err != nil {
			return p.fail("无效 thinking 内容块")
		}
		opaque["thinking"] = anthropicRaw(p.blockThinking.String())
		opaque["signature"] = anthropicRaw(p.blockSignature.String())
		raw = anthropicRaw(opaque)
	case "redacted_thinking":
		raw = p.rawBlock
	}
	if b.Type != "text" && providerJSONContainsSecret(raw, p.key) {
		return p.fail("响应工具或不透明项目含凭据信息，未执行")
	}
	if len(raw) > p.bounds.body-p.retainedBytes {
		return p.fail("保留的内容块超过本地字节上限")
	}
	p.retainedBytes += len(raw)
	p.blocks = append(p.blocks, raw)
	p.block = nil
	p.rawBlock = nil
	p.count++
	return nil
}
func (p *anthropicParser) event(e anthropicEvent) error {
	if e.Type == "ping" {
		return nil
	}
	if e.Type == "error" {
		return p.providerError(e.Error)
	}
	if p.stopped {
		return p.fail("结束标记后有额外事件")
	}
	switch e.Type {
	case "message_start":
		if p.started || e.Message == nil || e.Message.Type != "message" || e.Message.Role != "assistant" || e.Message.ID == "" || len(e.Message.Content) > 0 || e.Message.Stop != "" {
			return p.fail("无效 message_start")
		}
		p.started = true
		p.wireUsage.merge(e.Message.Usage)
	case "content_block_start":
		if !p.started || p.delta || e.Index == nil || *e.Index != p.count {
			return p.fail("内容块索引错误")
		}
		return p.startBlock(e.Block)
	case "content_block_delta":
		if !p.started || p.delta || p.block == nil || e.Index == nil || *e.Index != p.count {
			return p.fail("内容块增量索引错误")
		}
		switch {
		case p.block.Type == "text" && e.Delta.Type == "text_delta":
			if err := p.appendText(e.Delta.Text); err != nil {
				return err
			}
			p.blockText.WriteString(e.Delta.Text)
		case p.block.Type == "tool_use" && e.Delta.Type == "input_json_delta" && e.Delta.Partial != nil:
			if len(*e.Delta.Partial) > 200000-p.blockJSON.Len() {
				return p.fail("工具参数过长")
			}
			if err := p.take(len(*e.Delta.Partial)); err != nil {
				return err
			}
			p.blockJSON.WriteString(*e.Delta.Partial)
		case p.block.Type == "thinking" && e.Delta.Type == "thinking_delta" && e.Delta.Thinking != nil:
			if err := p.take(len(*e.Delta.Thinking)); err != nil {
				return err
			}
			p.blockThinking.WriteString(*e.Delta.Thinking)
		case p.block.Type == "thinking" && e.Delta.Type == "signature_delta" && e.Delta.Signature != nil:
			if err := p.take(len(*e.Delta.Signature)); err != nil {
				return err
			}
			p.blockSignature.WriteString(*e.Delta.Signature)
		default:
			return p.fail("无效或不支持的内容块增量")
		}
	case "content_block_stop":
		if !p.started || p.delta || e.Index == nil || *e.Index != p.count || e.Incomplete {
			return p.fail("内容块未完整结束")
		}
		return p.finishBlock()
	case "message_delta":
		if !p.started || p.block != nil {
			return p.fail("提前结束消息")
		}
		p.delta = true
		if e.Delta.Stop != "" {
			if p.stop != "" && p.stop != e.Delta.Stop {
				return p.fail("结束原因冲突")
			}
			p.stop = e.Delta.Stop
		}
		if e.Usage != nil && e.Usage.Output != nil {
			p.outputFinal = true
		}
		p.wireUsage.merge(e.Usage)
	case "message_stop":
		if !p.started || !p.delta || p.block != nil || p.stop == "" {
			return p.fail("消息未完整结束")
		}
		p.stopped = true
	default:
		// The API may add metadata events; don't reinterpret those as tools
		// or terminal status, and still require all recognized boundaries.
	}
	return nil
}

func (p *anthropicParser) stream(r io.Reader) error {
	wire := &io.LimitedReader{R: r, N: p.bounds.total + 1}
	sc := bufio.NewScanner(wire)
	sc.Buffer(make([]byte, 8192), p.bounds.frame)
	var data strings.Builder
	name := ""
	dispatch := func() error {
		s := strings.TrimSpace(data.String())
		data.Reset()
		if s == "" {
			name = ""
			return nil
		}
		var e anthropicEvent
		if json.Unmarshal([]byte(s), &e) != nil || e.Type == "" || (name != "" && name != e.Type) {
			return p.fail("无效 SSE 事件")
		}
		name = ""
		return p.event(e)
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if err := dispatch(); err != nil {
				return err
			}
			if p.stopped {
				break
			}
		} else if strings.HasPrefix(line, "event:") {
			name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			if data.Len() > 0 {
				data.WriteByte('\n')
			}
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
			if data.Len() > p.bounds.frame {
				return p.fail("流式事件过长")
			}
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if wire.N == 0 {
		return p.fail("流式传输超过本地字节上限")
	}
	if !p.stopped && data.Len() > 0 {
		if err := dispatch(); err != nil {
			return err
		}
	}
	if !p.stopped {
		return p.fail("流式响应缺少 message_stop")
	}
	return nil
}
func (p *anthropicParser) nonstream(r io.Reader) error {
	raw, err := io.ReadAll(io.LimitReader(r, int64(p.bounds.body)+1))
	if err != nil {
		return err
	}
	if len(raw) > p.bounds.body {
		return p.fail("非流式响应过长")
	}
	var m anthropicWireMessage
	if json.Unmarshal(raw, &m) != nil {
		return p.fail("非流式响应格式错误")
	}
	if m.Error != nil {
		return p.providerError(m.Error)
	}
	if m.Type != "message" || m.Role != "assistant" || m.ID == "" || m.Stop == "" {
		return p.fail("消息缺少完整结束信息")
	}
	p.wireUsage.merge(m.Usage)
	for _, b := range m.Content {
		if err := p.startBlock(b); err != nil {
			return err
		}
		if err := p.finishBlock(); err != nil {
			return err
		}
	}
	p.stop = m.Stop
	p.stopped = true
	return nil
}
func (p *anthropicParser) result() (Message, string, error) {
	switch p.stop {
	case "max_tokens":
		// Return visible partial text, but never release even a syntactically
		// valid tool call on a truncated response.
		return p.reply, "length", p.fail("输出达到 max_tokens，未执行未完整结束的工具")
	case "end_turn", "stop_sequence":
		p.flushText()
		if p.mode == "text" && responseHasSecret(p.text.raw.String(), p.key) && mightBeTextTool(p.text.raw.String()) {
			return p.reply, "", p.fail("工具输出含凭据信息，未执行")
		}
		if len(p.calls) > 0 || p.reply.Content == "" {
			return p.reply, "", p.fail("结束原因与响应内容不一致")
		}
		p.reply.AnthropicFinal = true
		return p.reply, "stop", nil
	case "tool_use":
		if len(p.calls) == 0 || p.mode != "native" || responseHasSecret(p.text.raw.String(), p.key) {
			return p.reply, "", p.fail("工具结束标记缺少有效工具调用")
		}
		p.reply.ToolCalls = p.calls
		// Preserve sequence (including signed thinking) for this active tool
		// continuation only. Never deserialize, serialize or display it.
		if p.requiresReplay {
			p.reply.AnthropicBlocks = p.blocks
		}
		p.flushText()
		return p.reply, "tool_calls", nil
	default:
		return p.reply, "", p.fail("服务未正常结束（" + capText(p.stop, 80) + "）")
	}
}
func (p *anthropicParser) flushText() {
	p.text.flush()
	p.reply.Content = p.text.visible.String()
	if p.mode == "text" && !p.text.shown && p.reply.Content != "" {
		if _, matched, _ := parseTextTool(p.reply.Content); !matched {
			p.emit(Event{Kind: "text", Text: p.reply.Content})
			p.text.shown = true
		}
	}
}

func (a *App) completeAnthropic(ctx context.Context, c Config, msgs []Message, emit func(Event), opts requestOptions) (Message, *Usage, string, error) {
	body, err := anthropicBody(c, msgs, opts)
	if err != nil {
		return Message{}, nil, "", err
	}
	configured := opts.configuredOutput
	if configured <= 0 {
		configured = c.Output
	}
	emit(Event{Kind: "model_request", Model: c.Model, ProfileID: c.ProfileID, Estimate: estimate(msgs, c.Mode), Metrics: &RequestMetrics{Context: c.Context, Output: c.Output, ConfiguredOutput: configured}})
	start := time.Now()
	var first *int64
	var usage *Usage
	defer func() {
		metrics := &RequestMetrics{Context: c.Context, Output: c.Output, ConfiguredOutput: configured, ElapsedMS: time.Since(start).Milliseconds(), FirstMS: first}
		kind := "model_result"
		if usage != nil {
			kind = "usage"
		}
		emit(Event{Kind: kind, Model: c.Model, ProfileID: c.ProfileID, Usage: usage, Metrics: metrics})
	}()
	res, err := a.request(ctx, c, "POST", "/messages", body)
	if err != nil {
		return Message{}, nil, "", err
	}
	defer res.Body.Close()
	streaming := strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), "text/event-stream")
	allowed := map[string]bool{}
	if tools, ok := body["tools"].([]map[string]any); ok {
		for _, t := range tools {
			if name, ok := t["name"].(string); ok {
				allowed[name] = true
			}
		}
	}
	p := anthropicParser{reply: Message{Role: "assistant"}, bounds: responseBounds(c.Output), mode: c.Mode, key: c.APIKey, ids: map[string]bool{}, emit: emit, text: &providerStreamText{key: c.APIKey, mode: c.Mode, emit: emit}, allowed: allowed, first: func() {
		if streaming && first == nil {
			ms := time.Since(start).Milliseconds()
			first = &ms
		}
	}}
	if streaming {
		err = p.stream(res.Body)
	} else {
		err = p.nonstream(res.Body)
	}
	// The message_start output count is only initial cumulative output.
	// On a partial stream, or on a provider omitting final output counts,
	// preserve reported input/cache counts but leave final output unknown.
	if streaming && (!p.stopped || !p.outputFinal) {
		p.wireUsage.Output = nil
	}
	usage = p.wireUsage.canonical()
	if err != nil {
		return p.reply, usage, "", err
	}
	if err = ctx.Err(); err != nil {
		return p.reply, usage, "", err
	}
	reply, finish, err := p.result()
	return reply, usage, finish, err
}
