package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/samcharles93/tau/internal/agent/tools"
	"github.com/samcharles93/tau/internal/chat"
	"github.com/samcharles93/tau/internal/config"
)

type compactTestStreamer struct {
	seen []chat.ChatSessionState
}

func (s *compactTestStreamer) StreamChatCompletionFull(
	_ context.Context,
	session chat.ChatSessionState,
	_ string,
	_ map[string]string,
	cb chat.StreamCallbacks,
) (chat.CompletionResult, error) {
	s.seen = append(s.seen, chat.CloneChatSessionState(&session))
	if cb.OnDelta != nil {
		_ = cb.OnDelta("summary of previous work")
	}
	return chat.CompletionResult{FinishReason: "stop"}, nil
}

func TestMaybeAutoCompactReplacesHistoryAndKeepsActivePrompt(t *testing.T) {
	bus := newTestBus(t)
	streamer := &compactTestStreamer{}
	coordinator, err := NewCoordinator(context.Background(), CoordinatorConfig{
		Bus:         bus,
		TokenSource: func(context.Context, config.ProviderConfig) (string, error) { return "", nil },
		Streamer:    streamer,
		Registry:    tools.NewRegistry(),
		AutoCompact: config.AutoCompactConfig{
			Enabled:        true,
			ThresholdRatio: 0.01,
			TargetRatio:    0.01,
		},
	})
	require.NoError(t, err)
	t.Cleanup(coordinator.Close)

	now := time.Now().UTC()
	state, err := chat.NewChatSessionState("session-compact", chat.ChatSessionConfig{
		Provider: config.ProviderConfig{Name: "test", BaseURL: "https://example.test", Auth: config.AuthConfig{Type: config.AuthTypeNone}},
		Model: chat.ChatModelRef{
			ID: "model",
			Config: config.ModelConfig{
				ContextWindow: 200,
			},
		},
		SystemPrompt: "system prompt",
	}, now)
	require.NoError(t, err)
	state.Status = chat.ChatSessionStreaming
	state.ActiveRequestID = "req-1"
	state.Messages = []chat.ChatMessage{
		{ID: chat.NewMessageID(), Role: chat.ChatRoleUser, Content: strings.Repeat("old user ", 20), CreatedAt: now},
		{ID: chat.NewMessageID(), Role: chat.ChatRoleAssistant, Content: strings.Repeat("old assistant ", 20), CreatedAt: now},
		{ID: chat.NewMessageID(), Role: chat.ChatRoleUser, Content: strings.Repeat("more old user ", 20), CreatedAt: now},
		{ID: chat.NewMessageID(), Role: chat.ChatRoleAssistant, Content: strings.Repeat("more old assistant ", 20), CreatedAt: now},
		{ID: chat.NewMessageID(), Role: chat.ChatRoleUser, Content: "current request", CreatedAt: now},
	}
	currentID := state.Messages[len(state.Messages)-1].ID

	coordinator.mu.Lock()
	coordinator.sessions[state.SessionID] = &coordinatorSession{state: state}
	coordinator.mu.Unlock()

	compacted, ok, err := coordinator.maybeAutoCompact(context.Background(), *state, "")
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, compacted.Messages, 2)
	require.Contains(t, compacted.Messages[0].Content, "summary of previous work")
	require.Equal(t, chat.ChatRoleUser, compacted.Messages[0].Role)
	require.Equal(t, "current request", compacted.Messages[1].Content)
	require.Equal(t, currentID, compacted.Messages[1].ID)

	require.Len(t, streamer.seen, 1)
	require.Len(t, streamer.seen[0].Tools, 0)
	require.Empty(t, streamer.seen[0].ActiveRequestID)
	require.Contains(t, streamer.seen[0].SystemPrompt, "You are compacting")
	require.Contains(t, streamer.seen[0].Messages[len(streamer.seen[0].Messages)-1].Content, "Compact the conversation history")
}

