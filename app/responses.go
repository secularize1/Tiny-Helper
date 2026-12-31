package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

// Native Responses is explicitly selected, never probed/fallback. Keep replay
// local and correlate function_call_output with call_id (not item id). The
// canonical Message drives the same local tool approval/execution engine;
// protocol-specific replay items retain required encrypted reasoning/order.
const responsesMaxItems = 64
const responsesMaxCalls = 8
const responsesMaxArguments = 200000

type responsePart struct {
	Type    string `json:"type"`
	Text    string `json:"text"`
	Refusal string `json:"refusal"`
}
type responseCaller struct {
	Type     string `json:"type"`
	CallerID string `json:"caller_id,omitempty"`
}
type responseSummary struct {
	Type string `json:"type"`
	Text string `json:"text"`
}
type responseItem struct {
	Type      string          `json:"type"`
	ID        string          `json:"id"`
	Role      string          `json:"role"`
	Phase     string          `json:"phase"`
	Caller    *responseCaller `json:"caller"`
	Async     bool            `json:"async"`
	Namespace string          `json:"namespace"`
	Status    string          `json:"status"`
	CallID    string          `json:"call_id"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Content   []responsePart  `json:"content"`
	Encrypted string          `json:"encrypted_content"`
	Summary   json.RawMessage `json:"summary"`
}
type responseWire struct {
	ID                   string                                      `json:"id"`
	Status               string                                      `json:"status"`
	Output               []json.RawMessage                           `json:"output"`
	Usage                json.RawMessage                             `json:"usage"`
	Error                *wireError                                  `json:"error"`
	InputTransformations []struct{ ID, Action, Reason, Type string } `json:"input_transformations"`
	Incomplete           *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
}
type responseEvent struct {
	Type         string        `json:"type"`
	Response     *responseWire `json:"response"`
	Item         *responseItem `json:"item"`
	Part         *responsePart `json:"part"`
	ItemID       string        `json:"item_id"`
	OutputIndex  *int          `json:"output_index"`
	ContentIndex *int          `json:"content_index"`
	Delta        string        `json:"delta"`
	Text         string        `json:"text"`
	Refusal      string        `json:"refusal"`
	Arguments    string        `json:"arguments"`
	Name         string        `json:"name"`
	Message      string        `json:"message"`
}

func responsesError(msg string) error {
	return errors.New("Responses：" + msg + "；未执行未确认的工具调用")
}
func responseSecret(s, key string) string {
	if key != "" {
		return strings.ReplaceAll(s, key, "[key]")
	}
	return s
}
func responseHasSecret(s, key string) bool { return key != "" && strings.Contains(s, key) }
func responseValidID(s string) bool {
	return s != "" && len(s) <= 4096 && !strings.ContainsAny(s, "\r\n\t\x00")
}
func responseValidArgs(s string) bool {
	s = strings.TrimSpace(s)
	return len(s) > 0 && len(s) <= responsesMaxArguments && s[0] == '{' && json.Valid([]byte(s))
}
func responsePartText(p responsePart) (string, error) {
	switch p.Type {
	case "output_text":
		return p.Text, nil
	case "refusal":
		return p.Refusal, nil
	}
	return "", responsesError("不支持的消息内容类型")
}
func responsesUsage(raw json.RawMessage) *Usage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var w struct {
		Input   *int `json:"input_tokens"`
		Output  *int `json:"output_tokens"`
		Total   *int `json:"total_tokens"`
		Details struct {
			Cached *int `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	}
	if json.Unmarshal(raw, &w) != nil {
		return nil
	}
	u := &Usage{missingPrompt: !validCount(w.Input), missingCompletion: !validCount(w.Output), missingTotal: !validCount(w.Total)}
	if !u.missingPrompt {
		u.Prompt = *w.Input
	}
	if !u.missingCompletion {
		u.Completion = *w.Output
	}
	if !u.missingTotal {
		u.Total = *w.Total
	}
	if !u.missingPrompt && validCount(w.Details.Cached) && *w.Details.Cached <= u.Prompt {
		u.Cached = w.Details.Cached
	}
	return u
}

