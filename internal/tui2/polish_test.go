package tui2

import (
	"strings"
	"testing"
	"time"

	tauchat "github.com/samcharles93/tau/internal/chat"
)

// Tests for the four tui2 micro-interaction issues landed together:
// #252 (tool-row flash), #251 (completion acknowledgment), #249 (new-output
// pill), #250 (cursor focus/blink).

func TestFlashToolMarksRowAndDecaysOnTick(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.width = 80
	m.tools = []toolState{
		{id: "t1", name: "read", status: "done"},
		{id: "t2", name: "grep", status: "done"},
	}

	m.focusNextTool(-1)
	if m.flashToolID != m.tools[m.focusedTool].id {
		t.Fatalf("flashToolID = %q, want the newly focused row %q", m.flashToolID, m.tools[m.focusedTool].id)
	}
	if m.flashFrames != toolFlashTicks {
		t.Fatalf("flashFrames = %d, want %d", m.flashFrames, toolFlashTicks)
	}
	flashed, _ := m.renderToolGroupBox(m.tools, "", m.focusedTool, m.width)
	// Peak flash frame uses Warm Ochre (#D19A66 -> 209;154;102) bold highlight
	// rather than harsh SGR reverse video.
	if !strings.Contains(flashed, "38;2;209;154;102") {
		t.Fatalf("flashed row missing eased Warm Ochre highlight: %q", flashed)
	}
	if strings.Contains(flashed, "\x1b[1;7m") {
		t.Fatalf("flashed row should not use harsh reverse video: %q", flashed)
	}

	// The flash rides the shared tick and settles back to the plain focused
	// row rather than needing a timer of its own.
	for range toolFlashTicks {
		m.handleResultMsg(tickMsg{})
	}
	if m.flashFrames != 0 {
		t.Fatalf("flashFrames = %d after %d ticks, want 0", m.flashFrames, toolFlashTicks)
	}
	if m.toolFlashing(m.tools[m.focusedTool].id) {
		t.Fatal("row still flashing after the countdown expired")
	}
	settled, _ := m.renderToolGroupBox(m.tools, "", m.focusedTool, m.width)
	if flashed == settled {
		t.Fatal("flashed row was indistinguishable from settled row")
	}
}

func TestStartTickSharesOneChain(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)

	if cmd := m.startTick(); cmd == nil {
		t.Fatal("expected a tick Cmd when no chain is running")
	}
	if !m.tickRunning {
		t.Fatal("tickRunning should be true once a chain is started")
	}
	if cmd := m.startTick(); cmd != nil {
		t.Fatal("expected a second startTick to join the running chain, got a new one")
	}

	// With nothing left to animate, the tick stops and releases the chain.
	m.handleResultMsg(tickMsg{})
	if m.tickRunning {
		t.Fatal("tickRunning should clear once nothing is animating")
	}
}

func TestCompletionShowsDoneAcknowledgmentThenSettles(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.width = 100
	m.handleChatEvent(tauchat.ChatResponseStartedEvent{})
	m.handleChatEvent(tauchat.ChatResponseCompletedEvent{})

	if m.doneFrames != doneTicks {
		t.Fatalf("doneFrames = %d, want %d after a clean completion", m.doneFrames, doneTicks)
	}
	if !strings.Contains(stripANSI(m.computeStatusBar()), "Done in") {
		t.Fatalf("status bar = %q, want the completion acknowledgment", stripANSI(m.computeStatusBar()))
	}

	for range doneTicks {
		m.handleResultMsg(tickMsg{})
	}
	plain := stripANSI(m.computeStatusBar())
	if strings.Contains(plain, "Done in") {
		t.Fatalf("status bar = %q, acknowledgment should have expired", plain)
	}
	if !strings.Contains(plain, "Ready") {
		t.Fatalf("status bar = %q, want Ready after the acknowledgment", plain)
	}
}

func TestCancelledTurnDoesNotShowDoneAcknowledgment(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.width = 100
	m.handleChatEvent(tauchat.ChatResponseStartedEvent{})
	m.handleChatEvent(tauchat.ChatResponseCancelledEvent{})

	if m.doneFrames != 0 {
		t.Fatalf("doneFrames = %d, want 0 after a cancelled turn", m.doneFrames)
	}
	plain := stripANSI(m.computeStatusBar())
	if strings.Contains(plain, "Done in") || !strings.Contains(plain, "Cancelled") {
		t.Fatalf("status bar = %q, want Cancelled and no Done acknowledgment", plain)
	}
}

