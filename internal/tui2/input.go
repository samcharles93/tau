package tui2

import (
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	tauchat "github.com/samcharles93/tau/internal/chat"
	"github.com/samcharles93/tau/internal/theme"
)

// clearInput resets the input buffer and cursor together - every reset site
// must clear both or the cursor can end up pointing past the end of a
// shorter (or empty) buffer.
func (m *model) clearInput() {
	m.input = ""
	m.inputCursor = 0
	m.inputModeCommand = ""
	m.inputSel.clear()
	m.compDismissed = false
	m.compDismissedToken = ""
	// Attachments are bound to the submitted text's placeholders; once the
	// buffer is cleared they can no longer resolve, so drop them.
	m.attachments = nil
}

// clearScreen wipes the visible scrollback (Ctrl+Shift+L) without touching the
// underlying chat session - unlike /clear, which sends a
// ResetChatSessionCommand and actually starts a new session, this only
// clears what's rendered locally. The next ChatSessionSnapshotEvent (e.g.
// from /session, /resume) still rebuilds renderedLines from the real
// session history, so nothing is actually lost.
func (m *model) clearScreen() {
	m.renderedLines = m.renderedLines[:0]
	m.committedGroups = m.committedGroups[:0]
	m.committedReasoning = m.committedReasoning[:0]
	m.viewport.SetContentLines(m.renderedLines)
	m.autoFollow = true
	m.viewportSel.clear()
	m.viewport.GotoBottom()
}

// deleteInputSelection removes the currently selected input range (if any),
// moves the cursor to where the selection started, and clears it. Reports
// whether there was a selection to consume, so insertAtCursor/backspaceAt-
// Cursor/deleteAtCursor can fall back to their normal single-character
// behavior when there wasn't one - this is what makes typing/backspace/
// delete replace or remove a mouse-dragged selection, exactly like any
// normal text field.
func (m *model) deleteInputSelection() bool {
	lo, hi, ok := m.inputSel.bounds()
	if !ok {
		return false
	}
	rs := []rune(m.input)
	lo = max(min(lo, len(rs)), 0)
	hi = max(min(hi, len(rs)), 0)
	rs = append(rs[:lo], rs[hi:]...)
	m.input = string(rs)
	m.inputCursor = lo
	m.inputSel.clear()
	return true
}

func (m *model) insertAtCursor(s string) {
	m.deleteInputSelection()
	rs := []rune(m.input)
	ins := []rune(s)
	nr := make([]rune, 0, len(rs)+len(ins))
	nr = append(nr, rs[:m.inputCursor]...)
	nr = append(nr, ins...)
	nr = append(nr, rs[m.inputCursor:]...)
	m.input = string(nr)
	m.inputCursor += len(ins)
}

func (m *model) backspaceAtCursor() {
	if m.deleteInputSelection() {
		return
	}
	if m.inputCursor <= 0 {
		return
	}
	rs := []rune(m.input)
	rs = append(rs[:m.inputCursor-1], rs[m.inputCursor:]...)
	m.input = string(rs)
	m.inputCursor--
}

func (m *model) deleteAtCursor() {
	if m.deleteInputSelection() {
		return
	}
	rs := []rune(m.input)
	if m.inputCursor >= len(rs) {
		return
	}
	rs = append(rs[:m.inputCursor], rs[m.inputCursor+1:]...)
	m.input = string(rs)
}

func (m *model) moveCursorLeft() {
	if minPos := m.inputPromptStripRunes(); m.inputCursor > minPos {
		m.inputCursor--
	}
}

func (m *model) moveCursorRight() {
	if m.inputCursor < utf8.RuneCountInString(m.input) {
		m.inputCursor++
	}
}

func (m *model) killToLineStart() {
	rs := []rune(m.input)
	m.input = string(rs[m.inputCursor:])
	m.inputCursor = 0
}

func (m *model) killToLineEnd() {
	rs := []rune(m.input)
	if m.inputCursor < len(rs) {
		m.input = string(rs[:m.inputCursor])
	}
}

func (m *model) wordLeft() int {
	rs := []rune(m.input)
	minPos := m.inputPromptStripRunes()
	i := m.inputCursor
	for i > minPos && rs[i-1] == ' ' {
		i--
	}
	for i > minPos && rs[i-1] != ' ' && rs[i-1] != '\n' {
		i--
	}
	return max(i, minPos)
}

func (m *model) wordRight() int {
	rs := []rune(m.input)
	i := m.inputCursor
	for i < len(rs) && rs[i] != ' ' && rs[i] != '\n' {
		i++
	}
	for i < len(rs) && rs[i] == ' ' {
		i++
	}
	return i
}

