package tui2

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"

	"github.com/samcharles93/tau/internal/agent/tools"
	tauchat "github.com/samcharles93/tau/internal/chat"
	tauconfig "github.com/samcharles93/tau/internal/config"
	"github.com/samcharles93/tau/internal/eventbus"
	"github.com/samcharles93/tau/internal/metrics"
)

func TestModeBadgeCaretFlipsAndIsClickable(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	idle := stripANSI(m.renderInputArea())
	if !strings.Contains(idle, "╭ chat ▾ ─") {
		t.Fatalf("idle input box missing down caret '╭ chat ▾ ─':\n%s", idle)
	}

	// Clicking directly on the trailing caret cell inside modeBadge bounds opens
	// the popover and flips the caret to "▴".
	geom := m.computeLayout()
	caretX := geom.modeBadgeEndX - 2
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: caretX, Y: geom.inputStartY})
	if m.modeMenu == nil {
		t.Fatalf("clicking caret at X=%d (badge [%d,%d)) did not open modeMenu", caretX, geom.modeBadgeStartX, geom.modeBadgeEndX)
	}
	open := stripANSI(m.renderInputArea())
	if !strings.Contains(open, "╭ chat ▴ ─") {
		t.Fatalf("open input box missing up caret '╭ chat ▴ ─':\n%s", open)
	}
}

func TestModeMenuWheelScrollsWithoutScrollingViewport(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	for i := range 60 {
		m.appendMessage("user", fmt.Sprintf("line %02d", i))
	}
	m.View()
	m.viewport.GotoBottom()
	startOffset := m.viewport.YOffset()

	m.openModeMenu()
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 5, Y: 20})
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 5, Y: 20})
	if m.modeMenu.selected != 2 {
		t.Fatalf("modeMenu.selected = %d, want 2 after 2 wheel-down steps", m.modeMenu.selected)
	}
	if m.viewport.YOffset() != startOffset {
		t.Fatalf("viewport scrolled while modeMenu open: %d != %d", m.viewport.YOffset(), startOffset)
	}
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp, X: 5, Y: 20})
	if m.modeMenu.selected != 1 {
		t.Fatalf("modeMenu.selected = %d, want 1 after wheel-up", m.modeMenu.selected)
	}
}

func TestSessionTreeOverlayWheelAndClick(t *testing.T) {
	rt := &fakeRuntime{}
	m := newTestModel(rt, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	for i := range 60 {
		m.appendMessage("user", fmt.Sprintf("line %02d", i))
	}
	m.View()
	m.viewport.GotoBottom()
	startOffset := m.viewport.YOffset()

	now := time.Now()
	m.sessionSummaries = []tauchat.SessionSummary{
		{ID: "sess-1", Title: "First", UpdatedAt: now},
		{ID: "sess-2", Title: "Second", UpdatedAt: now.Add(-time.Minute)},
		{ID: "sess-3", Title: "Third", UpdatedAt: now.Add(-2 * time.Minute)},
	}
	m.sessionTreeOverlay = &sessionTreeState{}

	// Wheel down moves selection without scrolling viewport.
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 50, Y: 15})
	if m.sessionTreeOverlay.selected != 1 {
		t.Fatalf("sessionTreeOverlay.selected = %d, want 1", m.sessionTreeOverlay.selected)
	}
	if m.viewport.YOffset() != startOffset {
		t.Fatalf("viewport scrolled while session tree open: %d != %d", m.viewport.YOffset(), startOffset)
	}

	// Click on the third row loads sess-3 and closes the overlay.
	_, bx, by, _, rowForBoxLine := m.sessionTreeLayout()
	targetLine := -1
	for lineIdx, rowIdx := range rowForBoxLine {
		if rowIdx == 2 {
			targetLine = lineIdx
			break
		}
	}
	if targetLine < 0 {
		t.Fatalf("rowForBoxLine missing row 2: %v", rowForBoxLine)
	}
	_, cmd := m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: bx + 4, Y: by + targetLine})
	drainCmd(cmd)
	if m.sessionTreeOverlay != nil {
		t.Fatal("clicking session row should close session tree")
	}
	if len(rt.sent) != 1 {
		t.Fatalf("sent %d commands, want 1 LoadSessionCommand", len(rt.sent))
	}
	loadCmd, ok := rt.sent[0].(tauchat.LoadSessionCommand)
	if !ok || loadCmd.SessionID != "sess-3" {
		t.Fatalf("sent command = %#v, want LoadSessionCommand{SessionID: sess-3}", rt.sent[0])
	}

	// Click outside closes the session tree.
	m.sessionTreeOverlay = &sessionTreeState{}
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 0, Y: 0})
	if m.sessionTreeOverlay != nil {
		t.Fatal("clicking outside should close session tree")
	}
}

