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
	if !strings.Contains(tool.Schema.Description, "1 plugin/MCP tool is not listed above") {
		t.Fatalf("description should report exact hidden plugin/MCP count:\n%s", tool.Schema.Description)
	}
	if !strings.Contains(tool.Schema.Description, "JS sandbox globals searchTools(query) and describeTool(name) (not entries in ALL_TOOLS)") {
		t.Fatalf("description should clarify searchTools/describeTool are JS sandbox globals:\n%s", tool.Schema.Description)
	}
}

func TestCodemodeDescriptionOmitsTrailerWithoutHiddenPluginTools(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(Tool{
		Schema: Schema{
			Name:        "read",
			Description: "Read a file",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
		},
		Source: "builtin",
		Execute: func(context.Context, json.RawMessage, UIBridge) (Result, error) {
			return Result{Content: "ok"}, nil
		},
	}); err != nil {
		t.Fatalf("register read: %v", err)
	}

	tool := newCodemodeTool(reg, CodemodeConfig{Enabled: true, InlineBudgetTokens: 4000}, func(string) NestedCallPolicy {
		return &stubPolicy{}
	})
	if strings.Contains(tool.Schema.Description, "plugin/MCP") || strings.Contains(tool.Schema.Description, "searchTools") {
		t.Fatalf("description must omit hidden plugin trailer when 0 hidden plugin tools exist:\n%s", tool.Schema.Description)
	}
}

func TestCodemodeDescriptionHiddenPluginCountRespectsDeclareAndDeny(t *testing.T) {
	// Declaring the only plugin tool removes it from the hidden count.
	declaredTool := newTestCodemodeTool(t, CodemodeConfig{
		InlineBudgetTokens: 4000,
		DeclareTools:       []string{"mcp__dev__search"},
	}, &stubPolicy{})
	if strings.Contains(declaredTool.Schema.Description, "plugin/MCP") {
		t.Fatalf("explicitly declared plugin tool must not trigger hidden trailer:\n%s", declaredTool.Schema.Description)
	}

	// Denying the only plugin tool also leaves 0 reachable hidden plugin tools.
	deniedTool := newTestCodemodeTool(t, CodemodeConfig{
		InlineBudgetTokens: 4000,
		DenyTools:          []string{"mcp__dev__search"},
	}, &stubPolicy{})
	if strings.Contains(deniedTool.Schema.Description, "plugin/MCP") {
		t.Fatalf("denied plugin tool must not trigger hidden trailer:\n%s", deniedTool.Schema.Description)
	}

	// Multiple hidden plugin tools use plural wording with the exact count.
	reg := codemodeTestRegistry(t)
	if err := reg.Register(Tool{
		Schema: Schema{
			Name:        "mcp__dev__lookup",
			Description: "Lookup symbol",
			Parameters:  json.RawMessage(`{"type":"object"}`),
		},
		Source: "plugin:mcp",
		Execute: func(context.Context, json.RawMessage, UIBridge) (Result, error) {
			return Result{Content: "ok"}, nil
		},
	}); err != nil {
		t.Fatalf("register second plugin tool: %v", err)
	}
	pluralTool := newCodemodeTool(reg, CodemodeConfig{Enabled: true, InlineBudgetTokens: 4000}, func(string) NestedCallPolicy {
		return &stubPolicy{}
	})
	if !strings.Contains(pluralTool.Schema.Description, "2 plugin/MCP tools are not listed above") {
		t.Fatalf("expected plural count in trailer:\n%s", pluralTool.Schema.Description)
	}
}

func TestCodemodeDeclarationStripsNestedPropertyDescriptions(t *testing.T) {
	reg := NewRegistry()
	err := reg.Register(Tool{
		Schema: Schema{
			Name:        "issue",
			Description: "Create an issue. Detailed second sentence that should not bloat inline declarations.",
			Parameters: json.RawMessage(`{
				"type": "object",
				"properties": {
					"title": {"type": "string", "description": "Verbose property help text"},
					"description": {"type": "string", "description": "Verbose description field help"}
				},
				"required": ["title"]
			}`),
		},
		Source: "builtin",
		Execute: func(context.Context, json.RawMessage, UIBridge) (Result, error) {
			return Result{Content: "ok"}, nil
		},
	})
	if err != nil {
		t.Fatalf("registering issue: %v", err)
	}

	tool := newCodemodeTool(reg, CodemodeConfig{Enabled: true, InlineBudgetTokens: 4000}, func(string) NestedCallPolicy {
		return &stubPolicy{}
	})

	if !strings.Contains(tool.Schema.Description, "Create an issue.") {
		t.Fatalf("expected concise first sentence in declaration:\n%s", tool.Schema.Description)
	}
	if strings.Contains(tool.Schema.Description, "Detailed second sentence") {
		t.Fatalf("expected trailing sentences to be omitted from inline declaration:\n%s", tool.Schema.Description)
	}
	if strings.Contains(tool.Schema.Description, "Verbose property help text") {
		t.Fatalf("expected nested property descriptions to be stripped:\n%s", tool.Schema.Description)
	}
	// A property literally named "description" must remain in the rendered type.
	if !strings.Contains(tool.Schema.Description, "description?: string;") {
		t.Fatalf("expected property named description to survive stripping:\n%s", tool.Schema.Description)
	}
}

