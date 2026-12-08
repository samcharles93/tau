// Package chat provides the domain types for Tau's chat system, including
// the MetricEvent type used for observability across the event bus.
package chat

import (
	"time"

	"github.com/samcharles93/tau/internal/config"
)

// MetricCategory groups metrics by subsystem for subscriber filtering.
type MetricCategory string

const (
	MetricCategoryLLM       MetricCategory = "llm"       // token counts, cost, latency
	MetricCategoryTool      MetricCategory = "tool"      // tool invocations, durations, errors
	MetricCategorySkill     MetricCategory = "skill"     // skill activations
	MetricCategoryExtension MetricCategory = "extension" // extension commands
	MetricCategorySession   MetricCategory = "session"   // session lifecycle
)

// MetricEvent is published on the event bus by the coordinator. A single type
// with a Category discriminator keeps the bus API simple: one Publisher, any
// number of Subscribers, each filtering by category.
//
// MetricEvent is NOT a ChatEvent - it routes on its own bus topic, separate
// from ChatSessionSnapshotEvent and friends.
type MetricEvent struct {
	Category  MetricCategory    `json:"category"`
	Name      string            `json:"name"`   // e.g. "tool.read.duration", "llm.response"
	Value     float64           `json:"value"`  // numeric value (tokens, ms, count, usd)
	Unit      string            `json:"unit"`   // "tokens", "ms", "count", "usd"
	Labels    map[string]string `json:"labels"` // provider, model, tool, status, error_kind
	SessionID string            `json:"session_id"`
	RequestID string            `json:"request_id,omitempty"`
	CallID    string            `json:"call_id,omitempty"`
	Timestamp time.Time         `json:"timestamp"`
}

// CostPerMillionTokens is the standard pricing unit for LLM APIs.
const CostPerMillionTokens = 1_000_000

// AddUsage returns the component-wise sum of two ChatUsage values.
func AddUsage(a, b ChatUsage) ChatUsage {
	return ChatUsage{
		PromptTokens:        a.PromptTokens + b.PromptTokens,
		CompletionTokens:    a.CompletionTokens + b.CompletionTokens,
		OutputTokens:        a.OutputTokens + b.OutputTokens,
		TotalTokens:         a.TotalTokens + b.TotalTokens,
		CachedTokens:        a.CachedTokens + b.CachedTokens,
		CacheCreationTokens: a.CacheCreationTokens + b.CacheCreationTokens,
	}
}

// CalculateCost estimates the USD cost of a completion from model pricing and
// usage data. Returns 0 when pricing is not configured.
//
// usage.PromptTokens is the total prompt token count and already includes
// CachedTokens and CacheCreationTokens as subsets (see ai-sdk's usageFromWire
// for why this holds across providers): the uncached portion is priced at
// costCfg.Input, cache reads at costCfg.CacheRead, cache writes at
// costCfg.CacheWrite, and completion tokens at costCfg.Output. Uncached prompt
// tokens are clamped at zero so anomalous provider reports never produce
// negative costs.
func CalculateCost(costCfg config.CostConfig, usage ChatUsage) float64 {
	if costCfg.Input == 0 && costCfg.Output == 0 && costCfg.CacheRead == 0 && costCfg.CacheWrite == 0 {
		return 0
	}
	uncachedPrompt := max(0, usage.PromptTokens-usage.CachedTokens-usage.CacheCreationTokens)
	inputCost := float64(uncachedPrompt) * costCfg.Input / CostPerMillionTokens
	cacheReadCost := float64(usage.CachedTokens) * costCfg.CacheRead / CostPerMillionTokens
	cacheWriteCost := float64(usage.CacheCreationTokens) * costCfg.CacheWrite / CostPerMillionTokens
	outputCost := float64(usage.CompletionTokens) * costCfg.Output / CostPerMillionTokens
	return inputCost + cacheReadCost + cacheWriteCost + outputCost
}
