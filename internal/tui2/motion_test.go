package tui2

import (
	"strings"
	"testing"

	"github.com/samcharles93/tau/internal/theme"
	"github.com/samcharles93/tau/pkg/taui/termkit"
)

func TestEaseOutCubicAndLerpColor(t *testing.T) {
	if got := easeOutCubic(-0.5); got != 0 {
		t.Fatalf("easeOutCubic(-0.5) = %v, want 0", got)
	}
	if got := easeOutCubic(0); got != 0 {
		t.Fatalf("easeOutCubic(0) = %v, want 0", got)
	}
	if got := easeOutCubic(1); got != 1 {
		t.Fatalf("easeOutCubic(1) = %v, want 1", got)
	}
	if got := easeOutCubic(1.5); got != 1 {
		t.Fatalf("easeOutCubic(1.5) = %v, want 1", got)
	}
	mid := easeOutCubic(0.5)
	if mid <= 0.5 || mid >= 1.0 {
		t.Fatalf("easeOutCubic(0.5) = %v, want strictly in (0.5, 1.0)", mid)
	}

	a := termkit.Color{0, 100, 200}
	b := termkit.Color{100, 200, 0}
	if got := lerpColor(a, b, 0); got != a {
		t.Fatalf("lerpColor(t=0) = %v, want %v", got, a)
	}
	if got := lerpColor(a, b, 1); got != b {
		t.Fatalf("lerpColor(t=1) = %v, want %v", got, b)
	}
	if got := lerpColor(a, b, 0.5); got != (termkit.Color{50, 150, 100}) {
		t.Fatalf("lerpColor(t=0.5) = %v, want {50 150 100}", got)
	}
}

func TestBusyShimmerAndBreathingDot(t *testing.T) {
	f0 := busyShimmerStyle(0, theme.AccentColor)("● Thinking")
	f6 := busyShimmerStyle(6, theme.AccentColor)("● Thinking")

	if stripANSI(f0) != "● Thinking" || stripANSI(f6) != "● Thinking" {
		t.Fatalf("shimmer altered plain text: f0=%q f6=%q", stripANSI(f0), stripANSI(f6))
	}
	if f0 == f6 {
		t.Fatal("shimmer and breathing dot did not advance across frames")
	}
	if got := shimmerText("", 0, theme.AccentColor, theme.SecondaryColor); got != "" {
		t.Fatalf("shimmerText empty = %q, want empty", got)
	}
	if got := stripANSI(shimmerText("hi", -5, theme.AccentColor, theme.SecondaryColor)); got != "hi" {
		t.Fatalf("shimmerText negative frame plain = %q, want hi", got)
	}
}

func TestDoneFadeColor(t *testing.T) {
	if got := doneFadeColor(doneTicks); got != theme.ToneSuccess {
		t.Fatalf("doneFadeColor(doneTicks) = %v, want ToneSuccess %v", got, theme.ToneSuccess)
	}
	if got := doneFadeColor(0); got != theme.SecondaryColor {
		t.Fatalf("doneFadeColor(0) = %v, want SecondaryColor %v", got, theme.SecondaryColor)
	}
}

func TestDimBaseForModalPreservesPlainTextAndAvoidsBackgroundOverride(t *testing.T) {
	base := "plain line\n\x1b[38;2;209;154;102maccent\x1b[0m after reset"
	dimmed := dimBaseForModal(base)

	if stripANSI(dimmed) != stripANSI(base) {
		t.Fatalf("dimBaseForModal altered plain text: %q vs %q", stripANSI(dimmed), stripANSI(base))
	}
	if !strings.Contains(dimmed, "\x1b[2m") {
		t.Fatalf("dimBaseForModal missing SGR 2 faint code: %q", dimmed)
	}
	if !strings.Contains(dimmed, "\x1b[0m\x1b[2m") {
		t.Fatalf("dimBaseForModal did not re-assert faint after embedded reset: %q", dimmed)
	}
	if strings.Contains(dimmed, "48;") {
		t.Fatalf("dimBaseForModal must not set background fill: %q", dimmed)
	}
	if dimBaseForModal("") != "" {
		t.Fatal("dimBaseForModal(\"\") should return empty string")
	}
}

func TestRenderSubCharBarWidthAndColorProgression(t *testing.T) {
	for _, frac := range []float64{-0.2, 0.0, 0.032, 0.30, 0.50, 0.75, 1.0, 1.5} {
		bar := renderSubCharBar(frac, 8)
		if w := visibleWidth(stripANSI(bar)); w != 8 {
			t.Errorf("renderSubCharBar(%v, 8) visible width = %d, want 8 (%q)", frac, w, stripANSI(bar))
		}
	}
	if renderSubCharBar(0.5, 0) != "" {
		t.Fatal("renderSubCharBar with width 0 should return empty string")
	}

	low := meterColor(0.0)
	mid := meterColor(0.5)
	high := meterColor(1.0)
	if low != theme.SuccessColor || mid != theme.AccentColor || high != theme.ErrorColor {
		t.Fatalf("meterColor endpoints = (%v, %v, %v), want (%v, %v, %v)", low, mid, high, theme.SuccessColor, theme.AccentColor, theme.ErrorColor)
	}
}

func TestRenderLeaderRow(t *testing.T) {
	row := renderLeaderRow("Reasoning display", "peek", 40)
	plain := stripANSI(row)
	if visibleWidth(plain) != 40 {
		t.Fatalf("renderLeaderRow width = %d, want 40: %q", visibleWidth(plain), plain)
	}
	if !strings.Contains(plain, "···") {
		t.Fatalf("renderLeaderRow missing leader dots: %q", plain)
	}
	if !strings.HasPrefix(plain, "Reasoning display ") || !strings.HasSuffix(plain, " peek") {
		t.Fatalf("renderLeaderRow unexpected alignment: %q", plain)
	}

	tight := renderLeaderRow("Label", "Value", 11)
	if stripANSI(tight) != "Label Value" {
		t.Fatalf("tight renderLeaderRow = %q, want 'Label Value'", stripANSI(tight))
	}
}

func TestHelpBodyRendersAllSections(t *testing.T) {
	for _, width := range []int{120, 60} {
		body, _ := renderHelpBody(width, nil)
		plain := stripANSI(strings.Join(body, "\n"))
		for _, sec := range helpSections {
			want := strings.ToUpper(sec.title)
			if !strings.Contains(plain, want) {
				t.Errorf("width %d: renderHelpBody missing section %q:\n%s", width, want, plain)
			}
		}
	}
}
