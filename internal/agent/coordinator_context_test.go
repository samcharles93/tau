package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/samcharles93/tau/internal/agent/tools"
	"github.com/samcharles93/tau/internal/chat"
	"github.com/samcharles93/tau/internal/config"
)

func contextPart(t *testing.T, evt chat.ContextUsageEvent, name string) int {
	t.Helper()
	for _, p := range evt.Parts {
		if p.Name == name {
			return p.Tokens
		}
	}
	t.Fatalf("no part named %q in %+v", name, evt.Parts)
	return 0
}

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
	require.Equal(t, 78, contextPart(t, evt, "Tool schemas"))
	require.Equal(t, 204, contextPart(t, evt, "Messages"))
	require.Equal(t, 100, contextPart(t, evt, "System prompt"), "no PromptParts -> whole prompt is one part")
	require.Equal(t, 100+78+204, evt.Total)
	require.Equal(t, 1000, evt.ContextWindow)
	require.False(t, evt.Exact, "no API call yet -> total is the estimate")
}

func TestContextUsageEventUsesPromptParts(t *testing.T) {
	state := &chat.ChatSessionState{
		SessionID:    "s2",
		SystemPrompt: strings.Repeat("a", 4000),
		PromptParts: map[string]int{
			PromptPartSkills:       800,  // 200 tokens
			PromptPartContextFiles: 1600, // 400 tokens
			PromptPartAgent:        1200, // 300 tokens
		},
		Model: chat.ChatModelRef{Config: config.ModelConfig{ContextWindow: 8000}},
	}

	evt := contextUsageEvent(state, time.Now().UTC())
	require.Equal(t, 200, contextPart(t, evt, PromptPartSkills))
	require.Equal(t, 400, contextPart(t, evt, PromptPartContextFiles))
	require.Equal(t, 300, contextPart(t, evt, PromptPartAgent))
	require.NotContains(t, evt.Parts, chat.ContextUsagePart{Name: "System prompt"})
	// Prompt parts are sorted largest first.
	require.Equal(t, PromptPartContextFiles, evt.Parts[2].Name)
	require.Equal(t, PromptPartAgent, evt.Parts[3].Name)
	require.Equal(t, PromptPartSkills, evt.Parts[4].Name)
}

func TestContextUsageEventPrefersProviderTotal(t *testing.T) {
	state := &chat.ChatSessionState{
		SessionID:    "s3",
		SystemPrompt: strings.Repeat("a", 400),
		LastUsage:    chat.ChatUsage{PromptTokens: 500},
		Model:        chat.ChatModelRef{Config: config.ModelConfig{ContextWindow: 1000}},
	}

	evt := contextUsageEvent(state, time.Now().UTC())
	require.Equal(t, 500, evt.Total)
	require.True(t, evt.Exact, "total comes from the last API response")
	require.Equal(t, 100, contextPart(t, evt, "System prompt"), "categories stay estimates")
}

func TestHandleContextUsageEmitsEvent(t *testing.T) {
	c, sub := newSummarizeTestCoordinator(t, &summarizeTestStreamer{}, nil)
	state := addSummarizeTestSession(t, c, "sess-ctx", "hello there")
	state.SystemPrompt = strings.Repeat("s", 800)
	state.PromptParts = map[string]int{PromptPartAgent: 800}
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
	require.Equal(t, 200, contextPart(t, evt, PromptPartAgent))
	require.Equal(t, 4096, evt.ContextWindow)
	require.Greater(t, contextPart(t, evt, "Messages"), 0)
	require.False(t, evt.Exact)
	total := 0
	for _, p := range evt.Parts {
		total += p.Tokens
	}
	require.Equal(t, total, evt.Total)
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

func TestHandleContextUsagePopulatesToolSchemasWhenIdle(t *testing.T) {
	bus := newTestBus(t)
	registry := tools.NewRegistry()
	require.NoError(t, registry.Register(tools.Tool{
		Schema: tools.Schema{
			Name:        "read_file",
			Description: strings.Repeat("d", 400),
			Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
		},
		Execute: func(context.Context, json.RawMessage, tools.UIBridge) (tools.Result, error) {
			return tools.Result{Content: "ok"}, nil
		},
	}))
	require.NoError(t, registry.Register(tools.Tool{
		Schema: tools.Schema{
			Name:        "codemode",
			Description: strings.Repeat("c", 800),
			Parameters:  json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"}}}`),
		},
		Execute: func(context.Context, json.RawMessage, tools.UIBridge) (tools.Result, error) {
			return tools.Result{Content: "ok"}, nil
		},
	}))

	c, err := NewCoordinator(context.Background(), CoordinatorConfig{
		Bus: bus,
		TokenSource: func(context.Context, config.ProviderConfig) (string, error) {
			return "token", nil
		},
		Streamer: &summarizeTestStreamer{},
		Registry: registry,
	})
	require.NoError(t, err)
	t.Cleanup(c.Close)

	sub, err := c.SubscribeEvents()
	require.NoError(t, err)

	state := addSummarizeTestSession(t, c, "sess-idle-tools", "hello")
	state.SystemPrompt = strings.Repeat("s", 400)
	state.Model.Config.ContextWindow = 8192
	// Idle session: state.Tools has never been populated by runTurnIteration.
	require.Empty(t, state.Tools)

	require.NoError(t, c.Send(chat.ContextUsageCommand{
		SessionID:   "sess-idle-tools",
		RequestedAt: time.Now().UTC(),
	}))

	evt := drainUntil[chat.ContextUsageEvent](t, sub, 3*time.Second, func(e chat.ChatEvent) bool {
		ce, ok := e.(chat.ContextUsageEvent)
		return ok && ce.SessionID == "sess-idle-tools"
	})

	wantToolTokens := toolSchemaTokens(c.buildToolDefs())
	require.Greater(t, wantToolTokens, 0)
	require.Equal(t, wantToolTokens, contextPart(t, evt, "Tool schemas"))
	require.GreaterOrEqual(t, evt.Total, wantToolTokens)

	// Narrowing AllowedTools must be reflected in the next /context report too.
	c.SetAllowedTools([]string{"read_file"})
	require.NoError(t, c.Send(chat.ContextUsageCommand{
		SessionID:   "sess-idle-tools",
		RequestedAt: time.Now().UTC(),
	}))
	filteredEvt := drainUntil[chat.ContextUsageEvent](t, sub, 3*time.Second, func(e chat.ChatEvent) bool {
		ce, ok := e.(chat.ContextUsageEvent)
		return ok && ce.SessionID == "sess-idle-tools"
	})
	filteredTokens := contextPart(t, filteredEvt, "Tool schemas")
	require.Greater(t, filteredTokens, 0)
	require.Less(t, filteredTokens, wantToolTokens)
}
