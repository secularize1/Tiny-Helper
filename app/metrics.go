package main

import "encoding/json"

// Usage retains whether each count was actually reported by the service.
// Canonical cached_tokens is normalized from common compatible response fields;
// nil (including missing/malformed data) is distinct from an actual zero.
type Usage struct {
	Prompt, Completion, Total                      int
	Cached                                         *int
	CacheCreation                                  *int
	missingPrompt, missingCompletion, missingTotal bool
}

type usageWire struct {
	Prompt        *int `json:"prompt_tokens,omitempty"`
	Completion    *int `json:"completion_tokens,omitempty"`
	Total         *int `json:"total_tokens,omitempty"`
	Cached        *int `json:"cached_tokens,omitempty"`
	CacheCreation *int `json:"cache_creation_input_tokens,omitempty"`
}

func validCount(p *int) bool { return p != nil && *p >= 0 && *p <= 1_000_000_000 }
func (u *Usage) UnmarshalJSON(raw []byte) error {
	var w struct {
		Prompt         *int            `json:"prompt_tokens"`
		Completion     *int            `json:"completion_tokens"`
		Total          *int            `json:"total_tokens"`
		Cached         json.RawMessage `json:"cached_tokens"`
		CacheCreation  json.RawMessage `json:"cache_creation_input_tokens"`
		PromptCacheHit json.RawMessage `json:"prompt_cache_hit_tokens"`
		Details        json.RawMessage `json:"prompt_tokens_details"`
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return err
	}
	*u = Usage{missingPrompt: !validCount(w.Prompt), missingCompletion: !validCount(w.Completion), missingTotal: !validCount(w.Total)}
	if !u.missingPrompt {
		u.Prompt = *w.Prompt
	}
	if !u.missingCompletion {
		u.Completion = *w.Completion
	}
	if !u.missingTotal {
		u.Total = *w.Total
	}
	var details struct {
		Cached json.RawMessage `json:"cached_tokens"`
	}
	_ = json.Unmarshal(w.Details, &details)
	for _, rawCache := range []json.RawMessage{details.Cached, w.PromptCacheHit, w.Cached} {
		var cache *int
		if json.Unmarshal(rawCache, &cache) == nil && !u.missingPrompt && validCount(cache) && *cache <= u.Prompt {
			u.Cached = cache
			break
		}
	}
	var creation *int
	if json.Unmarshal(w.CacheCreation, &creation) == nil && !u.missingPrompt && validCount(creation) && *creation <= u.Prompt {
		if u.Cached == nil || *creation <= u.Prompt-*u.Cached {
			u.CacheCreation = creation
		}
	}
	return nil
}
func (u Usage) MarshalJSON() ([]byte, error) {
	w := usageWire{Cached: u.Cached, CacheCreation: u.CacheCreation}
	if !u.missingPrompt {
		w.Prompt = &u.Prompt
	}
	if !u.missingCompletion {
		w.Completion = &u.Completion
	}
	if !u.missingTotal {
		w.Total = &u.Total
	}
	return json.Marshal(w)
}

// Local measurements, not provider-supplied timing estimates. Output rate
// is computed from reported completion tokens / network request wall time;
// it includes queue/prefill/transport, not pure server decode throughput.
type RequestMetrics struct {
	Context          int    `json:"context,omitempty"`
	Output           int    `json:"output,omitempty"`
	ConfiguredOutput int    `json:"configuredOutput,omitempty"`
	ElapsedMS        int64  `json:"elapsed_ms,omitempty"`
	FirstMS          *int64 `json:"first_ms,omitempty"`
}