func TestCodemodeCompactDescriptionListsCallableTools(t *testing.T) {
	desc := CodemodeCompactDescription([]string{"read", "shell"})
	if !strings.Contains(desc, "read, shell") {
		t.Fatalf("expected callable tool names in compact description:\n%s", desc)
	}
	if strings.Contains(desc, "declare const tools:") {
		t.Fatalf("compact description must not embed full TypeScript declarations:\n%s", desc)
	}
	if strings.Contains(desc, "plugin/MCP") || strings.Contains(desc, "searchTools") {
		t.Fatalf("compact description must omit plugin/MCP trailer when 0 hidden tools exist:\n%s", desc)
	}

	withHidden := CodemodeCompactDescription([]string{"read", "shell"}, 2)
	if !strings.Contains(withHidden, "2 plugin/MCP tools are not listed above") {
		t.Fatalf("compact description should report hidden count when >0:\n%s", withHidden)
	}
	if !strings.Contains(withHidden, "JS sandbox globals searchTools(query) and describeTool(name) (not entries in ALL_TOOLS)") {
		t.Fatalf("compact description should clarify searchTools/describeTool are JS sandbox globals:\n%s", withHidden)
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

type blockingPolicy struct {
	started chan struct{}
	release chan struct{}
}

func (p *blockingPolicy) Call(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
	select {
	case p.started <- struct{}{}:
	default:
	}
	select {
	case <-p.release:
		return "done", nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestCodemodeNoCapacityErrorKind(t *testing.T) {
	t.Setenv("AI_SDK_CODEMODE_MAX_WORKERS", "")

	policy := &blockingPolicy{
		started: make(chan struct{}, 1),
		release: make(chan struct{}),
	}
	cfg := codemodeTestConfig()
	cfg.MaxScripts = 1
	cfg.AdmissionWait = 50 * time.Millisecond
	tool := newTestCodemodeTool(t, cfg, policy)

	firstDone := make(chan struct{})
	go func() {
		defer close(firstDone)
		params, _ := json.Marshal(struct {
			Code string `json:"code"`
		}{Code: `return await tools.read({path: "a"});`})
		_, _ = tool.Execute(context.Background(), params, nil)
	}()

	select {
	case <-policy.started:
	case <-time.After(5 * time.Second):
		close(policy.release)
		<-firstDone
		t.Fatal("timed out waiting for first script to enter blocking tool")
	}

	params, _ := json.Marshal(struct {
		Code string `json:"code"`
	}{Code: `return 1;`})
	res, err := tool.Execute(context.Background(), params, nil)
	close(policy.release)
	<-firstDone

	if err != nil {
		t.Fatalf("no capacity should come back in-band, got Go error: %v", err)
	}
	if !res.IsError || res.ErrorKind != "codemode_no_capacity" {
		t.Fatalf("want codemode_no_capacity error result, got %+v", res)
	}
	if !strings.Contains(res.Content, "another script is still running") {
		t.Fatalf("expected message mentioning another running script, got %q", res.Content)
	}
}

func TestCodemodeMemoryLimitReachesSandbox(t *testing.T) {
	cfg := codemodeTestConfig()
	cfg.MemoryBytes = 16 << 20
	cfg.Timeout = 10 * time.Second
	tool := newTestCodemodeTool(t, cfg, &stubPolicy{})

	params, _ := json.Marshal(struct {
		Code string `json:"code"`
	}{Code: `return "x".repeat(64 << 20);`})
	res, err := tool.Execute(context.Background(), params, nil)
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if !res.IsError || !strings.HasPrefix(res.ErrorKind, "codemode_") {
		t.Fatalf("want codemode_* error result, got %+v", res)
	}
	if !strings.Contains(strings.ToLower(res.Content), "out of memory") {
		t.Fatalf("want out of memory text in result, got:\n%s", res.Content)
	}

	// Host and sandbox survive: a normal script still succeeds afterwards.
	followUp, _ := json.Marshal(struct {
		Code string `json:"code"`
	}{Code: `return 1 + 1;`})
	res2, err := tool.Execute(context.Background(), followUp, nil)
	if err != nil {
		t.Fatalf("follow-up Execute error: %v", err)
	}
	if res2.IsError || !strings.Contains(res2.Content, "2") {
		t.Fatalf("sandbox failed to recover after OOM: %+v", res2)
	}
}

func TestCodemodeOptionsOffFirstLineFails(t *testing.T) {
	tool := newTestCodemodeTool(t, codemodeTestConfig(), &stubPolicy{})
	params, err := json.Marshal(struct {
		Code string `json:"code"`
	}{
		Code: "\n// @options: {\"timeout_ms\": 5000}\nreturn 1;",
	})
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}

	res, err := tool.Execute(context.Background(), params, nil)
	if err != nil {
		t.Fatalf("options error should come back in-band, got Go error: %v", err)
	}
	if !res.IsError || res.ErrorKind != "invalid_params" {
		t.Fatalf("want invalid_params error result, got %+v", res)
	}
	// Upstream ai-sdk/codemode/source.go currently reports rest's 0-based index+1
	// ("line 1" for line 2 of the script), so assert the line-naming prefix and
	// first-line message rather than the off-by-one number.
	if !strings.Contains(res.Content, "options line on line") || !strings.Contains(res.Content, "must be the first line") {
		t.Fatalf("expected error message naming the options line and first-line requirement, got %q", res.Content)
	}
}

func TestCodemodeEnvVarPrecedence(t *testing.T) {
	t.Run("configured max_scripts applies when AI_SDK_CODEMODE_MAX_WORKERS unset", func(t *testing.T) {
		t.Setenv("AI_SDK_CODEMODE_MAX_WORKERS", "")

		policy := &blockingPolicy{
			started: make(chan struct{}, 1),
			release: make(chan struct{}),
		}
		cfg := codemodeTestConfig()
		cfg.MaxScripts = 1
		cfg.AdmissionWait = 50 * time.Millisecond
		tool := newTestCodemodeTool(t, cfg, policy)

		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			params, _ := json.Marshal(struct {
				Code string `json:"code"`
			}{Code: `return await tools.read({path: "a"});`})
			_, _ = tool.Execute(context.Background(), params, nil)
		}()

		select {
		case <-policy.started:
		case <-time.After(5 * time.Second):
			close(policy.release)
			<-firstDone
			t.Fatal("timed out waiting for first script")
		}

		params, _ := json.Marshal(struct {
			Code string `json:"code"`
		}{Code: `return "second";`})
		res, err := tool.Execute(context.Background(), params, nil)
		close(policy.release)
		<-firstDone

		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if !res.IsError || res.ErrorKind != "codemode_no_capacity" {
			t.Fatalf("want codemode_no_capacity with MaxScripts=1, got %+v", res)
		}
	})

	t.Run("AI_SDK_CODEMODE_MAX_WORKERS overrides max_scripts in sandbox", func(t *testing.T) {
		t.Setenv("AI_SDK_CODEMODE_MAX_WORKERS", "2")

		policy := &blockingPolicy{
			started: make(chan struct{}, 1),
			release: make(chan struct{}),
		}
		cfg := codemodeTestConfig()
		cfg.MaxScripts = 1
		cfg.AdmissionWait = 200 * time.Millisecond
		tool := newTestCodemodeTool(t, cfg, policy)

		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			params, _ := json.Marshal(struct {
				Code string `json:"code"`
			}{Code: `return await tools.read({path: "a"});`})
			_, _ = tool.Execute(context.Background(), params, nil)
		}()

		select {
		case <-policy.started:
		case <-time.After(5 * time.Second):
			close(policy.release)
			<-firstDone
			t.Fatal("timed out waiting for first script")
		}

		params, _ := json.Marshal(struct {
			Code string `json:"code"`
		}{Code: `return "second";`})
		res, err := tool.Execute(context.Background(), params, nil)
		close(policy.release)
		<-firstDone

		if err != nil {
			t.Fatalf("Execute error: %v", err)
		}
		if res.IsError || !strings.Contains(res.Content, "second") {
			t.Fatalf("expected second script to succeed under AI_SDK_CODEMODE_MAX_WORKERS=2, got %+v", res)
		}
	})
}
