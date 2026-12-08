package tui2

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	tauchat "github.com/samcharles93/tau/internal/chat"
)

func TestModeBadgeClickOpensAnchoredPopoverAboveInput(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	geom := m.computeLayout()
	if geom.modeBadgeStartX != 1 || geom.modeBadgeEndX <= geom.modeBadgeStartX {
		t.Fatalf("unexpected mode badge bounds [%d, %d)", geom.modeBadgeStartX, geom.modeBadgeEndX)
	}

	// Clicking the mode badge opens the popover pre-selected on "chat".
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: geom.modeBadgeStartX + 1, Y: geom.inputStartY})
	if m.modeMenu == nil {
		t.Fatal("expected mode badge click to open modeMenu")
	}
	if m.modeMenu.items[m.modeMenu.selected].kind != modeMenuChat {
		t.Fatalf("selected mode = %+v, want chat", m.modeMenu.items[m.modeMenu.selected])
	}

	// Popover must be anchored directly at modeBadgeStartX and right above
	// geom.inputStartY (NOT centered on the 100x30 terminal).
	menuStr := renderModeMenu(m.modeMenu)
	mx, my := m.clampModeMenuPosition(menuStr, geom.modeBadgeStartX, geom.inputStartY)
	mh := lipgloss.Height(menuStr)
	if mx != geom.modeBadgeStartX {
		t.Fatalf("popover X = %d, want anchored at modeBadgeStartX=%d (not centered)", mx, geom.modeBadgeStartX)
	}
	if my+mh != geom.inputStartY {
		t.Fatalf("popover bottom = %d (my=%d, mh=%d), want directly above inputStartY=%d", my+mh, my, mh, geom.inputStartY)
	}

	// View composites the popover right above the input box with active marker.
	viewLines := strings.Split(stripANSI(m.View().Content), "\n")
	popoverSlice := strings.Join(viewLines[my:my+mh], "\n")
	if !strings.Contains(popoverSlice, "chat") || !strings.Contains(popoverSlice, "✓") || !strings.Contains(popoverSlice, "shell local") {
		t.Fatalf("expected composited popover above input box, got:\n%s", popoverSlice)
	}

	// Re-clicking the mode badge closes the popover.
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: geom.modeBadgeStartX + 1, Y: geom.inputStartY})
	if m.modeMenu != nil {
		t.Fatal("re-clicking mode badge should close modeMenu")
	}

	// Clicking outside also closes it.
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: geom.modeBadgeStartX + 1, Y: geom.inputStartY})
	if m.modeMenu == nil {
		t.Fatal("expected modeMenu to reopen")
	}
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 80, Y: 2})
	if m.modeMenu != nil {
		t.Fatal("clicking outside should close modeMenu")
	}

	// Badge click is ignored while busy or running bash.
	m.agentState = agentStreaming
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: geom.modeBadgeStartX + 1, Y: geom.inputStartY})
	if m.modeMenu != nil {
		t.Fatal("mode badge click must be ignored while agent is streaming")
	}
	m.agentState = agentReady
	m.bashRunning = true
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: geom.modeBadgeStartX + 1, Y: geom.inputStartY})
	if m.modeMenu != nil {
		t.Fatal("mode badge click must be ignored while bash is running")
	}
}