func TestDiffAndChildTranscriptViewerWheelAndOutsideClick(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	for i := range 60 {
		m.appendMessage("user", fmt.Sprintf("line %02d", i))
	}
	m.View()
	m.viewport.GotoBottom()
	startOffset := m.viewport.YOffset()

	// Diff viewer: wheel scrolls diff viewport, not background; click outside closes.
	var oldLines, newLines []string
	for i := range 60 {
		oldLines = append(oldLines, fmt.Sprintf("old line %02d", i))
		newLines = append(newLines, fmt.Sprintf("new line %02d", i))
	}
	m.openDiffViewer(toolState{
		id:   "edit-1",
		name: "edit",
		details: tools.DiffDetails{
			Path:       "main.go",
			OldContent: strings.Join(oldLines, "\n"),
			NewContent: strings.Join(newLines, "\n"),
		},
	})
	if m.diffViewer == nil {
		t.Fatal("expected diffViewer to open")
	}
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 50, Y: 15})
	if m.diffViewer.viewport.YOffset() == 0 {
		t.Fatal("expected wheel down to scroll diffViewer viewport")
	}
	if m.viewport.YOffset() != startOffset {
		t.Fatalf("background viewport scrolled while diffViewer open: %d != %d", m.viewport.YOffset(), startOffset)
	}
	_, bx, by := m.diffViewerLayout()
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: bx + 2, Y: by + 2})
	if m.diffViewer == nil {
		t.Fatal("click inside diffViewer should keep it open")
	}
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 0, Y: 0})
	if m.diffViewer != nil {
		t.Fatal("click outside diffViewer should close it")
	}

	// Child transcript viewer: wheel scrolls overlay viewport; click outside closes.
	vp := viewport.New(viewport.WithWidth(60), viewport.WithHeight(10))
	vp.SetContent(strings.Join(newLines, "\n"))
	m.childTranscriptViewer = &childTranscriptViewerState{
		title:    "agent research#abc",
		viewport: vp,
	}
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 50, Y: 15})
	if m.childTranscriptViewer.viewport.YOffset() == 0 {
		t.Fatal("expected wheel down to scroll childTranscriptViewer viewport")
	}
	if m.viewport.YOffset() != startOffset {
		t.Fatalf("background viewport scrolled while childTranscriptViewer open: %d != %d", m.viewport.YOffset(), startOffset)
	}
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 0, Y: 0})
	if m.childTranscriptViewer != nil {
		t.Fatal("click outside childTranscriptViewer should close it")
	}
}

func TestCompletionsWheelAndClickAcceptsRow(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	for i := range 60 {
		m.appendMessage("user", fmt.Sprintf("line %02d", i))
	}
	m.View()
	m.viewport.GotoBottom()
	startOffset := m.viewport.YOffset()

	m.input = "/"
	m.inputCursor = 1
	m.syncCompletionSelection()

	rows, _, ok := m.completionsVisible()
	if !ok || len(rows) < 2 {
		t.Fatalf("expected visible completions for '/', got ok=%v len=%d", ok, len(rows))
	}

	// Wheel down moves compSelected without scrolling viewport.
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 50, Y: 15})
	if m.compSelected != 1 {
		t.Fatalf("compSelected = %d, want 1", m.compSelected)
	}
	if m.viewport.YOffset() != startOffset {
		t.Fatalf("viewport scrolled while completions open: %d != %d", m.viewport.YOffset(), startOffset)
	}

	// Narrow to "/hel" so clicking row 0 accepts /help and opens helpOverlay.
	m.input = "/hel"
	m.inputCursor = 4
	m.syncCompletionSelection()
	rows, _, ok = m.completionsVisible()
	if !ok || len(rows) == 0 {
		t.Fatal("expected /help completion row")
	}
	_, bx, by, rowForBoxLine := m.completionsOverlayLayout(rows)
	targetLine := -1
	for lineIdx, rowIdx := range rowForBoxLine {
		if rowIdx == 0 {
			targetLine = lineIdx
			break
		}
	}
	if targetLine < 0 {
		t.Fatalf("rowForBoxLine missing row 0: %v", rowForBoxLine)
	}
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: bx + 4, Y: by + targetLine})
	if m.helpOverlay == nil {
		t.Fatal("clicking /help completion row should accept and run /help")
	}
}

func TestNewOutputPillClickJumpsToBottom(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	for i := range 80 {
		m.appendMessage("user", fmt.Sprintf("msg %02d", i))
	}
	m.View()
	m.viewport.ScrollUp(10)
	m.autoFollow = false

	geom := m.computeLayout()
	if geom.newOutputPillY < 0 || geom.newOutputPillStartX < 0 {
		t.Fatalf("expected visible new-output pill bounds, got y=%d [%d,%d)", geom.newOutputPillY, geom.newOutputPillStartX, geom.newOutputPillEndX)
	}

	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: geom.newOutputPillStartX + 2, Y: geom.newOutputPillY})
	if !m.autoFollow || !m.viewport.AtBottom() {
		t.Fatalf("clicking new-output pill did not jump to bottom: autoFollow=%v atBottom=%v", m.autoFollow, m.viewport.AtBottom())
	}
}

