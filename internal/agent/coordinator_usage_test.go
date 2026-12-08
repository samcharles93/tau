package agent

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/samcharles93/tau/internal/agent/tools"
	"github.com/samcharles93/tau/internal/chat"
	"github.com/samcharles93/tau/internal/config"
	"github.com/samcharles93/tau/internal/metrics"
)

type scriptedStep struct {
	delta  string
	result chat.CompletionResult
	err    error
}

type scriptedUsageStreamer struct {
	mu    sync.Mutex
	steps []scriptedStep
	idx   int
}

func (s *scriptedUsageStreamer) StreamChatCompletionFull(
	_ context.Context,
	_ chat.ChatSessionState,
	_ string,
	_ map[string]string,
	cb chat.StreamCallbacks,
) (chat.CompletionResult, error) {
	s.mu.Lock()
	if s.idx >= len(s.steps) {
		s.mu.Unlock()
		return chat.CompletionResult{}, errors.New("unexpected extra LLM call")
	}
	step := s.steps[s.idx]
	s.idx++
	s.mu.Unlock()

	if step.err != nil {
		return chat.CompletionResult{}, step.err
	}
	if step.delta != "" && cb.OnDelta != nil {
		if err := cb.OnDelta(step.delta); err != nil {
			return chat.CompletionResult{}, err
		}
	}
	return step.result, nil
}

