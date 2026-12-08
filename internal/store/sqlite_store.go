package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	sqlite "modernc.org/sqlite"

	"github.com/samcharles93/tau/internal/chat"
	"github.com/samcharles93/tau/internal/config"
)

// SQLiteStore implements SessionStore backed by a local SQLite database.
// Messages are stored in the messages table. JSONL export files are written
// as a convenience artifact but the app never reads them.
type SQLiteStore struct {
	db          *sql.DB
	sessionsDir string // directory for JSONL export files
}

// NewSQLiteStore opens or creates the SQLite database at dbPath and runs
// pending migrations. sessionsDir is where JSONL export files are written.
func NewSQLiteStore(ctx context.Context, dbPath, sessionsDir string) (*SQLiteStore, error) {
	// modernc.org/sqlite ignores unrecognized DSN query keys like
	// _journal_mode/_busy_timeout/_foreign_keys, so none of these actually
	// applied via the connection string; each is re-enforced via PRAGMA below.
	dsn := dbPath
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("store: open sqlite: %w", err)
	}

	// Belt and suspenders: enforce WAL mode, busy timeout, and foreign keys after open.
	if _, err := db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: enable WAL mode: %w", err)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout=5000"); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: set busy timeout: %w", err)
	}
	if _, err := db.ExecContext(ctx, "PRAGMA foreign_keys=ON"); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: enable foreign keys: %w", err)
	}

	// Serialise all database operations through a single connection.
	// This is the canonical pattern for Go + SQLite: multiple connections
	// to the same file cause SQLITE_BUSY even under WAL mode because each
	// connection holds independent read/write locks at the pager level.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	if err := Migrate(ctx, db); err != nil {
		db.Close()
		return nil, err
	}

	return &SQLiteStore{db: db, sessionsDir: sessionsDir}, nil
}

// Save writes session metadata and messages to SQLite in a single transaction.
// Existing sessions are upserted; messages are deleted and re-inserted.
func (s *SQLiteStore) Save(ctx context.Context, state chat.ChatSessionState, duration time.Duration) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback after commit is a no-op

	usage := state.TotalUsage
	if usage == (chat.ChatUsage{}) {
		usage = state.LastUsage
	}
	cost := state.TotalCost
	if cost == 0 {
		cost = calculateCost(state.Model.Config, usage)
	}

	_, err = tx.ExecContext(
		ctx, `
		INSERT INTO sessions (
			id, model_id, provider, created_at, updated_at, status,
			message_count, input_tokens, output_tokens, cache_read,
			cache_write, total_tokens, cost, duration_ms, tool_calls,
			tool_errors, system_prompt, parent_session_id, agent_instance_id,
			title
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			updated_at         = excluded.updated_at,
			status             = excluded.status,
			message_count      = excluded.message_count,
			input_tokens       = excluded.input_tokens,
			output_tokens      = excluded.output_tokens,
			cache_read         = excluded.cache_read,
			cache_write        = excluded.cache_write,
			total_tokens       = excluded.total_tokens,
			cost               = excluded.cost,
			duration_ms        = excluded.duration_ms,
			tool_calls         = excluded.tool_calls,
			tool_errors        = excluded.tool_errors,
			system_prompt      = excluded.system_prompt,
			parent_session_id  = excluded.parent_session_id,
			agent_instance_id  = excluded.agent_instance_id,
			title              = excluded.title
	`,
		state.SessionID,
		state.Model.ID,
		state.Provider.Name,
		formatTime(state.CreatedAt),
		formatTime(state.UpdatedAt),
		string(state.Status),
		len(state.Messages),
		usage.PromptTokens,
		usage.CompletionTokens,
		usage.CachedTokens,
		usage.CacheCreationTokens,
		usage.TotalTokens,
		cost,
		duration.Milliseconds(),
		state.ToolCalls,
		state.ToolErrors,
		state.SystemPrompt,
		nullString(state.ParentSessionID),
		nullString(state.AgentInstanceID),
		sessionTitle(state.Messages),
	)
	if err != nil {
		return fmt.Errorf("store: upsert session: %w", err)
	}

	if err := replaceMessages(ctx, tx, state); err != nil {
		return err
	}

	return tx.Commit()
}

