package tui2

import (
	"fmt"
	"strings"

	"github.com/samcharles93/tau/internal/agent/tools"
)

// codemodeDetailsOf pulls codemode's structured result out of a tool's
// details. The event carries details as `any`, so this is the same shape of
// type assertion the diff viewer uses for tools.DiffDetails.
func codemodeDetailsOf(details any) (tools.CodemodeDetails, bool) {
	switch d := details.(type) {
	case tools.CodemodeDetails:
		return d, true
	case *tools.CodemodeDetails:
		if d != nil {
			return *d, true
		}
	}
	return tools.CodemodeDetails{}, false
}

// codemodeRollup is the collapsed row's one-line summary: what the script did
// and how long it took. The result text itself is usually the interesting
// part, so this goes beside it rather than replacing it.
func codemodeRollup(d tools.CodemodeDetails) string {
	if len(d.Calls) == 0 {
		return ""
	}
	return fmt.Sprintf("%d calls, %.1fs", len(d.Calls), float64(d.DurationMs)/1000)
}

// codemodeBody renders the script and its nested calls for the expanded tool
// box. The result text follows it, so a user reading a failure sees which call
// failed before the output that came back.
func codemodeBody(d tools.CodemodeDetails) []string {
	var lines []string
	if script := strings.TrimSpace(d.Script); script != "" {
		lines = append(lines, "script:")
		for line := range strings.SplitSeq(script, "\n") {
			lines = append(lines, "  "+line)
		}
	}
	if len(d.Calls) > 0 {
		lines = append(lines, "", "calls:")
		for _, call := range d.Calls {
			lines = append(lines, "  "+codemodeCallLine(call))
		}
	}
	return lines
}

// codemodeCallLine renders one nested call: status glyph, name, duration, and
// the error when there is one.
func codemodeCallLine(call tools.CodemodeCall) string {
	glyph := "✓"
	switch call.Status {
	case "error":
		glyph = "✗"
	case "cancelled":
		glyph = "⊘"
	}
	line := fmt.Sprintf("%s %s (%dms)", glyph, call.Name, call.DurationMs)
	if call.Error != "" {
		line += ": " + firstLine(call.Error)
	}
	return line
}

// firstLine keeps a multi-line tool error to its first line, so one failing
// call can't push the rest of the call list off the box.
func firstLine(s string) string {
	if before, _, ok := strings.Cut(s, "\n"); ok {
		return strings.TrimSpace(before)
	}
	return strings.TrimSpace(s)
}