func (m *model) deleteWordBeforeCursor() {
	i := m.wordLeft()
	rs := []rune(m.input)
	rs = append(rs[:i], rs[m.inputCursor:]...)
	m.input = string(rs)
	m.inputCursor = i
}

// atFirstLineStart/atLastLineEnd gate Up/Down between history recall and
// intra-buffer cursor movement (see the "up"/"down" cases in handleKey).
func (m *model) atFirstLineStart() bool { return m.inputCursor <= m.inputPromptStripRunes() }

func (m *model) atLastLineEnd() bool {
	return m.inputCursor >= utf8.RuneCountInString(m.input)
}

// splitInputLines returns the logical lines (split on '\n') of m.input.
func (m *model) splitInputLines() [][]rune {
	rs := []rune(m.input)
	var out [][]rune
	start := 0
	for i, r := range rs {
		if r == '\n' {
			out = append(out, rs[start:i])
			start = i + 1
		}
	}
	return append(out, rs[start:])
}

// cursorLineCol returns (line index, column) for the current cursor.
func (m *model) cursorLineCol(lines [][]rune) (int, int) {
	pos := 0
	for idx, ln := range lines {
		end := pos + len(ln)
		if m.inputCursor <= end {
			return idx, m.inputCursor - pos
		}
		pos = end + 1 // +1 for the newline
	}
	return len(lines) - 1, len(lines[len(lines)-1])
}

// linePos returns the absolute cursor index for (line, col) within lines.
func linePos(lines [][]rune, targetLine, col int) int {
	pos := 0
	for i := range targetLine {
		pos += len(lines[i]) + 1
	}
	return pos + min(col, len(lines[targetLine]))
}

// moveCursorVert moves the cursor up (-1) or down (+1) one logical line,
// preserving visual display column where possible (accounting for any
// promoted shell prefix stripped from line 0 so Up never lands behind "!"/"!!").
func (m *model) moveCursorVert(dir int) {
	lines := m.splitInputLines()
	curLine, curCol := m.cursorLineCol(lines)
	target := curLine + dir
	if target < 0 || target >= len(lines) {
		return
	}
	strip := m.inputPromptStripRunes()
	displayCol := curCol
	if curLine == 0 && strip > 0 {
		displayCol = max(curCol-strip, 0)
	}
	var col int
	if target == 0 && strip > 0 {
		minCol := min(strip, len(lines[0]))
		col = max(min(strip+displayCol, len(lines[0])), minCol)
	} else {
		col = min(displayCol, len(lines[target]))
	}
	m.inputCursor = linePos(lines, target, col)
}

const (
	messageModeQueue = "queue"
	messageModeSteer = "steer"
)

func (m *model) effectiveMessageMode() string {
	if strings.EqualFold(strings.TrimSpace(m.messageMode), messageModeSteer) {
		return messageModeSteer
	}
	return messageModeQueue
}

// busySteerCue reports whether the composer should display the steer cue while
// a turn is running in steer mode (plain prompt text injects before the next
// tool or model step on Enter, while slash, skill, and shell commands retain
// their normal chrome).
func (m *model) busySteerCue() bool {
	if !m.inResponse() || m.effectiveMessageMode() != messageModeSteer {
		return false
	}
	text := strings.TrimSpace(m.input)
	return !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "!") && !strings.HasPrefix(text, "$")
}

// inputPromptSpec returns the rendered prompt prefix and how many leading
// runes of line 0 of m.input are represented by that prefix ("!" -> 1,
// "!!" -> 2) so the prefix isn't duplicated in the input buffer display.
// It is the single source of truth for renderInputArea, renderInputLineRows,
// inputPositionAt, and cursor-navigation bounds.
func (m *model) inputPromptSpec() (prefix string, stripRunes int) {
	if m.steering {
		return inputSteerPromptStyle.Render("(steer) > "), 0
	}
	if strings.HasPrefix(m.input, "!!") {
		return inputShellLocalPromptStyle.Render("!! "), 2
	}
	if strings.HasPrefix(m.input, "!") {
		return inputShellPromptStyle.Render("! "), 1
	}
	if m.busySteerCue() {
		return inputSteerPromptStyle.Render("(steer) > "), 0
	}
	return inputPromptStyle.Render("> "), 0
}

func (m *model) inputPromptStripRunes() int {
	_, stripRunes := m.inputPromptSpec()
	return stripRunes
}

// inputBoxInnerWidth returns the usable column width inside the input box's
// left/right borders and 1-space inner horizontal padding.
func inputBoxInnerWidth(boxWidth int) int {
	if boxWidth <= 0 {
		boxWidth = 80
	}
	return max(boxWidth-4, 1)
}

