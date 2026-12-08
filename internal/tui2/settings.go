package tui2

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	tauchat "github.com/samcharles93/tau/internal/chat"
	"github.com/samcharles93/tau/internal/theme"
)

const (
	settingsOverlayWidthFrac  = 0.78
	settingsOverlayHeightFrac = 0.85
	settingsOverlayMinWidth   = 54
	settingsOverlayMaxWidth   = 88
	settingsInlineRadioMinW   = 66
	settingsFlashTicks        = 3
)

type settingsOverlayState struct {
	snapshot     tauchat.SettingsSnapshot
	selected     int
	scrollOffset int
	loading      bool
	saving       bool
	statusText   string
	statusIsErr  bool
	flashKey     string
	flashFrames  int
	flashOn      bool
}

type settingsOptionHit struct {
	value  string
	startX int // inclusive, box-relative cell column
	endX   int // exclusive
}

type settingsRowHit struct {
	itemIdx    int
	startY     int // inclusive, box-relative row
	endY       int // inclusive
	controlY   int // box-relative row containing option pills (-1 when clipped)
	optionHits []settingsOptionHit
}

type settingsLoadedMsg struct {
	snapshot tauchat.SettingsSnapshot
	err      error
}

type settingsSavedMsg struct {
	key      string
	scope    tauchat.SettingScope
	on       bool
	snapshot tauchat.SettingsSnapshot
	err      error
}

// cmdSettings opens the interactive /settings overlay and loads the current
// snapshot asynchronously from m.settings.
func (m *model) cmdSettings(_ string) tea.Cmd {
	if m.settings == nil {
		return m.setNotification("settings are not available")
	}
	m.closeOtherExclusiveOverlays(overlaySettings)
	m.settingsOverlay = &settingsOverlayState{loading: true}
	ctrl := m.settings
	ctx := m.ctx
	return func() tea.Msg {
		snap, err := ctrl.Load(ctx)
		return settingsLoadedMsg{snapshot: snap, err: err}
	}
}

func (m *model) handleSettingsLoadedMsg(msg settingsLoadedMsg) tea.Cmd {
	st := m.settingsOverlay
	if st == nil {
		return nil
	}
	st.loading = false
	if msg.err != nil {
		st.statusText = msg.err.Error()
		st.statusIsErr = true
		return nil
	}
	st.snapshot = msg.snapshot
	st.statusIsErr = false
	st.statusText = msg.snapshot.ConfigPath
	if len(st.snapshot.Items) == 0 {
		st.selected = 0
	} else {
		st.selected = max(0, min(st.selected, len(st.snapshot.Items)-1))
	}
	return nil
}

func (m *model) handleSettingsSavedMsg(msg settingsSavedMsg) tea.Cmd {
	st := m.settingsOverlay
	if st == nil {
		return nil
	}
	st.saving = false
	if msg.err != nil {
		st.statusText = msg.err.Error()
		st.statusIsErr = true
		return nil
	}
	st.snapshot = msg.snapshot
	st.statusIsErr = false
	liveCmd := m.applyLiveSettingChange(msg.key, msg.snapshot)
	st.flashKey = msg.key
	st.flashFrames = settingsFlashTicks
	st.flashOn = msg.on
	switch {
	case msg.scope == tauchat.SettingScopeNextSession:
		st.statusText = "Saved · applies next session"
	case msg.snapshot.ConfigPath != "":
		st.statusText = "Saved to " + msg.snapshot.ConfigPath
	default:
		st.statusText = "Saved"
	}
	return tea.Batch(liveCmd, m.startTick())
}

func (m *model) applyLiveSettingChange(key string, snap tauchat.SettingsSnapshot) tea.Cmd {
	for _, item := range snap.Items {
		if item.Key != key {
			continue
		}
		switch key {
		case "ui.reasoning":
			m.setReasoningMode(item.StringValue)
		case "ui.tool_calls_default_collapsed":
			m.toolCallsDefaultCollapsed = item.BoolValue
		case "ui.message_mode":
			m.messageMode = item.StringValue
		case "default_reasoning_effort":
			m.defaultReasoningEffort = item.StringValue
			val := strings.ToLower(strings.TrimSpace(item.StringValue))
			if val != "" && slices.Contains(effortLevels(m.currentModelRef()), val) {
				m.reasoningEffort = val
				effort := val
				return sendCommand(m.runtime, tauchat.UpdateChatSessionCommand{
					SessionID: m.sessionID,
					Patch:     tauchat.ChatSessionPatch{ReasoningEffort: &effort},
				})
			}
		}
		return nil
	}
	return nil
}

