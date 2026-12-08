package tui2

import (
	"strings"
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

func TestCodemodeBody(t *testing.T) {
	details := tools.CodemodeDetails{
		Script: "const a = await tools.read({ path: \"a.txt\" });\nreturn a;",
		Calls: []tools.CodemodeCall{
			{Name: "read", Status: "ok", DurationMs: 12},
			{Name: "shell", Status: "error", DurationMs: 30, Error: "blocked by plugin\nsecond line"},
			{Name: "grep", Status: "cancelled"},
		},
	}

	body := strings.Join(codemodeBody(details), "\n")
	for _, want := range []string{
		"script:",
		`const a = await tools.read({ path: "a.txt" });`,
		"calls:",
		"✓ read (12ms)",
		"✗ shell (30ms): blocked by plugin",
		"⊘ grep (0ms)",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "second line") {
		t.Fatal("a multi-line error should be cut to its first line")
	}
}

func TestCodemodeResultTextFallsBackWithoutDetails(t *testing.T) {
	if got := codemodeResultText(toolState{name: "codemode", result: "plain result"}); got != "plain result" {
		t.Fatalf("without details the result text must pass through, got %q", got)
	}
	if got := codemodeResultText(toolState{
		name:    "read",
		result:  "file text",
		details: tools.CodemodeDetails{Script: "return 1;"},
	}); got != "file text" {
		t.Fatalf("another tool's details must not be rendered as codemode, got %q", got)
	}
	got := codemodeResultText(toolState{
		name:    "codemode",
		result:  "alpha",
		details: tools.CodemodeDetails{Script: "return a;", Calls: []tools.CodemodeCall{{Name: "read", Status: "ok"}}},
	})
	if !strings.HasPrefix(got, "script:") || !strings.HasSuffix(got, "alpha") {
		t.Fatalf("expanded text should put the script first and the output last, got %q", got)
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