// shiftLineSpans shifts absolute rune placeholder spans by -stripRunes for
// line 0 display when leading trigger runes ("!"/"!!") are promoted into the
// prompt prefix.
func shiftLineSpans(spans []placeholderSpan, stripRunes int) []placeholderSpan {
	if stripRunes <= 0 || len(spans) == 0 {
		return spans
	}
	out := make([]placeholderSpan, 0, len(spans))
	for _, sp := range spans {
		s := max(sp.start-stripRunes, 0)
		e := max(sp.end-stripRunes, 0)
		if e > s {
			out = append(out, placeholderSpan{start: s, end: e})
		}
	}
	return out
}

// renderInputArea draws the (possibly multi-line) input buffer with a
// highlighted block at the caret position - mirrors pkg/taui/lineinput.go's
// visual cursor (a coloured background over the character under the cursor)
// rather than the terminal's native cursor, so it composes as plain content
// alongside the rest of View()'s single string.
func (m *model) renderInputArea() string {
	lines := m.splitInputLines()
	curLine, curCol := m.cursorLineCol(lines)
	selLoAbs, selHiAbs, hasSel := m.inputSel.bounds()

	innerWidth := inputBoxInnerWidth(m.width)
	prefix, stripRunes := m.inputPromptSpec()
	prefixWidth := visibleWidth(stripANSI(prefix))
	body := make([]string, 0, len(lines))
	cursorBodyIdx := 0
	spans := m.imagePlaceholderSpans()
	cursorSt := m.cursorStyle()
	for i, ln := range lines {
		rows, cursorRow := renderInputLineRows(prefix, prefixWidth, stripRunes, lines, i, ln, curLine, curCol, selLoAbs, selHiAbs, hasSel, innerWidth, spans, cursorSt)
		if cursorRow >= 0 {
			cursorBodyIdx = len(body) + cursorRow
		}
		body = append(body, rows...)
	}
	if desc := m.inputModePlaceholder(); desc != "" && len(body) > 0 {
		lastIdx := len(body) - 1
		if rem := innerWidth - visibleWidth(stripANSI(body[lastIdx])); rem > 0 {
			body[lastIdx] += inputPlaceholderStyle.Render(truncateANSIToWidth(desc, rem, "…"))
		}
	}

	_, borderStyle, titleStyle := m.inputModeChrome()
	badgeTitle := m.inputModeBadgeTitle()
	body, _, hint := m.clipInputBodyWindow(body, cursorBodyIdx)
	// Attachment rows always render below the (possibly clipped) input body,
	// so a long buffer scrolling the input can never hide them.
	body = append(body, m.renderAttachmentLines()...)
	return renderInputBox(m.width, badgeTitle, borderStyle, titleStyle, body, hint)
}

// lineSelectionBounds converts absolute selection bounds into this line's
// local rune range, reporting whether any of the selection overlaps the line.
func lineSelectionBounds(lineStartAbs, lineLen, selLoAbs, selHiAbs int, hasSel bool) (lo, hi int, has bool) {
	if !hasSel {
		return 0, 0, false
	}
	lo = max(selLoAbs-lineStartAbs, 0)
	hi = min(selHiAbs-lineStartAbs, lineLen)
	return lo, hi, lo < hi
}

// stripPromptPrefixLine strips stripRunes from line 0's display runes,
// shifting the local cursor, selection bounds, and placeholder spans by the
// same count so promoted prompt prefixes ("!"/"!!") aren't duplicated in the
// buffer view.
func stripPromptPrefixLine(ln []rune, stripRunes int, isCurLine bool, curCol int, lineHasSel bool, selLo, selHi int, spans []placeholderSpan) (displayLn []rune, displayCurCol int, newHasSel bool, newSelLo, newSelHi int, displaySpans []placeholderSpan) {
	strip := min(stripRunes, len(ln))
	displayLn = ln[strip:]
	displayCurCol = curCol
	if isCurLine {
		displayCurCol = max(curCol-strip, 0)
	}
	if lineHasSel {
		selLo = max(selLo-strip, 0)
		selHi = max(selHi-strip, 0)
		lineHasSel = selLo < selHi
	}
	return displayLn, displayCurCol, lineHasSel, selLo, selHi, shiftLineSpans(spans, strip)
}

