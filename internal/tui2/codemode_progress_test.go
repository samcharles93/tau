package tui2

import (
	"strings"
	"testing"

	tauchat "github.com/samcharles93/tau/internal/chat"
)

// TestCodemodeLiveProgressWhileRunning drives the real event handlers with the
// chunks the codemode tool streams while a script runs, and checks the running
// row shows the latest nested call instead of sitting frozen.
func TestCodemodeLiveProgressWhileRunning(t *testing.T) {
	m := newProgressTestModel()

	m.handleChatEvent(tauchat.ChatToolExecutionStartedEvent{
		CallID:   "call-1",
		ToolName: "codemode",
		Summary:  "fan out over three files",
	})
	m.handleChatEvent(tauchat.ChatToolOutputEvent{CallID: "call-1", Chunk: "✓ read (3ms)"})
	m.handleChatEvent(tauchat.ChatToolOutputEvent{CallID: "call-1", Chunk: "✓ read (5ms)"})
	m.handleChatEvent(tauchat.ChatToolOutputEvent{CallID: "call-1", Chunk: "✗ shell (30ms): blocked by plugin"})

	running := m.renderToolBox(m.tools[0], false, 1, 100)
	if !strings.Contains(running, "✗ shell (30ms): blocked by plugin") {
		t.Fatalf("running row should show the latest nested call:\n%s", running)
	}
	if strings.Contains(running, "✓ read (3ms)") {
		t.Fatalf("running row should show the tail, not the first line:\n%s", running)
	}

	// Once the call completes the rollup takes over, so the row stops showing
	// a stale per-call line.
	m.handleChatEvent(tauchat.ChatToolExecutionCompletedEvent{
		CallID:        "call-1",
		ToolName:      "codemode",
		ResultSummary: "alpha,beta,gamma",
		Details:       codemodeTestDetails(),
	})
	done := m.renderToolBox(m.tools[0], false, 1, 100)
	if !strings.Contains(done, "3 calls") {
		t.Fatalf("completed row should show the rollup:\n%s", done)
	}
	if strings.Contains(done, "✗ shell") {
		t.Fatalf("completed row should not keep the live tail:\n%s", done)
	}
}

// TestCodemodeProgressChunksDoNotLeakToOtherTools checks a chunk only lands on
// the call it belongs to.
func TestCodemodeProgressChunksDoNotLeakToOtherTools(t *testing.T) {
	m := newProgressTestModel()

	m.handleChatEvent(tauchat.ChatToolExecutionStartedEvent{CallID: "a", ToolName: "read"})
	m.handleChatEvent(tauchat.ChatToolExecutionStartedEvent{CallID: "b", ToolName: "codemode"})
	m.handleChatEvent(tauchat.ChatToolOutputEvent{CallID: "b", Chunk: "✓ read (1ms)"})

	for _, tool := range m.tools {
		if tool.id == "a" && len(tool.tailLines) != 0 {
			t.Fatalf("codemode chunk leaked into the read row: %v", tool.tailLines)
		}
		if tool.id == "b" && len(tool.tailLines) == 0 {
			t.Fatal("codemode row should have received the chunk")
		}
	}
}

// newProgressTestModel is the smallest model the tool-event reducers need.
func newProgressTestModel() *model {
	return &model{
		width:       120,
		height:      40,
		focusedTool: -1,
		agentState:  agentRunningTool,
	}
}
