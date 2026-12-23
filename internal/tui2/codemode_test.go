package tui2

import (
	"testing"

	"github.com/samcharles93/tau/internal/agent/tools"
)

func TestCodemodeDetailsOf(t *testing.T) {
	want := tools.CodemodeDetails{Script: "return 1;", DurationMs: 1500}
	if got, ok := codemodeDetailsOf(want); !ok || got.Script != want.Script {
		t.Fatalf("value form not recognised: %+v %v", got, ok)
	}
	if got, ok := codemodeDetailsOf(&want); !ok || got.Script != want.Script {
		t.Fatalf("pointer form not recognised: %+v %v", got, ok)
	}
	if _, ok := codemodeDetailsOf(tools.DiffDetails{Path: "a.go"}); ok {
		t.Fatal("diff details must not be read as codemode details")
	}
	if _, ok := codemodeDetailsOf(nil); ok {
		t.Fatal("nil details must not be read as codemode details")
	}
}

func TestCodemodeRollup(t *testing.T) {
	details := tools.CodemodeDetails{
		DurationMs: 1870,
		Calls:      []tools.CodemodeCall{{Name: "read"}, {Name: "grep"}},
	}
	if got := codemodeRollup(details); got != "2 calls, 1.9s" {
		t.Fatalf("rollup = %q, want %q", got, "2 calls, 1.9s")
	}
	if got := codemodeRollup(tools.CodemodeDetails{}); got != "" {
		t.Fatalf("a script with no calls should have no rollup, got %q", got)
	}
}

// codemodeTestDetails is a finished codemode execution, for the rendering tests.
func codemodeTestDetails() tools.CodemodeDetails {
	return tools.CodemodeDetails{
		Script:     "const xs = await Promise.all(files.map(f => tools.read({path: f})));",
		DurationMs: 1870,
		Calls: []tools.CodemodeCall{
			{Name: "read", Status: "ok", DurationMs: 3},
			{Name: "read", Status: "ok", DurationMs: 5},
			{Name: "shell", Status: "error", DurationMs: 30, Error: "blocked by plugin"},
		},
	}
}
