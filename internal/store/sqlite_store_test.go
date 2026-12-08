package store_test

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite" // register the "sqlite" driver for raw-SQL tests

	"github.com/samcharles93/tau/internal/chat"
	"github.com/samcharles93/tau/internal/config"
	"github.com/samcharles93/tau/internal/store"
)

func TestSQLiteStore_SaveAndLoad(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	state := chatSessionFixture("test-session", "claude-sonnet", "anthropic")
	state.Messages = []chat.ChatMessage{
		{Role: chat.ChatRoleSystem, Content: "You are helpful."},
		{Role: chat.ChatRoleUser, Content: "Hello"},
		{Role: chat.ChatRoleAssistant, Content: "Hi there!", ReasoningContent: "User said hello, I should greet them."},
	}
	state.LastUsage = chat.ChatUsage{
		PromptTokens:     100,
		CompletionTokens: 50,
		TotalTokens:      150,
	}

	err := s.Save(ctx, state, 5*time.Second)
	require.NoError(t, err)

	loaded, err := s.Load(ctx, "test-session")
	require.NoError(t, err)

	assert.Equal(t, "test-session", loaded.SessionID)
	assert.Equal(t, "claude-sonnet", loaded.Model.ID)
	assert.Equal(t, "anthropic", loaded.Provider.Name)
	assert.Equal(t, "You are helpful.", loaded.SystemPrompt)
	assert.Equal(t, 3, len(loaded.Messages))

	assert.Equal(t, chat.ChatRoleSystem, loaded.Messages[0].Role)
	assert.Equal(t, "You are helpful.", loaded.Messages[0].Content)

	assert.Equal(t, chat.ChatRoleUser, loaded.Messages[1].Role)
	assert.Equal(t, "Hello", loaded.Messages[1].Content)

	assert.Equal(t, chat.ChatRoleAssistant, loaded.Messages[2].Role)
	assert.Equal(t, "Hi there!", loaded.Messages[2].Content)
	assert.Equal(t, "User said hello, I should greet them.", loaded.Messages[2].ReasoningContent)
}

func TestSQLiteStore_MessageTimestampsRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// RFC3339 persistence is second-resolution, so use whole seconds.
	t0 := time.Date(2026, 6, 29, 10, 0, 0, 0, time.UTC)
	state := chatSessionFixture("ts-session", "claude-sonnet", "anthropic")
	state.Messages = []chat.ChatMessage{
		{Role: chat.ChatRoleUser, Content: "Hello", CreatedAt: t0},
		{Role: chat.ChatRoleAssistant, Content: "Hi!", CreatedAt: t0.Add(7 * time.Second)},
	}

	require.NoError(t, s.Save(ctx, state, 5*time.Second))

	loaded, err := s.Load(ctx, "ts-session")
	require.NoError(t, err)
	require.Equal(t, 2, len(loaded.Messages))

	// Explicit per-message timestamps survive the round-trip exactly,
	// rather than being synthesised from the session start.
	assert.True(t, loaded.Messages[0].CreatedAt.Equal(t0),
		"user CreatedAt = %s, want %s", loaded.Messages[0].CreatedAt, t0)
	assert.True(t, loaded.Messages[1].CreatedAt.Equal(t0.Add(7*time.Second)),
		"assistant CreatedAt = %s, want %s", loaded.Messages[1].CreatedAt, t0.Add(7*time.Second))
}

func TestSQLiteStore_MessageTimestampFallback(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// Messages without a CreatedAt (e.g. persisted before per-message
	// timestamps were tracked) fall back to a synthesised, ascending time
	// derived from the session start.
	state := chatSessionFixture("legacy-session", "gpt-4", "openai")
	state.Messages = []chat.ChatMessage{
		{Role: chat.ChatRoleUser, Content: "first"},
		{Role: chat.ChatRoleAssistant, Content: "second"},
	}

	require.NoError(t, s.Save(ctx, state, 0))

	loaded, err := s.Load(ctx, "legacy-session")
	require.NoError(t, err)
	require.Equal(t, 2, len(loaded.Messages))

	assert.False(t, loaded.Messages[0].CreatedAt.IsZero(), "fallback timestamp should be set")
	assert.True(t, loaded.Messages[1].CreatedAt.After(loaded.Messages[0].CreatedAt),
		"synthesised timestamps should be strictly ascending")
}

