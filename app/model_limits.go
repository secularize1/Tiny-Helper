package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// These are local configuration ceilings, not model capability claims.
// Keep small-model defaults and reserve output inside the context budget.
const (
	maxContextTokens = 1_048_576
	maxOutputTokens  = 131_072
	minContextTokens = 2048
	minOutputTokens  = 64
	legacyOutputCap  = 32768
	// The context estimator counts roughly one token per three JSON bytes.
	// Allow the largest context-sized task plus configuration/envelope overhead.
	maxRunBodyBytes = maxContextTokens*3 + (1 << 20)
	providerTimeout = 20 * time.Minute
)

func positiveMin(a, b int) int {
	if a <= 0 {
		return max(0, b)
	}
	if b <= 0 {
		return a
	}
	return min(a, b)
}

// Compatible /models endpoints expose different names for the same limits.
// Normalize to the existing public/disk schema; unknown values are omitted.
// If reported limits conflict, use the smaller positive value.
func (m *ModelInfo) UnmarshalJSON(raw []byte) error {
	type caps struct {
		Context    int `json:"context_length"`
		Window     int `json:"context_window"`
		Output     int `json:"max_output_tokens"`
		Completion int `json:"max_completion_tokens"`
	}
	var w struct {
		ID string `json:"id"`
		caps
		Top caps `json:"top_provider"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return err
	}
	*m = ModelInfo{ID: w.ID,
		Context: positiveMin(positiveMin(w.Context, w.Window), positiveMin(w.Top.Context, w.Top.Window)),
		Output:  positiveMin(positiveMin(w.Output, w.Completion), positiveMin(w.Top.Output, w.Top.Completion)),
	}
	return nil
}

func applyModelCaps(c Config, models []ModelInfo) (Config, error) {
	for _, m := range models {
		if m.ID != c.Model {
			continue
		}
		if m.Context > 0 && m.Context < minContextTokens || m.Output > 0 && m.Output < minOutputTokens {
			return c, errors.New("模型声明的上下文或输出上限低于本地最小设置")
		}
		c.Context = positiveMin(c.Context, m.Context)
		c.Output = min(positiveMin(c.Output, m.Output), c.Context/2)
		break
	}
	return c, nil
}

// Only /api/run can accept a context-sized JSON payload. Every other local
// endpoint retains its original 1 MiB request limit.
func decodeRun(w http.ResponseWriter, r *http.Request, in *RunInput) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxRunBodyBytes)
	d := json.NewDecoder(r.Body)
	err := d.Decode(in)
	if err == nil {
		var extra any
		err = d.Decode(&extra)
		if err == io.EOF {
			return true
		}
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "任务请求超过本地传输字节上限，请缩短任务或分段发送"})
	} else {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid request"})
	}
	return false
}

func promptFits(c Config, prompt string) bool {
	// The current user task may never be compacted away. Test the same
	// estimate and output reserve before recording a task/checkpoint.
	return estimate([]Message{{Role: "system", Content: promptFor(c)}, {Role: "user", Content: prompt}}, c.Mode) <= newContextBudget(c).target()
}

// Byte guards supplement (not replace) the selected token budget: a
// compatible service may ignore max_tokens or emit unusually large frames.
// Keep legacy limits for ordinary requests. Higher explicit output budgets
// get proportional room for UTF-8, JSON escaping and protocol framing.
type completionBounds struct {
	part, combined, frame, body int
	total                       int64
}

func responseBounds(output int) completionBounds {
	output = clamp(output, 1024, minOutputTokens, maxOutputTokens)
	if output <= legacyOutputCap {
		return completionBounds{part: 1 << 20, combined: 2 << 20, frame: 2 << 20, body: 4 << 20, total: 32 << 20}
	}
	decoded := output * 32
	encoded := min(64<<20, decoded*6+(4<<20))
	return completionBounds{part: decoded, combined: decoded, frame: encoded, body: encoded, total: int64(max(32<<20, output*512))}
}

func (b completionBounds) check(answer, reasoning, incoming int, isReasoning bool) error {
	part := answer
	if isReasoning {
		part = reasoning
	}
	if incoming > b.part-part || incoming > b.combined-answer-reasoning {
		return fmt.Errorf("响应超过当前输出预算对应的本地字节上限（%d MiB），未执行未完成的工具", b.combined>>20)
	}
	return nil
}

// The ordinary 20-minute deadline remains. A large explicitly configured
// completion may need much longer even at 50 tokens/s. Scale for about 25
// tokens/s plus prefill/network headroom, bounded to two hours. The existing
// context cancellation remains available throughout.
func completionTimeout(output int) time.Duration {
	output = clamp(output, 1024, minOutputTokens, maxOutputTokens)
	if output <= legacyOutputCap {
		return providerTimeout
	}
	return min(2*time.Hour, max(providerTimeout, 5*time.Minute+time.Duration(output)*time.Second/25))
}

// Limit title work to a prefix of the task instead of splitting megabytes of
// pasted source or using a truncated tail as part of the chat title.
func promptTitlePrefix(prompt string) string {
	prompt = strings.TrimSpace(prompt)
	count := 0
	for i := range prompt {
		if count == 80 {
			return prompt[:i]
		}
		count++
	}
	return prompt
}