// TestAutoCompactUsesCompactModelContextWindow guards tau-6dn: when auto-
// compact is configured with a custom model, the MaxTokens budget must be
// derived from that model's context window (via ModelLookup), not the
// session model's. A fallback to the session window applies when the lookup
// misses.
func TestAutoCompactUsesCompactModelContextWindow(t *testing.T) {
	newState := func(t *testing.T) chat.ChatSessionState {
		now := time.Now().UTC()
		state, err := chat.NewChatSessionState("session-compact-model", chat.ChatSessionConfig{
			Provider: config.ProviderConfig{Name: "test", BaseURL: "https://example.test"},
			Model: chat.ChatModelRef{
				ID:     "big",
				Config: config.ModelConfig{ContextWindow: 200},
			},
			SystemPrompt: "system prompt",
		}, now)
		require.NoError(t, err)
		state.Status = chat.ChatSessionStreaming
		state.ActiveRequestID = "req-1"
		state.Messages = []chat.ChatMessage{
			{ID: chat.NewMessageID(), Role: chat.ChatRoleUser, Content: strings.Repeat("old user ", 20), CreatedAt: now},
			{ID: chat.NewMessageID(), Role: chat.ChatRoleAssistant, Content: strings.Repeat("old assistant ", 20), CreatedAt: now},
			{ID: chat.NewMessageID(), Role: chat.ChatRoleUser, Content: strings.Repeat("more old user ", 20), CreatedAt: now},
			{ID: chat.NewMessageID(), Role: chat.ChatRoleUser, Content: "current request", CreatedAt: now},
		}
		return *state
	}

	newCoordinator := func(t *testing.T, streamer *compactTestStreamer, lookup ModelLookup) *Coordinator {
		bus := newTestBus(t)
		c, err := NewCoordinator(context.Background(), CoordinatorConfig{
			Bus:         bus,
			TokenSource: func(context.Context, config.ProviderConfig) (string, error) { return "", nil },
			Streamer:    streamer,
			Registry:    tools.NewRegistry(),
			ModelLookup: lookup,
			AutoCompact: config.AutoCompactConfig{
				Enabled:        true,
				ThresholdRatio: 0.5,
				TargetRatio:    0.25,
				Model:          "small",
			},
		})
		require.NoError(t, err)
		t.Cleanup(c.Close)
		return c
	}

	t.Run("uses compact model window when lookup resolves", func(t *testing.T) {
		streamer := &compactTestStreamer{}
		c := newCoordinator(t, streamer, func(id string) *chat.ChatModelRef {
			if id == "small" {
				return &chat.ChatModelRef{ID: "small", Config: config.ModelConfig{ContextWindow: 50}}
			}
			return nil
		})
		state := newState(t)
		c.mu.Lock()
		c.sessions[state.SessionID] = &coordinatorSession{state: &state}
		c.mu.Unlock()

		_, ok, err := c.maybeAutoCompact(context.Background(), state, "")
		require.NoError(t, err)
		require.True(t, ok)
		require.Len(t, streamer.seen, 1)
		require.Equal(t, "small", streamer.seen[0].Model.ID)
		require.Equal(t, 12, streamer.seen[0].Parameters.MaxTokens, "budget must come from the compact model's window (50 * 0.25), not the session model's (200 * 0.25 = 50)")
	})

	t.Run("falls back to session model window when lookup misses", func(t *testing.T) {
		streamer := &compactTestStreamer{}
		c := newCoordinator(t, streamer, func(string) *chat.ChatModelRef { return nil })
		state := newState(t)
		c.mu.Lock()
		c.sessions[state.SessionID] = &coordinatorSession{state: &state}
		c.mu.Unlock()

		_, ok, err := c.maybeAutoCompact(context.Background(), state, "")
		require.NoError(t, err)
		require.True(t, ok)
		require.Len(t, streamer.seen, 1)
		require.Equal(t, 50, streamer.seen[0].Parameters.MaxTokens, "fallback must use the session model's window (200 * 0.25)")
	})
}