func TestSQLiteStore_SaveWithToolCalls(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	state := chatSessionFixture("tool-session", "gpt-4", "openai")
	state.Messages = []chat.ChatMessage{
		{Role: chat.ChatRoleUser, Content: "Read /tmp/x"},
		{
			Role:    chat.ChatRoleAssistant,
			Content: "",
			ToolCalls: []chat.ChatToolCall{
				{
					ID:   "call_1",
					Type: "function",
					Function: chat.ChatFunctionCall{
						Name:      "read",
						Arguments: `{"path":"/tmp/x"}`,
					},
				},
			},
		},
		{
			Role:       chat.ChatRoleTool,
			Content:    "file contents here",
			ToolCallID: "call_1",
			ToolResult: &chat.ToolResultMetadata{
				ToolName: "read", RequestID: "request_1", Status: "success",
				Duration: 3 * time.Millisecond, ResultBytes: 18,
			},
		},
		{Role: chat.ChatRoleAssistant, Content: "The file contains: file contents here"},
	}

	err := s.Save(ctx, state, 2*time.Second)
	require.NoError(t, err)

	loaded, err := s.Load(ctx, "tool-session")
	require.NoError(t, err)

	require.Equal(t, 4, len(loaded.Messages))

	// Verify tool call round-trip.
	assistant := loaded.Messages[1]
	require.Equal(t, 1, len(assistant.ToolCalls))
	assert.Equal(t, "call_1", assistant.ToolCalls[0].ID)
	assert.Equal(t, "read", assistant.ToolCalls[0].Function.Name)
	assert.Equal(t, `{"path":"/tmp/x"}`, assistant.ToolCalls[0].Function.Arguments)

	// Verify tool result round-trip.
	tool := loaded.Messages[2]
	assert.Equal(t, "call_1", tool.ToolCallID)
	assert.Equal(t, "file contents here", tool.Content)
	require.NotNil(t, tool.ToolResult)
	assert.Equal(t, "read", tool.ToolResult.ToolName)
	assert.Equal(t, "request_1", tool.ToolResult.RequestID)
	assert.Equal(t, 3*time.Millisecond, tool.ToolResult.Duration)
}

func TestSQLiteStore_SaveUpdatesExisting(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	state := chatSessionFixture("update-session", "model-a", "prov-a")
	state.Messages = []chat.ChatMessage{
		{Role: chat.ChatRoleUser, Content: "First message"},
	}
	err := s.Save(ctx, state, 1*time.Second)
	require.NoError(t, err)

	// Add more messages and save again.
	state.Messages = append(
		state.Messages,
		chat.ChatMessage{Role: chat.ChatRoleAssistant, Content: "First reply"},
		chat.ChatMessage{Role: chat.ChatRoleUser, Content: "Second message"},
	)
	state.LastUsage = chat.ChatUsage{
		PromptTokens:     200,
		CompletionTokens: 100,
		TotalTokens:      300,
	}
	err = s.Save(ctx, state, 3*time.Second)
	require.NoError(t, err)

	loaded, err := s.Load(ctx, "update-session")
	require.NoError(t, err)
	assert.Equal(t, 3, len(loaded.Messages))
	assert.Equal(t, "Second message", loaded.Messages[2].Content)
}