func TestModeMenuMouseClickSelectsModesAndPreservesDraft(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.input = "echo hi"
	m.inputCursor = len([]rune(m.input))

	clickMenuItem := func(targetLabel string) {
		t.Helper()
		geom := m.computeLayout()
		m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: geom.modeBadgeStartX + 1, Y: geom.inputStartY})
		if m.modeMenu == nil {
			t.Fatalf("modeMenu did not open before selecting %q", targetLabel)
		}
		idx := -1
		for i, item := range m.modeMenu.items {
			if item.label == targetLabel {
				idx = i
				break
			}
		}
		if idx < 0 {
			t.Fatalf("modeMenu missing item %q: %+v", targetLabel, m.modeMenu.items)
		}
		menuStr := renderModeMenu(m.modeMenu)
		mx, my := m.clampModeMenuPosition(menuStr, geom.modeBadgeStartX, geom.inputStartY)
		m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: mx + 2, Y: my + 1 + idx})
		if m.modeMenu != nil {
			t.Fatalf("modeMenu did not close after selecting %q", targetLabel)
		}
	}

	// chat -> shell
	clickMenuItem("shell")
	if m.input != "!echo hi" || m.inputCursor != 8 || m.inputModeCommand != "" {
		t.Fatalf("after shell: input=%q cursor=%d mode=%q, want '!echo hi', 8, ''", m.input, m.inputCursor, m.inputModeCommand)
	}

	// shell -> shell local
	clickMenuItem("shell local")
	if m.input != "!!echo hi" || m.inputCursor != 9 || m.inputModeCommand != "" {
		t.Fatalf("after shell local: input=%q cursor=%d mode=%q, want '!!echo hi', 9, ''", m.input, m.inputCursor, m.inputModeCommand)
	}

	// shell local -> agent mode (Planning)
	clickMenuItem("Planning")
	if m.input != "echo hi" || m.inputCursor != 7 || m.inputModeCommand != "plan" {
		t.Fatalf("after Planning: input=%q cursor=%d mode=%q, want 'echo hi', 7, 'plan'", m.input, m.inputCursor, m.inputModeCommand)
	}

	// Planning -> chat
	clickMenuItem("chat")
	if m.input != "echo hi" || m.inputCursor != 7 || m.inputModeCommand != "" {
		t.Fatalf("after chat: input=%q cursor=%d mode=%q, want 'echo hi', 7, ''", m.input, m.inputCursor, m.inputModeCommand)
	}

	// Empty input -> shell / shell local clamps cursor past promoted prefix.
	m.clearInput()
	clickMenuItem("shell")
	if m.input != "!" || m.inputCursor != 1 {
		t.Fatalf("empty -> shell: input=%q cursor=%d, want '!', 1", m.input, m.inputCursor)
	}
	clickMenuItem("shell local")
	if m.input != "!!" || m.inputCursor != 2 {
		t.Fatalf("shell -> shell local (empty): input=%q cursor=%d, want '!!', 2", m.input, m.inputCursor)
	}
}

func TestModeMenuKeyboardNavigationAndEscDismiss(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.openModeMenu()
	if m.modeMenu == nil {
		t.Fatal("expected modeMenu to open")
	}

	// Typing a regular letter is swallowed while modeMenu is open.
	m.handleKey(charKey('x'))
	if m.input != "" {
		t.Fatalf("regular key leaked into input while modeMenu open: %q", m.input)
	}

	// Down / j moves to shell (1) -> shell local (2); Up / k returns to shell (1).
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m.handleKey(charKey('j'))
	if m.modeMenu.selected != 2 {
		t.Fatalf("selected = %d, want 2 (shell local)", m.modeMenu.selected)
	}
	m.handleKey(charKey('k'))
	if m.modeMenu.selected != 1 {
		t.Fatalf("selected = %d, want 1 (shell)", m.modeMenu.selected)
	}

	// Enter applies shell and closes.
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.modeMenu != nil {
		t.Fatal("Enter should close modeMenu")
	}
	if m.input != "!" || m.inputCursor != 1 {
		t.Fatalf("after Enter on shell: input=%q cursor=%d, want '!', 1", m.input, m.inputCursor)
	}

	// Reopening pre-selects active mode ("shell", index 1); Esc dismisses unchanged.
	m.openModeMenu()
	if m.modeMenu.selected != 1 || m.modeMenu.activeIndex != 1 {
		t.Fatalf("reopened modeMenu selected=%d active=%d, want 1, 1", m.modeMenu.selected, m.modeMenu.activeIndex)
	}
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyDown})
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.modeMenu != nil {
		t.Fatal("Esc should close modeMenu")
	}
	if m.input != "!" {
		t.Fatalf("Esc should leave input unchanged, got %q", m.input)
	}
}

