package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	agentspec "github.com/samcharles93/tau/internal/agent/spec"
	"github.com/samcharles93/tau/internal/chat"
	tauconfig "github.com/samcharles93/tau/internal/config"
)

const (
	defaultAutoCompactThresholdRatio = 0.75
	defaultAutoCompactTargetRatio    = 0.35
	autoCompactMinMessages           = 4
	estimatedCharsPerToken           = 4
)

// autoCompactTrigger names the rule that decided to compact. It rides the
// session.auto_compacted metric label and the log line so an operator can tell
// which budget was actually hit.
const (
	triggerReserve = "reserve"
	triggerRatio   = "ratio"
)

// autoCompactThreshold picks the token count at which compaction starts, and
// which rule produced it. The reserve rule leaves a fixed number of tokens for
// the reply (contextWindow - reserve), which is the only way to say "room for
// the largest answer this model produces"; the ratio rule is the older
// proportional budget. Whichever triggers first wins, so a configured ratio
// keeps compacting when it is the more eager of the two.
//
// A reserve at or above the window leaves no usable threshold at all (it would
// compact on every turn). Rather than do that, it is ignored and the ratio
// takes over; ignoredReserve reports that reserve value so the caller can say
// so out loud. A threshold of 0 means neither rule applies and no compaction
// can happen.
func autoCompactThreshold(cfg tauconfig.AutoCompactConfig, state chat.ChatSessionState, contextWindow int) (threshold int, trigger string, ignoredReserve int) {
	if contextWindow <= 0 {
		return 0, "", 0
	}
	threshold = int(float64(contextWindow) * cfg.ThresholdRatio)
	trigger = triggerRatio

	reserve, reserveOK := cfg.EffectiveReserve(state.Provider.Name, state.Model.ID)
	if !reserveOK {
		return threshold, trigger, 0
	}
	reserveThreshold := contextWindow - reserve
	if reserveThreshold <= 0 {
		return threshold, trigger, reserve
	}
	if threshold <= 0 || reserveThreshold <= threshold {
		return reserveThreshold, triggerReserve, 0
	}
	return threshold, trigger, 0
}

func normalizeAutoCompactConfig(cfg tauconfig.AutoCompactConfig) tauconfig.AutoCompactConfig {
	if cfg.ThresholdRatio <= 0 || cfg.ThresholdRatio >= 1 {
		cfg.ThresholdRatio = defaultAutoCompactThresholdRatio
	}
	if cfg.TargetRatio <= 0 || cfg.TargetRatio >= cfg.ThresholdRatio {
		cfg.TargetRatio = defaultAutoCompactTargetRatio
	}
	return cfg
}

