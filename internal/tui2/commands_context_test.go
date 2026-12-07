package tui2

import (
	"strings"
	"testing"
	"time"

	tauchat "github.com/samcharles93/tau/internal/chat"
)

func TestCmdContextSendsCommand(t *testing.T) {
	rt := &fakeRuntime{}
	m := newTestModel(rt, nil)

	cmd := m.cmdContext("")
	if cmd == nil {
		t.Fatal("expected non-nil Cmd")
	}
	drainCmd(cmd)
	if len(rt.sent) != 1 {
		t.Fatalf("sent %d commands, want 1", len(rt.sent))
	}
	ctxCmd, ok := rt.sent[0].(tauchat.ContextUsageCommand)
	if !ok {
		t.Fatalf("sent = %T, want ContextUsageCommand", rt.sent[0])
	}
	if ctxCmd.SessionID != m.sessionID {
		t.Errorf("SessionID = %q, want %q", ctxCmd.SessionID, m.sessionID)
	}
	if ctxCmd.RequestedAt.IsZero() {
		t.Error("RequestedAt should be set")
	}
}

func TestContextCommandRegistered(t *testing.T) {
	entry, ok := slashIndex["context"]
	if !ok {
		t.Fatal("slashIndex missing /context")
	}
	if entry.run == nil {
		t.Error("/context has nil run")
	}
}

func TestContextUsageText(t *testing.T) {
	e := tauchat.ContextUsageEvent{
		SessionID: "s1",
		Parts: []tauchat.ContextUsagePart{
			{Name: "Messages", Tokens: 73700},
			{Name: "Tool schemas", Tokens: 16800},
			{Name: "context files", Tokens: 6900},
			{Name: "skills", Tokens: 10000},
			{Name: "agent", Tokens: 2900},
		},
		Total:         120000,
		ContextWindow: 400000,
		Exact:         true,
		OccurredAt:    time.Now().UTC(),
	}
	text := contextUsageText(e)
	for _, want := range []string{
		"Context: 120.0k / 400.0k ( 30.0%)",
		"Messages",
		"73.7k",
		"Tool schemas",
		"16.8k",
		"context files",
		"6.9k",
		"skills",
		"10.0k",
		"agent",
		"2.9k",
		"Free space",
		"280.0k",
		"reported by the last API call",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("contextUsageText missing %q:\n%s", want, text)
		}
	}
}

func TestContextUsageTextEstimatedAndUnknownWindow(t *testing.T) {
	e := tauchat.ContextUsageEvent{
		SessionID: "s2",
		Parts:     []tauchat.ContextUsagePart{{Name: "Messages", Tokens: 204}, {Name: "System prompt", Tokens: 177}},
		Total:     381,
		Exact:     false,
	}
	text := contextUsageText(e)
	if !strings.Contains(text, "context window unknown") {
		t.Errorf("expected unknown-window header, got:\n%s", text)
	}
	if !strings.Contains(text, "estimates") {
		t.Errorf("expected estimate disclaimer, got:\n%s", text)
	}
	if strings.Contains(text, "Free space") {
		t.Errorf("no free-space row without a context window, got:\n%s", text)
	}
}