// The Responses tool definitions are flattened, not a separate broader tool
// set. Non-strict schema is explicit to maintain the existing optional fields
// and argument repair/permission behavior. No server-hosted tools are enabled.
func responsesTools(c Config, opts requestOptions) ([]map[string]any, map[string]bool, error) {
	allowed := map[string]bool{}
	if c.Mode != "native" {
		return nil, allowed, nil
	}
	raw, ok := opts.body(c, nil)["tools"].(json.RawMessage)
	if !ok {
		return nil, nil, responsesError("本地工具定义无效")
	}
	var defs []struct {
		Type     string `json:"type"`
		Function struct {
			Name        string          `json:"name"`
			Description string          `json:"description"`
			Parameters  json.RawMessage `json:"parameters"`
		} `json:"function"`
	}
	if json.Unmarshal(raw, &defs) != nil {
		return nil, nil, responsesError("本地工具定义无效")
	}
	var tools []map[string]any
	for _, d := range defs {
		f := d.Function
		if d.Type != "function" || f.Name == "" || allowed[f.Name] || len(f.Parameters) == 0 {
			return nil, nil, responsesError("本地工具定义不受支持")
		}
		allowed[f.Name] = true
		tools = append(tools, map[string]any{"type": "function", "name": f.Name, "description": f.Description, "parameters": f.Parameters, "strict": false})
	}
	return tools, allowed, nil
}

type responsesIDs struct {
	items, calls map[string]bool
	callers      map[string]*responseCaller
}

func newResponsesIDs() responsesIDs {
	return responsesIDs{map[string]bool{}, map[string]bool{}, map[string]*responseCaller{}}
}
func validResponseCaller(c *responseCaller) bool {
	return c == nil || c.Type == "direct" && c.CallerID == ""
}

