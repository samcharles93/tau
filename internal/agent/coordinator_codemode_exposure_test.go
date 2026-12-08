package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/samcharles93/tau/internal/agent/tools"
	"github.com/samcharles93/tau/internal/config"
)

// newCodemodeExposureCoordinator builds a coordinator with three tools and the
// codemode exposure settings under test.
func newCodemodeExposureCoordinator(t *testing.T, only bool, keep []string) *Coordinator {
	t.Helper()
	reg := tools.NewRegistry()
	for _, name := range []string{"codemode", "read", "shell"} {
		err := reg.Register(tools.Tool{
			Schema: tools.Schema{Name: name, Description: name + " tool"},
			Source: "builtin",
			Execute: func(context.Context, json.RawMessage, tools.UIBridge) (tools.Result, error) {
				return tools.Result{Content: "ok"}, nil
			},
		})
		if err != nil {
			t.Fatalf("registering %s: %v", name, err)
		}
	}

	c, err := NewCoordinator(context.Background(), CoordinatorConfig{
		Bus:                  newTestBus(t),
		Registry:             reg,
		Streamer:             noopStreamer{},
		CodemodeOnly:         only,
		CodemodeKeepDeclared: keep,
		TokenSource: func(context.Context, config.ProviderConfig) (string, error) {
			return "", nil
		},
	})
	if err != nil {
		t.Fatalf("NewCoordinator: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestBuildToolDefsCodemodeModeOn(t *testing.T) {
	c := newCodemodeExposureCoordinator(t, false, nil)
	// A nil keep list and mode off: every registered tool stays declared.
	defs := c.buildToolDefs()
	if len(defs) != 3 {
		t.Fatalf("want all 3 tools declared, got %d", len(defs))
	}
}

func TestBuildToolDefsCodemodeModeOnly(t *testing.T) {
	c := newCodemodeExposureCoordinator(t, true, nil)
	defs := c.buildToolDefs()
	if len(defs) != 1 || defs[0].Function.Name != "codemode" {
		t.Fatalf("mode only should declare just codemode, got %d tools", len(defs))
	}
}

func TestBuildToolDefsCodemodeModeOnlyKeepsDeclared(t *testing.T) {
	c := newCodemodeExposureCoordinator(t, true, []string{"read"})
	defs := c.buildToolDefs()

	seen := make(map[string]bool, len(defs))
	for _, def := range defs {
		seen[def.Function.Name] = true
	}
	if !seen["codemode"] || !seen["read"] {
		t.Fatalf("want codemode and read declared, got %v", seen)
	}
	if seen["shell"] {
		t.Fatalf("shell should be hidden in mode only, got %v", seen)
	}
}

func TestCodemodeOnlyStillExecutesHiddenTool(t *testing.T) {
	c := newCodemodeExposureCoordinator(t, true, nil)
	// Hidden from the model, still reachable when a script asks for it.
	got, err := c.CodemodePolicy("s1").Call(context.Background(), "shell", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("hidden tool should stay callable from a script: %v", err)
	}
	if got != "ok" {
		t.Fatalf("unexpected result: %v", got)
	}
}