// handleSettingsKey consumes all keystrokes while the /settings overlay is open.
func (m *model) handleSettingsKey(msg tea.KeyPressMsg) tea.Cmd {
	st := m.settingsOverlay
	if st == nil {
		return nil
	}
	switch msg.String() {
	case "esc", "q":
		m.settingsOverlay = nil
	case "up", "k":
		m.setSettingsSelection(st.selected - 1)
	case "down", "j":
		m.setSettingsSelection(st.selected + 1)
	case "home":
		m.setSettingsSelection(0)
	case "end":
		m.setSettingsSelection(len(st.snapshot.Items) - 1)
	case "pgup":
		m.setSettingsSelection(st.selected - 5)
	case "pgdown":
		m.setSettingsSelection(st.selected + 5)
	case "space", "enter":
		return m.mutateSelectedSetting(1, false, false)
	case "right", "l":
		return m.mutateSelectedSetting(1, true, true)
	case "left", "h":
		return m.mutateSelectedSetting(-1, true, false)
	}
	return nil
}

func (m *model) setSettingsSelection(idx int) {
	st := m.settingsOverlay
	if st == nil {
		return
	}
	n := len(st.snapshot.Items)
	if n == 0 {
		st.selected = 0
		return
	}
	st.selected = max(0, min(idx, n-1))
}

// handleSettingsWheel moves row selection when scrolling inside /settings.
func (m *model) handleSettingsWheel(dir int) {
	if m.settingsOverlay == nil {
		return
	}
	m.setSettingsSelection(m.settingsOverlay.selected + dir)
}

// handleSettingsClick resolves a left-click while /settings is open: clicking
// outside closes the overlay; clicking a setting row toggles a bool or selects
// the clicked enum option (cycling forward if clicked outside an option pill).
func (m *model) handleSettingsClick(x, y int) tea.Cmd {
	rendered, bx, by, rowHits := m.settingsLayout()
	bw, bh := lipgloss.Width(rendered), lipgloss.Height(rendered)
	if x < bx || x >= bx+bw || y < by || y >= by+bh {
		m.settingsOverlay = nil
		return nil
	}
	relX := x - bx
	relY := y - by
	for _, h := range rowHits {
		if relY < h.startY || relY > h.endY {
			continue
		}
		m.settingsOverlay.selected = h.itemIdx
		item := m.settingsOverlay.snapshot.Items[h.itemIdx]
		if item.Kind == tauchat.SettingKindEnum && relY == h.controlY {
			for _, opt := range h.optionHits {
				if relX >= opt.startX && relX < opt.endX {
					if opt.value == item.StringValue {
						return nil
					}
					return m.saveSettingEnum(item, opt.value)
				}
			}
		}
		return m.mutateSelectedSetting(1, false, false)
	}
	return nil
}

func (m *model) mutateSelectedSetting(enumDelta int, explicitBool, boolTarget bool) tea.Cmd {
	st := m.settingsOverlay
	if st == nil || st.loading || st.saving || m.settings == nil || len(st.snapshot.Items) == 0 {
		return nil
	}
	st.selected = max(0, min(st.selected, len(st.snapshot.Items)-1))
	item := st.snapshot.Items[st.selected]
	switch item.Kind {
	case tauchat.SettingKindBool:
		nextVal := !item.BoolValue
		if explicitBool {
			nextVal = boolTarget
			if nextVal == item.BoolValue {
				return nil
			}
		}
		return m.saveSettingBool(item, nextVal)
	case tauchat.SettingKindEnum:
		if len(item.Options) == 0 {
			return nil
		}
		curIdx := max(slices.Index(item.Options, item.StringValue), 0)
		nextIdx := (curIdx + enumDelta + len(item.Options)) % len(item.Options)
		return m.saveSettingEnum(item, item.Options[nextIdx])
	}
	return nil
}

func (m *model) saveSettingBool(item tauchat.SettingItem, value bool) tea.Cmd {
	st := m.settingsOverlay
	if st == nil || st.saving || m.settings == nil {
		return nil
	}
	st.saving = true
	ctrl := m.settings
	ctx := m.ctx
	return func() tea.Msg {
		snap, err := ctrl.SetBool(ctx, item.Key, value)
		return settingsSavedMsg{
			key:      item.Key,
			scope:    item.Scope,
			on:       value,
			snapshot: snap,
			err:      err,
		}
	}
}

func (m *model) saveSettingEnum(item tauchat.SettingItem, value string) tea.Cmd {
	st := m.settingsOverlay
	if st == nil || st.saving || m.settings == nil {
		return nil
	}
	st.saving = true
	ctrl := m.settings
	ctx := m.ctx
	return func() tea.Msg {
		snap, err := ctrl.SetEnum(ctx, item.Key, value)
		return settingsSavedMsg{
			key:      item.Key,
			scope:    item.Scope,
			on:       value != "off" && value != "disabled",
			snapshot: snap,
			err:      err,
		}
	}
}