func (c *Coordinator) maybeAutoCompact(ctx context.Context, state chat.ChatSessionState, bearerToken string) (chat.ChatSessionState, bool, error) {
	c.mu.Lock()
	rawAutoCompact := c.autoCompact
	c.mu.Unlock()

	cfg := normalizeAutoCompactConfig(rawAutoCompact)
	if !cfg.Enabled {
		return state, false, nil
	}
	if len(state.Messages) < autoCompactMinMessages {
		return state, false, nil
	}
	contextWindow := state.Model.Config.ContextWindow
	if contextWindow <= 0 {
		return state, false, nil
	}
	staticTokens := estimateStaticTokens(state)
	estimatedTokens, thresholdTokens, trigger, over := c.autoCompactOverBudget(cfg, state, contextWindow, staticTokens)
	if !over {
		return state, false, nil
	}

	// Compaction only shrinks conversation history - it cannot touch the
	// system prompt or tool schemas. If that static overhead alone already
	// meets or exceeds the target budget, compacting history can never
	// bring the request back under budget: skip it (warning once per
	// session) instead of silently burning an LLM call to "summarize" a
	// handful of messages that were never the actual problem, which would
	// otherwise re-trigger on every subsequent turn and erase real
	// conversation history for no benefit.
	if targetTokens := int(float64(contextWindow) * cfg.TargetRatio); targetTokens > 0 && staticTokens >= targetTokens {
		c.warnAutoCompactFutile(state, staticTokens, contextWindow)
		return state, false, nil
	}

	// The config check can only see models it knows a window for; this is the
	// runtime half, where the session's real window is known.
	c.logAutoCompact(state, cfg, trigger, estimatedTokens, thresholdTokens, contextWindow)

	compacted, err := c.compactState(ctx, state, bearerToken, cfg)
	if err != nil {
		return state, false, err
	}
	if len(compacted.Messages) >= len(state.Messages) {
		return state, false, nil
	}

	now := time.Now().UTC()
	c.mu.Lock()
	session, ok := c.sessions[state.SessionID]
	if !ok || session.state == nil {
		c.mu.Unlock()
		return state, false, errors.New("session not found")
	}
	if session.state.ActiveRequestID != state.ActiveRequestID {
		c.mu.Unlock()
		return state, false, errors.New("active request changed during compaction")
	}
	session.state.Messages = compacted.Messages
	session.state.UpdatedAt = now
	snapshot := chat.CloneChatSessionState(session.state)
	c.mu.Unlock()

	c.emit(chat.ChatNotificationEvent{
		Message: fmt.Sprintf(
			"auto-compacted history: %d messages -> %d messages",
			len(state.Messages),
			len(snapshot.Messages),
		),
		Level:      chat.ChatNotificationInfo,
		OccurredAt: now,
	})
	c.emit(chat.ChatSessionSnapshotEvent{State: snapshot})
	c.emitMetrics(chat.MetricEvent{
		Category:  chat.MetricCategorySession,
		Name:      "session.auto_compacted",
		Value:     float64(len(state.Messages) - len(snapshot.Messages)),
		Unit:      "messages",
		SessionID: state.SessionID,
		Labels: map[string]string{
			"before_messages":   fmt.Sprintf("%d", len(state.Messages)),
			"after_messages":    fmt.Sprintf("%d", len(snapshot.Messages)),
			"estimated_tokens":  fmt.Sprintf("%d", estimatedTokens),
			"context_window":    fmt.Sprintf("%d", contextWindow),
			"threshold_percent": fmt.Sprintf("%.0f", cfg.ThresholdRatio*100),
			// trigger says which budget actually fired (reserve or ratio) -
			// threshold_percent alone can't, since a reserve trigger isn't a
			// percentage of the window at all.
			"trigger":          trigger,
			"threshold_tokens": fmt.Sprintf("%d", thresholdTokens),
		},
	})
	return snapshot, true, nil
}

// logAutoCompact records which trigger started compaction and the numbers
// behind it, so an operator can tell a reserve-driven compaction from a
// ratio-driven one without decoding the session state afterwards.
func (c *Coordinator) logAutoCompact(state chat.ChatSessionState, cfg tauconfig.AutoCompactConfig, trigger string, estimatedTokens, thresholdTokens, contextWindow int) {
	c.loggerWith(state.SessionID).Info(
		"auto-compacting history",
		"trigger", trigger,
		"estimated_tokens", estimatedTokens,
		"threshold_tokens", thresholdTokens,
		"context_window", contextWindow,
		"threshold_ratio", cfg.ThresholdRatio,
	)
}

// autoCompactOverBudget reports whether the estimated request has passed the
// compaction threshold, and which trigger put it there. It is also where a
// configured reserve that leaves no room is reported, since that is the point
// at which the reserve would otherwise have fired on every turn.
func (c *Coordinator) autoCompactOverBudget(cfg tauconfig.AutoCompactConfig, state chat.ChatSessionState, contextWindow, staticTokens int) (estimated, threshold int, trigger string, over bool) {
	estimated = staticTokens + estimateMessagesTokens(state.Messages)
	threshold, trigger, ignoredReserve := autoCompactThreshold(cfg, state, contextWindow)
	if ignoredReserve > 0 {
		c.warnAutoCompactReserveTooLarge(state, ignoredReserve, contextWindow)
	}
	return estimated, threshold, trigger, threshold > 0 && estimated >= threshold
}