// replaceMessages deletes the session's existing messages and re-inserts the
// current set. Simple and correct for the message counts we expect (<10K per
// session).
func replaceMessages(ctx context.Context, tx *sql.Tx, state chat.ChatSessionState) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM messages WHERE session_id = ?", state.SessionID); err != nil {
		return fmt.Errorf("store: delete messages: %w", err)
	}

	ins, err := tx.PrepareContext(ctx, `
		INSERT INTO messages (session_id, seq, role, content, reasoning_content, tool_calls, tool_call_id, created_at, client_id, tool_result, attachments)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return fmt.Errorf("store: prepare message insert: %w", err)
	}
	defer ins.Close()

	for i, msg := range state.Messages {
		tcJSON := encodeToolCalls(msg.ToolCalls)
		resultJSON := encodeToolResult(msg.ToolResult)
		attachmentsJSON := encodeAttachments(msg.Attachments)
		msgTime := msg.CreatedAt
		if msgTime.IsZero() {
			// Fall back to synthesising from the session start for messages
			// persisted before per-message timestamps were tracked.
			msgTime = state.CreatedAt.Add(time.Duration(i) * time.Second)
		}

		if _, err := ins.ExecContext(
			ctx,
			state.SessionID, i,
			string(msg.Role),
			msg.Content,
			msg.ReasoningContent,
			tcJSON,
			msg.ToolCallID,
			formatTime(msgTime),
			msg.ID,
			resultJSON,
			attachmentsJSON,
		); err != nil {
			return fmt.Errorf("store: insert message %d: %w", i, err)
		}
	}
	return nil
}

// Load reconstructs a ChatSessionState from SQLite. Returns an error if the
// session does not exist.
func (s *SQLiteStore) Load(ctx context.Context, id string) (chat.ChatSessionState, error) {
	var row struct {
		modelID, provider, createdStr, updatedStr, status, systemPrompt string
		parentID                                                        sql.NullString
		agentInstID                                                     sql.NullString
		messageCount                                                    int
		inputTokens, outputTokens, cacheRead, cacheWrite, totalTokens   int
		cost                                                            float64
		toolCalls, toolErrors                                           int
	}
	err := s.db.QueryRowContext(ctx, `
		SELECT model_id, provider, created_at, updated_at, status, system_prompt,
		       message_count, parent_session_id, agent_instance_id,
		       input_tokens, output_tokens, cache_read, cache_write, total_tokens,
		       cost, tool_calls, tool_errors
		FROM sessions WHERE id = ?
	`, id).Scan(
		&row.modelID, &row.provider, &row.createdStr, &row.updatedStr,
		&row.status, &row.systemPrompt, &row.messageCount, &row.parentID, &row.agentInstID,
		&row.inputTokens, &row.outputTokens, &row.cacheRead, &row.cacheWrite, &row.totalTokens,
		&row.cost, &row.toolCalls, &row.toolErrors,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return chat.ChatSessionState{}, fmt.Errorf("store: session %q not found", id)
		}
		return chat.ChatSessionState{}, fmt.Errorf("store: load session: %w", err)
	}

	createdAt, err := parseStoredTime("session created_at", row.createdStr)
	if err != nil {
		return chat.ChatSessionState{}, err
	}
	updatedAt, err := parseStoredTime("session updated_at", row.updatedStr)
	if err != nil {
		return chat.ChatSessionState{}, err
	}

	msgRows, err := s.db.QueryContext(ctx, `
		SELECT seq, role, content, reasoning_content, tool_calls, tool_call_id, created_at, client_id, tool_result, attachments
		FROM messages WHERE session_id = ? ORDER BY seq
	`, id)
	if err != nil {
		return chat.ChatSessionState{}, fmt.Errorf("store: load messages: %w", err)
	}
	defer msgRows.Close()

	messages, err := scanMessageRows(msgRows)
	if err != nil {
		return chat.ChatSessionState{}, err
	}

	return chat.ChatSessionState{
		SessionID:       id,
		Model:           chat.ChatModelRef{ID: row.modelID},
		Provider:        config.ProviderConfig{Name: row.provider},
		ProviderName:    row.provider,
		SystemPrompt:    row.systemPrompt,
		ParentSessionID: row.parentID.String,
		AgentInstanceID: row.agentInstID.String,
		Status:          chat.ChatSessionStatus(row.status),
		Messages:        messages,
		TotalUsage: chat.ChatUsage{
			PromptTokens:        row.inputTokens,
			CompletionTokens:    row.outputTokens,
			CachedTokens:        row.cacheRead,
			CacheCreationTokens: row.cacheWrite,
			TotalTokens:         row.totalTokens,
		},
		TotalCost:  row.cost,
		ToolCalls:  row.toolCalls,
		ToolErrors: row.toolErrors,
		CreatedAt:  createdAt,
		UpdatedAt:  updatedAt,
	}, nil
}

// scanMessageRows decodes all message rows (ordered by seq) into
// chat.ChatMessage values, including the attachments JSON column.
func scanMessageRows(rows *sql.Rows) ([]chat.ChatMessage, error) {
	var messages []chat.ChatMessage
	for rows.Next() {
		var (
			seq                                                                              int
			role, content, reasoning                                                         string
			toolCallsJSON, toolCallID, createdStr, clientID, toolResultJSON, attachmentsJSON string
		)
		if err := rows.Scan(&seq, &role, &content, &reasoning, &toolCallsJSON, &toolCallID, &createdStr, &clientID, &toolResultJSON, &attachmentsJSON); err != nil {
			return nil, fmt.Errorf("store: scan message: %w", err)
		}
		msgCreatedAt, err := parseStoredTime(fmt.Sprintf("message %d created_at", seq), createdStr)
		if err != nil {
			return nil, err
		}
		messages = append(messages, chat.ChatMessage{
			ID:               clientID,
			Role:             chat.ChatRole(role),
			Content:          content,
			ReasoningContent: reasoning,
			ToolCalls:        decodeToolCalls(toolCallsJSON),
			ToolCallID:       toolCallID,
			CreatedAt:        msgCreatedAt,
			ToolResult:       decodeToolResult(toolResultJSON),
			Attachments:      decodeAttachments(attachmentsJSON),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return messages, nil
}

func parseStoredTime(field, value string) (time.Time, error) {
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return time.Time{}, fmt.Errorf("store: parse %s %q: %w", field, value, err)
	}
	return parsed, nil
}

// cursorSep separates the created_at and id components of a composite
// pagination cursor. It is a control character so it can never collide with
// a timestamp or session ID.
const cursorSep = "\x1f"

// List returns paginated session summaries, most recently active first
// (updated_at). The cursor is an opaque composite (updated_at, id) token from
// a previous nextCursor (empty for the first page); a legacy single-column
// cursor is still accepted. Returns up to limit summaries plus a nextCursor
// (empty when there are no more pages).
// summaryColumns is the shared projection for session-summary queries (List,
// Summary). The trailing whitespace lets callers append WHERE/ORDER BY
// clauses directly.
const summaryColumns = `
	SELECT s.id, s.model_id, s.provider, s.created_at, s.updated_at, s.status,
	       s.message_count, s.input_tokens, s.output_tokens, s.total_tokens,
	       s.cost, s.duration_ms, s.tool_calls, s.tool_errors,
	       s.system_prompt, s.parent_session_id, s.agent_instance_id,
	       COALESCE(ai.spec_name, '') as agent_spec_name,
	       COALESCE(COALESCE(NULLIF(s.title, ''), (
	           SELECT substr(replace(m.content, char(10), ' '), 1, 80)
	           FROM messages m
	           WHERE m.session_id = s.id AND m.role = 'user'
	           ORDER BY m.seq ASC LIMIT 1
	       )), '') AS title
	FROM sessions s
	LEFT JOIN agent_instances ai ON s.agent_instance_id = ai.id
`

// scanSessionSummary scans one row of the summaryColumns projection.
func scanSessionSummary(row interface{ Scan(dest ...any) error }) (SessionSummary, error) {
	var createdStr, updatedStr string
	var parentID, agentInstID sql.NullString
	var sum SessionSummary
	if err := row.Scan(
		&sum.ID, &sum.ModelID, &sum.Provider,
		&createdStr, &updatedStr, &sum.Status,
		&sum.MessageCount, &sum.InputTokens, &sum.OutputTokens,
		&sum.TotalTokens, &sum.Cost, &sum.DurationMs,
		&sum.ToolCalls, &sum.ToolErrors,
		&sum.SystemPrompt, &parentID, &agentInstID,
		&sum.AgentSpecName, &sum.Title,
	); err != nil {
		return SessionSummary{}, err
	}
	sum.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)
	sum.UpdatedAt, _ = time.Parse(time.RFC3339, updatedStr)
	sum.ParentSessionID = parentID.String
	sum.AgentInstanceID = agentInstID.String
	return sum, nil
}

// Summary returns the metadata summary for a single session.
func (s *SQLiteStore) Summary(ctx context.Context, id string) (SessionSummary, error) {
	rows, err := s.db.QueryContext(ctx, summaryColumns+" WHERE s.id = ?", id)
	if err != nil {
		return SessionSummary{}, fmt.Errorf("store: summary: %w", err)
	}
	defer rows.Close()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return SessionSummary{}, fmt.Errorf("store: summary: %w", err)
		}
		return SessionSummary{}, ErrSessionNotFound
	}
	sum, err := scanSessionSummary(rows)
	if err != nil {
		return SessionSummary{}, fmt.Errorf("store: scan session row: %w", err)
	}
	return sum, nil
}

func (s *SQLiteStore) List(ctx context.Context, limit int, cursor string) ([]SessionSummary, string, error) {
	if limit <= 0 {
		limit = 10
	}

	query := summaryColumns
	var args []any

	if cursor != "" {
		if updatedAt, id, ok := strings.Cut(cursor, cursorSep); ok {
			// Composite cursor gives a total order, so rows sharing an
			// updated_at timestamp are never skipped between pages.
			query += " WHERE (s.updated_at < ?) OR (s.updated_at = ? AND s.id < ?)"
			args = append(args, updatedAt, updatedAt, id)
		} else {
			// Legacy single-column cursor.
			query += " WHERE s.updated_at < ?"
			args = append(args, cursor)
		}
	}
	query += " ORDER BY s.updated_at DESC, s.id DESC LIMIT ?"
	args = append(args, limit+1) // extra row to detect next page

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("store: list sessions: %w", err)
	}
	defer rows.Close()

	var summaries []SessionSummary
	for rows.Next() {
		sum, err := scanSessionSummary(rows)
		if err != nil {
			return nil, "", fmt.Errorf("store: scan session row: %w", err)
		}
		summaries = append(summaries, sum)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(summaries) > limit {
		// The extra row at index `limit` tells us there is a next page.
		// Use the last *visible* row as the composite cursor so the
		// extra row is included in the following page, even when rows
		// share an updated_at timestamp.
		last := summaries[limit-1]
		nextCursor = last.UpdatedAt.UTC().Format(time.RFC3339) + cursorSep + last.ID
		summaries = summaries[:limit]
	}

	return summaries, nextCursor, nil
}

// Delete removes a session and its messages.
func (s *SQLiteStore) Delete(ctx context.Context, id string) error {
	result, err := s.db.ExecContext(ctx, "DELETE FROM sessions WHERE id = ?", id)
	if err != nil {
		return fmt.Errorf("store: delete session: %w", err)
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return fmt.Errorf("store: session %q not found", id)
	}
	return nil
}

// ExportMessages streams all messages for a session as JSON-encoded lines.
func (s *SQLiteStore) ExportMessages(ctx context.Context, id string) (<-chan []byte, <-chan error) {
	out := make(chan []byte, 64)
	errs := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errs)

		var exists int
		err := s.db.QueryRowContext(ctx, "SELECT 1 FROM sessions WHERE id = ?", id).Scan(&exists)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				errs <- fmt.Errorf("store: session %q not found", id)
			} else {
				errs <- err
			}
			return
		}

		rows, err := s.db.QueryContext(ctx, `
			SELECT role, content, reasoning_content, tool_calls, tool_call_id, tool_result, attachments
			FROM messages WHERE session_id = ? ORDER BY seq
		`, id)
		if err != nil {
			errs <- err
			return
		}
		defer rows.Close()

		for rows.Next() {
			// Check before the send so cancellation is prompt even while the
			// consumer is still draining (select would otherwise pick randomly
			// between a ready send and a ready ctx.Done).
			if err := ctx.Err(); err != nil {
				errs <- err
				return
			}
			line, err := s.buildJSONLLine(rows)
			if err != nil {
				errs <- err
				return
			}
			select {
			case out <- line:
			case <-ctx.Done():
				errs <- ctx.Err()
				return
			}
		}
		if err := rows.Err(); err != nil {
			errs <- err
		}
	}()

	return out, errs
}

func (s *SQLiteStore) buildJSONLLine(scanner interface {
	Scan(dest ...any) error
},
) ([]byte, error) {
	var role, content, reasoning, toolCallsJSON, toolCallID, toolResultJSON, attachmentsJSON string
	if err := scanner.Scan(&role, &content, &reasoning, &toolCallsJSON, &toolCallID, &toolResultJSON, &attachmentsJSON); err != nil {
		return nil, err
	}

	line := map[string]any{
		"role":    role,
		"content": content,
	}
	if reasoning != "" {
		line["reasoning_content"] = reasoning
	}
	if toolCallsJSON != "" {
		var tc []json.RawMessage
		if err := json.Unmarshal([]byte(toolCallsJSON), &tc); err == nil && len(tc) > 0 {
			line["tool_calls"] = tc
		}
	}
	if toolCallID != "" {
		line["tool_call_id"] = toolCallID
	}
	if toolResultJSON != "" {
		var result chat.ToolResultMetadata
		if err := json.Unmarshal([]byte(toolResultJSON), &result); err == nil {
			line["tool_result"] = result
		}
	}
	if attachmentsJSON != "" {
		var attachments []json.RawMessage
		if err := json.Unmarshal([]byte(attachmentsJSON), &attachments); err == nil && len(attachments) > 0 {
			line["attachments"] = attachments
		}
	}

	data, err := json.Marshal(line)
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// Count returns the total number of stored sessions.
func (s *SQLiteStore) Count(ctx context.Context) (int, error) {
	var count int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sessions").Scan(&count)
	return count, err
}

// defaultSearchLimit is applied when Search gets a non-positive limit.
const defaultSearchLimit = 20

// Search full-text searches message content across all sessions via the
// messages_fts index (kept in sync by triggers - see migrationV11). Hits are
// best-ranked first; snippet terms are wrapped in SnippetMark.
func (s *SQLiteStore) Search(ctx context.Context, query string, limit, offset int) ([]SearchHit, error) {
	match := ftsMatchQuery(query)
	if match == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	if offset < 0 {
		offset = 0
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT f.session_id, f.seq, f.role,
		       snippet(messages_fts, 0, ?, ?, '…', 12),
		       m.created_at,
		       rank
		FROM messages_fts f
		JOIN messages m ON m.id = f.rowid
		WHERE messages_fts MATCH ?
		ORDER BY rank
		LIMIT ? OFFSET ?
	`, SnippetMark, SnippetMark, match, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("store: search messages: %w", err)
	}
	defer rows.Close()

	var hits []SearchHit
	for rows.Next() {
		var h SearchHit
		var createdStr string
		if err := rows.Scan(&h.SessionID, &h.Seq, &h.Role, &h.Snippet, &createdStr, &h.Rank); err != nil {
			return nil, fmt.Errorf("store: scan search hit: %w", err)
		}
		h.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: search messages: %w", err)
	}
	return hits, nil
}

