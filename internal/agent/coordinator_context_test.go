package agent

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/samcharles93/tau/internal/chat"
	"github.com/samcharles93/tau/internal/config"
)

func TestContextUsageEventEstimates(t *testing.T) {
	state := &chat.ChatSessionState{
		SessionID:    "s1",
		SystemPrompt: strings.Repeat("a", 400), // 100 tokens
		Tools: []chat.ChatToolDef{{
			Function: chat.ChatToolDefFunction{
				Name:        "read_file",
				Description: strings.Repeat("d", 300),
				Parameters:  []byte("{}"),
			},
		}}, // (9 + 300 + 2) chars = 311 -> 78 tokens
		Messages: []chat.ChatMessage{
			{Role: chat.ChatRoleUser, Content: strings.Repeat("m", 800)}, // 200 + 4 per message = 204
		},
		Model: chat.ChatModelRef{Config: config.ModelConfig{ContextWindow: 1000}},
	}

	evt := contextUsageEvent(state, time.Now().UTC())
	require.Equal(t, "s1", evt.SessionID)
	require.Equal(t, 100, evt.SystemPrompt)
	require.Equal(t, 78, evt.Tools)
	require.Equal(t, 204, evt.Messages)
	require.Equal(t, 100+78+204, evt.Total)
	require.Equal(t, 1000, evt.ContextWindow)
	require.False(t, evt.Exact, "no API call yet -> total is the estimate")
}

func TestContextUsageEventPrefersProviderTotal(t *testing.T) {
	state := &chat.ChatSessionState{
		SessionID:    "s2",
		SystemPrompt: strings.Repeat("a", 400),
		LastUsage:    chat.ChatUsage{PromptTokens: 500},
		Model:        chat.ChatModelRef{Config: config.ModelConfig{ContextWindow: 1000}},
	}

	evt := contextUsageEvent(state, time.Now().UTC())
	require.Equal(t, 500, evt.Total)
	require.True(t, evt.Exact, "total comes from the last API response")
	require.Equal(t, 100, evt.SystemPrompt, "categories stay estimates")
}

func TestHandleContextUsageEmitsEvent(t *testing.T) {
	c, sub := newSummarizeTestCoordinator(t, &summarizeTestStreamer{}, nil)
	state := addSummarizeTestSession(t, c, "sess-ctx", "hello there")
	state.SystemPrompt = strings.Repeat("s", 800)
	state.Model.Config.ContextWindow = 4096

	require.NoError(t, c.Send(chat.ContextUsageCommand{
		SessionID:   "sess-ctx",
		RequestedAt: time.Now().UTC(),
	}))

	evt := drainUntil[chat.ContextUsageEvent](t, sub, 3*time.Second, func(e chat.ChatEvent) bool {
		_, ok := e.(chat.ContextUsageEvent)
		return ok
	})
	require.Equal(t, "sess-ctx", evt.SessionID)
	require.Equal(t, 200, evt.SystemPrompt)
	require.Equal(t, 4096, evt.ContextWindow)
	require.Greater(t, evt.Messages, 0)
	require.False(t, evt.Exact)
	require.Equal(t, evt.SystemPrompt+evt.Tools+evt.Messages, evt.Total)
}

func TestHandleContextUsageUnknownSession(t *testing.T) {
	c, sub := newSummarizeTestCoordinator(t, &summarizeTestStreamer{}, nil)

	require.NoError(t, c.Send(chat.ContextUsageCommand{
		SessionID:   "nope",
		RequestedAt: time.Now().UTC(),
	}))

	evt := drainUntil[chat.ChatRuntimeErrorEvent](t, sub, 3*time.Second, func(e chat.ChatEvent) bool {
		_, ok := e.(chat.ChatRuntimeErrorEvent)
		return ok
	})
	require.Equal(t, "nope", evt.SessionID)
	require.Equal(t, "session not found", evt.Message)
	require.False(t, evt.Fatal)
}
