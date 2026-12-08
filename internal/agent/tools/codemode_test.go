package tools

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// stubPolicy answers nested calls from maps, recording what was asked.
type stubPolicy struct {
	replies  map[string]string
	failures map[string]error
	calls    []string
}

func (p *stubPolicy) Call(_ context.Context, name string, args json.RawMessage) (any, error) {
	p.calls = append(p.calls, name)
	if err, ok := p.failures[name]; ok {
		return nil, err
	}
	if reply, ok := p.replies[name]; ok {
		return reply, nil
	}
	return string(args), nil
}

func codemodeTestRegistry(t *testing.T) *Registry {
	t.Helper()
	reg := NewRegistry()
	register := func(name, description, source string) {
		tool := Tool{
			Schema: Schema{
				Name:        name,
				Description: description,
				Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
			},
			Source: source,
			Execute: func(context.Context, json.RawMessage, UIBridge) (Result, error) {
				return Result{Content: "direct result"}, nil
			},
		}
		if err := reg.Replace(tool); err != nil {
			t.Fatalf("registering %s: %v", name, err)
		}
	}
	register("read", "Read a file from the workspace", "builtin")
	register("shell", "Run a shell command", "builtin")
	register("mcp__dev__search", "Search a repository", "plugin:mcp")
	return reg
}

func newTestCodemodeTool(t *testing.T, cfg CodemodeConfig, policy NestedCallPolicy) Tool {
	t.Helper()
	cfg.Enabled = true
	return newCodemodeTool(codemodeTestRegistry(t), cfg, func(string) NestedCallPolicy { return policy })
}

func TestCodemodeDisabledRegistersNothing(t *testing.T) {
	reg := codemodeTestRegistry(t)
	factory := func(string) NestedCallPolicy { return &stubPolicy{} }
	if err := RegisterCodemodeTool(reg, CodemodeConfig{Enabled: false}, factory); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, ok := reg.Get("codemode"); ok {
		t.Fatal("a disabled codemode must not be registered")
	}
}

func TestCodemodeDescriptionDeclaresBuiltinsOnly(t *testing.T) {
	tool := newTestCodemodeTool(t, CodemodeConfig{InlineBudgetTokens: 4000}, &stubPolicy{})

	if !strings.Contains(tool.Schema.Description, "read(args:") {
		t.Fatalf("description is missing the read declaration:\n%s", tool.Schema.Description)
	}
	if strings.Contains(tool.Schema.Description, "mcp__dev__search(args:") {
		t.Fatalf("plugin tools should stay undeclared:\n%s", tool.Schema.Description)
	}
	if !strings.Contains(tool.Schema.Description, "searchTools") {
		t.Fatalf("description should point at searchTools for undeclared tools:\n%s", tool.Schema.Description)
	}
}

func TestCodemodeRunsScriptThroughPolicy(t *testing.T) {
	policy := &stubPolicy{replies: map[string]string{"read": "package main\nfunc main() {}"}}
	tool := newTestCodemodeTool(t, codemodeTestConfig(), policy)

	params := json.RawMessage(`{"code":"const src = await tools.read({path: \"main.go\"}); text(src.split(\"\\n\").length + \" lines\"); return \"done\";"}`)
	res, err := tool.Execute(context.Background(), params, nil)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if res.IsError {
		t.Fatalf("script failed: %s", res.Content)
	}
	if len(policy.calls) != 1 || policy.calls[0] != "read" {
		t.Fatalf("want one read call, got %v", policy.calls)
	}
	if !strings.Contains(res.Content, "2 lines") {
		t.Fatalf("script output missing:\n%s", res.Content)
	}

	details, ok := res.Details.(CodemodeDetails)
	if !ok {
		t.Fatalf("want CodemodeDetails, got %T", res.Details)
	}
	if len(details.Calls) != 1 || details.Calls[0].Name != "read" || details.Calls[0].Status != "ok" {
		t.Fatalf("details missing the call: %+v", details.Calls)
	}
	if details.Script == "" {
		t.Fatal("details should carry the script for the UI")
	}
	if res.MetricLabels["codemode_calls"] != "1" {
		t.Fatalf("want a call metric label, got %v", res.MetricLabels)
	}
}