func settingsBoxWidth(termWidth int) int {
	if termWidth <= 0 {
		termWidth = 80
	}
	w := int(float64(termWidth) * settingsOverlayWidthFrac)
	w = max(settingsOverlayMinWidth, min(w, settingsOverlayMaxWidth))
	return min(w, max(termWidth-2, 20))
}

func settingsFlashColor(framesRemaining int, on bool) lipgloss.Style {
	progress := 1 - clamp01(float64(framesRemaining)/float64(settingsFlashTicks))
	target := theme.SecondaryColor
	if on {
		target = theme.SuccessColor
	}
	c := lerpColor(theme.AccentColor, target, easeOutCubic(progress))
	return lipgloss.NewStyle().Foreground(themeHex(c)).Bold(true)
}

func renderSettingControl(item tauchat.SettingItem, boxW int, flashing, flashOn bool, flashFrames int) (control string, optionHits []settingsOptionHit) {
	if item.Kind == tauchat.SettingKindBool {
		if item.BoolValue {
			style := lipgloss.NewStyle().Foreground(themeHex(theme.SuccessColor)).Bold(true)
			if flashing {
				style = settingsFlashColor(flashFrames, flashOn)
			}
			return style.Render("[●─ on ]"), nil
		}
		style := lipgloss.NewStyle().Foreground(themeHex(theme.SecondaryColor)).Faint(true)
		if flashing {
			style = settingsFlashColor(flashFrames, flashOn)
		}
		return style.Render("[─○ off]"), nil
	}

	activeStyle := lipgloss.NewStyle().Foreground(themeHex(theme.SuccessColor)).Bold(true)
	if item.Dimmed {
		activeStyle = lipgloss.NewStyle().Foreground(themeHex(theme.SecondaryColor)).Faint(true)
	}
	if flashing {
		activeStyle = settingsFlashColor(flashFrames, flashOn)
	}
	inactiveStyle := lipgloss.NewStyle().Faint(true)

	if boxW < settingsInlineRadioMinW {
		return activeStyle.Render("‹ " + item.StringValue + " ›"), nil
	}

	var b strings.Builder
	col := 0
	for i, opt := range item.Options {
		if i > 0 {
			b.WriteString("  ")
			col += 2
		}
		var token string
		if opt == item.StringValue {
			token = activeStyle.Render("◉ " + opt)
		} else {
			token = inactiveStyle.Render("○ " + opt)
		}
		w := visibleWidth(stripANSI(token))
		optionHits = append(optionHits, settingsOptionHit{
			value:  opt,
			startX: col,
			endX:   col + w,
		})
		b.WriteString(token)
		col += w
	}
	return b.String(), optionHits
}

func buildSettingsRowMeta(item tauchat.SettingItem) string {
	var parts []string
	if item.Description != "" {
		parts = append(parts, item.Description)
	}
	if item.Scope == tauchat.SettingScopeNextSession {
		parts = append(parts, "[next session]")
	}
	if item.Note != "" {
		parts = append(parts, "["+item.Note+"]")
	}
	return strings.Join(parts, " · ")
}

func buildSettingsBody(st *settingsOverlayState, boxW, innerWidth int) (body []string, hits []settingsRowHit) {
	if st.loading {
		return []string{compDescStyle.Render("Loading settings…")}, nil
	}
	if len(st.snapshot.Items) == 0 {
		return []string{compDescStyle.Render("No settings available.")}, nil
	}

	lastGroup := ""
	for i, item := range st.snapshot.Items {
		if item.Group != lastGroup {
			if len(body) > 0 {
				body = append(body, "")
			}
			body = append(body, helpTitleStyle.Render(strings.ToUpper(item.Group)))
			lastGroup = item.Group
		}

		startY := len(body)
		focused := i == st.selected
		focusGlyph := "  "
		labelStyle := compItemStyle
		if item.Dimmed {
			labelStyle = compDescStyle
		}
		if focused {
			focusGlyph = toolFocusMarkerStyle.Render("▸ ")
			labelStyle = lipgloss.NewStyle().Foreground(themeHex(theme.AccentColor)).Bold(true)
		}
		left := focusGlyph + labelStyle.Render(item.Label)
		flashing := st.flashFrames > 0 && st.flashKey == item.Key
		control, optHits := renderSettingControl(item, boxW, flashing, st.flashOn, st.flashFrames)
		rowLine := renderLeaderRow(left, control, innerWidth)
		body = append(body, rowLine)

		// Translate option hits from control-local columns to box-relative columns.
		const contentOffsetX = 2 // "│ " prefix added by renderBoxAround
		controlW := visibleWidth(stripANSI(control))
		leftW := visibleWidth(stripANSI(left))
		controlStartX := contentOffsetX + max(innerWidth-controlW, leftW+1)
		for oi := range optHits {
			optHits[oi].startX += controlStartX
			optHits[oi].endX += controlStartX
		}

		if meta := buildSettingsRowMeta(item); meta != "" {
			for _, line := range wrapWords(meta, max(innerWidth-2, 16)) {
				body = append(body, "  "+compDescStyle.Render(line))
			}
		}
		hits = append(hits, settingsRowHit{
			itemIdx:    i,
			startY:     startY,
			endY:       len(body) - 1,
			optionHits: optHits,
		})
	}
	return body, hits
}