// TestAutoCompactThreshold pins the reserve-vs-ratio trigger selection. The
// reserve rule leaves room for the largest reply; the ratio is the older
// proportional budget; whichever fires first wins.
func TestAutoCompactThreshold(t *testing.T) {
	base := config.AutoCompactConfig{Enabled: true, ThresholdRatio: 0.75}
	stateFor := func(provider, model string) chat.ChatSessionState {
		return chat.ChatSessionState{
			Provider: config.ProviderConfig{Name: provider},
			Model:    chat.ChatModelRef{ID: model},
		}
	}

	cases := []struct {
		name        string
		cfg         config.AutoCompactConfig
		provider    string
		model       string
		window      int
		wantTokens  int
		wantTrigger string
		wantIgnored int
	}{
		{
			name:        "reserve wins on a small window",
			cfg:         base,
			provider:    "deepseek",
			model:       "flash",
			window:      32000,
			wantTokens:  32000 - config.DefaultAutoCompactReserveTokens,
			wantTrigger: triggerReserve,
		},
		{
			name:        "ratio wins on a large window",
			cfg:         base,
			provider:    "openai",
			model:       "big",
			window:      1000000,
			wantTokens:  750000,
			wantTrigger: triggerRatio,
		},
		{
			name:        "explicit zero reserve falls back to the ratio",
			cfg:         base.WithReserveTokens(0),
			provider:    "deepseek",
			model:       "flash",
			window:      32000,
			wantTokens:  24000,
			wantTrigger: triggerRatio,
		},
		{
			name:        "override applies to its own model only",
			cfg:         withOverrides(base, map[string]int{"openai/big": 400000}),
			provider:    "openai",
			model:       "big",
			window:      1000000,
			wantTokens:  600000,
			wantTrigger: triggerReserve,
		},
		{
			name:        "other models keep the default reserve",
			cfg:         withOverrides(base, map[string]int{"openai/big": 400000}),
			provider:    "openai",
			model:       "small",
			window:      32000,
			wantTokens:  32000 - config.DefaultAutoCompactReserveTokens,
			wantTrigger: triggerReserve,
		},
		{
			name:        "reserve larger than the window is ignored, not obeyed",
			cfg:         base.WithReserveTokens(40000),
			provider:    "deepseek",
			model:       "flash",
			window:      32000,
			wantTokens:  24000,
			wantTrigger: triggerRatio,
			wantIgnored: 40000,
		},
		{
			name:       "unknown window disables compaction",
			cfg:        base,
			provider:   "deepseek",
			model:      "flash",
			window:     0,
			wantTokens: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tokens, trigger, ignored := autoCompactThreshold(tc.cfg, stateFor(tc.provider, tc.model), tc.window)
			require.Equal(t, tc.wantTokens, tokens)
			require.Equal(t, tc.wantTrigger, trigger)
			require.Equal(t, tc.wantIgnored, ignored)
		})
	}
}

// withOverrides copies base with per-model reserves attached.
func withOverrides(base config.AutoCompactConfig, overrides map[string]int) config.AutoCompactConfig {
	base.ModelOverrides = overrides
	return base
}