func TestCoordinator_UsageTrackerAndStoreMatchAcrossMultiTurnAndToolIterations(t *testing.T) {
	bus := newTestBus(t)
	tracker := metrics.NewUsageTracker(bus.Client("usage-test"))
	t.Cleanup(tracker.Close)

	mgr, rawStore := newTestSessionManagerAndStore(t)

	registry := tools.NewRegistry()
	require.NoError(t, registry.Register(tools.Tool{
		Schema: tools.Schema{
			Name:       "echo_tool",
			Parameters: json.RawMessage(`{"type":"object"}`),
		},
		Execute: func(context.Context, json.RawMessage, tools.UIBridge) (tools.Result, error) {
			return tools.Result{Content: "tool output"}, nil
		},
	}))

	// Pricing matching mistral / zai-glm-5-4 ($1.40/M in, $4.40/M out, $0.14/M cache read).
	costCfg := config.CostConfig{
		Input:     1.4,
		Output:    4.4,
		CacheRead: 0.14,
	}

	call1 := chat.ChatUsage{PromptTokens: 33730, CompletionTokens: 16, TotalTokens: 33746}
	call2 := chat.ChatUsage{PromptTokens: 33753, CachedTokens: 33700, CompletionTokens: 102, TotalTokens: 33855}
	call3a := chat.ChatUsage{PromptTokens: 33850, CachedTokens: 33750, CompletionTokens: 90, TotalTokens: 33940}
	call3b := chat.ChatUsage{PromptTokens: 33917, CachedTokens: 33792, CompletionTokens: 55, TotalTokens: 33972}

	streamer := &scriptedUsageStreamer{
		steps: []scriptedStep{
			{
				delta:  "reply 1",
				result: chat.CompletionResult{FinishReason: "stop", Usage: call1},
			},
			{
				delta:  "reply 2",
				result: chat.CompletionResult{FinishReason: "stop", Usage: call2},
			},
			{
				result: chat.CompletionResult{
					FinishReason: "tool_calls",
					Usage:        call3a,
					ToolCalls: []chat.ChatToolCall{{
						ID:       "call-1",
						Type:     "function",
						Function: chat.ChatFunctionCall{Name: "echo_tool", Arguments: `{}`},
					}},
				},
			},
			{
				delta:  "reply 3 after tool",
				result: chat.CompletionResult{FinishReason: "stop", Usage: call3b},
			},
		},
	}

	c, err := NewCoordinator(context.Background(), CoordinatorConfig{
		Bus: bus,
		TokenSource: func(context.Context, config.ProviderConfig) (string, error) {
			return "token", nil
		},
		Streamer:       streamer,
		Registry:       registry,
		SessionManager: mgr,
	})
	require.NoError(t, err)

	sub, err := c.SubscribeEvents()
	require.NoError(t, err)
	defer sub.Close()

	const sessionID = "sess-3-turns-4-calls"
	require.NoError(t, c.Send(chat.StartChatSessionCommand{
		SessionID: sessionID,
		Config: chat.ChatSessionConfig{
			Provider: config.ProviderConfig{Name: "mistral", BaseURL: "https://api.mistral.ai/v1"},
			Model: chat.ChatModelRef{
				ID:     "zai-glm-5-4",
				URL:    "https://api.mistral.ai/v1",
				Config: config.ModelConfig{ID: "zai-glm-5-4", Cost: costCfg},
			},
		},
	}))
	drainUntil[chat.ChatSessionSnapshotEvent](t, sub, 2*time.Second, func(e chat.ChatEvent) bool {
		snap, ok := e.(chat.ChatSessionSnapshotEvent)
		return ok && snap.State.SessionID == sessionID
	})

	var lastCompleted chat.ChatResponseCompletedEvent
	for i, reqID := range []string{"req-1", "req-2", "req-3"} {
		require.NoError(t, c.Send(chat.SubmitChatPromptCommand{
			SessionID:   sessionID,
			RequestID:   reqID,
			Prompt:      "turn prompt",
			SubmittedAt: time.Now().UTC(),
		}))
		lastCompleted = drainUntil[chat.ChatResponseCompletedEvent](t, sub, 3*time.Second, func(e chat.ChatEvent) bool {
			ce, ok := e.(chat.ChatResponseCompletedEvent)
			return ok && ce.RequestID == reqID
		})
		if i == 2 {
			// Turn 3 spanned 2 LLM calls: verify per-turn cumulative usage and cache-aware cost.
			wantTurn3Usage := chat.AddUsage(call3a, call3b)
			wantTurn3Cost := chat.CalculateCost(costCfg, call3a) + chat.CalculateCost(costCfg, call3b)
			assert.Equal(t, 2, lastCompleted.TurnIterations)
			assert.Equal(t, wantTurn3Usage, lastCompleted.CumulativeUsage)
			assert.InDelta(t, wantTurn3Cost, lastCompleted.CumulativeCost, 1e-12)
		}
	}

	wantPrompt := call1.PromptTokens + call2.PromptTokens + call3a.PromptTokens + call3b.PromptTokens
	wantCompletion := call1.CompletionTokens + call2.CompletionTokens + call3a.CompletionTokens + call3b.CompletionTokens
	wantCached := call1.CachedTokens + call2.CachedTokens + call3a.CachedTokens + call3b.CachedTokens
	wantTotal := call1.TotalTokens + call2.TotalTokens + call3a.TotalTokens + call3b.TotalTokens
	wantCost := chat.CalculateCost(costCfg, call1) +
		chat.CalculateCost(costCfg, call2) +
		chat.CalculateCost(costCfg, call3a) +
		chat.CalculateCost(costCfg, call3b)

	// Wait for the async UsageTracker bus subscriber to observe all 4 llm.response events.
	require.Eventually(t, func() bool {
		s := tracker.Snapshot(sessionID)
		return s != nil && s.TurnCount == 4 && s.ToolCalls == 1 && s.Cost >= wantCost-1e-12
	}, 2*time.Second, time.Millisecond)

	live := tracker.Snapshot(sessionID)
	require.NotNil(t, live)

	// Close persists the session to SQLite.
	c.Close()

	persisted, err := rawStore.Summary(context.Background(), sessionID)
	require.NoError(t, err)

	// Live UsageTracker (status bar) and persisted SQLiteStore (exit summary) must match identically.
	assert.Equal(t, wantPrompt, live.PromptTokens)
	assert.Equal(t, wantCompletion, live.CompletionTokens)
	assert.Equal(t, wantCached, live.CachedTokens)
	assert.Equal(t, wantTotal, live.TotalTokens)
	assert.Equal(t, call3b.PromptTokens, live.LastPromptTokens, "LastPromptTokens must stay single-call for ctx%%")
	assert.InDelta(t, wantCost, live.Cost, 1e-12)
	assert.Equal(t, 1, live.ToolCalls)
	assert.Equal(t, 0, live.ToolErrors)

	assert.Equal(t, live.PromptTokens, persisted.InputTokens)
	assert.Equal(t, live.CompletionTokens, persisted.OutputTokens)
	assert.Equal(t, live.TotalTokens, persisted.TotalTokens)
	assert.InDelta(t, live.Cost, persisted.Cost, 1e-12)
	assert.Equal(t, live.ToolCalls, persisted.ToolCalls)
	assert.Equal(t, live.ToolErrors, persisted.ToolErrors)
}