func TestSQLiteStore_ListAndPagination(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// Create sessions with staggered timestamps.
	now := time.Now().UTC()
	for i := range 5 {
		state := chatSessionFixture("sess-"+string(rune('a'+i)), "model", "prov")
		state.CreatedAt = now.Add(-time.Duration(4-i) * time.Hour)
		state.UpdatedAt = state.CreatedAt
		state.Messages = []chat.ChatMessage{
			{Role: chat.ChatRoleUser, Content: "msg"},
		}
		err := s.Save(ctx, state, 0)
		require.NoError(t, err)
	}

	// Page 1: first 3, newest first.
	page1, cursor, err := s.List(ctx, 3, "")
	require.NoError(t, err)
	require.Equal(t, 3, len(page1))
	assert.Equal(t, "sess-e", page1[0].ID) // newest
	assert.Equal(t, "sess-d", page1[1].ID)
	assert.Equal(t, "sess-c", page1[2].ID)
	assert.NotEmpty(t, cursor)

	// Page 2: remaining 2.
	page2, cursor2, err := s.List(ctx, 3, cursor)
	require.NoError(t, err)
	require.Equal(t, 2, len(page2))
	assert.Equal(t, "sess-b", page2[0].ID)
	assert.Equal(t, "sess-a", page2[1].ID)
	assert.Empty(t, cursor2) // no more pages
}

// TestSQLiteStore_ListOrdersByUpdatedAt guards the last-activity ordering:
// rows sort by updated_at DESC, not created_at, and each row carries a title
// derived from its first user message.
func TestSQLiteStore_ListOrdersByUpdatedAt(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	now := time.Now().UTC()
	// Created earlier but updated more recently: must sort first.
	olderActive := chatSessionFixture("older-active", "model", "prov")
	olderActive.CreatedAt = now.Add(-3 * time.Hour)
	olderActive.UpdatedAt = now.Add(-30 * time.Minute)
	olderActive.Messages = []chat.ChatMessage{{Role: chat.ChatRoleUser, Content: "  old but\nrecent  "}}
	require.NoError(t, s.Save(ctx, olderActive, 0))
	// Created later but updated earlier: sorts second despite newer creation.
	newerIdle := chatSessionFixture("newer-idle", "model", "prov")
	newerIdle.CreatedAt = now.Add(-1 * time.Hour)
	newerIdle.UpdatedAt = now.Add(-2 * time.Hour)
	newerIdle.Messages = []chat.ChatMessage{{Role: chat.ChatRoleUser, Content: "new but stale"}}
	require.NoError(t, s.Save(ctx, newerIdle, 0))

	page, cursor, err := s.List(ctx, 10, "")
	require.NoError(t, err)
	require.Empty(t, cursor)
	require.Len(t, page, 2)
	assert.Equal(t, "older-active", page[0].ID)
	assert.Equal(t, "newer-idle", page[1].ID)
	assert.Equal(t, "old but recent", page[0].Title)
	assert.Equal(t, "new but stale", page[1].Title)
}

