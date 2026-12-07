package agent

import (
	"context"
	"time"

	"github.com/samcharles93/tau/internal/chat"
)

// handleContextUsage answers ContextUsageCommand (/context) with a
// context-window attribution for the session: how many tokens the system
// prompt, tool schemas, and conversation messages each contribute, the total
// prompt size, and the model's context window. The per-category counts are
// estimates; the total is anchored to the provider-reported prompt tokens of
// the last LLM call when one has run.
func (c *Coordinator) handleContextUsage(_ context.Context, cmd chat.ContextUsageCommand) {
	now := normalizedTime(cmd.RequestedAt)

	c.mu.Lock()
	session, ok := c.sessions[cmd.SessionID]
	if !ok {
		c.mu.Unlock()
		c.emit(chat.ChatRuntimeErrorEvent{
			SessionID:  cmd.SessionID,
			Message:    "session not found",
			Fatal:      false,
			OccurredAt: now,
		})
		return
	}
	state := chat.CloneChatSessionState(session.state)
	c.mu.Unlock()

	c.emit(contextUsageEvent(&state, now))
}

// contextUsageEvent builds the ContextUsageEvent for a session state. The
// category estimates reuse the same chars/4 heuristic as auto-compact
// (estimateStaticTokens/estimateMessagesTokens) so the numbers agree with
// the compaction logic; Total prefers the exact prompt tokens reported by
// the provider for the last LLM call.
func contextUsageEvent(state *chat.ChatSessionState, now time.Time) chat.ContextUsageEvent {
	systemPrompt := charsToTokens(len(state.SystemPrompt))
	toolsTokens := 0
	for _, tool := range state.Tools {
		chars := len(tool.Function.Name) + len(tool.Function.Description) + len(tool.Function.Parameters)
		toolsTokens += charsToTokens(chars)
	}
	messages := estimateMessagesTokens(state.Messages)

	total := systemPrompt + toolsTokens + messages
	exact := false
	if state.LastUsage.PromptTokens > 0 {
		total = state.LastUsage.PromptTokens
		exact = true
	}
	return chat.ContextUsageEvent{
		SessionID:     state.SessionID,
		SystemPrompt:  systemPrompt,
		Tools:         toolsTokens,
		Messages:      messages,
		Total:         total,
		ContextWindow: state.Model.Config.ContextWindow,
		Exact:         exact,
		OccurredAt:    now,
	}
}