func TestCommittedReasoningBlockClickTogglesCollapse(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.showReasoning = true
	m.reasoning = "detailed step-by-step reasoning trace"
	m.streaming = "Final answer."
	m.finalizeResponse("msg-1")

	if len(m.committedReasoning) != 1 || !m.committedReasoning[0].collapsed {
		t.Fatalf("expected 1 collapsed committed reasoning block, got %+v", m.committedReasoning)
	}

	geom := m.computeLayout()
	clickY := geom.viewportStartY + m.committedReasoning[0].lineIdx
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 4, Y: clickY})
	m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: 4, Y: clickY})
	if m.committedReasoning[0].collapsed {
		t.Fatal("clicking collapsed reasoning block should expand it")
	}
	if !strings.Contains(stripANSI(strings.Join(m.renderedLines, "\n")), "detailed step-by-step") {
		t.Fatal("expanded reasoning text missing from renderedLines")
	}

	geom = m.computeLayout()
	clickY = geom.viewportStartY + m.committedReasoning[0].lineIdx
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 4, Y: clickY})
	m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: 4, Y: clickY})
	if !m.committedReasoning[0].collapsed {
		t.Fatal("second click on reasoning block should collapse it back")
	}
}

func TestStatusBarContextAndStopHintClicksPreserveDrag(t *testing.T) {
	bus := eventbus.New()
	t.Cleanup(bus.Close)
	tracker := metrics.NewUsageTracker(bus.Client("usage"))
	t.Cleanup(tracker.Close)
	pub := eventbus.Publish[tauchat.MetricEvent](bus.Client("coordinator"))
	pub.Publish(tauchat.MetricEvent{
		Category: tauchat.MetricCategoryLLM,
		Name:     "llm.response",
		Value:    34_000,
		Labels: map[string]string{
			"prompt_tokens":     "33900",
			"completion_tokens": "100",
		},
		SessionID: "sess",
	})
	for range 100 {
		if totals := tracker.Snapshot("sess"); totals != nil && totals.TotalTokens == 34_000 {
			break
		}
		time.Sleep(time.Millisecond)
	}

	rt := &fakeRuntime{}
	models := []tauchat.ChatModelRef{
		{ID: "zai-glm-5-4", Provider: "mistral", Config: tauconfig.ModelConfig{ContextWindow: 1_000_000}},
	}
	m := newModel(t.Context(), rt, nil, "sess", "zai-glm-5-4", "mistral", models, nil, nil, "peek", "", false, tracker, false)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m.View()

	geom := m.computeLayout()
	if geom.ctxPctStartX < 0 || geom.ctxPctEndX <= geom.ctxPctStartX {
		t.Fatalf("expected ctx N%% bounds in status bar, got [%d,%d) in %q", geom.ctxPctStartX, geom.ctxPctEndX, stripANSI(m.computeStatusBar()))
	}

	// Plain click on "ctx 3%" dispatches /context (ContextUsageCommand).
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: geom.ctxPctStartX + 1, Y: geom.statusY})
	_, cmd := m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: geom.ctxPctStartX + 1, Y: geom.statusY})
	drainCmd(cmd)
	if len(rt.sent) != 1 {
		t.Fatalf("sent %d commands after ctx click, want 1", len(rt.sent))
	}
	if _, ok := rt.sent[0].(tauchat.ContextUsageCommand); !ok {
		t.Fatalf("sent command = %T, want ContextUsageCommand", rt.sent[0])
	}

	// Drag-select across "ctx 3%" keeps selection and does not dispatch /context.
	rt.sent = nil
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: geom.ctxPctStartX, Y: geom.statusY})
	m.Update(tea.MouseMotionMsg{Button: tea.MouseLeft, X: geom.ctxPctEndX, Y: geom.statusY})
	_, cmd = m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: geom.ctxPctEndX, Y: geom.statusY})
	drainCmd(cmd)
	if len(rt.sent) != 0 {
		t.Fatalf("drag across ctx %% must not dispatch command, got %#v", rt.sent)
	}
	if !m.statusSel.armed() {
		t.Fatal("drag across ctx %% should preserve status selection")
	}

	// Plain click on "Ctrl+C Stop" while busy cancels the active turn.
	m.agentState = agentStreaming
	geom = m.computeLayout()
	if geom.stopHintStartX < 0 || geom.stopHintEndX <= geom.stopHintStartX {
		t.Fatalf("expected 'Ctrl+C Stop' bounds while streaming, got [%d,%d) in %q", geom.stopHintStartX, geom.stopHintEndX, stripANSI(m.computeStatusBar()))
	}
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: geom.stopHintStartX + 2, Y: geom.statusY})
	_, cmd = m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: geom.stopHintStartX + 2, Y: geom.statusY})
	drainCmd(cmd)
	if len(rt.sent) != 1 {
		t.Fatalf("sent %d commands after Stop click, want 1", len(rt.sent))
	}
	if _, ok := rt.sent[0].(tauchat.CancelChatRequestCommand); !ok {
		t.Fatalf("sent command = %T, want CancelChatRequestCommand", rt.sent[0])
	}
}