// Accept only completed text/refusal, ordinary local function calls, and
// opaque encrypted reasoning. Never turn an unknown hosted action, partial
// arguments, or reasoning plaintext into executable history or UI output.
// A reasoning model that doesn't return encrypted content cannot safely
// continue statelessly; fail clearly rather than silently lose tool context.
func validatedResponseItems(raw []json.RawMessage, ids responsesIDs, allowed map[string]bool, c Config, history bool) (Message, string, error) {
	m := Message{Role: "assistant"}
	if len(raw) == 0 || len(raw) > responsesMaxItems {
		return m, "", responsesError("输出项目缺失或过多")
	}
	limits := responseBounds(c.Output)
	if history {
		limits = responseBounds(maxOutputTokens)
	}
	var plain, redacted strings.Builder
	used := 0
	for _, r := range raw {
		var i responseItem
		if json.Unmarshal(r, &i) != nil || !responseValidID(i.ID) || ids.items[i.ID] || responseHasSecret(i.ID, c.APIKey) {
			return m, "", responsesError("输出项目标识非法或重复")
		}
		ids.items[i.ID] = true
		if i.Status != "" && i.Status != "completed" {
			return m, "", responsesError("输出项目未完成")
		}
		item := map[string]any{"id": i.ID, "type": i.Type}
		if i.Status != "" {
			item["status"] = i.Status
		}
		switch i.Type {
		case "message":
			if i.Role != "assistant" || len(i.Content) > responsesMaxItems || (i.Phase != "" && i.Phase != "commentary" && i.Phase != "final_answer") {
				return m, "", responsesError("输出消息角色或内容无效")
			}
			parts := make([]map[string]any, 0, len(i.Content))
			for _, p := range i.Content {
				s, e := responsePartText(p)
				if e != nil {
					return m, "", e
				}
				if len(s) > limits.part-plain.Len() {
					return m, "", responsesError("输出文本超过本地限制")
				}
				plain.WriteString(s)
				safe := responseSecret(s, c.APIKey)
				redacted.WriteString(safe)
				if p.Type == "output_text" {
					parts = append(parts, map[string]any{"type": p.Type, "text": safe, "annotations": []any{}})
				} else {
					parts = append(parts, map[string]any{"type": p.Type, "refusal": safe})
				}
			}
			item["role"] = "assistant"
			item["content"] = parts
			if i.Phase != "" {
				item["phase"] = i.Phase
			}
		case "function_call":
			if !validResponseCaller(i.Caller) || i.Async || i.Namespace != "" || !responseValidID(i.CallID) || ids.calls[i.CallID] || len(m.ToolCalls) >= responsesMaxCalls || !responseValidArgs(i.Arguments) || i.Name == "" || len(i.Name) > 256 || responseHasSecret(i.CallID, c.APIKey) || responseHasSecret(i.Name, c.APIKey) || providerJSONContainsSecret([]byte(i.Arguments), c.APIKey) || (!history && (!allowed[i.Name] || c.Mode != "native")) {
				return m, "", responsesError("本地函数参数、名称或调用标识无效")
			}
			ids.calls[i.CallID] = true
			m.ToolCalls = append(m.ToolCalls, Call{Index: len(m.ToolCalls), ID: i.CallID, Type: "function", Function: Function{Name: i.Name, Arguments: i.Arguments}})
			item["call_id"] = i.CallID
			item["name"] = i.Name
			item["arguments"] = i.Arguments
			if i.Caller != nil {
				item["caller"] = i.Caller
				ids.callers[i.CallID] = i.Caller
			}
		case "reasoning":
			if i.Encrypted == "" || len(i.Encrypted) > limits.part || responseHasSecret(i.Encrypted, c.APIKey) {
				return m, "", responsesError("服务未返回可用的加密推理项目，无法安全地继续无云存储模式")
			}
			// Preserve the documented opaque item ID/encrypted payload. A
			// service may return an explicit summary even though none was
			// requested: retain only validated summary metadata in replay,
			// never emit it as visible output or store raw reasoning content.
			summary := []responseSummary{}
			if len(i.Summary) > 0 && string(i.Summary) != "null" {
				if len(i.Summary) > limits.part || json.Unmarshal(i.Summary, &summary) != nil || len(summary) > responsesMaxItems {
					return m, "", responsesError("加密推理项目元数据无效")
				}
				for _, part := range summary {
					if part.Type != "summary_text" || responseHasSecret(part.Text, c.APIKey) {
						return m, "", responsesError("加密推理项目元数据无效")
					}
				}
			}
			item["encrypted_content"] = i.Encrypted
			item["summary"] = summary
		default:
			return m, "", responsesError("输出包含未启用的服务器工具或未知项目")
		}
		serialized, e := json.Marshal(item)
		if e != nil || len(serialized) > limits.combined-used {
			return m, "", responsesError("输出项目超过本地限制")
		}
		used += len(serialized)
		m.ResponsesItems = append(m.ResponsesItems, serialized)
	}
	m.Content = responseSecret(plain.String(), c.APIKey)
	if redacted.String() != m.Content {
		return Message{Role: "assistant"}, "", responsesError("输出中的凭据跨项目边界，无法安全重放")
	}
	if m.Content == "" && len(m.ToolCalls) == 0 {
		return m, "", responsesError("响应没有可用文本或本地工具")
	}
	return m, plain.String(), nil
}
func sameResponseCalls(a, b []Call) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || a[i].Type != b[i].Type || a[i].Function != b[i].Function {
			return false
		}
	}
	return true
}