// settingsLayout computes the rendered /settings box, its centered origin, and
// visible box-relative click hit targets. Shared by compositeSettingsOverlay
// and handleSettingsClick so rendering and mouse hit-testing stay aligned.
func (m *model) settingsLayout() (rendered string, bx, by int, rowHits []settingsRowHit) {
	st := m.settingsOverlay
	boxW := settingsBoxWidth(m.width)
	innerWidth := max(boxW-4, 1)

	body, allHits := buildSettingsBody(st, boxW, innerWidth)

	// Cap visible body height to fit within settingsOverlayHeightFrac, keeping
	// the selected setting visible as the user navigates.
	visibleBody := body
	scroll := 0
	if m.height > 0 {
		maxBoxH := max(int(float64(m.height)*settingsOverlayHeightFrac), 10)
		maxBodyH := max(maxBoxH-5, 3) // 2 borders + divider + status + hints
		if len(body) > maxBodyH {
			scroll = clampSettingsScroll(st.scrollOffset, len(body), maxBodyH, allHits, st.selected)
			st.scrollOffset = scroll
			visibleBody = body[scroll:min(scroll+maxBodyH, len(body))]
		} else {
			st.scrollOffset = 0
		}
	}

	// Translate visible hit spans into box-relative rows (+1 for top border).
	for _, h := range allHits {
		visStart := h.startY - scroll
		visEnd := h.endY - scroll
		if visEnd < 0 || visStart >= len(visibleBody) {
			continue
		}
		h.controlY = -1
		if visStart >= 0 {
			h.controlY = visStart + 1
		}
		h.startY = max(visStart, 0) + 1
		h.endY = min(visEnd, len(visibleBody)-1) + 1
		rowHits = append(rowHits, h)
	}

	statusText := truncateANSIToWidth(st.statusText, innerWidth, "…")
	statusLine := compDescStyle.Render(statusText)
	if st.statusIsErr {
		statusLine = toolErrorStyle.Render(statusText)
	} else if strings.HasPrefix(st.statusText, "Saved") {
		statusLine = toolSuccessStyle.Render(statusText)
	}
	hintsText := truncateANSIToWidth("↑↓ move  space/enter toggle  ←→ cycle  esc close", innerWidth, "…")
	hints := compDescStyle.Render(hintsText)

	finalBody := make([]string, 0, len(visibleBody)+3)
	finalBody = append(finalBody, visibleBody...)
	finalBody = append(
		finalBody,
		paletteDividerStyle.Render(strings.Repeat("─", innerWidth)),
		statusLine,
		hints,
	)

	rendered = renderBoxAround(boxW, "Settings", finalBody)
	bx, by = centerRect(m.width, m.height, lipgloss.Width(rendered), lipgloss.Height(rendered))
	return rendered, bx, by, rowHits
}

func clampSettingsScroll(scroll, bodyLen, maxBodyH int, hits []settingsRowHit, selected int) int {
	for _, h := range hits {
		if h.itemIdx != selected {
			continue
		}
		if h.startY < scroll {
			scroll = h.startY
		}
		if h.endY >= scroll+maxBodyH {
			scroll = h.endY - maxBodyH + 1
		}
		break
	}
	maxScroll := max(bodyLen-maxBodyH, 0)
	return max(0, min(scroll, maxScroll))
}

func (m *model) compositeSettingsOverlay(base string) string {
	rendered, bx, by, _ := m.settingsLayout()

	compositor := lipgloss.NewCompositor(
		lipgloss.NewLayer(dimBaseForModal(base)).X(0).Y(0),
		lipgloss.NewLayer(rendered).X(bx).Y(by).Z(1),
	)
	canvas := lipgloss.NewCanvas(m.width, m.height)
	canvas.Compose(compositor)
	return canvas.Render()
}