func TestCoordinator_FailedTurnPreservesPriorUsageOnPersist(t *testing.T) {
	bus := newTestBus(t)
	mgr, rawStore := newTestSessionManagerAndStore(t)

	costCfg := config.CostConfig{Input: 1.4, Output: 4.4, CacheRead: 0.14}
	call1 := chat.ChatUsage{PromptTokens: 10000, CachedTokens: 8000, CompletionTokens: 100, TotalTokens: 10100}

	streamer := &scriptedUsageStreamer{
		steps: []scriptedStep{
			{delta: "ok", result: chat.CompletionResult{FinishReason: "stop", Usage: call1}},
			{err: errors.New("upstream 500")},
		},
	}

	c, err := NewCoordinator(context.Background(), CoordinatorConfig{
		Bus: bus,
		TokenSource: func(context.Context, config.ProviderConfig) (string, error) {
			return "token", nil
		},
		Streamer:       streamer,
		Registry:       tools.NewRegistry(),
		SessionManager: mgr,
	})
	require.NoError(t, err)

	sub, err := c.SubscribeEvents()
	require.NoError(t, err)
	defer sub.Close()

	const sessionID = "sess-fail-after-ok"
	require.NoError(t, c.Send(chat.StartChatSessionCommand{
		SessionID: sessionID,
		Config: chat.ChatSessionConfig{
			Provider: config.ProviderConfig{Name: "mistral", BaseURL: "https://api.mistral.ai/v1"},
			Model: chat.ChatModelRef{
				ID:     "zai-glm-5-4",
				URL:    "https://api.mistral.ai/v1",
				Config: config.ModelConfig{ID: "zai-glm-5-4", Cost: costCfg},
			},
		},
	}))
	drainUntil[chat.ChatSessionSnapshotEvent](t, sub, 2*time.Second, func(e chat.ChatEvent) bool {
		snap, ok := e.(chat.ChatSessionSnapshotEvent)
		return ok && snap.State.SessionID == sessionID
	})

	require.NoError(t, c.Send(chat.SubmitChatPromptCommand{
		SessionID: sessionID, RequestID: "req-1", Prompt: "turn 1", SubmittedAt: time.Now().UTC(),
	}))
	drainUntil[chat.ChatResponseCompletedEvent](t, sub, 2*time.Second, func(e chat.ChatEvent) bool {
		ce, ok := e.(chat.ChatResponseCompletedEvent)
		return ok && ce.RequestID == "req-1"
	})

	// Turn 2 fails, which zeroes LastUsage on state - TotalUsage/TotalCost must survive.
	require.NoError(t, c.Send(chat.SubmitChatPromptCommand{
		SessionID: sessionID, RequestID: "req-2", Prompt: "turn 2", SubmittedAt: time.Now().UTC(),
	}))
	drainUntil[chat.ChatRuntimeErrorEvent](t, sub, 2*time.Second, func(e chat.ChatEvent) bool {
		re, ok := e.(chat.ChatRuntimeErrorEvent)
		return ok && re.RequestID == "req-2"
	})

	c.Close()

	persisted, err := rawStore.Summary(context.Background(), sessionID)
	require.NoError(t, err)
	assert.Equal(t, call1.PromptTokens, persisted.InputTokens)
	assert.Equal(t, call1.CompletionTokens, persisted.OutputTokens)
	assert.Equal(t, call1.TotalTokens, persisted.TotalTokens)
	assert.InDelta(t, chat.CalculateCost(costCfg, call1), persisted.Cost, 1e-12)
}

