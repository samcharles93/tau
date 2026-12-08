package tui2

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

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
			lines = append(lines, "  "+call.Line())
		}
	}
	return lines
}

// renderCodemodeExpanded renders a finished codemode call for the expanded
// single-layer tool box: a dim "script:" label with syntax-highlighted JS
// (2-space indented, falling back to plain 2-space indent when mdCache is
// nil), a dim "calls:" label with status-colored call rows preserving
// "  ✓ <name> (<N>ms)", and output lines with raw "==> text N/M <==" markers
// and `Script completed in ` footers styled dim.
func (m *model) renderCodemodeExpanded(t toolState, d tools.CodemodeDetails, width int) string {
	var lines []string

	if script := strings.TrimSpace(d.Script); script != "" {
		lines = append(lines, toolMetaStyle.Render("script:"))
		lines = append(lines, m.renderCodemodeScript(script, max(width-2, 20))...)
	}

	if len(d.Calls) > 0 {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, toolMetaStyle.Render("calls:"))
		for _, call := range d.Calls {
			lines = append(lines, renderCodemodeCallLine(call))
		}
	}

	if result := strings.TrimRight(t.result, "\n"); result != "" {
		if len(lines) > 0 {
			lines = append(lines, "")
		}
		for line := range strings.SplitSeq(result, "\n") {
			if isCodemodeOutputMetaLine(line) {
				lines = append(lines, toolMetaStyle.Render(line))
			} else {
				lines = append(lines, line)
			}
		}
	}

	if len(lines) == 0 {
		return "No output"
	}
	return strings.Join(lines, "\n")
}

func (m *model) renderCodemodeScript(script string, width int) []string {
	if m.mdCache != nil {
		fenced := "```javascript\n" + script + "\n```"
		if highlighted, ok := m.renderGlamourResult(fenced, width); ok && highlighted != "" {
			rawLines := strings.Split(highlighted, "\n")
			out := make([]string, len(rawLines))
			for i, line := range rawLines {
				if strings.TrimSpace(stripANSI(line)) == "" {
					out[i] = ""
				} else {
					out[i] = "  " + line
				}
			}
			return out
		}
	}
	rawLines := strings.Split(script, "\n")
	out := make([]string, len(rawLines))
	for i, line := range rawLines {
		out[i] = "  " + line
	}
	return out
}

func renderCodemodeCallLine(call tools.CodemodeCall) string {
	return "  " + codemodeCallGlyphStyle(call.Status).Render(call.Line())
}

func codemodeCallGlyphStyle(status string) lipgloss.Style {
	switch status {
	case "error":
		return toolErrorStyle
	case "cancelled":
		return toolMetaStyle
	default:
		return toolSuccessStyle
	}
}

func isCodemodeOutputMetaLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, "==> ") && strings.HasSuffix(trimmed, " <==") {
		return true
	}
	return strings.HasPrefix(trimmed, "Script completed in ")
}

func codemodeDetailsCacheKey(d tools.CodemodeDetails) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d|%d|%t|%s", d.DurationMs, d.Output, d.Truncated, d.Script)
	for _, call := range d.Calls {
		fmt.Fprintf(&b, "\x00%s|%s|%d|%s", call.Name, call.Status, call.DurationMs, call.Error)
	}
	return b.String()
}
