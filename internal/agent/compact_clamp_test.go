package agent

import (
	"strings"
	"testing"

	"github.com/samcharles93/tau/internal/chat"
)

func TestClampToolResultsForCompaction(t *testing.T) {
	long := strings.Repeat("x", compactionToolResultChars+500)
	messages := []chat.ChatMessage{
		{Role: chat.ChatRoleUser, Content: long},
		{Role: chat.ChatRoleTool, Content: long},
		{Role: chat.ChatRoleTool, Content: "short result"},
		{Role: chat.ChatRoleAssistant, Content: long},
	}

	got := clampToolResultsForCompaction(messages)

	if len(got) != len(messages) {
		t.Fatalf("message count changed: %d", len(got))
	}
	if got[0].Content != long {
		t.Fatal("user messages must reach the summariser intact")
	}
	if got[3].Content != long {
		t.Fatal("assistant messages must reach the summariser intact")
	}
	if len(got[1].Content) > compactionToolResultChars+200 {
		t.Fatalf("tool result was not clamped: %d bytes", len(got[1].Content))
	}
	if !strings.Contains(got[1].Content, "characters truncated for the summary") {
		t.Fatalf("clamped result should say what it dropped:\n%s", got[1].Content[len(got[1].Content)-120:])
	}
	if got[2].Content != "short result" {
		t.Fatal("a short tool result must be left alone")
	}
	if messages[1].Content != long {
		t.Fatal("clamping must not mutate the caller's messages")
	}
}