// ftsMatchQuery converts free-text input into a safe FTS5 MATCH expression:
// each whitespace-separated term becomes a double-quoted phrase (embedded
// quotes doubled) restricted to the content column, and terms are ANDed.
// Quoting neutralizes FTS5 syntax characters (parens, colons, operators) in
// user input, so a malformed query can never produce a syntax error.
func ftsMatchQuery(query string) string {
	terms := strings.Fields(query)
	if len(terms) == 0 {
		return ""
	}
	quoted := make([]string, 0, len(terms))
	for _, t := range terms {
		quoted = append(quoted, `content:"`+strings.ReplaceAll(t, `"`, `""`)+`"`)
	}
	return strings.Join(quoted, " ")
}

// SessionJSONLPath returns the canonical JSONL export file path for a session.
func (s *SQLiteStore) SessionJSONLPath(sessionID string, createdAt time.Time) string {
	filename := fmt.Sprintf(
		"%s_%s.jsonl",
		createdAt.UTC().Format("2006-01-02T15-04-05"),
		sessionID,
	)
	return filepath.Join(s.sessionsDir, filename)
}

// Close closes the database connection.
func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

// sqliteConstraintPrimaryKey and sqliteConstraintUnique are SQLite result
// codes (modernc.org/sqlite/lib.SQLITE_CONSTRAINT_PRIMARYKEY/_UNIQUE).
// Hardcoded rather than importing the lib subpackage, which isn't meant for
// public consumption - these codes are part of SQLite's stable C ABI.
const (
	sqliteConstraintPrimaryKey = 1555
	sqliteConstraintUnique     = 2067
)

