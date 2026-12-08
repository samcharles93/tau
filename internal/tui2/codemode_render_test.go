package tui2

import (
	"strings"
	"testing"

	"github.com/samcharles93/tau/internal/agent/tools"
)

// TestRenderExpandedCodemodeBox renders the expanded box end to end: the whole
// point of the details type is that the script and its calls show up there.
func TestRenderExpandedCodemodeBox(t *testing.T) {
	m := &model{focusedTool: -1}
	state := toolState{
		id:     "call-1",
		name:   "codemode",
		status: "done",
		result: "alpha,beta,gamma",
		details: tools.CodemodeDetails{
			Script:     "const [a, b] = await Promise.all([tools.read({path: 'a.txt'}), tools.read({path: 'b.txt'})]);",
			DurationMs: 42,
			Calls: []tools.CodemodeCall{
				{Name: "read", Status: "ok", DurationMs: 3},
				{Name: "read", Status: "ok", DurationMs: 4},
			},
		},
	}
	t.Cleanup(func() { m.expandedToolCache = nil })

	for _, width := range []int{140, 60} {
		rendered := m.renderToolBox(state, true, 1, width)
		for _, want := range []string{"script:", "Promise.all", "calls:", "✓ read (3ms)", "alpha,beta,gamma"} {
			if !strings.Contains(rendered, want) {
				t.Fatalf("width %d: expanded box missing %q:\n%s", width, want, rendered)
			}
		}
		if lines := strings.Split(rendered, "\n"); len(lines) < 8 {
			t.Fatalf("width %d: expanded box looks collapsed:\n%s", width, rendered)
		}
	}
}

// TestRenderCompactCodemodeRow checks the collapsed row shows the rollup in
// place of the raw result, which is where a long result would otherwise sit.
func TestRenderCompactCodemodeRow(t *testing.T) {
	m := &model{focusedTool: -1}
	state := toolState{
		id:     "call-2",
		name:   "codemode",
		status: "done",
		result: strings.Repeat("very long output line\n", 20),
		details: tools.CodemodeDetails{
			DurationMs: 1870,
			Calls:      []tools.CodemodeCall{{Name: "read"}, {Name: "grep"}},
		},
	}
	rendered := m.renderToolBox(state, false, 1, 100)
	if !strings.Contains(rendered, "2 calls, 1.9s") {
		t.Fatalf("collapsed row missing the rollup:\n%s", rendered)
	}
	if strings.Contains(rendered, "very long output line\nvery long") {
		t.Fatalf("collapsed row should not dump the raw result:\n%s", rendered)
	}
}
