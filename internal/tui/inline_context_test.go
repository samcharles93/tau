package tui

import (
	"testing"

	tauchat "github.com/samcharles93/tau/internal/chat"
)

func TestHandleContextCommandSendsCommand(t *testing.T) {
	c, rt := newTestChat(t)

	c.handleContextCommand("")
	cmd, ok := rt.last().(tauchat.ContextUsageCommand)
	if !ok {
		t.Fatalf("last command = %T, want ContextUsageCommand", rt.last())
	}
	if cmd.SessionID != c.sid() {
		t.Errorf("SessionID = %q, want %q", cmd.SessionID, c.sid())
	}
	if cmd.RequestedAt.IsZero() {
		t.Error("RequestedAt should be set")
	}
}

func TestContextInCommandTable(t *testing.T) {
	entry, ok := slashByName["context"]
	if !ok {
		t.Fatal("slashByName missing /context")
	}
	if entry.run == nil {
		t.Error("/context has nil run")
	}
}