func (c *Coordinator) compactState(ctx context.Context, state chat.ChatSessionState, bearerToken string, cfg tauconfig.AutoCompactConfig) (chat.ChatSessionState, error) {
	history, current := splitCompactionHistory(state.Messages)
	if len(history) == 0 {
		return state, nil
	}
	def, ok := agentspec.Lookup("compact")
	if !ok {
		return state, errors.New("compact agent not found")
	}

	compactState := chat.CloneChatSessionState(&state)
	compactState.SystemPrompt = RenderAgentPrompt(def, c.projectDir)
	compactState.PromptParts = map[string]int{PromptPartAgent: len(compactState.SystemPrompt)}
	compactState.Messages = clampToolResultsForCompaction(history)
	compactState.Messages = append(compactState.Messages, chat.ChatMessage{
		ID:        chat.NewMessageID(),
		Role:      chat.ChatRoleUser,
		Content:   compactionInstruction(state, cfg),
		CreatedAt: time.Now().UTC(),
	})
	compactState.Tools = nil
	compactState.PendingAssistant = ""
	compactState.ActiveRequestID = ""
	compactState.Status = chat.ChatSessionIdle
	if cfg.Model != "" {
		compactState.Model.ID = cfg.Model
		if c.modelLookup != nil {
			if full := c.modelLookup(cfg.Model); full != nil {
				compactState.Model = *full
			}
		}
	}
	// Derive the token budget from the *compaction* model's context window when
	// it is known - the session model's window is wrong when cfg.Model resolves
	// to a model with a different window (tau-6dn). Fall back to the session
	// model's window, with a warning, when the compact model has no config.
	window := compactState.Model.Config.ContextWindow
	if window <= 0 {
		window = state.Model.Config.ContextWindow
		if cfg.Model != "" {
			c.loggerWith(state.SessionID).Warn(
				"auto-compact model has no known context window, falling back to session model's",
				"compact_model", cfg.Model,
				"fallback_context_window", window,
			)
		}
	}
	if window > 0 {
		compactState.Parameters.MaxTokens = int(float64(window) * cfg.TargetRatio)
	}

	var summary strings.Builder
	result, err := c.streamer.StreamChatCompletionFull(ctx, compactState, bearerToken, nil, chat.StreamCallbacks{
		OnDelta: func(delta string) error {
			summary.WriteString(delta)
			return nil
		},
	})
	if err != nil {
		return state, fmt.Errorf("compact history: %w", err)
	}
	if summary.Len() == 0 && strings.TrimSpace(result.FinishReason) == "" {
		return state, errors.New("compact history: empty response")
	}
	summaryText := strings.TrimSpace(summary.String())
	if summaryText == "" {
		return state, errors.New("compact history: empty summary")
	}

	replacement := []chat.ChatMessage{{
		ID:        chat.NewMessageID(),
		Role:      chat.ChatRoleUser,
		Content:   "Conversation summary before auto-compaction:\n\n" + summaryText,
		CreatedAt: time.Now().UTC(),
	}}
	if current != nil {
		replacement = append(replacement, *current)
	}
	state.Messages = replacement
	state.UpdatedAt = time.Now().UTC()
	return state, nil
}

// compactionToolResultChars caps how much of one tool result reaches the
// summarisation request. Tool results are the largest contributors to context
// - a single codemode or shell result can be tens of thousands of tokens - so
// sending them whole makes the summariser pay for exactly the content it is
// there to summarize away, and risks overflowing the model it runs on. The
// marker keeps the truncation visible rather than silently lossy.
const compactionToolResultChars = 2000

// clampToolResultsForCompaction returns a copy of messages with tool results
// shortened. Every other field, and every other role, is left alone: the
// summary has to be able to read what the user and the model actually said.
func clampToolResultsForCompaction(messages []chat.ChatMessage) []chat.ChatMessage {
	out := make([]chat.ChatMessage, len(messages))
	copy(out, messages)
	for i, msg := range out {
		if msg.Role != chat.ChatRoleTool || len(msg.Content) <= compactionToolResultChars {
			continue
		}
		dropped := len(msg.Content) - compactionToolResultChars
		out[i].Content = msg.Content[:compactionToolResultChars] +
			fmt.Sprintf("\n[... %d characters truncated for the summary ...]", dropped)
	}
	return out
}

func splitCompactionHistory(messages []chat.ChatMessage) ([]chat.ChatMessage, *chat.ChatMessage) {
	if len(messages) == 0 {
		return nil, nil
	}
	last := messages[len(messages)-1]
	if last.Role == chat.ChatRoleUser {
		current := last
		return messages[:len(messages)-1], &current
	}
	return messages, nil
}