// IsUniqueConstraintError reports whether err is a SQLite primary-key or
// unique-constraint violation, e.g. an instance ID collision on
// SaveAgentInstance. Callers use this to distinguish "retry with a new ID"
// from a genuine failure.
func IsUniqueConstraintError(err error) bool {
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) {
		return false
	}
	code := sqliteErr.Code()
	return code == sqliteConstraintPrimaryKey || code == sqliteConstraintUnique
}

// SaveAgentInstance persists a new agent instance row.
func (s *SQLiteStore) SaveAgentInstance(ctx context.Context, inst AgentInstance) error {
	_, err := s.db.ExecContext(
		ctx, `
		INSERT INTO agent_instances (
			id, spec_name, spec_scope, spec_source_path, spec_hash,
			spec_snapshot, resolved_provider, resolved_model,
			effective_tools, depth, parent_instance_id, pid,
			process_start_ns, started_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, inst.ID, inst.SpecName, inst.SpecScope, nullString(inst.SpecSourcePath),
		inst.SpecHash, inst.SpecSnapshot, inst.ResolvedProvider,
		inst.ResolvedModel, nullString(inst.EffectiveTools), inst.Depth,
		nullString(inst.ParentInstanceID), nullInt(inst.PID),
		nullInt64(inst.ProcessStartNS), formatTime(inst.StartedAt),
	)
	if err != nil {
		return fmt.Errorf("store: save agent instance: %w", err)
	}
	return nil
}

// SetAgentInstancePID records the child's OS process identity once it has
// actually started (see docs/specs/agents/04-storage-and-sessions.md,
// Orphan sweep: PID check with process-start identity).
func (s *SQLiteStore) SetAgentInstancePID(ctx context.Context, id string, pid int, processStartNS int64) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE agent_instances
		SET pid = ?, process_start_ns = ?
		WHERE id = ?
	`, nullInt(pid), nullInt64(processStartNS), id)
	if err != nil {
		return fmt.Errorf("store: set agent instance pid: %w", err)
	}
	return nil
}

