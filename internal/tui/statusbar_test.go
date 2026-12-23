package tui

import (
	"strings"
	"testing"

	"github.com/samcharles93/tau/pkg/taui"
	"github.com/samcharles93/tau/pkg/taui/termkit"
)

// The core layout/width-pressure algorithm (renderStatusBar/joinSegs) and
// the shared formatters (humanizeTokens/formatCost/contextPct/
// formatContextPct) now live in pkg/taui/statusline.go and are covered
// exhaustively there (narrow widths, empty groups, Unicode, ANSI/OSC
// hyperlinks, undroppable segments, formatting boundaries - see
// pkg/taui/statusline_test.go). What remains here is this frontend's own
// styling glue: that joinSegs/renderStatusBar are wired to termkit-based
// grey by default, and that contextStyle maps severity to termkit colors.

func TestJoinSegs_UsesTermkitGreyDefault(t *testing.T) {
	termkit.ForceColor()
	t.Cleanup(termkit.DisableColor)

	styled, plain := taui.JoinStatusLineSegs([]statusSeg{{Text: "a"}, {Text: "b"}}, statusGrey)
	if plain != "a · b" {
		t.Fatalf("plain = %q, want %q", plain, "a · b")
	}
	// The separator (and any unstyled segment) must carry the grey escape
	// this frontend's statusGrey applies - proving the taui.JoinStatusLineSegs
	// wrapper is actually passing statusGrey through, not silently dropping
	// styling like a bare default(s string) string { return s } would.
	if !strings.Contains(styled, "\x1b[") {
		t.Fatalf("expected ANSI styling from the termkit grey default, got %q", styled)
	}
}

func TestRenderStatusBar_PinsLeftAndJustifiesRight(t *testing.T) {
	termkit.DisableColor()

	left := []statusSeg{{Text: "τ tau", Prio: prioTransient}, {Text: "opus"}}
	right := []statusSeg{{Text: "$0.42", Prio: prioCost}}

	const width = 40
	out := renderStatusBar(width, left, right)

	if !strings.HasPrefix(out, "τ tau · opus") {
		t.Fatalf("left group not pinned left: %q", out)
	}
	if !strings.HasSuffix(out, "$0.42") {
		t.Fatalf("right group not flush-right: %q", out)
	}
}

func TestContextStyle(t *testing.T) {
	if contextStyle(50) != nil {
		t.Error("expected nil (default grey) style below 75%")
	}
	if contextStyle(80) == nil {
		t.Error("expected an amber style at 75-89%")
	}
	if contextStyle(95) == nil {
		t.Error("expected a red style at 90%+")
	}
}
