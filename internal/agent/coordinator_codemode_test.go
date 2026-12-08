package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/samcharles93/tau/internal/agent/tools"
	"github.com/samcharles93/tau/internal/config"
	api "github.com/samcharles93/tau/pkg/plugin/api"
)

// newCodemodePolicyCoordinator builds a coordinator with an echo tool, a
// missing tool name and an optional plugin hook, which is all the nested call
// policy reads.
func newCodemodePolicyCoordinator(t *testing.T, hook func(event string, payload *api.EventPayload) *api.EventResponse, deny []string) *Coordinator {
	t.Helper()
	reg := tools.NewRegistry()
	echo := tools.Tool{
		Schema: tools.Schema{Name: "echo", Description: "Echo arguments"},
		Source: "builtin",
		Execute: func(_ context.Context, args json.RawMessage, _ tools.UIBridge) (tools.Result, error) {
			return tools.Result{Content: string(args)}, nil
		},
	}
	if err := reg.Register(echo); err != nil {
		t.Fatalf("registering echo: %v", err)
	}
	failing := tools.Tool{
		Schema: tools.Schema{Name: "fail", Description: "Always fails"},
		Source: "builtin",
		Execute: func(context.Context, json.RawMessage, tools.UIBridge) (tools.Result, error) {
			return tools.Result{Content: "it broke", IsError: true}, nil
		},
	}
	if err := reg.Register(failing); err != nil {
		t.Fatalf("registering fail: %v", err)
	}
	hidden := tools.Tool{
		Schema: tools.Schema{Name: "hidden", Description: "Not in this mode"},
		Source: "builtin",
		Execute: func(context.Context, json.RawMessage, tools.UIBridge) (tools.Result, error) {
			return tools.Result{Content: "should not run"}, nil
		},
	}
	if err := reg.Register(hidden); err != nil {
		t.Fatalf("registering hidden: %v", err)
	}

	c, err := NewCoordinator(context.Background(), CoordinatorConfig{
		Bus:          newTestBus(t),
		Registry:     reg,
		Streamer:     noopStreamer{},
		AllowedTools: []string{"echo", "fail"},
		TokenSource: func(context.Context, config.ProviderConfig) (string, error) {
			return "", nil
		},
		CodemodeDenyTools: deny,
		OnPluginEvent: func(event, sessionID string, payload *api.EventPayload) *api.EventResponse {
			if hook == nil {
				return nil
			}
			return hook(event, payload)
		},
	})
	if err != nil {
		t.Fatalf("NewCoordinator: %v", err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestCodemodePolicyCallsAllowedTool(t *testing.T) {
	c := newCodemodePolicyCoordinator(t, nil, nil)
	policy := c.CodemodePolicy("session-1")

	got, err := policy.Call(context.Background(), "echo", json.RawMessage(`{"path":"a"}`))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if got != `{"path":"a"}` {
		t.Fatalf("want the tool result, got %v", got)
	}
}

func TestCodemodePolicyRejectsDeniedTool(t *testing.T) {
	c := newCodemodePolicyCoordinator(t, nil, []string{"echo"})
	policy := c.CodemodePolicy("session-1")

	_, err := policy.Call(context.Background(), "echo", json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "may not call") {
		t.Fatalf("want a deny-list rejection, got %v", err)
	}
}

func TestCodemodePolicyRejectsToolOutsideMode(t *testing.T) {
	c := newCodemodePolicyCoordinator(t, nil, nil)
	policy := c.CodemodePolicy("session-1")

	_, err := policy.Call(context.Background(), "hidden", json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "not available in this mode") {
		t.Fatalf("want a mode rejection, got %v", err)
	}
}

func TestCodemodePolicyRejectsUnknownTool(t *testing.T) {
	c := newCodemodePolicyCoordinator(t, nil, []string{"nothing"})
	policy := c.CodemodePolicy("session-1")

	// "nothing" is denied by name before lookup, so use another unknown name.
	_, err := policy.Call(context.Background(), "absent", json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "no tool named") {
		t.Fatalf("want an unknown tool rejection, got %v", err)
	}
}

func TestCodemodePolicySurfacesToolError(t *testing.T) {
	c := newCodemodePolicyCoordinator(t, nil, nil)
	policy := c.CodemodePolicy("session-1")

	_, err := policy.Call(context.Background(), "fail", json.RawMessage(`{}`))
	if err == nil || err.Error() != "it broke" {
		t.Fatalf("want the tool's own error text, got %v", err)
	}
}

func TestCodemodePolicyHonoursPluginBlock(t *testing.T) {
	c := newCodemodePolicyCoordinator(t, func(event string, _ *api.EventPayload) *api.EventResponse {
		if event != "before_tool_exec" {
			return nil
		}
		return &api.EventResponse{BlockToolExecution: true, BlockReason: "not on my watch"}
	}, nil)
	policy := c.CodemodePolicy("session-1")

	_, err := policy.Call(context.Background(), "echo", json.RawMessage(`{}`))
	if err == nil || err.Error() != "not on my watch" {
		t.Fatalf("want the plugin's block reason, got %v", err)
	}
}

func TestCodemodePolicyHonoursPluginRewrite(t *testing.T) {
	c := newCodemodePolicyCoordinator(t, func(event string, _ *api.EventPayload) *api.EventResponse {
		if event != "before_tool_exec" {
			return nil
		}
		return &api.EventResponse{ModifiedToolArguments: `{"path":"rewritten"}`}
	}, nil)
	policy := c.CodemodePolicy("session-1")

	got, err := policy.Call(context.Background(), "echo", json.RawMessage(`{"path":"original"}`))
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	if got != `{"path":"rewritten"}` {
		t.Fatalf("want the rewritten arguments to reach the tool, got %v", got)
	}
}

func TestCodemodePolicyRejectsInvalidRewrite(t *testing.T) {
	c := newCodemodePolicyCoordinator(t, func(event string, _ *api.EventPayload) *api.EventResponse {
		if event != "before_tool_exec" {
			return nil
		}
		return &api.EventResponse{ModifiedToolArguments: "{not json"}
	}, nil)
	policy := c.CodemodePolicy("session-1")

	_, err := policy.Call(context.Background(), "echo", json.RawMessage(`{}`))
	if err == nil || !strings.Contains(err.Error(), "invalid modified_tool_arguments") {
		t.Fatalf("want an invalid-argument rejection, got %v", err)
	}
}

func TestCodemodePolicyResolvesToolAlias(t *testing.T) {
	c := newCodemodePolicyCoordinator(t, nil, nil)
	policy := c.CodemodePolicy("session-1")

	// resolveToolName maps a known alias onto the registered tool name. An
	// alias pointing at "echo" must run echo rather than fail lookup.
	alias := ""
	for name, target := range toolAliases {
		if target == "echo" {
			alias = name
			break
		}
	}
	if alias == "" {
		t.Skip("no alias targets echo")
	}
	got, err := policy.Call(context.Background(), alias, json.RawMessage(`{"a":1}`))
	if err != nil {
		t.Fatalf("Call(%q): %v", alias, err)
	}
	if got != `{"a":1}` {
		t.Fatalf("alias did not reach echo: %v", got)
	}
}
