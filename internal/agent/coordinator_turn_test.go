package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/samcharles93/tau/internal/agent/tools"
	"github.com/samcharles93/tau/internal/chat"
	"github.com/samcharles93/tau/internal/config"
	"github.com/samcharles93/tau/pkg/plugin/api"
)

type stubEventSubscriberReloader struct {
	hasSubscribers bool
}

func (s *stubEventSubscriberReloader) ReloadExtensions(context.Context, bool) (chat.ExtensionReloadResult, error) {
	return chat.ExtensionReloadResult{}, nil
}

func (s *stubEventSubscriberReloader) ExtensionCommands(context.Context) []chat.ExtensionCommand {
	return nil
}

func (s *stubEventSubscriberReloader) RunExtensionCommand(context.Context, string, string, any) (string, *chat.ExtensionView, error) {
	return "", nil, nil
}

func (s *stubEventSubscriberReloader) HasEventSubscribers() bool {
	return s.hasSubscribers
}

func TestInjectSummarySchemaPropertyConciseAndCached(t *testing.T) {
	raw := json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)
	first := injectSummarySchemaProperty(raw)
	second := injectSummarySchemaProperty(raw)

	if string(first) != string(second) {
		t.Fatalf("cached result mismatch: %s vs %s", first, second)
	}

	var decoded struct {
		Properties map[string]struct {
			Type        string `json:"type"`
			Description string `json:"description"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(first, &decoded); err != nil {
		t.Fatalf("unmarshal injected schema: %v", err)
	}
	summaryProp, ok := decoded.Properties[toolCallSummaryProperty]
	if !ok {
		t.Fatalf("expected %q property to be injected: %s", toolCallSummaryProperty, first)
	}
	if summaryProp.Type != "string" {
		t.Fatalf("summary property type = %q, want string", summaryProp.Type)
	}
	if len(summaryProp.Description) == 0 || len(summaryProp.Description) > 64 {
		t.Fatalf("expected concise summary description (1..64 chars), got %d chars: %q", len(summaryProp.Description), summaryProp.Description)
	}

	// Already-declared summary property must be left unchanged.
	existing := json.RawMessage(`{"type":"object","properties":{"summary":{"type":"string","description":"custom"}}}`)
	if got := injectSummarySchemaProperty(existing); string(got) != string(existing) {
		t.Fatalf("expected existing summary property to stay untouched, got %s", got)
	}
}

func TestBuildToolDefsCompactsCodemodeInModeOnOnly(t *testing.T) {
	makeCoordinator := func(t *testing.T, only bool) *Coordinator {
		t.Helper()
		reg := tools.NewRegistry()
		for _, name := range []string{"read", "shell", "agent"} {
			err := reg.Register(tools.Tool{
				Schema: tools.Schema{
					Name:        name,
					Description: name + " tool. Extra details.",
					Parameters:  json.RawMessage(`{"type":"object","properties":{"arg":{"type":"string","description":"long help"}}}`),
				},
				Source: "builtin",
				Execute: func(context.Context, json.RawMessage, tools.UIBridge) (tools.Result, error) {
					return tools.Result{Content: "ok"}, nil
				},
			})
			if err != nil {
				t.Fatalf("register %s: %v", name, err)
			}
		}

		c, err := NewCoordinator(context.Background(), CoordinatorConfig{
			Bus:               newTestBus(t),
			Registry:          reg,
			Streamer:          noopStreamer{},
			CodemodeOnly:      only,
			CodemodeDenyTools: []string{"codemode", "agent"},
			TokenSource: func(context.Context, config.ProviderConfig) (string, error) {
				return "", nil
			},
		})
		if err != nil {
			t.Fatalf("NewCoordinator: %v", err)
		}
		t.Cleanup(c.Close)

		if err := tools.RegisterCodemodeTool(reg, tools.CodemodeConfig{
			Enabled:            true,
			InlineBudgetTokens: 3000,
			DenyTools:          []string{"codemode", "agent"},
		}, c.CodemodePolicy); err != nil {
			t.Fatalf("RegisterCodemodeTool: %v", err)
		}
		return c
	}

	findCodemode := func(t *testing.T, defs []chat.ChatToolDef) chat.ChatToolDef {
		t.Helper()
		for _, d := range defs {
			if d.Function.Name == "codemode" {
				return d
			}
		}
		t.Fatal("codemode tool missing from buildToolDefs")
		return chat.ChatToolDef{}
	}

	// Mode "on": direct tools are already declared, so codemode uses the compact
	// description without duplicating TypeScript declarations or denied tools.
	onCoord := makeCoordinator(t, false)
	onDef := findCodemode(t, onCoord.buildToolDefs())
	if strings.Contains(onDef.Function.Description, "declare const tools:") {
		t.Fatalf("mode on should not repeat TypeScript declarations:\n%s", onDef.Function.Description)
	}
	if !strings.Contains(onDef.Function.Description, "read, shell") {
		t.Fatalf("mode on should list callable tools:\n%s", onDef.Function.Description)
	}
	if strings.Contains(onDef.Function.Description, "agent") {
		t.Fatalf("mode on should exclude denied tool agent:\n%s", onDef.Function.Description)
	}

	// Mode "only": direct tools are hidden, so codemode keeps its TypeScript
	// declarations.
	onlyCoord := makeCoordinator(t, true)
	onlyDef := findCodemode(t, onlyCoord.buildToolDefs())
	if !strings.Contains(onlyDef.Function.Description, "declare const tools:") {
		t.Fatalf("mode only should keep TypeScript declarations:\n%s", onlyDef.Function.Description)
	}
}

func TestPluginHooksSkipDispatchWhenNoEventSubscribers(t *testing.T) {
	reloader := &stubEventSubscriberReloader{hasSubscribers: false}
	var dispatched []string

	c, err := NewCoordinator(context.Background(), CoordinatorConfig{
		Bus:               newTestBus(t),
		Registry:          tools.NewRegistry(),
		Streamer:          noopStreamer{},
		ExtensionReloader: reloader,
		OnPluginEvent: func(event, _ string, _ *api.EventPayload) *api.EventResponse {
			dispatched = append(dispatched, event)
			return nil
		},
		TokenSource: func(context.Context, config.ProviderConfig) (string, error) {
			return "", nil
		},
	})
	if err != nil {
		t.Fatalf("NewCoordinator: %v", err)
	}
	t.Cleanup(c.Close)

	state := chat.ChatSessionState{
		SessionID:    "s1",
		SystemPrompt: "base",
		Model:        chat.ChatModelRef{ID: "m1"},
		Messages:     []chat.ChatMessage{{Role: "user", Content: "hi"}},
	}

	_ = c.applyContextPluginHook("s1", state)
	_, _, origPrompt, origModel := c.beforeLLMCallHook("s1", state, "tok")
	if len(dispatched) != 0 {
		t.Fatalf("expected 0 plugin dispatches without subscribers, got %v", dispatched)
	}
	if origPrompt != "base" || origModel != "m1" {
		t.Fatalf("unexpected originals: prompt=%q model=%q", origPrompt, origModel)
	}

	// Once a subscriber loads, both hooks dispatch normally.
	reloader.hasSubscribers = true
	_ = c.applyContextPluginHook("s1", state)
	_, _, _, _ = c.beforeLLMCallHook("s1", state, "tok")
	if len(dispatched) != 2 || dispatched[0] != "context" || dispatched[1] != "before_llm_call" {
		t.Fatalf("expected context and before_llm_call dispatches, got %v", dispatched)
	}
}