// renderInputLineRows renders logical line i (runes ln) of the input into
// wrapped body rows. It returns the rows plus the index of the row carrying
// the cursor (-1 when the cursor is on another line), so renderInputArea can
// keep clipInputBodyWindow's cursor window correct.
func renderInputLineRows(prefix string, prefixWidth, stripRunes int, lines [][]rune, i int, ln []rune, curLine, curCol, selLoAbs, selHiAbs int, hasSel bool, innerWidth int, spans []placeholderSpan, cursorSt lipgloss.Style) (rows []string, cursorRow int) {
	contentWidth := max(innerWidth-prefixWidth, 1)
	continuationPrefix := strings.Repeat(" ", prefixWidth)

	// Selection bounds are absolute rune positions into m.input; convert
	// to this line's own local rune range so per-chunk rendering can treat
	// them the same way it already treats curCol.
	selLo, selHi, lineHasSel := lineSelectionBounds(linePos(lines, i, 0), len(ln), selLoAbs, selHiAbs, hasSel)

	displayLn := ln
	displayCurCol := curCol
	displaySpans := spans
	if i == 0 && stripRunes > 0 {
		displayLn, displayCurCol, lineHasSel, selLo, selHi, displaySpans = stripPromptPrefixLine(
			ln, stripRunes, curLine == 0, curCol, lineHasSel, selLo, selHi, spans,
		)
	}

	chunks := wrapInputLine(displayLn, contentWidth)
	if i == curLine && displayCurCol == len(displayLn) && len(chunks) > 0 {
		last := chunks[len(chunks)-1]
		if visibleWidth(string(displayLn[last.start:last.end])) >= contentWidth {
			chunks = append(chunks, inputLineChunk{start: len(displayLn), end: len(displayLn)})
		}
	}
	cursorRow = -1
	for j, chunk := range chunks {
		rowPrefix := prefix
		if i > 0 || j > 0 {
			rowPrefix = continuationPrefix
		}

		hasCursor := i == curLine && ((displayCurCol >= chunk.start && displayCurCol < chunk.end) || (displayCurCol == len(displayLn) && j == len(chunks)-1))
		if hasCursor {
			cursorRow = len(rows)
		}
		rows = append(rows, renderInputChunkRow(displayLn, chunk, rowPrefix, displaySpans, cursorSt, hasCursor, displayCurCol, lineHasSel, selLo, selHi))
	}
	return rows, cursorRow
}

// inputPositionAt maps a (row, col) coordinate within the rendered input
// box's text area - row 0 is the box's top border; col 0 is the box's left
// border - to a rune index into m.input. This is the inverse of
// renderInputArea's own layout math (same prefix/strip/wrap/clip calls), so a
// click positions the cursor at exactly the character under the mouse.
func (m *model) inputPositionAt(row, col int) int {
	lines := m.splitInputLines()
	curLine, curCol := m.cursorLineCol(lines)

	innerWidth := inputBoxInnerWidth(m.width)
	prefix, stripRunes := m.inputPromptSpec()
	prefixWidth := visibleWidth(stripANSI(prefix))
	contentWidth := max(innerWidth-prefixWidth, 1)
	textCol := max(col-2-prefixWidth, 0) // -1 left border, -1 inner padding space

	type rowRange struct {
		lineIdx int
		start   int
		end     int
	}
	var allRows []rowRange
	cursorBodyIdx := 0
	for i, ln := range lines {
		strip := 0
		if i == 0 && stripRunes > 0 {
			strip = min(stripRunes, len(ln))
		}
		displayLn := ln[strip:]
		displayCurCol := curCol
		if i == 0 {
			displayCurCol = max(curCol-strip, 0)
		}
		chunks := wrapInputLine(displayLn, contentWidth)
		for j, ch := range chunks {
			if i == curLine && ((displayCurCol >= ch.start && displayCurCol < ch.end) || (displayCurCol == len(displayLn) && j == len(chunks)-1)) {
				cursorBodyIdx = len(allRows)
			}
			allRows = append(allRows, rowRange{
				lineIdx: i,
				start:   strip + ch.start,
				end:     strip + ch.end,
			})
		}
	}

	start, hasHint := m.inputWindowBounds(len(allRows), cursorBodyIdx)
	bodyRowOffset := 1 // top border
	if hasHint {
		bodyRowOffset = 2 // top border + scroll hint row
	}
	bodyRow := row - bodyRowOffset
	if bodyRow < 0 {
		return stripRunes
	}
	targetRow := start + bodyRow
	if targetRow >= 0 && targetRow < len(allRows) {
		r := allRows[targetRow]
		rel := min(textCol, r.end-r.start)
		return linePos(lines, r.lineIdx, r.start+rel)
	}
	// Past all rendered lines (e.g. the placeholder row, or below the
	// content) - snap to the very end of the buffer.
	return utf8.RuneCountInString(m.input)
}

// inputSelectionText returns the substring of m.input between rune
// positions lo and hi (half-open - these are cursor positions, not
// inclusive line indices like the viewport's), for finalizeSelection.
func (m *model) inputSelectionText(lo, hi int) string {
	runes := []rune(m.input)
	lo = max(min(lo, len(runes)), 0)
	hi = max(min(hi, len(runes)), 0)
	if lo >= hi {
		return ""
	}
	return string(runes[lo:hi])
}