// Reconstruct canonical synthetic/user messages and actual protocol items.
// Verify every tool result matches exactly one earlier call, before requests
// cross the provider boundary. Replay only same-protocol history selected by
// the engine; never forward local-only fields to another protocol.
func responsesInput(msgs []Message, c Config) ([]any, responsesIDs, error) {
	ids := newResponsesIDs()
	pending := map[string]bool{}
	var in []any
	for _, m := range msgs {
		if m.Role != "tool" && len(pending) != 0 {
			return nil, ids, responsesError("历史中存在缺失的本地工具结果")
		}
		if len(m.ResponsesItems) > 0 && m.Role != "assistant" {
			return nil, ids, responsesError("历史项目所属角色无效")
		}
		switch m.Role {
		case "system", "developer", "user":
			if len(m.ToolCalls) != 0 || m.ToolID != "" {
				return nil, ids, responsesError("消息协议不一致")
			}
			in = append(in, map[string]any{"role": m.Role, "content": m.Content})
		case "assistant":
			if len(m.ResponsesItems) > 0 {
				check, _, e := validatedResponseItems(m.ResponsesItems, ids, nil, c, true)
				if e != nil || check.Content != m.Content || !sameResponseCalls(check.ToolCalls, m.ToolCalls) {
					return nil, ids, responsesError("历史 Responses 项目与本地调用不一致，不能安全重放")
				}
				for _, item := range check.ResponsesItems {
					in = append(in, item)
				}
				for _, call := range m.ToolCalls {
					pending[call.ID] = true
				}
				continue
			}
			if m.Content != "" || len(m.ToolCalls) == 0 {
				in = append(in, map[string]any{"role": "assistant", "content": m.Content})
			}
			for _, call := range m.ToolCalls {
				if call.Type != "function" || !responseValidID(call.ID) || ids.calls[call.ID] || !responseValidArgs(call.Function.Arguments) || call.Function.Name == "" || len(call.Function.Name) > 256 {
					return nil, ids, responsesError("历史本地调用无效")
				}
				ids.calls[call.ID] = true
				pending[call.ID] = true
				in = append(in, map[string]any{"type": "function_call", "call_id": call.ID, "name": call.Function.Name, "arguments": call.Function.Arguments})
			}
		case "tool":
			if !pending[m.ToolID] || len(m.ToolCalls) != 0 {
				return nil, ids, responsesError("历史工具结果与调用不匹配")
			}
			delete(pending, m.ToolID)
			output := map[string]any{"type": "function_call_output", "call_id": m.ToolID, "output": m.Content}
			if caller := ids.callers[m.ToolID]; caller != nil {
				output["caller"] = caller
			}
			in = append(in, output)
		default:
			return nil, ids, responsesError("历史包含未支持的消息角色")
		}
	}
	if len(pending) != 0 {
		return nil, ids, responsesError("历史工具结果不完整")
	}
	return in, ids, nil
}

// Streaming keeps text live, but buffers any possible credential prefix so
// a key split across SSE frames is never emitted or saved in a partial answer.
type responsePartState struct {
	kind                                string
	deltas                              strings.Builder
	hasDelta, done, partAdded, partDone bool
	final                               string
}
type responseSlot struct {
	id, kind, callID, name string
	added, done, argsDone  bool
	args                   strings.Builder
	hasArgs                bool
	finalArgs              string
	finalItem              *responseItem
	parts                  map[int]*responsePartState
}
type responsesStream struct {
	slots      map[int]*responseSlot
	ids        map[string]int
	responseID string
	terminal   *responseWire
	stopped    bool
	bounds     completionBounds
	text       *providerStreamText
	first      func()
}