func TestStatusBarModelNameClickOpensPaletteAndDragStillSelects(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.modelName = "zai-glm-5-4"
	m.provider = "mistral"
	m.availableModels = []tauchat.ChatModelRef{
		{ID: "zai-glm-5-4", Provider: "mistral"},
		{ID: "gpt-5", Provider: "openai"},
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.View()

	geom := m.computeLayout()
	if geom.modelNameStartX < 0 || geom.modelNameEndX <= geom.modelNameStartX {
		t.Fatalf("expected valid modelName bounds in status bar, got [%d, %d)", geom.modelNameStartX, geom.modelNameEndX)
	}

	// Verify UTF-8/grapheme alignment: slicing status bar cells at
	// [modelNameStartX, modelNameEndX) must match m.modelName exactly.
	statusPlain := stripANSI(m.computeStatusBar())
	if got := m.statusSelectionText(geom.modelNameStartX, geom.modelNameEndX); got != m.modelName {
		t.Fatalf("status cells [%d:%d] = %q, want %q (full status: %q)", geom.modelNameStartX, geom.modelNameEndX, got, m.modelName, statusPlain)
	}

	// Plain click inside modelName opens the model picker palette.
	clickX := geom.modelNameStartX + 2
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: clickX, Y: geom.statusY})
	m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: clickX, Y: geom.statusY})
	if m.palette == nil || m.palette.kind != paletteModels {
		t.Fatalf("expected model palette to open on modelName click, got %+v", m.palette)
	}
	if m.statusSel.armed() {
		t.Fatal("status selection should be cleared after plain click on modelName")
	}

	// Plain click outside modelName (on left side "τ · Ready") does NOT open palette.
	m.palette = nil
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: 0, Y: geom.statusY})
	m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: 0, Y: geom.statusY})
	if m.palette != nil {
		t.Fatalf("click outside modelName should not open palette, got %+v", m.palette)
	}

	// Drag-selecting across the model name keeps selection and does NOT open palette.
	m.Update(tea.MouseClickMsg{Button: tea.MouseLeft, X: geom.modelNameStartX, Y: geom.statusY})
	m.Update(tea.MouseMotionMsg{Button: tea.MouseLeft, X: geom.modelNameEndX, Y: geom.statusY})
	m.Update(tea.MouseReleaseMsg{Button: tea.MouseLeft, X: geom.modelNameEndX, Y: geom.statusY})
	if m.palette != nil {
		t.Fatalf("drag-select across status bar must not open model palette, got %+v", m.palette)
	}
	if !m.statusSel.armed() {
		t.Fatal("expected drag-select across status bar to preserve selection")
	}
	lo, hi, ok := m.statusSel.bounds()
	if !ok || m.statusSelectionText(lo, hi) != m.modelName {
		t.Fatalf("drag selection = %q (ok=%v), want %q", m.statusSelectionText(lo, hi), ok, m.modelName)
	}
}

func TestStatusBarModelBoundsRespectsSegmentBoundaries(t *testing.T) {
	status := "τ · Ready                                           o3 · foo3"
	start, end := statusBarModelBounds(status, "o3")
	if start < 0 {
		t.Fatal("expected to find segment 'o3'")
	}
	runes := []rune(status)
	if got := string(runes[start:end]); got != "o3" {
		t.Fatalf("matched %q at [%d:%d], want 'o3'", got, start, end)
	}
	if end >= len(runes)-2 {
		t.Fatalf("matched substring inside 'foo3' instead of standalone 'o3': [%d:%d]", start, end)
	}
	if s, e := statusBarModelBounds(status, "missing"); s != -1 || e != -1 {
		t.Fatalf("missing model returned [%d:%d], want [-1:-1]", s, e)
	}
}