type inputLineChunk struct {
	start int
	end   int
}

func wrapInputLine(ln []rune, maxWidth int) []inputLineChunk {
	if maxWidth < 1 {
		maxWidth = 1
	}
	if len(ln) == 0 {
		return []inputLineChunk{{start: 0, end: 0}}
	}

	var chunks []inputLineChunk
	start, width := 0, 0
	for i, r := range ln {
		rw := max(visibleWidth(string(r)), 1)
		if width > 0 && width+rw > maxWidth {
			chunks = append(chunks, inputLineChunk{start: start, end: i})
			start = i
			width = 0
		}
		width += rw
	}
	chunks = append(chunks, inputLineChunk{start: start, end: len(ln)})
	return chunks
}

// renderInputChunkRow renders one wrapped chunk of the input buffer as a
// single body row, splitting at placeholder spans so "[Image #N]" tokens can
// be styled distinctly from the surrounding text (see attachments.go).
func renderInputChunkRow(ln []rune, chunk inputLineChunk, rowPrefix string, spans []placeholderSpan, cursorSt lipgloss.Style, hasCursor bool, curCol int, lineHasSel bool, selLo, selHi int) string {
	segs := splitBySpans(chunk.start, chunk.end, spans)
	if len(segs) == 1 && !segs[0].placeholder {
		switch {
		case !hasCursor && !lineHasSel:
			return rowPrefix + inputStyle.Render(string(ln[chunk.start:chunk.end]))
		default:
			return rowPrefix + renderInputChunk(ln, chunk.start, chunk.end, inputStyle, cursorSt, hasCursor, curCol, lineHasSel, selLo, selHi)
		}
	}
	var sb strings.Builder
	sb.WriteString(rowPrefix)
	for _, seg := range segs {
		st := inputStyle
		if seg.placeholder {
			st = inputAttachmentStyle
		}
		switch {
		case !hasCursor && !lineHasSel:
			sb.WriteString(st.Render(string(ln[seg.start:seg.end])))
		default:
			sb.WriteString(renderInputChunk(ln, seg.start, seg.end, st, cursorSt, hasCursor, curCol, lineHasSel, selLo, selHi))
		}
	}
	return sb.String()
}

func (m *model) inputModePlaceholder() string {
	if m.inputModeCommand != "" && strings.TrimSpace(m.input) == "" {
		if entry, ok := slashIndex[m.inputModeCommand]; ok && entry.isAgent {
			return entry.description
		}
	}
	text := m.input
	if !strings.HasPrefix(text, "/") || !strings.HasSuffix(text, " ") {
		return ""
	}
	name, args := slashNameAndArgs(text)
	if args != "" {
		return ""
	}
	entry, ok := slashIndex[name]
	if !ok || !entry.isAgent {
		return ""
	}
	return entry.description
}

func (m *model) inputModeTitle() string {
	if m.steering || m.busySteerCue() {
		return "steer"
	}
	if m.inputModeCommand != "" {
		if entry, ok := slashIndex[m.inputModeCommand]; ok && entry.isAgent {
			return entry.modeLabel()
		}
	}
	text := strings.TrimSpace(m.input)
	switch {
	case strings.HasPrefix(text, "!!"):
		return "shell local"
	case strings.HasPrefix(text, "!"):
		return "shell"
	case strings.HasPrefix(text, "/"):
		name, _ := slashNameAndArgs(text)
		if entry, ok := slashIndex[name]; ok {
			if entry.isAgent {
				return entry.modeLabel()
			}
			return "command"
		}
		return "command"
	default:
		return "chat"
	}
}

// inputModeBadgeTitle returns the composer border badge label with a trailing
// caret indicating clickability ("chat ▾", flipping to "chat ▴" while the
// mode selector popover is open).
func (m *model) inputModeBadgeTitle() string {
	caret := "▾"
	if m.modeMenu != nil {
		caret = "▴"
	}
	return m.inputModeTitle() + " " + caret
}

func (m *model) inputModeChrome() (title string, borderStyle, titleStyle lipgloss.Style) {
	title = m.inputModeTitle()
	switch title {
	case "steer":
		return title, inputBoxStyle, inputSteerPromptStyle
	case "shell":
		return title, lipgloss.NewStyle().Foreground(themeHex(theme.BashFG)), inputShellPromptStyle
	case "shell local":
		return title, lipgloss.NewStyle().Foreground(themeHex(theme.BashExcludedFG)), inputShellLocalPromptStyle
	case "command":
		return title, inputBoxStyle, inputCommandTitleStyle
	case "chat":
		return title, inputBoxStyle, boxTitleStyle
	default:
		// Active agent modes (for example, Planning or Research).
		return title, inputBoxStyle, inputPromptStyle
	}
}