func (s *responsesStream) bind(idx *int, id, kind string) (*responseSlot, error) {
	if idx == nil || *idx < 0 || *idx >= responsesMaxItems || !responseValidID(id) {
		return nil, responsesError("流式项目索引或标识无效")
	}
	if n, ok := s.ids[id]; ok && n != *idx {
		return nil, responsesError("流式项目标识重复")
	}
	slot := s.slots[*idx]
	if slot == nil {
		slot = &responseSlot{id: id, kind: kind, parts: map[int]*responsePartState{}}
		s.slots[*idx] = slot
		s.ids[id] = *idx
	} else if slot.id != id || (kind != "" && slot.kind != "" && slot.kind != kind) {
		return nil, responsesError("流式项目标识或类型不匹配")
	}
	if slot.kind == "" {
		slot.kind = kind
	}
	return slot, nil
}
func responseSupportedItem(kind string) bool {
	return kind == "message" || kind == "function_call" || kind == "reasoning"
}
func (s *responsesStream) part(slot *responseSlot, index *int, kind string) (*responsePartState, error) {
	if index == nil || *index < 0 || *index >= responsesMaxItems || slot.done {
		return nil, responsesError("流式文本索引或状态无效")
	}
	p := slot.parts[*index]
	if p == nil {
		p = &responsePartState{kind: kind}
		slot.parts[*index] = p
	} else if kind != "" && p.kind != "" && p.kind != kind {
		return nil, responsesError("流式文本类型不匹配")
	}
	if p.kind == "" {
		p.kind = kind
	}
	return p, nil
}
func (s *responsesStream) recordID(r *responseWire) error {
	if r == nil || !responseValidID(r.ID) {
		return responsesError("流式响应标识无效")
	}
	if s.responseID != "" && s.responseID != r.ID {
		return responsesError("流式响应标识改变")
	}
	s.responseID = r.ID
	return nil
}
func (s *responsesStream) consume(e responseEvent) error {
	if s.terminal != nil {
		return responsesError("终止事件后收到额外响应")
	}
	switch e.Type {
	case "response.created", "response.in_progress", "response.queued":
		return s.recordID(e.Response)
	case "response.completed", "response.failed", "response.incomplete":
		if x := s.recordID(e.Response); x != nil {
			return x
		}
		if e.Response.Status != strings.TrimPrefix(e.Type, "response.") {
			return responsesError("终止状态不匹配")
		}
		s.terminal = e.Response
		return nil
	case "error":
		return responsesError(capText(responseSecret(e.Message, s.text.key), 400))
	case "response.output_item.added", "response.output_item.done":
		if e.Item == nil || !responseSupportedItem(e.Item.Type) {
			return responsesError("流包含未启用的项目")
		}
		slot, x := s.bind(e.OutputIndex, e.Item.ID, e.Item.Type)
		if x != nil {
			return x
		}
		if slot.done {
			return responsesError("流式项目重复结束")
		}
		if e.Item.Type == "function_call" {
			if !validResponseCaller(e.Item.Caller) || e.Item.Async || e.Item.Namespace != "" || !responseValidID(e.Item.CallID) || e.Item.Name == "" || slot.callID != "" && slot.callID != e.Item.CallID || slot.name != "" && slot.name != e.Item.Name {
				return responsesError("流式函数标识或名称不匹配")
			}
			slot.callID = e.Item.CallID
			slot.name = e.Item.Name
			s.first()
		}
		if e.Type == "response.output_item.added" {
			if slot.added {
				return responsesError("流式项目重复创建")
			}
			slot.added = true
			return nil
		}
		if e.Item.Status != "" && e.Item.Status != "completed" {
			return responsesError("流式项目未完成")
		}
		slot.done = true
		slot.finalItem = e.Item
		return nil
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		slot, x := s.bind(e.OutputIndex, e.ItemID, "function_call")
		if x != nil {
			return x
		}
		if slot.done || slot.argsDone {
			return responsesError("函数参数重复结束")
		}
		s.first()
		if e.Type == "response.function_call_arguments.delta" {
			if len(e.Delta) > responsesMaxArguments-slot.args.Len() {
				return responsesError("函数参数超过本地限制")
			}
			slot.hasArgs = true
			slot.args.WriteString(e.Delta)
			return nil
		}
		if !responseValidArgs(e.Arguments) || slot.hasArgs && slot.args.String() != e.Arguments || e.Name != "" && slot.name != "" && slot.name != e.Name {
			return responsesError("函数参数结束内容不匹配")
		}
		slot.argsDone = true
		slot.finalArgs = e.Arguments
		return nil
	case "response.output_text.delta", "response.output_text.done", "response.refusal.delta", "response.refusal.done":
		slot, x := s.bind(e.OutputIndex, e.ItemID, "message")
		if x != nil {
			return x
		}
		kind := "output_text"
		value := e.Text
		if strings.Contains(e.Type, "refusal") {
			kind = "refusal"
			value = e.Refusal
		}
		p, x := s.part(slot, e.ContentIndex, kind)
		if x != nil {
			return x
		}
		if p.done {
			return responsesError("流式文本重复结束")
		}
		s.first()
		if strings.HasSuffix(e.Type, ".delta") {
			if len(e.Delta) > s.bounds.part-s.text.raw.Len() {
				return responsesError("流式文本超过本地限制")
			}
			p.hasDelta = true
			p.deltas.WriteString(e.Delta)
			s.text.push(e.Delta)
			return nil
		}
		if p.hasDelta && p.deltas.String() != value {
			return responsesError("流式文本结束内容不匹配")
		}
		p.done = true
		p.final = value
		return nil
	case "response.content_part.added", "response.content_part.done":
		slot, x := s.bind(e.OutputIndex, e.ItemID, "message")
		if x != nil {
			return x
		}
		if e.Part == nil {
			return responsesError("流式内容项目缺失")
		}
		if _, x = responsePartText(*e.Part); x != nil {
			return x
		}
		p, x := s.part(slot, e.ContentIndex, e.Part.Type)
		if x != nil {
			return x
		}
		if strings.HasSuffix(e.Type, ".added") {
			if p.partAdded {
				return responsesError("流式内容项目重复创建")
			}
			p.partAdded = true
			return nil
		}
		if p.partDone {
			return responsesError("流式内容项目重复结束")
		}
		p.partDone = true
		v, _ := responsePartText(*e.Part)
		if p.done && p.final != v || p.hasDelta && p.deltas.String() != v {
			return responsesError("流式内容项目不匹配")
		}
		p.final = v
		return nil
	case "response.output_text.annotation.added":
		_, x := s.bind(e.OutputIndex, e.ItemID, "message")
		return x
	case "response.reasoning_summary_part.added", "response.reasoning_summary_part.done", "response.reasoning_summary_text.delta", "response.reasoning_summary_text.done", "response.reasoning_text.delta", "response.reasoning_text.done":
		// Reasoning summaries/raw deltas are not displayed, stored, or used as
		// instructions. Only the terminal encrypted item is eligible for replay.
		_, x := s.bind(e.OutputIndex, e.ItemID, "reasoning")
		return x
	default:
		return responsesError("收到未支持的流式事件")
	}
}
func sameResponseItem(a, b responseItem) bool {
	if a.ID != b.ID || a.Type != b.Type || a.Role != b.Role || (a.Phase != "" && a.Phase != b.Phase) || a.Async != b.Async || a.Namespace != b.Namespace || (a.Caller != nil && (b.Caller == nil || *a.Caller != *b.Caller)) || a.CallID != b.CallID || a.Name != b.Name || a.Arguments != b.Arguments || len(a.Content) != len(b.Content) {
		return false
	}
	if a.Encrypted != "" && a.Encrypted != b.Encrypted {
		return false
	}
	for i := range a.Content {
		if a.Content[i] != b.Content[i] {
			return false
		}
	}
	return true
}
func (s *responsesStream) verify(raw []json.RawMessage) error {
	for n, slot := range s.slots {
		if n >= len(raw) {
			return responsesError("终止响应缺失已发送项目")
		}
		var i responseItem
		if json.Unmarshal(raw[n], &i) != nil || i.ID != slot.id || i.Type != slot.kind || slot.finalItem != nil && !sameResponseItem(*slot.finalItem, i) {
			return responsesError("终止响应项目与流式内容不匹配")
		}
		if i.Type == "function_call" && (slot.callID != "" && slot.callID != i.CallID || slot.name != "" && slot.name != i.Name || slot.hasArgs && slot.args.String() != i.Arguments || slot.argsDone && slot.finalArgs != i.Arguments) {
			return responsesError("终止响应函数参数或标识不匹配")
		}
		for j, p := range slot.parts {
			if j >= len(i.Content) || p.kind != i.Content[j].Type {
				return responsesError("终止响应文本项目不匹配")
			}
			v, x := responsePartText(i.Content[j])
			if x != nil {
				return x
			}
			if p.hasDelta && p.deltas.String() != v || (p.done || p.partDone) && p.final != v {
				return responsesError("终止响应文本与流式内容不匹配")
			}
		}
	}
	return nil
}

