package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestCodemodeStreamsProgressPerCall(t *testing.T) {
	policy := &stubPolicy{
		failures: map[string]error{"shell": errors.New("command not allowed")},
		replies:  map[string]string{"read": "file text"},
	}
	tool := newTestCodemodeTool(t, codemodeTestConfig(), policy)
	bridge := &logRecordingBridge{}

	code := `{"code":"await tools.read({path: \"a\"}); try { await tools.shell({command: \"x\"}); } catch (e) {}"}`
	res, err := tool.Execute(context.Background(), json.RawMessage(code), bridge)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if res.IsError {
		t.Fatalf("script failed: %s", res.Content)
	}

	bridge.mu.Lock()
	lines := append([]string(nil), bridge.logs...)
	bridge.mu.Unlock()

	if len(lines) != 2 {
		t.Fatalf("want one progress line per call, got %v", lines)
	}
	joined := strings.Join(lines, "|")
	if !strings.Contains(joined, "✓ read") {
		t.Fatalf("missing the successful call line: %v", lines)
	}
	if !strings.Contains(joined, "✗ shell") || !strings.Contains(joined, "command not allowed") {
		t.Fatalf("missing the failed call line: %v", lines)
	}

	// The live stream and the final details must agree, or the TUI would show
	// one thing while running and something else afterwards.
	details, ok := res.Details.(CodemodeDetails)
	if !ok {
		t.Fatalf("want CodemodeDetails, got %T", res.Details)
	}
	if len(details.Calls) != 2 {
		t.Fatalf("want 2 calls in details, got %d", len(details.Calls))
	}
	for i, call := range details.Calls {
		if !strings.HasPrefix(lines[i], strings.SplitN(call.Line(), " (", 2)[0]) {
			t.Fatalf("progress line %q does not match details line %q", lines[i], call.Line())
		}
	}
}

func TestCodemodeCallLine(t *testing.T) {
	cases := []struct {
		call CodemodeCall
		want string
	}{
		{CodemodeCall{Name: "read", Status: "ok", DurationMs: 12}, "✓ read (12ms)"},
		{CodemodeCall{Name: "shell", Status: "error", DurationMs: 30, Error: "blocked\nsecond line"}, "✗ shell (30ms): blocked"},
		{CodemodeCall{Name: "grep", Status: "cancelled"}, "⊘ grep (0ms)"},
	}
	for _, tc := range cases {
		if got := tc.call.Line(); got != tc.want {
			t.Fatalf("Line() = %q, want %q", got, tc.want)
		}
	}
}