func (m *model) cycleInputMode() {
	if m.inResponse() || m.activePrompt != nil || m.bashRunning {
		return
	}
	m.inputSel.clear()
	modes := inputModes()
	if len(modes) == 0 {
		return
	}

	current := m.currentInputModeIndex(modes)
	next := (current + 1) % len(modes)
	m.inputModeCommand = modes[next].command
}

func (m *model) currentInputModeIndex(modes []inputMode) int {
	for i, mode := range modes {
		if mode.command == m.inputModeCommand {
			return i
		}
	}
	return 0
}

// inputBoxHeightFrac caps how much of the terminal height the input box may
// grow to before its body scrolls, instead of pushing the viewport off the
// top of the screen - mirrors help.go's helpOverlayHeightFrac, the same
// "clip to a fraction of the terminal" idea. Unlike the /help overlay, the
// input box has no user-driven scroll state: it's an active text buffer, not
// a static reference panel, so the visible window just follows the cursor
// (see clipInputBody) rather than tracking a scrollOffset field.
const inputBoxHeightFrac = 0.6

// inputBoxChromeLines is the input box's border + optional scroll-hint
// overhead: top border, scroll hint row when clipped, bottom border.
const inputBoxChromeLines = 3

// inputWindowBounds computes the first visible body row and whether a scroll
// hint row is shown when totalRows exceeds the input box's height budget.
func (m *model) inputWindowBounds(totalRows, cursorIdx int) (start int, clipped bool) {
	if m.height <= 0 {
		return 0, false
	}
	maxBoxHeight := max(int(float64(m.height)*inputBoxHeightFrac), inputBoxChromeLines+1)
	maxBodyLines := maxBoxHeight - inputBoxChromeLines
	if maxBodyLines >= totalRows {
		return 0, false
	}
	maxBodyLines = max(maxBodyLines, 1)

	// Bias the window toward showing up to the cursor (classic "scroll
	// minimally to keep the cursor in view" behavior) rather than centering
	// it, since the cursor is usually at the end while actively typing.
	start = cursorIdx - maxBodyLines + 1
	start = max(start, 0)
	start = min(start, totalRows-maxBodyLines)
	return start, true
}

// clipInputBodyWindow windows body down to fit within inputBoxHeightFrac of
// the terminal, keeping cursorIdx visible and returning the window start index
// plus an optional scroll hint.
func (m *model) clipInputBodyWindow(body []string, cursorIdx int) (clipped []string, start int, hint string) {
	start, isClipped := m.inputWindowBounds(len(body), cursorIdx)
	if !isClipped {
		return body, 0, ""
	}
	maxBoxHeight := max(int(float64(m.height)*inputBoxHeightFrac), inputBoxChromeLines+1)
	maxBodyLines := max(maxBoxHeight-inputBoxChromeLines, 1)
	end := min(start+maxBodyLines, len(body))

	switch {
	case start > 0 && end < len(body):
		hint = inputPlaceholderStyle.Render("⋮ scrolled - more above and below")
	case start > 0:
		hint = inputPlaceholderStyle.Render("⋮ more above")
	case end < len(body):
		hint = inputPlaceholderStyle.Render("⋮ more below")
	}
	return body[start:end], start, hint
}

func renderInputBox(width int, title string, borderStyle, titleStyle lipgloss.Style, lines []string, hint string) string {
	if width <= 0 {
		width = 80
	}
	if width < 8 {
		return strings.Join(lines, "\n")
	}

	innerWidth := max(width-2, 1)
	top, bottom := titledBoxBordersStyled(width, title, borderStyle, titleStyle)

	out := make([]string, 0, len(lines)+3)
	out = append(out, top)
	if hint != "" {
		out = append(out, renderInputBoxLine(innerWidth, borderStyle, hint))
	}
	for _, line := range lines {
		out = append(out, renderInputBoxLine(innerWidth, borderStyle, line))
	}
	out = append(out, bottom)
	return strings.Join(out, "\n")
}

// titledBoxBorders builds the top/bottom rules for a box-drawn box with its
// title embedded in the top rule (e.g. "╭ chat ─...─╮") - shared by
// renderInputBox and renderBoxAround (help.go) so every bordered box in the
// TUI draws its border the same way.
func titledBoxBorders(width int, title string) (top, bottom string) {
	return titledBoxBordersStyled(width, title, inputBoxStyle, boxTitleStyle)
}

func titledBoxBordersStyled(width int, title string, borderStyle, titleStyle lipgloss.Style) (top, bottom string) {
	label := " " + title + " "
	topRuleWidth := max(width-2-lipgloss.Width(label), 0)
	top = borderStyle.Render("╭") + titleStyle.Render(label) + borderStyle.Render(strings.Repeat("─", topRuleWidth)+"╮")
	bottom = borderStyle.Render("╰" + strings.Repeat("─", width-2) + "╯")
	return top, bottom
}