func compactionInstruction(state chat.ChatSessionState, cfg tauconfig.AutoCompactConfig) string {
	targetTokens := 0
	if state.Model.Config.ContextWindow > 0 {
		targetTokens = int(float64(state.Model.Config.ContextWindow) * cfg.TargetRatio)
	}
	if targetTokens <= 0 {
		return "Compact the conversation history above into a dense continuation summary."
	}
	return fmt.Sprintf(
		"Compact the conversation history above into a dense continuation summary under roughly %d tokens.",
		targetTokens,
	)
}

// estimateStaticTokens estimates the token cost of everything auto-compact
// cannot shrink: the system prompt (AGENTS.md, skill catalog, tool
// capability metadata, etc.) and the tool schemas sent with every request.
// This is the floor below which compaction can never bring a request,
// however aggressively it summarizes conversation history.
func estimateStaticTokens(state chat.ChatSessionState) int {
	chars := len(state.SystemPrompt)
	for _, tool := range state.Tools {
		chars += len(tool.Function.Name)
		chars += len(tool.Function.Description)
		chars += len(tool.Function.Parameters)
	}
	return charsToTokens(chars)
}

// estimateMessagesTokens estimates the token cost of the compactable
// conversation history.
func estimateMessagesTokens(messages []chat.ChatMessage) int {
	chars := 0
	for _, msg := range messages {
		chars += len(msg.Content)
		chars += len(msg.ReasoningContent)
		chars += len(msg.ToolCallID)
		for _, call := range msg.ToolCalls {
			chars += len(call.ID)
			chars += len(call.Function.Name)
			chars += len(call.Function.Arguments)
		}
	}
	tokens := charsToTokens(chars)
	tokens += len(messages) * 4
	return tokens
}

func charsToTokens(chars int) int {
	tokens := (chars + estimatedCharsPerToken - 1) / estimatedCharsPerToken
	if tokens < 0 {
		return 0
	}
	return tokens
}

// warnAutoCompactReserveTooLarge notifies the user (once per session) that
// the configured reserve leaves no room in this model's context window, so the
// reserve trigger is ignored and the ratio decides. A reserve at or above the
// window would otherwise mean compacting on every single turn.
func (c *Coordinator) warnAutoCompactReserveTooLarge(state chat.ChatSessionState, reserve, contextWindow int) {
	c.mu.Lock()
	session, ok := c.sessions[state.SessionID]
	if !ok || session.autoCompactReserveWarned {
		c.mu.Unlock()
		return
	}
	session.autoCompactReserveWarned = true
	c.mu.Unlock()

	c.emit(chat.ChatNotificationEvent{
		Message: fmt.Sprintf(
			"auto-compact reserve ignored: a %d-token reserve leaves no room in this model's %d-token context window. The threshold_ratio trigger is being used instead; lower auto_compact.reserve_tokens or use auto_compact.model_overrides for this model.",
			reserve,
			contextWindow,
		),
		Level:      chat.ChatNotificationWarn,
		OccurredAt: time.Now().UTC(),
	})
}

// warnAutoCompactFutile notifies the user (once per session) that the
// static system prompt/tool schemas alone already meet or exceed the
// auto-compact target budget, so compacting conversation history cannot
// help. This points at a genuinely oversized prompt for the selected
// model's context window rather than a compactable conversation.
func (c *Coordinator) warnAutoCompactFutile(state chat.ChatSessionState, staticTokens, contextWindow int) {
	c.mu.Lock()
	session, ok := c.sessions[state.SessionID]
	if !ok || session.autoCompactFutileWarned {
		c.mu.Unlock()
		return
	}
	session.autoCompactFutileWarned = true
	c.mu.Unlock()

	c.emit(chat.ChatNotificationEvent{
		Message: fmt.Sprintf(
			"auto-compact skipped: system prompt and tool schemas alone use an estimated %d tokens against a %d-token context window - compacting conversation history cannot free enough room. Choose a model with a larger context window or reduce active skills/context files.",
			staticTokens,
			contextWindow,
		),
		Level:      chat.ChatNotificationWarn,
		OccurredAt: time.Now().UTC(),
	})
}