// TestSQLiteStore_ListTitleFallbackForLegacyRows guards the read-time title
// derivation: rows saved before the title column existed (title = ”) still
// get a title from their first user message when listed.
func TestSQLiteStore_ListTitleFallbackForLegacyRows(t *testing.T) {
	s, dbPath := newTestStoreAtPath(t)
	ctx := context.Background()

	// Simulate a pre-title-column row with a raw insert (title stays '').
	db, err := sql.Open("sqlite", dbPath)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.ExecContext(ctx, `INSERT INTO sessions (id, model_id, provider, created_at, updated_at, status)
		VALUES ('legacy-1', 'model', 'prov', '2026-01-01T00:00:00Z', '2026-01-02T00:00:00Z', 'idle')`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO messages (session_id, seq, role, content, created_at)
		VALUES ('legacy-1', 0, 'user', 'legacy first question' || char(10) || 'continued', '2026-01-01T00:00:00Z')`)
	require.NoError(t, err)

	page, _, err := s.List(ctx, 10, "")
	require.NoError(t, err)
	require.Len(t, page, 1)
	assert.Equal(t, "legacy-1", page[0].ID)
	assert.Equal(t, "legacy first question continued", page[0].Title)
}

// TestSQLiteStore_ListPaginationDuplicateTimestamps guards the composite
// (updated_at, id) cursor: when several sessions share the same updated_at
// timestamp, no row may be dropped across pages.
func TestSQLiteStore_ListPaginationDuplicateTimestamps(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	// All five sessions share one created_at timestamp.
	same := time.Now().UTC()
	ids := []string{"dup-a", "dup-b", "dup-c", "dup-d", "dup-e"}
	for _, id := range ids {
		state := chatSessionFixture(id, "model", "prov")
		state.CreatedAt = same
		state.UpdatedAt = same
		state.Messages = []chat.ChatMessage{
			{Role: chat.ChatRoleUser, Content: "msg"},
		}
		require.NoError(t, s.Save(ctx, state, 0))
	}

	// Walk all pages with a page size that forces splits inside the
	// duplicate-timestamp group.
	var got []string
	cursor := ""
	for {
		page, next, err := s.List(ctx, 2, cursor)
		require.NoError(t, err)
		for _, sum := range page {
			got = append(got, sum.ID)
		}
		if next == "" {
			break
		}
		cursor = next
	}

	assert.ElementsMatch(t, ids, got, "every session must appear exactly once across pages")
}

func TestSQLiteStore_Delete(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	state := chatSessionFixture("delete-me", "model", "prov")
	state.Messages = []chat.ChatMessage{
		{Role: chat.ChatRoleUser, Content: "bye"},
	}
	err := s.Save(ctx, state, 0)
	require.NoError(t, err)

	// Verify it exists.
	count, err := s.Count(ctx)
	require.NoError(t, err)
	assert.Equal(t, 1, count)

	err = s.Delete(ctx, "delete-me")
	require.NoError(t, err)

	// Verify it's gone.
	count, err = s.Count(ctx)
	require.NoError(t, err)
	assert.Equal(t, 0, count)

	_, err = s.Load(ctx, "delete-me")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestSQLiteStore_DeleteNonExistent(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	err := s.Delete(ctx, "no-such-session")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestSQLiteStore_LoadNonExistent(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	_, err := s.Load(ctx, "no-such-session")
	assert.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
}

func TestSQLiteStore_LoadRejectsMalformedTimestamps(t *testing.T) {
	tests := []struct {
		name      string
		corrupt   func(t *testing.T, ctx context.Context, db *sql.DB)
		wantField string
	}{
		{
			name: "session created_at",
			corrupt: func(t *testing.T, ctx context.Context, db *sql.DB) {
				t.Helper()
				_, err := db.ExecContext(ctx, `UPDATE sessions SET created_at = 'not-a-timestamp' WHERE id = 'corrupt-session'`)
				require.NoError(t, err)
			},
			wantField: "session created_at",
		},
		{
			name: "session updated_at",
			corrupt: func(t *testing.T, ctx context.Context, db *sql.DB) {
				t.Helper()
				_, err := db.ExecContext(ctx, `UPDATE sessions SET updated_at = 'not-a-timestamp' WHERE id = 'corrupt-session'`)
				require.NoError(t, err)
			},
			wantField: "session updated_at",
		},
		{
			name: "message created_at",
			corrupt: func(t *testing.T, ctx context.Context, db *sql.DB) {
				t.Helper()
				_, err := db.ExecContext(ctx, `UPDATE messages SET created_at = 'not-a-timestamp' WHERE session_id = 'corrupt-session' AND seq = 0`)
				require.NoError(t, err)
			},
			wantField: "message 0 created_at",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, dbPath := newTestStoreAtPath(t)
			ctx := context.Background()
			state := chatSessionFixture("corrupt-session", "model", "provider")
			state.Messages = []chat.ChatMessage{
				{Role: chat.ChatRoleUser, Content: "hello", CreatedAt: state.CreatedAt},
			}
			require.NoError(t, s.Save(ctx, state, 0))

			db, err := sql.Open("sqlite", dbPath)
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Close()) })
			tt.corrupt(t, ctx, db)

			loaded, err := s.Load(ctx, state.SessionID)
			require.Error(t, err)
			assert.Equal(t, chat.ChatSessionState{}, loaded, "malformed persisted state must not be partially loaded")
			assert.Contains(t, err.Error(), tt.wantField)
			var parseErr *time.ParseError
			assert.True(t, errors.As(err, &parseErr), "timestamp parse error must remain inspectable")
		})
	}
}

func TestSQLiteStore_ExportMessages(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	state := chatSessionFixture("export-me", "model", "prov")
	state.Messages = []chat.ChatMessage{
		{Role: chat.ChatRoleSystem, Content: "System prompt"},
		{Role: chat.ChatRoleUser, Content: "Hello"},
		{Role: chat.ChatRoleAssistant, Content: "Hi", ReasoningContent: "thought process"},
	}
	err := s.Save(ctx, state, 0)
	require.NoError(t, err)

	ch, errCh := s.ExportMessages(ctx, "export-me")

	var lines []string
	for line := range ch {
		lines = append(lines, string(line))
	}

	// Check for errors.
	select {
	case err := <-errCh:
		require.NoError(t, err)
	default:
	}

	require.Equal(t, 3, len(lines))
	assert.Contains(t, lines[0], `"role":"system"`)
	assert.Contains(t, lines[0], `"System prompt"`)
	assert.Contains(t, lines[1], `"role":"user"`)
	assert.Contains(t, lines[1], `"Hello"`)
	assert.Contains(t, lines[2], `"reasoning_content":"thought process"`)
}

func TestSQLiteStore_ExportJSONLFile(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	state := chatSessionFixture("file-export", "model", "prov")
	state.Messages = []chat.ChatMessage{
		{Role: chat.ChatRoleUser, Content: "test"},
	}
	err := s.Save(ctx, state, 0)
	require.NoError(t, err)

	tmpDir := t.TempDir()
	outputPath := filepath.Join(tmpDir, "export.jsonl")

	err = store.ExportSessionAsJSONL(ctx, s, "file-export", outputPath)
	require.NoError(t, err)

	data, err := os.ReadFile(outputPath)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"role":"user"`)
	assert.Contains(t, string(data), `"test"`)

	// Verify no temp file left behind.
	_, err = os.Stat(outputPath + ".tmp")
	assert.True(t, os.IsNotExist(err), "temp file should be cleaned up")
}

