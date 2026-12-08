package app

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	tauchat "github.com/samcharles93/tau/internal/chat"
	tauconfig "github.com/samcharles93/tau/internal/config"
	"github.com/samcharles93/tau/internal/sessions"
	"github.com/samcharles93/tau/internal/store"
)

func TestFormatTokensHuman(t *testing.T) {
	tests := []struct {
		n    int
		want string
	}{
		{0, "0"},
		{999, "999"},
		{1_000, "1.0k"},
		{33_972, "34.0k"},
		{101_573, "101.6k"},
		{135_513, "135.5k"},
		{1_500_000, "1.5M"},
	}
	for _, tc := range tests {
		assert.Equal(t, tc.want, formatTokensHuman(tc.n))
	}
}

func TestWriteExitSummary(t *testing.T) {
	dir := t.TempDir()
	rawStore, err := store.NewSQLiteStore(context.Background(), filepath.Join(dir, "sessions.db"), dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = rawStore.Close() })
	mgr := sessions.NewManager(rawStore)

	now := time.Now().UTC()
	target := tauchat.ChatSessionState{
		SessionID: "sess-target",
		Model:     tauchat.ChatModelRef{ID: "zai-glm-5-4"},
		Provider:  tauconfig.ProviderConfig{Name: "mistral"},
		Status:    tauchat.ChatSessionClosed,
		Messages: []tauchat.ChatMessage{
			{Role: tauchat.ChatRoleUser, Content: "hi"},
			{Role: tauchat.ChatRoleAssistant, Content: "hello"},
		},
		TotalUsage: tauchat.ChatUsage{
			PromptTokens:     135250,
			CompletionTokens: 263,
			CachedTokens:     101242,
			TotalTokens:      135513,
		},
		TotalCost: 0.06294,
		CreatedAt: now.Add(-time.Minute),
		UpdatedAt: now.Add(-10 * time.Second),
	}
	require.NoError(t, mgr.Save(context.Background(), target, 15*time.Second))

	// Save a newer unrelated session (e.g. a child agent) to prove
	// writeExitSummary looks up sessionID directly rather than relying on List(1).
	other := target
	other.SessionID = "sess-newer"
	other.UpdatedAt = now
	other.TotalUsage = tauchat.ChatUsage{TotalTokens: 500}
	other.TotalCost = 0.001
	require.NoError(t, mgr.Save(context.Background(), other, time.Second))

	// Even with a cancelled parent ctx (shutdown path), summary prints cleanly.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	var buf bytes.Buffer
	writeExitSummary(&buf, cancelledCtx, mgr, "sess-target", "")
	out := buf.String()
	assert.Contains(t, out, "Session sess-target saved - 2 messages, 135.5k tokens, $0.0629")
	assert.Contains(t, out, "Resume: tau --resume sess-target")

	// Empty session (0 messages) prints nothing.
	empty := target
	empty.SessionID = "sess-empty"
	empty.Messages = nil
	require.NoError(t, mgr.Save(context.Background(), empty, 0))
	buf.Reset()
	writeExitSummary(&buf, context.Background(), mgr, "sess-empty", "")
	assert.Empty(t, buf.String())
}