// CloseAgentInstance marks an instance as ended with the given status,
// usage, and (for abnormal ends) a structured failure reason.
func (s *SQLiteStore) CloseAgentInstance(ctx context.Context, id, exitStatus, usageJSON, failureReason string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE agent_instances
		SET ended_at = ?, exit_status = ?, usage_json = ?, failure_reason = ?
		WHERE id = ?
	`, formatTime(time.Now()), exitStatus, nullString(usageJSON), nullString(failureReason), id)
	if err != nil {
		return fmt.Errorf("store: close agent instance: %w", err)
	}
	return nil
}

// ResumeSession atomically transfers ownership of a session to newInstance.
// See docs/specs/agents/04-storage-and-sessions.md (Active session ownership):
// the session's current owning instance (if any) must have ended_at set
// before a new owner is admitted. Started as a regular (deferred) SQLite
// transaction rather than BEGIN IMMEDIATE - database/sql doesn't expose that
// directly, and the existing busy_timeout (5s) absorbs the write-upgrade
// contention this would otherwise need IMMEDIATE to avoid.
func (s *SQLiteStore) ResumeSession(ctx context.Context, sessionID string, newInstance AgentInstance) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: resume session: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }() //nolint:errcheck // rollback after commit is a no-op

	var currentInstanceID sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT agent_instance_id FROM sessions WHERE id = ?`, sessionID).Scan(&currentInstanceID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSessionNotFound
		}
		return fmt.Errorf("store: resume session: %w", err)
	}

	if currentInstanceID.Valid && currentInstanceID.String != "" {
		var endedAt sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT ended_at FROM agent_instances WHERE id = ?`, currentInstanceID.String).Scan(&endedAt)
		if err != nil && err != sql.ErrNoRows {
			return fmt.Errorf("store: resume session: %w", err)
		}
		if err == nil && !endedAt.Valid {
			return ErrSessionActive
		}
	}

	if _, err := tx.ExecContext(
		ctx, `
		INSERT INTO agent_instances (
			id, spec_name, spec_scope, spec_source_path, spec_hash,
			spec_snapshot, resolved_provider, resolved_model,
			effective_tools, depth, parent_instance_id, pid,
			process_start_ns, started_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, newInstance.ID, newInstance.SpecName, newInstance.SpecScope, nullString(newInstance.SpecSourcePath),
		newInstance.SpecHash, newInstance.SpecSnapshot, newInstance.ResolvedProvider,
		newInstance.ResolvedModel, nullString(newInstance.EffectiveTools), newInstance.Depth,
		nullString(newInstance.ParentInstanceID), nullInt(newInstance.PID),
		nullInt64(newInstance.ProcessStartNS), formatTime(newInstance.StartedAt),
	); err != nil {
		return fmt.Errorf("store: resume session: insert instance: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `UPDATE sessions SET agent_instance_id = ? WHERE id = ?`, newInstance.ID, sessionID); err != nil {
		return fmt.Errorf("store: resume session: update session: %w", err)
	}

	return tx.Commit()
}

// GetAgentInstance returns a single instance by id.
func (s *SQLiteStore) GetAgentInstance(ctx context.Context, id string) (AgentInstance, error) {
	var (
		inst           AgentInstance
		startedStr     string
		endedStr       sql.NullString
		sourcePath     sql.NullString
		effectiveTools sql.NullString
		parentID       sql.NullString
		pid            sql.NullInt64
		processStartNS sql.NullInt64
		exitStatus     sql.NullString
		failureReason  sql.NullString
		usageJSON      sql.NullString
	)
	err := s.db.QueryRowContext(ctx, `
		SELECT id, spec_name, spec_scope, spec_source_path, spec_hash,
		       spec_snapshot, resolved_provider, resolved_model,
		       effective_tools, depth, parent_instance_id, pid,
		       process_start_ns, started_at, ended_at, exit_status,
		       failure_reason, usage_json
		FROM agent_instances WHERE id = ?
	`, id).Scan(
		&inst.ID, &inst.SpecName, &inst.SpecScope, &sourcePath,
		&inst.SpecHash, &inst.SpecSnapshot, &inst.ResolvedProvider,
		&inst.ResolvedModel, &effectiveTools, &inst.Depth, &parentID,
		&pid, &processStartNS, &startedStr, &endedStr, &exitStatus,
		&failureReason, &usageJSON,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return AgentInstance{}, fmt.Errorf("store: agent instance %q not found", id)
		}
		return AgentInstance{}, fmt.Errorf("store: get agent instance: %w", err)
	}
	inst.SpecSourcePath = sourcePath.String
	inst.EffectiveTools = effectiveTools.String
	inst.ParentInstanceID = parentID.String
	if pid.Valid {
		inst.PID = int(pid.Int64)
	}
	if processStartNS.Valid {
		inst.ProcessStartNS = processStartNS.Int64
	}
	inst.StartedAt, _ = time.Parse(time.RFC3339, startedStr)
	if endedStr.Valid {
		inst.EndedAt, _ = time.Parse(time.RFC3339, endedStr.String)
	}
	inst.ExitStatus = exitStatus.String
	inst.FailureReason = failureReason.String
	inst.UsageJSON = usageJSON.String
	return inst, nil
}

