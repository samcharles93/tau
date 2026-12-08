package agent

import (
	"context"
	"slices"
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

	// state.Tools is only populated on the local copy inside runTurnIteration,
	// so idle sessions carry an empty slice; build the active tool definitions
	// on demand so /context includes tool schema token overhead.
	if len(state.Tools) == 0 && c.registry != nil {
		state.Tools = c.buildToolDefs()
	}

	c.emit(contextUsageEvent(&state, now))
}

// contextUsageEvent builds the ContextUsageEvent for a session state. The
// category estimates reuse the same chars/4 heuristic as auto-compact
// (estimateStaticTokens/estimateMessagesTokens) so the numbers agree with
// the compaction logic; Total prefers the exact prompt tokens reported by
// the provider for the last LLM call. When the session tracks the system
// prompt's components (PromptParts), they are attributed individually;
// otherwise the whole prompt is reported as one "system prompt" part.
func contextUsageEvent(state *chat.ChatSessionState, now time.Time) chat.ContextUsageEvent {
	parts := []chat.ContextUsagePart{
		{Name: "Messages", Tokens: estimateMessagesTokens(state.Messages)},
		{Name: "Tool schemas", Tokens: toolSchemaTokens(state.Tools)},
	}
	if len(state.PromptParts) > 0 {
		// Prompt components, largest first, so the dominant cost is visible.
		names := make([]string, 0, len(state.PromptParts))
		for name := range state.PromptParts {
			names = append(names, name)
		}
		slices.SortFunc(names, func(a, b string) int {
			return charsToTokens(state.PromptParts[b]) - charsToTokens(state.PromptParts[a])
		})
		for _, name := range names {
			parts = append(parts, chat.ContextUsagePart{Name: name, Tokens: charsToTokens(state.PromptParts[name])})
		}
	} else {
		parts = append(parts, chat.ContextUsagePart{Name: "System prompt", Tokens: charsToTokens(len(state.SystemPrompt))})
	}

	total := 0
	for _, p := range parts {
		total += p.Tokens
	}
	exact := false
	if state.LastUsage.PromptTokens > 0 {
		total = state.LastUsage.PromptTokens
		exact = true
	}
	return chat.ContextUsageEvent{
		SessionID:     state.SessionID,
		Parts:         parts,
		Total:         total,
		ContextWindow: state.Model.Config.ContextWindow,
		Exact:         exact,
		OccurredAt:    now,
	}
}

// toolSchemaTokens estimates the token cost of the tool definitions sent
// with each API request (name + description + JSON schema per tool).
func toolSchemaTokens(toolDefs []chat.ChatToolDef) int {
	tokens := 0
	for _, tool := range toolDefs {
		chars := len(tool.Function.Name) + len(tool.Function.Description) + len(tool.Function.Parameters)
		tokens += charsToTokens(chars)
	}
	return tokens
}