// renderInputBoxLine pads/truncates a (possibly styled) line to innerWidth
// (with 1-space left/right inner padding so content aligns with the 2-col
// transcript gutter) and wraps it in the box's side borders.
func renderInputBoxLine(innerWidth int, borderStyle lipgloss.Style, line string) string {
	contentWidth := max(innerWidth-2, 1)
	return borderStyle.Render("│") + " " + padVisible(line, contentWidth) + " " + borderStyle.Render("│")
}

// cursorStyle is the composer's cursor style: a filled block while the
// terminal window has focus, an outline-ish underline while it's blurred
// (#250). See inputCursorStyle/inputCursorBlurredStyle.
func (m *model) cursorStyle() lipgloss.Style {
	if m.focused {
		return inputCursorStyle
	}
	return inputCursorBlurredStyle
}

// renderInputChunk renders ln[chunkStart:chunkEnd], applying the block
// cursor (if hasCursor and cursorCol falls within this chunk, or sits
// exactly at chunkEnd - a cursor past the chunk's last rune still
// highlights a trailing blank cell so it's never invisible) and/or a
// reverse-video selection highlight for [selLo,selHi) - both absolute rune
// indices into the full ln, matching curCol's own convention. The cursor's
// own highlight takes visual priority over selection for the one rune it
// lands on. cursorSt is the cursor's style (see cursorStyle), so a blurred
// window can render it differently.
func renderInputChunk(ln []rune, chunkStart, chunkEnd int, st, cursorSt lipgloss.Style, hasCursor bool, cursorCol int, hasSel bool, selLo, selHi int) string {
	var b strings.Builder
	for p := chunkStart; p < chunkEnd; p++ {
		switch {
		case hasCursor && p == cursorCol:
			b.WriteString(cursorSt.Render(string(ln[p])))
		case hasSel && p >= selLo && p < selHi:
			b.WriteString("\x1b[7m")
			b.WriteString(st.Render(string(ln[p])))
			b.WriteString("\x1b[27m")
		default:
			b.WriteString(st.Render(string(ln[p])))
		}
	}
	if hasCursor && cursorCol == chunkEnd && cursorCol >= chunkStart {
		b.WriteString(cursorSt.Render(" "))
	}
	return b.String()
}

func (m *model) recallHistory(delta int) tea.Cmd {
	if len(m.history) == 0 {
		return nil
	}
	if m.historyIdx == -1 {
		// Start navigating: stash current input as draft before overwriting.
		m.draftInput = m.input
		if delta < 0 {
			m.historyIdx = len(m.history) - 1
		} else {
			m.historyIdx = 0
		}
	} else {
		m.historyIdx = min(max(m.historyIdx+delta, 0), len(m.history))
	}
	if m.historyIdx == len(m.history) {
		m.input = m.draftInput
	} else {
		m.input = m.history[m.historyIdx]
	}
	m.inputCursor = utf8.RuneCountInString(m.input)
	return nil
}

// seedHistoryFromMessages seeds the input history (Up/Down recall) from a
// loaded session's user messages - mirrors
// internal/tui/inline_chat.go's function of the same name. Leaves the
// current history untouched when the session had no user messages, rather
// than clearing it.
func (m *model) seedHistoryFromMessages(messages []tauchat.ChatMessage) {
	var prompts []string
	for _, msg := range messages {
		if msg.Role == tauchat.ChatRoleUser && strings.TrimSpace(msg.Content) != "" {
			prompts = append(prompts, msg.Content)
		}
	}
	if len(prompts) > 0 {
		m.history = prompts
		m.historyIdx = -1
	}
}

// submitPreflight validates a submission before the composer is cleared.
// ok is false when the submission must not proceed: text empty (a no-op),
// the vision gate blocking image attachments on a text-only model, or an
// unavailable agent mode - in those cases the returned Cmd carries the
// notification (if any) and the composer is left intact.
func (m *model) submitPreflight(text string, attachments []tauchat.ChatAttachment, modeCommand string) (cmd tea.Cmd, ok bool) {
	if text == "" {
		// Empty Enter is a no-op and keeps the selected agent mode active.
		return nil, false
	}
	// Vision gate: a model known to be text-only would reject the image parts
	// with a 400 on every turn (poisoning the session history), so block the
	// submit here and leave the composer intact for a /model switch.
	if msg := m.imageGateNotification(attachments); msg != "" {
		return m.setNotification(msg), false
	}
	if modeCommand != "" && !strings.HasPrefix(text, "/") && !strings.HasPrefix(text, "!") {
		entry, ok := slashIndex[modeCommand]
		if !ok || !entry.isAgent || !entry.modeSwitch {
			// Preserve the draft and selected mode when validation fails; the
			// user can recover by cycling back to chat or another valid mode.
			return m.setNotification("agent mode unavailable: " + modeCommand), false
		}
	}
	return nil, true
}