const agentInstanceColumns = `
	id, spec_name, spec_scope, spec_source_path, spec_hash,
	spec_snapshot, resolved_provider, resolved_model,
	effective_tools, depth, parent_instance_id, pid,
	process_start_ns, started_at, ended_at, exit_status,
	failure_reason, usage_json
`

// ListAgentInstances returns instances with the given parent, ordered by
// started_at desc. Empty parentID lists root instances.
func (s *SQLiteStore) ListAgentInstances(ctx context.Context, parentID string) ([]AgentInstance, error) {
	query := "SELECT " + agentInstanceColumns + " FROM agent_instances"
	var args []any
	if parentID == "" {
		query += " WHERE parent_instance_id IS NULL"
	} else {
		query += " WHERE parent_instance_id = ?"
		args = append(args, parentID)
	}
	query += " ORDER BY started_at DESC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list agent instances: %w", err)
	}
	defer rows.Close()
	return scanAgentInstances(rows)
}

// ListOpenAgentInstances returns every instance row (at any depth) with
// ended_at IS NULL, ordered by started_at ascending (oldest first - the
// orphan sweep has no reason to prefer either order, but ascending keeps
// long-stale rows first in logs). See docs/specs/agents/
// 04-storage-and-sessions.md (Orphan sweep: sweep algorithm).
func (s *SQLiteStore) ListOpenAgentInstances(ctx context.Context) ([]AgentInstance, error) {
	query := "SELECT " + agentInstanceColumns + " FROM agent_instances WHERE ended_at IS NULL ORDER BY started_at ASC"
	rows, err := s.db.QueryContext(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("store: list open agent instances: %w", err)
	}
	defer rows.Close()
	return scanAgentInstances(rows)
}