func TestCoordinator_ResumedSessionAccumulatesUsage(t *testing.T) {
	mgr, rawStore := newTestSessionManagerAndStore(t)
	costCfg := config.CostConfig{Input: 1.4, Output: 4.4, CacheRead: 0.14}
	call1 := chat.ChatUsage{PromptTokens: 20000, CachedTokens: 10000, CompletionTokens: 50, TotalTokens: 20050}
	call2 := chat.ChatUsage{PromptTokens: 25000, CachedTokens: 20000, CompletionTokens: 75, TotalTokens: 25075}

	const sessionID = "sess-resume-accum"
	sessionCfg := chat.ChatSessionConfig{
		Provider: config.ProviderConfig{Name: "mistral", BaseURL: "https://api.mistral.ai/v1"},
		Model: chat.ChatModelRef{
			ID:     "zai-glm-5-4",
			URL:    "https://api.mistral.ai/v1",
			Config: config.ModelConfig{ID: "zai-glm-5-4", Cost: costCfg},
		},
	}

	// Run 1: Turn 1 + persist.
	bus1 := newTestBus(t)
	c1, err := NewCoordinator(context.Background(), CoordinatorConfig{
		Bus:            bus1,
		TokenSource:    func(context.Context, config.ProviderConfig) (string, error) { return "token", nil },
		Streamer:       &scriptedUsageStreamer{steps: []scriptedStep{{delta: "first", result: chat.CompletionResult{FinishReason: "stop", Usage: call1}}}},
		Registry:       tools.NewRegistry(),
		SessionManager: mgr,
	})
	require.NoError(t, err)
	sub1, err := c1.SubscribeEvents()
	require.NoError(t, err)
	require.NoError(t, c1.Send(chat.StartChatSessionCommand{SessionID: sessionID, Config: sessionCfg}))
	drainUntil[chat.ChatSessionSnapshotEvent](t, sub1, 2*time.Second, func(e chat.ChatEvent) bool {
		snap, ok := e.(chat.ChatSessionSnapshotEvent)
		return ok && snap.State.SessionID == sessionID
	})
	require.NoError(t, c1.Send(chat.SubmitChatPromptCommand{SessionID: sessionID, RequestID: "r1", Prompt: "p1", SubmittedAt: time.Now().UTC()}))
	drainUntil[chat.ChatResponseCompletedEvent](t, sub1, 2*time.Second, func(e chat.ChatEvent) bool {
		ce, ok := e.(chat.ChatResponseCompletedEvent)
		return ok && ce.RequestID == "r1"
	})
	sub1.Close()
	c1.Close()

	// Run 2: Start template session, load saved session (same flow as --resume), run Turn 2, persist.
	bus2 := newTestBus(t)
	c2, err := NewCoordinator(context.Background(), CoordinatorConfig{
		Bus:            bus2,
		TokenSource:    func(context.Context, config.ProviderConfig) (string, error) { return "token", nil },
		Streamer:       &scriptedUsageStreamer{steps: []scriptedStep{{delta: "second", result: chat.CompletionResult{FinishReason: "stop", Usage: call2}}}},
		Registry:       tools.NewRegistry(),
		SessionManager: mgr,
	})
	require.NoError(t, err)
	sub2, err := c2.SubscribeEvents()
	require.NoError(t, err)
	require.NoError(t, c2.Send(chat.StartChatSessionCommand{SessionID: sessionID, Config: sessionCfg}))
	drainUntil[chat.ChatSessionSnapshotEvent](t, sub2, 2*time.Second, func(e chat.ChatEvent) bool {
		snap, ok := e.(chat.ChatSessionSnapshotEvent)
		return ok && snap.State.SessionID == sessionID
	})
	require.NoError(t, c2.Send(chat.LoadSessionCommand{SessionID: sessionID, RuntimeSessionID: sessionID}))
	drainUntil[chat.SessionLoadedEvent](t, sub2, 2*time.Second, func(e chat.ChatEvent) bool {
		le, ok := e.(chat.SessionLoadedEvent)
		return ok && le.State.SessionID == sessionID
	})
	require.NoError(t, c2.Send(chat.SubmitChatPromptCommand{SessionID: sessionID, RequestID: "r2", Prompt: "p2", SubmittedAt: time.Now().UTC()}))
	drainUntil[chat.ChatResponseCompletedEvent](t, sub2, 2*time.Second, func(e chat.ChatEvent) bool {
		ce, ok := e.(chat.ChatResponseCompletedEvent)
		return ok && ce.RequestID == "r2"
	})
	sub2.Close()
	c2.Close()

	persisted, err := rawStore.Summary(context.Background(), sessionID)
	require.NoError(t, err)
	assert.Equal(t, call1.PromptTokens+call2.PromptTokens, persisted.InputTokens)
	assert.Equal(t, call1.CompletionTokens+call2.CompletionTokens, persisted.OutputTokens)
	assert.Equal(t, call1.TotalTokens+call2.TotalTokens, persisted.TotalTokens)
	wantCost := chat.CalculateCost(costCfg, call1) + chat.CalculateCost(costCfg, call2)
	assert.InDelta(t, wantCost, persisted.Cost, 1e-12)
}