func TestSQLiteStore_ExportMessages_UnknownSession(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	ch, errCh := s.ExportMessages(ctx, "no-such-session")

	var lines []string
	for line := range ch {
		lines = append(lines, string(line))
	}
	assert.Empty(t, lines)

	err := <-errCh
	require.Error(t, err, "exporting a session that was never saved must error, not stream zero lines")
	assert.Contains(t, err.Error(), "not found")
}

func TestSQLiteStore_ExportJSONLFile_UnknownSession(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	tmpDir := t.TempDir()
	outputPath := filepath.Join(tmpDir, "export.jsonl")

	err := store.ExportSessionAsJSONL(ctx, s, "no-such-session", outputPath)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	_, statErr := os.Stat(outputPath)
	assert.True(t, os.IsNotExist(statErr), "no output file should be written when the session does not exist")
	_, statErr = os.Stat(outputPath + ".tmp")
	assert.True(t, os.IsNotExist(statErr), "no leftover temp file when the session does not exist")
}

func TestSQLiteStore_EmptyMessages(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	state := chatSessionFixture("empty-session", "model", "prov")
	// No messages.
	err := s.Save(ctx, state, 0)
	require.NoError(t, err)

	loaded, err := s.Load(ctx, "empty-session")
	require.NoError(t, err)
	assert.Equal(t, 0, len(loaded.Messages))
}