func (m *model) submitInput() tea.Cmd {
	// Interactive prompt active: handle prompt input.
	if m.activePrompt != nil {
		return m.resolvePrompt()
	}

	// When a turn is already running, Enter either queues behind the turn
	// (queue mode, default) or steers before the next tool/model step
	// (steer mode). Ctrl+S offers the opposite action so both stay one
	// keystroke away.
	if m.bashRunning {
		m.clearInput()
		return m.setNotification("still waiting for a response…")
	}

	text := strings.TrimSpace(m.input)
	// Resolve inline image attachments before clearInput drops them: only
	// placeholders still present in the submitted text are sent.
	attachments := m.liveAttachments(text)
	modeCommand := m.inputModeCommand
	if cmd, ok := m.submitPreflight(text, attachments, modeCommand); !ok {
		return cmd
	}
	m.clearInput()
	m.historyIdx = -1  // reset history navigation
	m.compSelected = 0 // reset completion dropdown selection
	m.compToken = ""
	// Record in history - every submitted line is recallable via up-arrow,
	// slash commands and bash commands included, not just LLM prompts.
	m.history = append(m.history, text)

	// Slash commands.
	if strings.HasPrefix(text, "/") {
		return m.handleSlashCommand(text)
	}

	// Skill invocation: $skillname [args].
	if strings.HasPrefix(text, "$") {
		return m.handleSkillInvocation(text)
	}

	// Bash mode: !command (or !!command, excluded from what the model sees)
	// runs outside the LLM turn loop. handleBashCommand does its own
	// bang-stripping on the full text, not just a single "!".
	if strings.HasPrefix(text, "!") {
		return m.handleBashCommand(text)
	}

	// Agent modes are control state, not input scaffolding. Apply the mode
	// only at submission so the composer contains exactly what the user
	// typed and copied/history text never leaks a synthetic "/plan" prefix.
	if modeCommand != "" {
		return m.runAgentCommand(modeCommand, text, attachments)
	}

	// Debounce guard: 300ms between submits (P2 #27).
	if elapsed := time.Since(m.lastSubmit); elapsed < 300*time.Millisecond {
		return m.setNotification("slow down - submit debounced")
	}
	m.lastSubmit = time.Now()

	// Mid-turn steer mode injects the prompt before the next tool or model
	// step via SteerChatPromptCommand; queue mode holds it for the next turn.
	if m.inResponse() && m.effectiveMessageMode() == messageModeSteer {
		return m.sendSteerPrompt(text, attachments)
	}
	return m.startOrQueueTurn(text, attachments)
}

func (m *model) sendSteerPrompt(text string, attachments []tauchat.ChatAttachment) tea.Cmd {
	m.steering = true
	return sendCommand(m.runtime, tauchat.SteerChatPromptCommand{
		SessionID:   m.sessionID,
		RequestID:   tauchat.NewRequestID(),
		Prompt:      text,
		Attachments: attachments,
		SubmittedAt: time.Now().UTC(),
	})
}

// startOrQueueTurn sends a prompt, queueing it behind a running turn.
func (m *model) startOrQueueTurn(text string, attachments []tauchat.ChatAttachment) tea.Cmd {
	if m.inResponse() {
		m.turnQueue = append(m.turnQueue, queuedTurn{text: text, attachments: attachments})
		return m.setNotification("queued - will send after current response")
	}

	// Record the user message locally for immediate display. Submitting a
	// prompt always means "show me what happens next" - resume following.
	m.autoFollow = true
	m.appendMessage("user", text)
	m.steering = false
	// Error and cancellation describe the prior turn, not the session. Clear
	// either terminal label as soon as the user starts the next turn instead
	// of waiting for the runtime's response-start event.
	m.agentState = agentThinking

	return sendCommand(m.runtime, tauchat.SubmitChatPromptCommand{
		SessionID:   m.sessionID,
		RequestID:   tauchat.NewRequestID(),
		Prompt:      text,
		Attachments: attachments,
		SubmittedAt: time.Now().UTC(),
	})
}

// drainTurnQueue sends the next queued prompt, if any.
func (m *model) drainTurnQueue() tea.Cmd {
	if len(m.turnQueue) == 0 {
		return nil
	}
	next := m.turnQueue[0]
	m.turnQueue = m.turnQueue[1:]
	return m.startOrQueueTurn(next.text, next.attachments)
}
