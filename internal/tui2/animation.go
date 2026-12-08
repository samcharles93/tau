package tui2

import (
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
)

// This file holds the "living" presentation touches that keep tui2 from
// feeling robotic while a turn is in flight: a calm dot animation for the
// working indicator, a compact elapsed-time formatter for tool rows, and
// the per-state glyphs for tool rows. All of it is driven off the existing
// 80ms spinner tick (see model.spinnerFrame) - no goroutines, no extra
// timers - so it composes through Bubbletea's normal Update/View flow.

// startTick arms the shared 80ms animation tick unless a chain is already
// live, so every animation source (turn progress, tool flash, completion
// acknowledgment) rides a single chain instead of piling up parallel ones
// that would double-step the frame counter.
func (m *model) startTick() tea.Cmd {
	if m.tickRunning {
		return nil
	}
	m.tickRunning = true
	return spinTick()
}

// animating reports whether anything on screen is still moving, so tickMsg
// knows whether to keep the chain alive.
func (m *model) animating() bool {
	return m.inResponse() || m.flashFrames > 0 || m.doneFrames > 0 ||
		(m.settingsOverlay != nil && m.settingsOverlay.flashFrames > 0)
}

// toolFlashTicks is how many 80ms ticks a tool-row highlight flash lasts:
// long enough to register as acknowledgment (~240ms), short enough not to
// feel like a state change of its own.
const toolFlashTicks = 3

// flashTool marks id as the tool row to highlight for toolFlashTicks ticks,
// acknowledging a focus change or expand/collapse that otherwise renders as
// an instant, silent swap (#252). Returns the Cmd that keeps the shared tick
// running for the flash's lifetime.
func (m *model) flashTool(id string) tea.Cmd {
	if id == "" {
		return nil
	}
	m.flashToolID = id
	m.flashFrames = toolFlashTicks
	return m.startTick()
}

// toolFlashing reports whether id's row should currently render flashed.
func (m *model) toolFlashing(id string) bool {
	return m.flashFrames > 0 && m.flashToolID == id
}

// doneTicks is how many 80ms ticks the status bar's completion
// acknowledgment stays up (~2s) before settling back to Ready (#251).
const doneTicks = 25

// thinkingDotFrames are the three animation frames for the working indicator:
// a single dot, two dots, three dots, then repeat.
var thinkingDotFrames = [...]string{
	"●",
	"●●",
	"●●●",
}

// thinkingDotFrameTicks is how many 80ms spinner ticks each dot frame stays
// visible before advancing. At 6 ticks per frame, each visual frame lasts
// ~480ms, giving a calm, unhurried pulse.
const thinkingDotFrameTicks = 6

// thinkingDots returns the dot frame for a given spinnerFrame index, advancing
// every thinkingDotFrameTicks ticks and wrapping through the three frames.
// Pure and total - safe for any int input, including negative values.
func thinkingDots(frame int) string {
	index := frame / thinkingDotFrameTicks
	n := len(thinkingDotFrames)
	return thinkingDotFrames[((index%n)+n)%n]
}

// formatElapsed renders a running duration compactly: whole seconds under a
// minute ("4s"), then "m:ss" ("1:07") beyond. Sub-second waits show "0s" so
// the clock is present from the first frame rather than blinking in late.
func formatElapsed(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d.Seconds())
	if secs < 60 {
		return strconv.Itoa(secs) + "s"
	}
	return strconv.Itoa(secs/60) + ":" + pad2(secs%60)
}

// formatToolDuration renders a settled tool call's duration with sub-second
// precision so fast tool calls read accurately instead of showing "0s":
// <1ms -> "<1ms", <1s -> "<N>ms", <10s -> one-decimal seconds ("1.4s"),
// >=10s -> formatElapsed ("12s", "1:07").
func formatToolDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Millisecond:
		return "<1ms"
	case d < time.Second:
		return strconv.FormatInt(d.Milliseconds(), 10) + "ms"
	case d < 10*time.Second:
		return formatTurnElapsed(d)
	default:
		return formatElapsed(d)
	}
}

func pad2(n int) string {
	if n < 10 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}

// toolGlyph returns the leading glyph for a tool row in a given lifecycle
// state: a live braille spinner frame while pending/running (so the row
// visibly works), a check when done, a cross on error. frame is the shared
// spinner tick so every running row animates in lockstep.
func toolGlyph(status string, frame int) string {
	switch status {
	case "done":
		return "✓"
	case "error":
		return "✗"
	default: // pending, running
		return spinnerFrames[frame%len(spinnerFrames)]
	}
}