func TestSQLiteStore_MigrationIdempotent(t *testing.T) {
	// Open the store twice - migration should be idempotent.
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")

	s1, err := store.NewSQLiteStore(context.Background(), dbPath, tmpDir)
	require.NoError(t, err)
	require.NoError(t, s1.Close())

	s2, err := store.NewSQLiteStore(context.Background(), dbPath, tmpDir)
	require.NoError(t, err)
	require.NoError(t, s2.Close())
}

func TestSQLiteStore_CostCalculation(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	state := chatSessionFixture("cost-session", "expensive-model", "openai")
	state.Model.Config.Cost = config.CostConfig{
		Input:  3.0,  // $3 per 1M input tokens
		Output: 15.0, // $15 per 1M output tokens
	}
	state.Messages = []chat.ChatMessage{
		{Role: chat.ChatRoleUser, Content: "expensive"},
	}
	state.LastUsage = chat.ChatUsage{
		PromptTokens:     500_000, // 0.5M
		CompletionTokens: 200_000, // 0.2M
		TotalTokens:      700_000,
	}

	err := s.Save(ctx, state, 1*time.Second)
	require.NoError(t, err)

	summaries, _, err := s.List(ctx, 1, "")
	require.NoError(t, err)
	require.Equal(t, 1, len(summaries))

	// Expected cost: (500K * 3.0 / 1M) + (200K * 15.0 / 1M) = 1.5 + 3.0 = 4.5
	assert.InDelta(t, 4.5, summaries[0].Cost, 0.001)
}

// Helpers

func newTestStore(t *testing.T) *store.SQLiteStore {
	t.Helper()
	s, _ := newTestStoreAtPath(t)
	return s
}

func newTestStoreAtPath(t *testing.T) (*store.SQLiteStore, string) {
	t.Helper()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	s, err := store.NewSQLiteStore(context.Background(), dbPath, tmpDir)
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	return s, dbPath
}

func chatSessionFixture(id, modelID, provider string) chat.ChatSessionState {
	now := time.Now().UTC()
	return chat.ChatSessionState{
		SessionID:    id,
		Model:        chat.ChatModelRef{ID: modelID},
		Provider:     config.ProviderConfig{Name: provider},
		SystemPrompt: "You are helpful.",
		Status:       chat.ChatSessionIdle,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
}

func TestSQLiteStore_MessageAttachmentsRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	png := []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A, 1, 2, 3}
	state := chatSessionFixture("attach-session", "model", "prov")
	state.Messages = []chat.ChatMessage{
		{Role: chat.ChatRoleUser, Content: "what is in [Image #1]?"},
		{
			Role:    chat.ChatRoleUser,
			Content: "compare [Image #1] and [Image #2]",
			Attachments: []chat.ChatAttachment{
				{Placeholder: "[Image #1]", MediaType: "image/png", Data: png},
				{Placeholder: "[Image #2]", MediaType: "image/jpeg", Data: []byte{0xFF, 0xD8, 0xFF}, Name: "photo.jpg"},
			},
		},
		{Role: chat.ChatRoleAssistant, Content: "They differ."},
	}
	require.NoError(t, s.Save(ctx, state, 0))

	loaded, err := s.Load(ctx, "attach-session")
	require.NoError(t, err)
	require.Equal(t, 3, len(loaded.Messages))

	msg := loaded.Messages[1]
	require.Equal(t, "compare [Image #1] and [Image #2]", msg.Content)
	require.Len(t, msg.Attachments, 2)
	assert.Equal(t, "[Image #1]", msg.Attachments[0].Placeholder)
	assert.Equal(t, "image/png", msg.Attachments[0].MediaType)
	assert.Equal(t, png, msg.Attachments[0].Data)
	assert.Equal(t, "photo.jpg", msg.Attachments[1].Name)
	assert.Equal(t, []byte{0xFF, 0xD8, 0xFF}, msg.Attachments[1].Data)

	// Messages without attachments decode as nil.
	assert.Nil(t, loaded.Messages[0].Attachments)
	assert.Nil(t, loaded.Messages[2].Attachments)
}

