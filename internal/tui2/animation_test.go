package tui2

import (
	"slices"
	"testing"
	"time"
)

// --- formatElapsed ---

func TestFormatElapsed(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{500 * time.Millisecond, "0s"},
		{4 * time.Second, "4s"},
		{59 * time.Second, "59s"},
		{60 * time.Second, "1:00"},
		{67 * time.Second, "1:07"},
		{125 * time.Second, "2:05"},
		{-3 * time.Second, "0s"},
	}
	for _, c := range cases {
		if got := formatElapsed(c.d); got != c.want {
			t.Errorf("formatElapsed(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

// --- toolGlyph ---

func TestToolGlyph(t *testing.T) {
	if g := toolGlyph("done", 0); g != "✓" {
		t.Errorf("done glyph = %q, want ✓", g)
	}
	if g := toolGlyph("error", 0); g != "✗" {
		t.Errorf("error glyph = %q, want ✗", g)
	}
	// Running/pending use the shared spinner frames and must animate.
	run0 := toolGlyph("running", 0)
	run1 := toolGlyph("running", 1)
	if run0 == run1 {
		t.Errorf("running glyph did not advance between frames (%q)", run0)
	}
	if !contains(spinnerFrames, run0) {
		t.Errorf("running glyph %q not a spinner frame", run0)
	}
	if toolGlyph("pending", 0) != toolGlyph("running", 0) {
		t.Error("pending and running should share the spinner glyph")
	}
}

func contains(ss []string, s string) bool {
	return slices.Contains(ss, s)
}