func TestCodemodeToolFailureReachesTheScript(t *testing.T) {
	policy := &stubPolicy{failures: map[string]error{"shell": errors.New("command not allowed")}}
	tool := newTestCodemodeTool(t, codemodeTestConfig(), policy)

	params := json.RawMessage(`{"code":"try { await tools.shell({command: \"rm -rf /\"}); } catch (e) { return \"blocked: \" + e.message; }"}`)
	res, err := tool.Execute(context.Background(), params, nil)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if !strings.Contains(res.Content, "blocked: command not allowed") {
		t.Fatalf("script did not see the failure:\n%s", res.Content)
	}
}

func TestCodemodeDeniedToolIsNotCallable(t *testing.T) {
	policy := &stubPolicy{}
	cfg := codemodeTestConfig()
	cfg.DenyTools = []string{"shell"}
	tool := newTestCodemodeTool(t, cfg, policy)

	res, err := tool.Execute(context.Background(), json.RawMessage(`{"code":"return typeof tools.shell;"}`), nil)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if !strings.Contains(res.Content, "undefined") {
		t.Fatalf("a denied tool should be absent from tools:\n%s", res.Content)
	}
	if len(policy.calls) != 0 {
		t.Fatalf("denied tool was called: %v", policy.calls)
	}
}

func TestCodemodeStoreIsSharedPerSession(t *testing.T) {
	tool := newTestCodemodeTool(t, codemodeTestConfig(), &stubPolicy{})
	ui := stubSessionBridge{id: "session-1"}

	first := json.RawMessage(`{"code":"store(\"seen\", 41); return load(\"seen\");"}`)
	if res, err := tool.Execute(context.Background(), first, ui); err != nil || res.IsError {
		t.Fatalf("first script failed: %v %s", err, res.Content)
	}
	second := json.RawMessage(`{"code":"return (load(\"seen\") ?? 0) + 1;"}`)
	res, err := tool.Execute(context.Background(), second, ui)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if !strings.Contains(res.Content, "42") {
		t.Fatalf("store did not survive between scripts:\n%s", res.Content)
	}
}

func TestCodemodeInvalidParams(t *testing.T) {
	tool := newTestCodemodeTool(t, codemodeTestConfig(), &stubPolicy{})
	for name, params := range map[string]json.RawMessage{
		"not json": json.RawMessage("{"),
		"no code":  json.RawMessage(`{}`),
		"empty":    json.RawMessage(`{"code":"   "}`),
	} {
		t.Run(name, func(t *testing.T) {
			res, err := tool.Execute(context.Background(), params, nil)
			if err != nil {
				t.Fatalf("invalid params should come back in-band, got %v", err)
			}
			if !res.IsError || res.ErrorKind != "invalid_params" {
				t.Fatalf("want an invalid_params result, got %+v", res)
			}
		})
	}
}

func TestCodemodeScriptFailureIsAToolError(t *testing.T) {
	tool := newTestCodemodeTool(t, codemodeTestConfig(), &stubPolicy{})
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"code":"throw new Error(\"nope\");"}`), nil)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if !res.IsError {
		t.Fatal("a failed script should be an error result")
	}
	if res.ErrorKind != "codemode_script" {
		t.Fatalf("want codemode_script, got %q", res.ErrorKind)
	}
	if !strings.Contains(res.Content, "nope") {
		t.Fatalf("failure text missing:\n%s", res.Content)
	}
}

// codemodeTestConfig returns a config every test would otherwise repeat.
func codemodeTestConfig() CodemodeConfig {
	return CodemodeConfig{
		Enabled:         true,
		Timeout:         10 * time.Second,
		MaxOutputTokens: 2000,
		MaxToolCalls:    10,
		MaxConcurrency:  2,
	}
}

// stubSessionBridge is a UIBridge that only answers SessionID.
type stubSessionBridge struct{ id string }

func (s stubSessionBridge) Confirm(context.Context, string, string) (bool, error) { return true, nil }

func (s stubSessionBridge) Select(context.Context, string, []string) (string, error) {
	return "", nil
}
func (s stubSessionBridge) Input(context.Context, string, string) (string, error) { return "", nil }
func (s stubSessionBridge) Notify(string, string)                                 {}
func (s stubSessionBridge) Log(string)                                            {}
func (s stubSessionBridge) SessionID() string                                     { return s.id }