func TestNewOutputPillOnlyWhileScrolledUp(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.width = 80
	lines := make([]string, 60)
	for i := range lines {
		lines[i] = "line"
	}
	m.viewport.SetHeight(10)
	m.viewport.SetContentLines(lines)

	if m.autoFollow {
		m.autoFollow = false
	}
	m.viewport.GotoTop()
	pill := stripANSI(m.newOutputPillView())
	if !strings.Contains(pill, "new") {
		t.Fatalf("pill = %q, want a new-output indicator while scrolled up", pill)
	}
	if got := m.newLinesBelow(); got != 50 {
		t.Fatalf("newLinesBelow = %d, want 50", got)
	}

	// Reaching the bottom clears it.
	m.viewport.GotoBottom()
	m.autoFollow = true
	if pill := m.newOutputPillView(); pill != "" {
		t.Fatalf("pill = %q, want none at the live tail", pill)
	}

	// Narrow terminals drop the badge rather than covering the message.
	m.autoFollow = false
	m.viewport.GotoTop()
	m.width = newOutputPillMinWidth - 1
	if pill := m.newOutputPillView(); pill != "" {
		t.Fatalf("pill = %q, want none on a narrow terminal", pill)
	}
}

func TestCursorStyleFollowsWindowFocus(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	ln := []rune("ab")

	focused := renderInputChunk(ln, 0, len(ln), inputStyle, m.cursorStyle(), true, 0, false, 0, 0)
	if !strings.Contains(focused, "48;2;128;134;150") {
		t.Fatalf("focused cursor = %q, want a filled block", focused)
	}

	m.focused = false
	blurred := renderInputChunk(ln, 0, len(ln), inputStyle, m.cursorStyle(), true, 0, false, 0, 0)
	if strings.Contains(blurred, "48;2;128;134;150") {
		t.Fatalf("blurred cursor = %q, want no filled block", blurred)
	}
	if !strings.Contains(blurred, ";4m") {
		t.Fatalf("blurred cursor = %q, want an underline outline", blurred)
	}
}

// TestBashOnlyCommandClearsBusyStatus covers a "!" command, which runs
// outside the turn loop: nothing follows it to clear the busy state its tool
// events raise, so the status bar used to sit on "Processing" (with a Ctrl+C
// Stop hint) until the next real turn.
func TestBashOnlyCommandClearsBusyStatus(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.width = 100
	m.bashRunning = true
	m.bashCallID = "bash-1"

	m.handleChatEvent(tauchat.ChatToolExecutionStartedEvent{CallID: "bash-1", ToolName: "shell"})
	m.handleChatEvent(tauchat.ChatToolExecutionCompletedEvent{CallID: "bash-1", ToolName: "shell"})

	if m.bashRunning {
		t.Fatal("bashRunning should be false once the bash call completes")
	}
	if m.agentState != agentReady {
		t.Fatalf("agentState = %v, want agentReady after a bash-only command", m.agentState)
	}
	plain := stripANSI(m.computeStatusBar())
	if strings.Contains(plain, "Ctrl+C Stop") || !strings.Contains(plain, "Ready") {
		t.Fatalf("status bar = %q, want Ready with no interrupt hint", plain)
	}
}

// TestBashInsideTurnKeepsProcessing guards the other side of the same
// branch: a bash call that happens during a real turn must not drop the bar
// back to Ready while the agent is still working.
func TestBashInsideTurnKeepsProcessing(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.width = 100
	m.handleChatEvent(tauchat.ChatResponseStartedEvent{})
	m.bashRunning = true
	m.bashCallID = "bash-2"

	m.handleChatEvent(tauchat.ChatToolExecutionStartedEvent{CallID: "bash-2", ToolName: "shell"})
	m.handleChatEvent(tauchat.ChatToolExecutionCompletedEvent{CallID: "bash-2", ToolName: "shell"})

	if m.agentState != agentProcessing {
		t.Fatalf("agentState = %v, want agentProcessing inside a live turn", m.agentState)
	}
}

func TestFormatTurnElapsed(t *testing.T) {
	cases := map[time.Duration]string{
		400 * time.Millisecond:  "0.4s",
		1490 * time.Millisecond: "1.4s",
		9500 * time.Millisecond: "9.5s",
		12 * time.Second:        "12s",
		67 * time.Second:        "1:07",
	}
	for d, want := range cases {
		if got := formatTurnElapsed(d); got != want {
			t.Errorf("formatTurnElapsed(%v) = %q, want %q", d, got, want)
		}
	}
}