// scanAgentInstances scans rows produced by a query selecting
// agentInstanceColumns, in that exact order.
func scanAgentInstances(rows *sql.Rows) ([]AgentInstance, error) {
	var instances []AgentInstance
	for rows.Next() {
		var (
			inst           AgentInstance
			startedStr     string
			endedStr       sql.NullString
			sourcePath     sql.NullString
			effectiveTools sql.NullString
			rowParentID    sql.NullString
			pid            sql.NullInt64
			processStartNS sql.NullInt64
			exitStatus     sql.NullString
			failureReason  sql.NullString
			usageJSON      sql.NullString
		)
		if err := rows.Scan(
			&inst.ID, &inst.SpecName, &inst.SpecScope, &sourcePath,
			&inst.SpecHash, &inst.SpecSnapshot, &inst.ResolvedProvider,
			&inst.ResolvedModel, &effectiveTools, &inst.Depth, &rowParentID,
			&pid, &processStartNS, &startedStr, &endedStr, &exitStatus,
			&failureReason, &usageJSON,
		); err != nil {
			return nil, fmt.Errorf("store: scan agent instance: %w", err)
		}
		inst.SpecSourcePath = sourcePath.String
		inst.EffectiveTools = effectiveTools.String
		inst.ParentInstanceID = rowParentID.String
		if pid.Valid {
			inst.PID = int(pid.Int64)
		}
		if processStartNS.Valid {
			inst.ProcessStartNS = processStartNS.Int64
		}
		inst.StartedAt, _ = time.Parse(time.RFC3339, startedStr)
		if endedStr.Valid {
			inst.EndedAt, _ = time.Parse(time.RFC3339, endedStr.String)
		}
		inst.ExitStatus = exitStatus.String
		inst.FailureReason = failureReason.String
		inst.UsageJSON = usageJSON.String
		instances = append(instances, inst)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return instances, nil
}

// ListChildren returns sessions that have the given parent_session_id,
// ordered by created_at desc.
func (s *SQLiteStore) ListChildren(ctx context.Context, parentSessionID string) ([]SessionSummary, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT s.id, s.model_id, s.provider, s.created_at, s.updated_at, s.status,
		       s.message_count, s.input_tokens, s.output_tokens, s.total_tokens,
		       s.cost, s.duration_ms, s.tool_calls, s.tool_errors,
		       s.system_prompt, s.parent_session_id, s.agent_instance_id,
		       COALESCE(ai.spec_name, '') as agent_spec_name
		FROM sessions s
		LEFT JOIN agent_instances ai ON s.agent_instance_id = ai.id
		WHERE s.parent_session_id = ?
		ORDER BY s.created_at DESC
	`, parentSessionID)
	if err != nil {
		return nil, fmt.Errorf("store: list children: %w", err)
	}
	defer rows.Close()

	var children []SessionSummary
	for rows.Next() {
		var createdStr, updatedStr string
		var parentID, agentInstID sql.NullString
		var sum SessionSummary
		if err := rows.Scan(
			&sum.ID, &sum.ModelID, &sum.Provider,
			&createdStr, &updatedStr, &sum.Status,
			&sum.MessageCount, &sum.InputTokens, &sum.OutputTokens,
			&sum.TotalTokens, &sum.Cost, &sum.DurationMs,
			&sum.ToolCalls, &sum.ToolErrors,
			&sum.SystemPrompt, &parentID, &agentInstID,
			&sum.AgentSpecName,
		); err != nil {
			return nil, fmt.Errorf("store: scan child: %w", err)
		}
		sum.CreatedAt, _ = time.Parse(time.RFC3339, createdStr)
		sum.UpdatedAt, _ = time.Parse(time.RFC3339, updatedStr)
		sum.ParentSessionID = parentID.String
		sum.AgentInstanceID = agentInstID.String
		children = append(children, sum)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return children, nil
}

func nullInt(v int) sql.NullInt64 {
	if v == 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: int64(v), Valid: true}
}

func nullInt64(v int64) sql.NullInt64 {
	if v == 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: v, Valid: true}
}

// Helpers

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}

// maxTitleRunes caps the derived session title length.
const maxTitleRunes = 80

// bashHistoryPrefix, bashHistoryInfix, and bashHistorySuffix delimit the
// synthetic user message format persisted for inline "!" bash commands:
// "Ran `<cmd>`\n\n```\n<output>\n```" (matching parseBashHistoryMessage).
const (
	bashHistoryPrefix = "Ran `"
	bashHistoryInfix  = "`\n\n```\n"
	bashHistorySuffix = "\n```"
)

func isBashHistoryMessage(content string) bool {
	rest, ok := strings.CutPrefix(content, bashHistoryPrefix)
	if !ok {
		return false
	}
	_, body, ok := strings.Cut(rest, bashHistoryInfix)
	if !ok {
		return false
	}
	_, ok = strings.CutSuffix(body, bashHistorySuffix)
	return ok
}

func formatSessionTitle(content string) string {
	title := strings.Join(strings.Fields(content), " ")
	if title == "" {
		return ""
	}
	runes := []rune(title)
	if len(runes) > maxTitleRunes {
		title = strings.TrimSpace(string(runes[:maxTitleRunes])) + "…"
	}
	return title
}

// sessionTitle derives a human-meaningful title from the session's first
// non-bash user message: whitespace-collapsed (so the first line and any wrap
// survive) and truncated to maxTitleRunes runes. Inline "!" bash messages are
// skipped whenever a regular user prompt exists, and used as a fallback only
// when no regular user message is present. Returns "" when there is no user
// message yet.
func sessionTitle(messages []chat.ChatMessage) string {
	fallback := ""
	for _, m := range messages {
		if m.Role != chat.ChatRoleUser {
			continue
		}
		if isBashHistoryMessage(m.Content) {
			if fallback == "" {
				fallback = formatSessionTitle(m.Content)
			}
			continue
		}
		if title := formatSessionTitle(m.Content); title != "" {
			return title
		}
	}
	return fallback
}

func encodeToolCalls(calls []chat.ChatToolCall) string {
	if len(calls) == 0 {
		return ""
	}
	data, _ := json.Marshal(calls)
	return string(data)
}

func decodeToolCalls(jsonStr string) []chat.ChatToolCall {
	if jsonStr == "" {
		return nil
	}
	var calls []chat.ChatToolCall
	if err := json.Unmarshal([]byte(jsonStr), &calls); err != nil {
		return nil
	}
	return calls
}

func encodeToolResult(result *chat.ToolResultMetadata) string {
	if result == nil {
		return ""
	}
	b, err := json.Marshal(result)
	if err != nil {
		return ""
	}
	return string(b)
}

func decodeToolResult(jsonStr string) *chat.ToolResultMetadata {
	if jsonStr == "" {
		return nil
	}
	var result chat.ToolResultMetadata
	if err := json.Unmarshal([]byte(jsonStr), &result); err != nil {
		return nil
	}
	return &result
}

// encodeAttachments serialises a message's inline attachments (images etc.)
// as a JSON array for the messages.attachments column. Empty/nil encodes as
// "" so pre-migration rows and attachment-free messages are indistinguishable.
func encodeAttachments(attachments []chat.ChatAttachment) string {
	if len(attachments) == 0 {
		return ""
	}
	data, err := json.Marshal(attachments)
	if err != nil {
		return ""
	}
	return string(data)
}

func decodeAttachments(jsonStr string) []chat.ChatAttachment {
	if jsonStr == "" {
		return nil
	}
	var attachments []chat.ChatAttachment
	if err := json.Unmarshal([]byte(jsonStr), &attachments); err != nil {
		return nil
	}
	return attachments
}

// calculateCost estimates session cost from usage and model pricing via the
// shared chat.CalculateCost helper so persisted costs match live metrics.
func calculateCost(cfg config.ModelConfig, usage chat.ChatUsage) float64 {
	return chat.CalculateCost(cfg.Cost, usage)
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}
