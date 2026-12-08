package tui2

import (
	"math"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/samcharles93/tau/internal/theme"
	"github.com/samcharles93/tau/pkg/taui/termkit"
)

// tickDurationSeconds matches spinTick's 80ms cadence in model.go.
const tickDurationSeconds = 0.08

// subCharBlocks holds Unicode eighth-block glyphs from 1/8 to 8/8 width,
// giving an 8-cell bar 64 discrete visual fill steps.
var subCharBlocks = [8]rune{'▏', '▎', '▍', '▌', '▋', '▊', '▉', '█'}

var (
	leaderDotStyle = lipgloss.NewStyle().Foreground(themeHex(theme.SecondaryColor)).Faint(true)
	faintReset     = strings.NewReplacer(
		"\x1b[m", "\x1b[m\x1b[2m",
		"\x1b[0m", "\x1b[0m\x1b[2m",
	)
)

func clamp01(t float64) float64 {
	return max(0, min(t, 1))
}

// easeOutCubic maps t in [0, 1] onto a smooth ease-out curve.
func easeOutCubic(t float64) float64 {
	t = clamp01(t)
	inv := 1 - t
	return 1 - inv*inv*inv
}

// lerpColor linearly interpolates between RGB colors a and b at progress t in [0, 1].
func lerpColor(a, b termkit.Color, t float64) termkit.Color {
	t = clamp01(t)
	return termkit.Color{
		lerpByte(a[0], b[0], t),
		lerpByte(a[1], b[1], t),
		lerpByte(a[2], b[2], t),
	}
}

func lerpByte(a, b uint8, t float64) uint8 {
	v := math.Round(float64(a) + (float64(b)-float64(a))*t)
	return uint8(max(0, min(v, 255)))
}

// breathingDotColor computes a 0.5 Hz sinusoidal color pulse between base and
// peak derived from the shared 80ms spinner frame.
func breathingDotColor(frame int, peak, base termkit.Color) termkit.Color {
	elapsed := float64(frame) * tickDurationSeconds
	t := 0.5 + 0.5*math.Sin(2*math.Pi*0.5*elapsed)
	return lerpColor(base, peak, t)
}

// shimmerText applies a restrained 4-cell traveling highlight crest between
// base and peak across text, driven purely from the shared 80ms frame counter.
func shimmerText(text string, frame int, peak, base termkit.Color) string {
	runes := []rune(text)
	if len(runes) == 0 {
		return ""
	}
	const radius = 2.5
	span := float64(len(runes)) + radius*2
	pos := math.Mod(float64(frame)*0.45, span)
	if pos < 0 {
		pos += span
	}
	center := pos - radius

	var b strings.Builder
	for i, r := range runes {
		dist := math.Abs(float64(i) - center)
		weight := 0.0
		if dist < radius {
			weight = 0.5 * (1 + math.Cos(math.Pi*dist/radius))
		}
		c := lerpColor(base, peak, weight)
		b.WriteString(lipgloss.NewStyle().Foreground(themeHex(c)).Render(string(r)))
	}
	return b.String()
}

// busyShimmerStyle returns a status-bar segment styler combining a 0.5 Hz
// breathing leading dot ("● ") with a subtle traveling highlight across the
// active label.
func busyShimmerStyle(frame int, accent termkit.Color) func(string) string {
	trough := lerpColor(theme.SecondaryColor, accent, 0.45)
	return func(s string) string {
		if rest, ok := strings.CutPrefix(s, "● "); ok {
			dotColor := breathingDotColor(frame, accent, theme.SecondaryColor)
			dot := lipgloss.NewStyle().Foreground(themeHex(dotColor)).Render("●")
			return dot + " " + shimmerText(rest, frame, accent, trough)
		}
		return shimmerText(s, frame, accent, trough)
	}
}

// doneFadeColor eases the completion acknowledgment from Sage Green toward
// Mid-Slate as doneFrames counts down to zero.
func doneFadeColor(framesRemaining int) termkit.Color {
	progress := 1 - clamp01(float64(framesRemaining)/float64(doneTicks))
	return lerpColor(theme.ToneSuccess, theme.SecondaryColor, easeOutCubic(progress))
}

// toolFlashStyleForFrame returns a 3-tick eased Warm Ochre highlight style for
// a newly focused or toggled tool row.
func toolFlashStyleForFrame(framesRemaining int) lipgloss.Style {
	progress := clamp01(float64(framesRemaining) / float64(toolFlashTicks))
	c := lerpColor(theme.ToneBody, theme.AccentColor, easeOutCubic(progress))
	return lipgloss.NewStyle().Foreground(themeHex(c)).Bold(true)
}

// dimBaseForModal applies SGR 2 (Faint) to every line of base without setting
// a background fill, creating a theme-safe focus scrim behind centered modals.
func dimBaseForModal(base string) string {
	if base == "" {
		return ""
	}
	lines := strings.Split(base, "\n")
	for i, line := range lines {
		lines[i] = "\x1b[2m" + faintReset.Replace(line) + "\x1b[22m"
	}
	return strings.Join(lines, "\n")
}

// meterColor maps a utilization fraction in [0, 1] smoothly from Sage Green
// through Warm Ochre to Salmon Pink.
func meterColor(fraction float64) termkit.Color {
	fraction = clamp01(fraction)
	if fraction <= 0.5 {
		return lerpColor(theme.SuccessColor, theme.AccentColor, fraction*2)
	}
	return lerpColor(theme.AccentColor, theme.ErrorColor, (fraction-0.5)*2)
}

// renderSubCharBar renders a fixed-width horizontal meter using Unicode
// eighth-block glyphs (64 discrete steps at width 8) colored by meterColor.
func renderSubCharBar(fraction float64, width int) string {
	if width <= 0 {
		return ""
	}
	fraction = clamp01(fraction)
	totalEighths := int(math.Round(fraction * float64(width*8)))
	totalEighths = max(0, min(totalEighths, width*8))

	full := totalEighths / 8
	rem := totalEighths % 8

	var filled strings.Builder
	for range full {
		filled.WriteRune(subCharBlocks[7])
	}
	if rem > 0 {
		filled.WriteRune(subCharBlocks[rem-1])
	}
	filledCells := full
	if rem > 0 {
		filledCells++
	}
	emptyCells := max(width-filledCells, 0)

	var out strings.Builder
	if filled.Len() > 0 {
		out.WriteString(lipgloss.NewStyle().Foreground(themeHex(meterColor(fraction))).Render(filled.String()))
	}
	if emptyCells > 0 {
		out.WriteString(leaderDotStyle.Render(strings.Repeat("░", emptyCells)))
	}
	return out.String()
}

// renderLeaderRow joins left and right to fit width with faint Mid-Slate
// leader dots ("·") filling the middle gap when at least 3 columns remain.
func renderLeaderRow(left, right string, width int) string {
	leftW := visibleWidth(stripANSI(left))
	rightW := visibleWidth(stripANSI(right))
	gap := width - leftW - rightW
	switch {
	case gap >= 3:
		return left + " " + leaderDotStyle.Render(strings.Repeat("·", gap-2)) + " " + right
	case gap >= 1:
		return left + strings.Repeat(" ", gap) + right
	default:
		return left + " " + right
	}
}