// TestMaybeAutoCompactReserveTriggerFires proves the reserve rule is what
// starts compaction: the same history is over the reserve threshold
// (contextWindow - reserve) but under the 75% ratio threshold, so it only
// compacts with the reserve trigger enabled.
func TestMaybeAutoCompactReserveTriggerFires(t *testing.T) {
	// 40000-token window: reserve threshold 40000-16384 = 23616, ratio
	// threshold 40000*0.75 = 30000. ~24500 estimated tokens sits between them.
	const window = 40000
	filler := strings.Repeat("x", 24500) // ~6100 tokens per message

	newCoordinator := func(t *testing.T, cfg config.AutoCompactConfig) *Coordinator {
		bus := newTestBus(t)
		coordinator, err := NewCoordinator(context.Background(), CoordinatorConfig{
			Bus:         bus,
			TokenSource: func(context.Context, config.ProviderConfig) (string, error) { return "", nil },
			Streamer:    &compactTestStreamer{},
			Registry:    tools.NewRegistry(),
			AutoCompact: cfg,
		})
		require.NoError(t, err)
		t.Cleanup(coordinator.Close)
		return coordinator
	}

	newState := func(t *testing.T) *chat.ChatSessionState {
		now := time.Now().UTC()
		state, err := chat.NewChatSessionState("session-reserve", chat.ChatSessionConfig{
			Provider: config.ProviderConfig{Name: "test", BaseURL: "https://example.test", Auth: config.AuthConfig{Type: config.AuthTypeNone}},
			Model:    chat.ChatModelRef{ID: "model", Config: config.ModelConfig{ContextWindow: window}},
		}, now)
		require.NoError(t, err)
		state.Status = chat.ChatSessionStreaming
		state.ActiveRequestID = "req-1"
		// autoCompactMinMessages is 4, so the history has to be at least that.
		state.Messages = []chat.ChatMessage{
			{ID: chat.NewMessageID(), Role: chat.ChatRoleUser, Content: filler, CreatedAt: now},
			{ID: chat.NewMessageID(), Role: chat.ChatRoleAssistant, Content: filler, CreatedAt: now},
			{ID: chat.NewMessageID(), Role: chat.ChatRoleUser, Content: filler, CreatedAt: now},
			{ID: chat.NewMessageID(), Role: chat.ChatRoleAssistant, Content: filler, CreatedAt: now},
			{ID: chat.NewMessageID(), Role: chat.ChatRoleUser, Content: "current request", CreatedAt: now},
		}
		return state
	}

	base := config.AutoCompactConfig{Enabled: true, ThresholdRatio: 0.75, TargetRatio: 0.1}

	t.Run("reserve trigger compacts between the two thresholds", func(t *testing.T) {
		c := newCoordinator(t, base)
		state := newState(t)
		c.mu.Lock()
		c.sessions[state.SessionID] = &coordinatorSession{state: state}
		c.mu.Unlock()

		_, ok, err := c.maybeAutoCompact(context.Background(), *state, "")
		require.NoError(t, err)
		require.True(t, ok, "history over contextWindow-reserve must compact even though it is under the ratio threshold")
	})

	t.Run("ratio only leaves the same history alone", func(t *testing.T) {
		c := newCoordinator(t, base.WithReserveTokens(0))
		state := newState(t)
		c.mu.Lock()
		c.sessions[state.SessionID] = &coordinatorSession{state: state}
		c.mu.Unlock()

		_, ok, err := c.maybeAutoCompact(context.Background(), *state, "")
		require.NoError(t, err)
		require.False(t, ok, "with the reserve disabled the 75%% ratio threshold is not reached, so nothing compacts")
	})

	t.Run("SetAutoCompactEnabled toggles compaction live and safely", func(t *testing.T) {
		c := newCoordinator(t, config.AutoCompactConfig{Enabled: false, ThresholdRatio: 0.75, TargetRatio: 0.1})
		state := newState(t)
		c.mu.Lock()
		c.sessions[state.SessionID] = &coordinatorSession{state: state}
		c.mu.Unlock()

		require.False(t, c.AutoCompactEnabled())
		_, ok, err := c.maybeAutoCompact(t.Context(), *state, "")
		require.NoError(t, err)
		require.False(t, ok, "compaction must not run while disabled")

		// Toggle concurrently while reading to verify mutex synchronization under -race.
		done := make(chan struct{})
		go func() {
			defer close(done)
			for i := range 20 {
				c.SetAutoCompactEnabled(i%2 == 0)
			}
		}()
		for range 20 {
			_ = c.AutoCompactEnabled()
		}
		<-done

		c.SetAutoCompactEnabled(true)
		require.True(t, c.AutoCompactEnabled())
		_, ok, err = c.maybeAutoCompact(t.Context(), *state, "")
		require.NoError(t, err)
		require.True(t, ok, "compaction must run once enabled live")

		c.SetAutoCompactEnabled(false)
		require.False(t, c.AutoCompactEnabled())
	})
}