// Responses streams terminate with response.completed/failed/incomplete, not
// necessarily Chat Completions' [DONE]. Accept optional [DONE] only after a
// typed terminal event, reject extra events, missing terminal and bounds.
func readResponsesStream(r io.Reader, s *responsesStream) error {
	wire := &io.LimitedReader{R: r, N: s.bounds.total + 1}
	scan := bufio.NewScanner(wire)
	scan.Buffer(make([]byte, 8192), s.bounds.frame)
	var data strings.Builder
	eventType := ""
	done := false
	dispatch := func() error {
		raw := strings.TrimSpace(data.String())
		data.Reset()
		kind := eventType
		eventType = ""
		if raw == "" {
			return nil
		}
		if raw == "[DONE]" {
			if s.terminal == nil {
				return responsesError("流结束但缺少终止响应")
			}
			done = true
			return nil
		}
		var event responseEvent
		if json.Unmarshal([]byte(raw), &event) != nil || kind != "" && kind != event.Type {
			return responsesError("流式事件格式无效")
		}
		if e := s.consume(event); e != nil {
			return e
		}
		if s.terminal != nil {
			if body, ok := r.(*providerStreamBody); ok {
				body.terminalReceived()
			}
		}
		return nil
	}
	for scan.Scan() {
		line := scan.Text()
		if line == "" {
			if e := dispatch(); e != nil {
				return e
			}
			if done {
				break
			}
			continue
		}
		if strings.HasPrefix(line, "event:") {
			if data.Len() > 0 {
				if e := dispatch(); e != nil {
					return e
				}
			}
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		if data.Len() > 0 {
			if json.Valid([]byte(data.String())) {
				if e := dispatch(); e != nil {
					return e
				}
			} else {
				data.WriteByte('\n')
			}
		}
		data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		if data.Len() > s.bounds.frame {
			return responsesError("流式事件超过本地限制")
		}
	}
	if e := scan.Err(); e != nil {
		// A complete, validated terminal frame is authoritative even if
		// the gateway leaves the connection open. Do not accept an
		// incomplete trailing frame, generic read error or pre-terminal
		// inactivity as success. All terminal item validation follows.
		body, ok := r.(*providerStreamBody)
		if !errors.Is(e, errProviderTerminalTail) || s.terminal == nil || data.Len() != 0 || eventType != "" || !ok || !body.endedLine() {
			return e
		}
	}
	if wire.N == 0 {
		return responsesError("流式传输超过本地限制")
	}
	if !done && data.Len() > 0 {
		if e := dispatch(); e != nil {
			return e
		}
	}
	if s.terminal == nil {
		return responsesError("流式响应未完整结束")
	}
	return nil
}

func (a *App) completeResponses(ctx context.Context, c Config, msgs []Message, emit func(Event), opts requestOptions) (Message, *Usage, string, error) {
	tools, allowed, e := responsesTools(c, opts)
	if e != nil {
		return Message{}, nil, "", e
	}
	input, ids, e := responsesInput(msgs, c)
	if e != nil {
		return Message{}, nil, "", e
	}
	body := map[string]any{"model": c.Model, "input": input, "store": false, "stream": !opts.nonStreaming, "max_output_tokens": c.Output, "include": []string{"reasoning.encrypted_content"}, "truncation": "disabled"}
	if c.Reasoning == "medium" || c.Reasoning == "high" {
		body["reasoning"] = map[string]string{"effort": c.Reasoning}
	} else if c.Reasoning == "max" {
		body["reasoning"] = map[string]string{"effort": "xhigh"}
	}
	if c.Mode == "native" {
		body["tools"] = tools
		body["tool_choice"] = "auto"
		body["parallel_tool_calls"] = false
	}
	configured := opts.configuredOutput
	if configured <= 0 {
		configured = c.Output
	}
	emit(Event{Kind: "model_request", Model: c.Model, ProfileID: c.ProfileID, Estimate: estimate(msgs, c.Mode), Metrics: &RequestMetrics{Context: c.Context, Output: c.Output, ConfiguredOutput: configured}})
	started := time.Now()
	var firstMS *int64
	var usage *Usage
	defer func() {
		metrics := &RequestMetrics{Context: c.Context, Output: c.Output, ConfiguredOutput: configured, ElapsedMS: time.Since(started).Milliseconds(), FirstMS: firstMS}
		if usage != nil {
			emit(Event{Kind: "usage", Model: c.Model, ProfileID: c.ProfileID, Usage: usage, Metrics: metrics})
		} else {
			emit(Event{Kind: "model_result", Model: c.Model, ProfileID: c.ProfileID, Metrics: metrics})
		}
	}()
	res, e := a.request(ctx, c, "POST", "/responses", body)
	if e != nil {
		return Message{}, nil, "", e
	}
	defer res.Body.Close()
	text := &providerStreamText{key: c.APIKey, emit: emit, mode: c.Mode}
	bounds := responseBounds(c.Output)
	partial := func() Message { return Message{Role: "assistant", Content: text.visible.String()} }
	var terminal *responseWire
	if strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), "text/event-stream") {
		s := &responsesStream{slots: map[int]*responseSlot{}, ids: map[string]int{}, bounds: bounds, text: text, first: func() {
			if firstMS == nil {
				ms := time.Since(started).Milliseconds()
				firstMS = &ms
			}
		}}
		e = readResponsesStream(res.Body, s)
		if s.terminal != nil {
			usage = responsesUsage(s.terminal.Usage)
		}
		if e != nil {
			return partial(), usage, "", e
		}
		terminal = s.terminal
		if terminal.Status == "completed" {
			if e = s.verify(terminal.Output); e != nil {
				return partial(), usage, "", e
			}
		}
	} else {
		raw, x := io.ReadAll(io.LimitReader(res.Body, int64(bounds.body)+1))
		if x != nil {
			return partial(), nil, "", x
		}
		if len(raw) > bounds.body {
			return partial(), nil, "", responsesError("非流式响应超过本地限制")
		}
		var r responseWire
		if json.Unmarshal(raw, &r) != nil || !responseValidID(r.ID) {
			return partial(), nil, "", responsesError("非流式响应格式无效")
		}
		terminal = &r
		usage = responsesUsage(r.Usage)
	}
	if ctx.Err() != nil {
		return partial(), usage, "", ctx.Err()
	}
	// Newer providers can report reasoning removed from their input (for
	// example after a task hint/prefix change). Keep canonical visible
	// history and never retry blindly or claim those items were retained.
	removed := 0
	for _, x := range terminal.InputTransformations {
		if x.Type == "reasoning" && x.Action == "removed" && ids.items[x.ID] {
			removed++
		}
	}
	if removed > 0 {
		emit(Event{Kind: "notice", Text: fmt.Sprintf("服务报告 %d 个加密推理项目未复用；已保留可见历史与实际工具结果。", removed)})
	}
	if terminal.Status != "completed" || terminal.Error != nil {
		// A terminal incomplete response may still contain useful visible
		// text. Never reconstruct or execute its function calls.
		if terminal.Status == "incomplete" && terminal.Error == nil {
			var p strings.Builder
			valid := true
			for _, raw := range terminal.Output {
				var i responseItem
				if json.Unmarshal(raw, &i) != nil {
					valid = false
					break
				}
				if i.Type != "message" || i.Role != "assistant" {
					continue
				}
				for _, part := range i.Content {
					s, err := responsePartText(part)
					if err != nil || len(s) > bounds.part-p.Len() {
						valid = false
						break
					}
					p.WriteString(s)
				}
			}
			if valid && strings.HasPrefix(p.String(), text.raw.String()) {
				text.push(p.String()[text.raw.Len():])
				text.flush()
			}
		}
		detail := terminal.Status
		if terminal.Error != nil {
			detail = terminal.Error.Message
		} else if terminal.Incomplete != nil {
			detail = terminal.Incomplete.Reason
		}
		return partial(), usage, "", responsesError("响应未正常完成：" + capText(responseSecret(detail, c.APIKey), 200))
	}
	m, plain, e := validatedResponseItems(terminal.Output, ids, allowed, c, false)
	if e != nil {
		return partial(), usage, "", e
	}
	if !strings.HasPrefix(plain, text.raw.String()) {
		return partial(), usage, "", responsesError("终止响应文本与已显示内容不一致")
	}
	text.push(plain[text.raw.Len():])
	text.flush()
	if m.Content != text.visible.String() {
		return partial(), usage, "", responsesError("终止响应文本校验失败")
	}
	if ctx.Err() != nil {
		return partial(), usage, "", ctx.Err()
	}
	finish := "stop"
	if len(m.ToolCalls) > 0 {
		finish = "tool_calls"
	}
	return m, usage, finish, nil
}
