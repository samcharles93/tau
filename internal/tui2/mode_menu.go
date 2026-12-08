package tui2

import (
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// modeMenuKind classifies the entries in the input-mode selector popover
// anchored to the composer's top-left mode badge.
type modeMenuKind int

const (
	modeMenuChat modeMenuKind = iota
	modeMenuShell
	modeMenuShellLocal
	modeMenuAgent
)

type modeMenuItem struct {
	label   string
	kind    modeMenuKind
	command string // slash command name when kind == modeMenuAgent
}

// modeMenuState holds the open input-mode selector popover. A nil *modeMenuState
// on model means the popover is closed - mirrors contextMenu's nil-sentinel idiom.
type modeMenuState struct {
	items       []modeMenuItem
	activeIndex int
	selected    int
}

// inputModeBadgeBounds returns the half-open [startX, endX) display-cell span
// occupied by " <title> " on row geom.inputStartY (titledBoxBordersStyled draws
// "╭" at col 0, followed immediately by " " + title + " "). Returns (-1, -1)
// when the terminal is too narrow for box borders (width < 8).
func inputModeBadgeBounds(width int, title string) (startX, endX int) {
	if width <= 0 {
		width = 80
	}
	if width < 8 || title == "" {
		return -1, -1
	}
	return 1, 1 + visibleWidth(" "+title+" ")
}

// statusBarSegmentBounds returns the half-open [startX, endX) display-cell span
// of needle inside the rendered status bar on row geom.statusY, using
// grapheme-aware visibleWidth so multi-byte glyphs (τ, ·, ↑, ↓) never skew
// hit-testing. Matches on space/line boundaries and returns (-1, -1) when
// needle is absent or truncated.
func statusBarSegmentBounds(statusStr, needle string) (startX, endX int) {
	if statusStr == "" || needle == "" {
		return -1, -1
	}
	plain := stripANSI(statusStr)
	searchEnd := len(plain)
	for searchEnd >= len(needle) {
		idx := strings.LastIndex(plain[:searchEnd], needle)
		if idx < 0 {
			return -1, -1
		}
		leftOK := idx == 0 || plain[idx-1] == ' '
		rightEnd := idx + len(needle)
		rightOK := rightEnd == len(plain) || plain[rightEnd] == ' '
		if leftOK && rightOK {
			startX = visibleWidth(plain[:idx])
			return startX, startX + visibleWidth(needle)
		}
		searchEnd = idx
	}
	return -1, -1
}

// statusBarModelBounds returns the half-open [startX, endX) cell span of
// modelName inside the rendered status bar, or (-1, -1) when absent.
func statusBarModelBounds(statusStr, modelName string) (startX, endX int) {
	return statusBarSegmentBounds(statusStr, modelName)
}

// statusBarContextBounds returns the half-open [startX, endX) cell span of the
// "ctx N%" segment inside the rendered status bar, or (-1, -1) when absent.
func statusBarContextBounds(statusStr string) (startX, endX int) {
	if statusStr == "" {
		return -1, -1
	}
	plain := stripANSI(statusStr)
	const prefix = "ctx "
	searchEnd := len(plain)
	for searchEnd >= len(prefix) {
		idx := strings.LastIndex(plain[:searchEnd], prefix)
		if idx < 0 {
			return -1, -1
		}
		if idx == 0 || plain[idx-1] == ' ' {
			rest := plain[idx+len(prefix):]
			endOff := strings.IndexByte(rest, ' ')
			if endOff < 0 {
				endOff = len(rest)
			}
			pctPart := rest[:endOff]
			if len(pctPart) >= 2 && pctPart[len(pctPart)-1] == '%' {
				seg := plain[idx : idx+len(prefix)+endOff]
				startX = visibleWidth(plain[:idx])
				return startX, startX + visibleWidth(seg)
			}
		}
		searchEnd = idx
	}
	return -1, -1
}

// buildModeMenuItems builds the ordered mode options: chat, shell, shell local,
// followed by all selectable agent modes from inputModes().
func buildModeMenuItems() []modeMenuItem {
	items := []modeMenuItem{
		{label: "chat", kind: modeMenuChat},
		{label: "shell", kind: modeMenuShell},
		{label: "shell local", kind: modeMenuShellLocal},
	}
	for _, mode := range inputModes() {
		if mode.command == "" {
			continue
		}
		entry, ok := slashIndex[mode.command]
		if !ok || !entry.isAgent {
			continue
		}
		items = append(items, modeMenuItem{
			label:   entry.modeLabel(),
			kind:    modeMenuAgent,
			command: mode.command,
		})
	}
	return items
}

// activeModeMenuIndex returns the index within items corresponding to the
// composer's currently active mode, defaulting to 0 ("chat").
func (m *model) activeModeMenuIndex(items []modeMenuItem) int {
	if m.inputModeCommand != "" {
		for i, item := range items {
			if item.kind == modeMenuAgent && item.command == m.inputModeCommand {
				return i
			}
		}
	}
	trimmed := strings.TrimSpace(m.input)
	targetKind := modeMenuChat
	switch {
	case strings.HasPrefix(trimmed, "!!"):
		targetKind = modeMenuShellLocal
	case strings.HasPrefix(trimmed, "!"):
		targetKind = modeMenuShell
	}
	for i, item := range items {
		if item.kind == targetKind {
			return i
		}
	}
	return 0
}

// openModeMenu opens the anchored mode selector popover when the composer is
// idle, pre-selecting and marking the currently active mode.
func (m *model) openModeMenu() {
	if m.inResponse() || m.bashRunning || m.activePrompt != nil {
		return
	}
	m.closeOtherExclusiveOverlays(overlayModeMenu)
	items := buildModeMenuItems()
	activeIdx := m.activeModeMenuIndex(items)
	m.modeMenu = &modeMenuState{
		items:       items,
		activeIndex: activeIdx,
		selected:    activeIdx,
	}
}

// renderModeMenu draws the compact rounded popover box with a "▶ " cursor on
// the selected row and a trailing "✓" marker on the currently active mode.
func renderModeMenu(mm *modeMenuState) string {
	maxLabelW := 0
	for _, item := range mm.items {
		if w := visibleWidth(item.label); w > maxLabelW {
			maxLabelW = w
		}
	}
	lines := make([]string, len(mm.items))
	for i, item := range mm.items {
		pad := strings.Repeat(" ", max(maxLabelW-visibleWidth(item.label), 0))
		suffix := "  "
		if i == mm.activeIndex {
			suffix = " ✓"
		}
		if i == mm.selected {
			lines[i] = "▶ " + contextMenuSelectedStyle.Render(item.label) + pad + suffix
		} else {
			lines[i] = "  " + item.label + pad + suffix
		}
	}
	return contextMenuStyle.Render(strings.Join(lines, "\n"))
}

// clampModeMenuPosition anchors the popover at anchorX (same X as the mode
// badge) sitting directly above anchorY (geom.inputStartY), clamped to screen
// bounds. Shared by compositeModeMenu and handleModeMenuClick so render and
// click hit-testing never disagree.
func (m *model) clampModeMenuPosition(menuStr string, anchorX, anchorY int) (x, y int) {
	mw := lipgloss.Width(menuStr)
	mh := lipgloss.Height(menuStr)
	x = max(anchorX, 0)
	y = anchorY - mh
	x = max(0, min(x, max(0, m.width-mw)))
	y = max(0, min(y, max(0, m.height-mh)))
	return x, y
}

// compositeModeMenu overlays the open mode selector popover directly above the
// input mode badge using a lipgloss Compositor (matching compositeContextMenu).
func (m *model) compositeModeMenu(base string, anchorX, anchorY int) string {
	menuStr := renderModeMenu(m.modeMenu)
	mx, my := m.clampModeMenuPosition(menuStr, anchorX, anchorY)

	compositor := lipgloss.NewCompositor(
		lipgloss.NewLayer(base).X(0).Y(0),
		lipgloss.NewLayer(menuStr).X(mx).Y(my).Z(1),
	)
	canvas := lipgloss.NewCanvas(m.width, m.height)
	canvas.Compose(compositor)
	return canvas.Render()
}

// handleModeMenuWheel moves the mode popover selection by dir, clamped to
// [0, len(items)-1].
func (m *model) handleModeMenuWheel(dir int) {
	n := len(m.modeMenu.items)
	if n == 0 {
		return
	}
	m.modeMenu.selected = max(0, min(m.modeMenu.selected+dir, n-1))
}

// handleModeMenuKey handles keyboard navigation while the mode popover is open.
func (m *model) handleModeMenuKey(msg tea.KeyPressMsg) tea.Cmd {
	n := len(m.modeMenu.items)
	if n == 0 {
		m.modeMenu = nil
		return nil
	}
	switch msg.String() {
	case "up", "k":
		m.modeMenu.selected = (m.modeMenu.selected - 1 + n) % n
	case "down", "j":
		m.modeMenu.selected = (m.modeMenu.selected + 1) % n
	case "enter":
		item := m.modeMenu.items[m.modeMenu.selected]
		m.modeMenu = nil
		m.applyModeMenuItem(item)
	case "esc":
		m.modeMenu = nil
	}
	return nil
}

// handleModeMenuClick resolves a left-click while the mode popover is open.
// Clicking an item applies that mode and closes the popover; clicking anywhere
// outside (including re-clicking the mode badge below it) closes it.
func (m *model) handleModeMenuClick(x, y int) tea.Cmd {
	geom := m.computeLayout()
	menuStr := renderModeMenu(m.modeMenu)
	mx, my := m.clampModeMenuPosition(menuStr, geom.modeBadgeStartX, geom.inputStartY)
	mw, mh := lipgloss.Width(menuStr), lipgloss.Height(menuStr)

	if x < mx || x >= mx+mw || y < my || y >= my+mh {
		m.modeMenu = nil
		return nil
	}

	itemIdx := y - my - 1 // 1-cell top border on contextMenuStyle
	if itemIdx < 0 || itemIdx >= len(m.modeMenu.items) {
		m.modeMenu = nil
		return nil
	}
	item := m.modeMenu.items[itemIdx]
	m.modeMenu = nil
	m.applyModeMenuItem(item)
	return nil
}

// applyModeMenuItem switches the composer to item while preserving any
// non-prefix draft text and keeping m.inputCursor within valid bounds.
func (m *model) applyModeMenuItem(item modeMenuItem) {
	m.inputSel.clear()
	rs := []rune(m.input)
	oldPrefix := 0
	for oldPrefix < len(rs) && rs[oldPrefix] == '!' {
		oldPrefix++
	}
	draft := string(rs[oldPrefix:])
	relCursor := max(m.inputCursor-oldPrefix, 0)

	switch item.kind {
	case modeMenuChat:
		m.inputModeCommand = ""
		m.input = draft
		m.inputCursor = min(relCursor, utf8.RuneCountInString(m.input))
	case modeMenuShell:
		m.inputModeCommand = ""
		m.input = "!" + draft
		m.inputCursor = max(1, min(1+relCursor, utf8.RuneCountInString(m.input)))
	case modeMenuShellLocal:
		m.inputModeCommand = ""
		m.input = "!!" + draft
		m.inputCursor = max(2, min(2+relCursor, utf8.RuneCountInString(m.input)))
	case modeMenuAgent:
		m.inputModeCommand = item.command
		m.input = draft
		m.inputCursor = min(relCursor, utf8.RuneCountInString(m.input))
	}
}