func TestSQLiteStore_ExportMessagesIncludesAttachments(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	state := chatSessionFixture("attach-export", "model", "prov")
	state.Messages = []chat.ChatMessage{
		{
			Role:    chat.ChatRoleUser,
			Content: "look at [Image #1]",
			Attachments: []chat.ChatAttachment{
				{Placeholder: "[Image #1]", MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}},
			},
		},
	}
	require.NoError(t, s.Save(ctx, state, 0))

	ch, errCh := s.ExportMessages(ctx, "attach-export")
	var lines []string
	for line := range ch {
		lines = append(lines, string(line))
	}
	select {
	case err := <-errCh:
		require.NoError(t, err)
	default:
	}
	require.Equal(t, 1, len(lines))
	assert.Contains(t, lines[0], `"attachments"`)
	assert.Contains(t, lines[0], `"placeholder":"[Image #1]"`)
	assert.Contains(t, lines[0], `"media_type":"image/png"`)
	// []byte marshals as base64 in JSON.
	assert.Contains(t, lines[0], `"data":"iVBORw=="`)
}

func TestSQLiteStore_MigrationV10AddsAttachmentsColumn(t *testing.T) {
	s, dbPath := newTestStoreAtPath(t)
	_ = s
	ctx := context.Background()
	db, err := sql.Open("sqlite", dbPath)
	require.NoError(t, err)
	defer db.Close()

	// The v10 migration must have added messages.attachments.
	var col string
	err = db.QueryRowContext(ctx, `SELECT name FROM pragma_table_info('messages') WHERE name = 'attachments'`).Scan(&col)
	require.NoError(t, err)
	assert.Equal(t, "attachments", col)

	// And the schema version is recorded as the latest migration.
	var v int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT MAX(version) FROM schema_version`).Scan(&v))
	assert.Equal(t, store.CurrentSchemaVersion(), v)
}

func TestSQLiteStore_TotalUsageCostAndToolsRoundTrip(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	state := chatSessionFixture("usage-session", "zai-glm-5-4", "mistral")
	state.Model.Config.Cost = config.CostConfig{
		Input:     1.4,
		Output:    4.4,
		CacheRead: 0.14,
	}
	state.Messages = []chat.ChatMessage{
		{Role: chat.ChatRoleUser, Content: "hi"},
		{Role: chat.ChatRoleAssistant, Content: "hello"},
	}
	// LastUsage is only the last call; TotalUsage/TotalCost carry the full session.
	state.LastUsage = chat.ChatUsage{
		PromptTokens:     33917,
		CompletionTokens: 55,
		CachedTokens:     33792,
		TotalTokens:      33972,
	}
	state.TotalUsage = chat.ChatUsage{
		PromptTokens:        135250,
		CompletionTokens:    263,
		CachedTokens:        101242,
		CacheCreationTokens: 0,
		TotalTokens:         135513,
	}
	state.TotalCost = 0.06294
	state.ToolCalls = 2
	state.ToolErrors = 1

	require.NoError(t, s.Save(ctx, state, 15*time.Second))

	sum, err := s.Summary(ctx, "usage-session")
	require.NoError(t, err)
	assert.Equal(t, 135250, sum.InputTokens)
	assert.Equal(t, 263, sum.OutputTokens)
	assert.Equal(t, 135513, sum.TotalTokens)
	assert.InDelta(t, 0.06294, sum.Cost, 1e-9)
	assert.Equal(t, 2, sum.ToolCalls)
	assert.Equal(t, 1, sum.ToolErrors)

	// Load must restore cumulative totals so resumed sessions accumulate rather than reset.
	loaded, err := s.Load(ctx, "usage-session")
	require.NoError(t, err)
	assert.Equal(t, state.TotalUsage, loaded.TotalUsage)
	assert.InDelta(t, 0.06294, loaded.TotalCost, 1e-9)
	assert.Equal(t, 2, loaded.ToolCalls)
	assert.Equal(t, 1, loaded.ToolErrors)

	// ON CONFLICT update must also update tool_calls and tool_errors.
	state.ToolCalls = 5
	state.ToolErrors = 2
	state.TotalUsage.TotalTokens = 140000
	state.TotalCost = 0.07123
	require.NoError(t, s.Save(ctx, state, 20*time.Second))

	sum2, err := s.Summary(ctx, "usage-session")
	require.NoError(t, err)
	assert.Equal(t, 140000, sum2.TotalTokens)
	assert.InDelta(t, 0.07123, sum2.Cost, 1e-9)
	assert.Equal(t, 5, sum2.ToolCalls)
	assert.Equal(t, 2, sum2.ToolErrors)
}

func TestSQLiteStore_CachedCostFallback(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()

	state := chatSessionFixture("cached-cost", "zai-glm-5-4", "mistral")
	state.Model.Config.Cost = config.CostConfig{
		Input:     1.4,
		Output:    4.4,
		CacheRead: 0.14,
	}
	state.Messages = []chat.ChatMessage{{Role: chat.ChatRoleUser, Content: "cached"}}
	state.LastUsage = chat.ChatUsage{
		PromptTokens:     33917,
		CompletionTokens: 55,
		CachedTokens:     33792,
		TotalTokens:      33972,
	}
	require.NoError(t, s.Save(ctx, state, time.Second))

	sum, err := s.Summary(ctx, "cached-cost")
	require.NoError(t, err)
	assert.InDelta(t, 0.00514788, sum.Cost, 1e-9)
}

func TestSessionTitleSkipsInlineBashHistoryMessages(t *testing.T) {
	cases := []struct {
		name     string
		messages []chat.ChatMessage
		want     string
	}{
		{
			name: "skips leading inline bash messages for first regular prompt",
			messages: []chat.ChatMessage{
				{Role: chat.ChatRoleUser, Content: "Ran `gs`\n\n```\nGPL Ghostscript 10.08.0\n```"},
				{Role: chat.ChatRoleUser, Content: "Ran `git status`\n\n```\nOn branch main\n```"},
				{Role: chat.ChatRoleUser, Content: "What can you tell me about ai-sdk?"},
			},
			want: "What can you tell me about ai-sdk?",
		},
		{
			name: "falls back to first inline bash message when no regular user prompt exists",
			messages: []chat.ChatMessage{
				{Role: chat.ChatRoleSystem, Content: "system prompt"},
				{Role: chat.ChatRoleUser, Content: "Ran `git status`\n\n```\nOn branch main\n```"},
				{Role: chat.ChatRoleUser, Content: "Ran `git diff`\n\n```\n\n```"},
			},
			want: "Ran `git status` ``` On branch main ```",
		},
		{
			name: "keeps regular prompt that merely starts with Ran",
			messages: []chat.ChatMessage{
				{Role: chat.ChatRoleUser, Content: "Ran into a build error on Linux"},
			},
			want: "Ran into a build error on Linux",
		},
		{
			name: "skips whitespace-only prompt and uses later regular prompt",
			messages: []chat.ChatMessage{
				{Role: chat.ChatRoleUser, Content: "Ran `ls`\n\n```\nREADME.md\n```"},
				{Role: chat.ChatRoleUser, Content: "   \n\t  "},
				{Role: chat.ChatRoleUser, Content: "Fix the failing store test"},
			},
			want: "Fix the failing store test",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStore(t)
			ctx := context.Background()
			state := chatSessionFixture("sess-"+tc.name, "test-model", "test-provider")
			state.Messages = tc.messages
			require.NoError(t, s.Save(ctx, state, time.Second))

			sum, err := s.Summary(ctx, state.SessionID)
			require.NoError(t, err)
			assert.Equal(t, tc.want, sum.Title)
		})
	}
}
