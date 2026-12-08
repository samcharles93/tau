package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/samcharles93/ai-sdk/codemode"
)

// CodemodeDetails is carried in Result.Details by the codemode tool, so a
// frontend can show the script, what it called and how long each call took
// without re-reading the transcript.
type CodemodeDetails struct {
	Script     string         `json:"script"`
	Calls      []CodemodeCall `json:"calls,omitempty"`
	Output     int            `json:"output_items,omitempty"`
	DurationMs int64          `json:"duration_ms"`
	Truncated  bool           `json:"truncated,omitempty"`
}

// CodemodeCall is one nested tool call a script made.
type CodemodeCall struct {
	Name       string `json:"name"`
	Status     string `json:"status"`
	DurationMs int64  `json:"duration_ms"`
	Error      string `json:"error,omitempty"`
}

// Line renders the call as one line: status glyph, name, duration, and the
// error when there is one. Live progress and the expanded tool box both use
// this, so what streams past while a script runs matches what stays on screen
// afterwards.
func (c CodemodeCall) Line() string {
	glyph := "✓"
	switch c.Status {
	case "error":
		glyph = "✗"
	case "cancelled":
		glyph = "⊘"
	}
	line := fmt.Sprintf("%s %s (%dms)", glyph, c.Name, c.DurationMs)
	if c.Error != "" {
		line += ": " + firstLineOf(c.Error)
	}
	return line
}

// firstLineOf keeps a multi-line tool error to its first line, so one failing
// call can't swamp a row or the progress stream.
func firstLineOf(s string) string {
	if before, _, ok := strings.Cut(s, "\n"); ok {
		return strings.TrimSpace(before)
	}
	return strings.TrimSpace(s)
}

// NestedCallPolicy is how the codemode tool reaches a tool the current turn is
// allowed to use. The coordinator supplies it, so a call made from a script
// passes the same permission filter and plugin hooks as a call made by the
// model, instead of becoming a second unguarded path into the registry.
type NestedCallPolicy interface {
	// Call runs one tool. A returned error is thrown into the script as an
	// Error with the same message; the returned value must be JSON
	// serialisable.
	Call(ctx context.Context, name string, args json.RawMessage) (any, error)
}

// CodemodePolicyFactory builds the policy for one session's executions. The
// coordinator owns the permission filter, so it supplies the policy rather
// than the tool holding a registry it would bypass everything with.
type CodemodePolicyFactory func(sessionID string) NestedCallPolicy

// CodemodeConfig configures the codemode tool. Every field is resolved from
// tau's config; nothing here has a hidden literal default.
type CodemodeConfig struct {
	// Enabled registers the tool. A disabled codemode is absent from the
	// model's tool list entirely.
	Enabled bool
	// Timeout is the per-script deadline, including time in tools.
	Timeout time.Duration
	// MaxOutputTokens caps the model-facing output of one call.
	MaxOutputTokens int
	// InlineBudgetTokens caps the declarations embedded in the description.
	InlineBudgetTokens int
	// MaxToolCalls caps nested calls per script.
	MaxToolCalls int
	// MaxConcurrency caps in-flight nested calls per script.
	MaxConcurrency int
	// MemoryBytes caps the guest VM heap per script.
	MemoryBytes int64
	// MaxScripts caps concurrent scripts across the sandbox.
	MaxScripts int
	// AdmissionWait caps how long a script queues for a free worker slot.
	AdmissionWait time.Duration
	// DenyTools names tools a script may not call.
	DenyTools []string
	// DeclareTools names tools that stay declared in the description even
	// though they would otherwise be left out (plugin tools, or tools the
	// inline budget would drop).
	DeclareTools []string
}

// codemodePluginToolPrefix marks the source of a plugin-registered tool. Plugin
// tools stay out of the modelled declarations: there can be dozens of them and
// they come and go with each MCP server, while searchTools() finds the ones a
// script needs.
const codemodePluginToolPrefix = "plugin:"

// codemodeIntro introduces the tool in its description, including when not to
// use it: a model that scripts one trivial call pays more than it saves.
const codemodeIntro = `Run an async JavaScript body that calls tools via await tools.<name>(args). Nested calls stay out of the conversation: only text(value) or return output reaches you (use console.log for diagnostics). Failed calls reject with Error, so Promise.allSettled keeps successes.

Use for multi-call batches you can filter or summarise, or oversized outputs. Skip for a single simple call or anything needing interactive user confirmation.`

// codemodeHiddenToolsTrailer returns a trailer describing how to discover
// hidden plugin and MCP tools inside a codemode script, or "" when no hidden
// plugin/MCP tools are reachable.
func codemodeHiddenToolsTrailer(hiddenCount int) string {
	if hiddenCount <= 0 {
		return ""
	}
	noun := "tools are"
	if hiddenCount == 1 {
		noun = "tool is"
	}
	return fmt.Sprintf(
		"\n\n%d plugin/MCP %s not listed above. Inside a codemode script, call the JS sandbox globals searchTools(query) and describeTool(name) (not entries in ALL_TOOLS), or inspect ALL_TOOLS.",
		hiddenCount, noun,
	)
}

// CodemodeCompactDescription builds a compact codemode tool description for
// exposure modes where the model already receives full JSON schemas for direct
// tools alongside codemode. Instead of repeating TypeScript declarations for
// every direct tool, it lists the callable tool names. An optional hidden
// plugin/MCP tool count appends the discovery trailer only when greater than 0.
func CodemodeCompactDescription(callableTools []string, hiddenPluginCount ...int) string {
	var b strings.Builder
	b.WriteString(codemodeIntro)
	if len(callableTools) > 0 {
		b.WriteString("\n\nCallable via await tools.<name>(args) using the schemas declared above: ")
		b.WriteString(strings.Join(callableTools, ", "))
		b.WriteString(".")
	}
	hidden := 0
	for _, n := range hiddenPluginCount {
		if n > 0 {
			hidden += n
		}
	}
	b.WriteString(codemodeHiddenToolsTrailer(hidden))
	return b.String()
}

// RegisterCodemodeTool registers the codemode scripting tool. It is a no-op
// when the config leaves it disabled, so call sites don't need to branch.
func RegisterCodemodeTool(reg *Registry, cfg CodemodeConfig, factory CodemodePolicyFactory) error {
	if !cfg.Enabled {
		return nil
	}
	if factory == nil {
		return errors.New("codemode: a nested call policy factory is required")
	}

	tool := newCodemodeTool(reg, cfg, factory)
	return reg.Register(tool)
}

// codemodeDescription builds the tool description: the intro, the declarations
// rendered from the tools registered right now, and a discovery trailer when
// undeclared plugin/MCP tools are reachable.
func codemodeDescription(reg *Registry, cfg CodemodeConfig) string {
	declared, hiddenPlugins := codemodePartitionTools(reg, cfg)
	declarations, dropped := codemode.RenderDeclarations(declared, cfg.InlineBudgetTokens)

	description := codemodeIntro + "\n\n" + declarations
	if dropped > 0 {
		description += fmt.Sprintf("\n\n%d further declared tools are left out for space; call the JS sandbox global searchTools() to list them.", dropped)
	}
	return description + codemodeHiddenToolsTrailer(hiddenPlugins)
}

// newCodemodeSandbox creates the sandbox with explicit host defaults visible at
// the wiring site.
func newCodemodeSandbox(cfg CodemodeConfig) *codemode.Sandbox {
	memoryBytes := cfg.MemoryBytes
	if memoryBytes <= 0 {
		memoryBytes = codemode.DefaultMemoryBytes
	}
	executions := cfg.MaxScripts
	if executions <= 0 {
		executions = codemode.DefaultExecutions
	}
	admissionWait := cfg.AdmissionWait
	if admissionWait <= 0 {
		admissionWait = codemode.DefaultAdmissionWait
	}
	return codemode.New(nil, codemode.Config{
		Timeout:        cfg.Timeout,
		MaxCalls:       cfg.MaxToolCalls,
		MaxConcurrency: cfg.MaxConcurrency,
		MemoryBytes:    memoryBytes,
		Executions:     executions,
		AdmissionWait:  admissionWait,
	})
}

// codemodeExecuteError maps a sandbox transport error to an in-band tool result.
func codemodeExecuteError(err error) Result {
	if errors.Is(err, codemode.ErrNoCapacity) {
		return Result{
			Content:   "codemode call failed: another script is still running and no worker slot became free (" + err.Error() + ")",
			IsError:   true,
			ErrorKind: "codemode_no_capacity",
		}
	}
	// A malformed or oversized script is the model's problem to fix, so it
	// comes back as a tool error rather than a Go error.
	return Result{Content: "codemode call failed: " + err.Error(), IsError: true, ErrorKind: "invalid_params"}
}

// newCodemodeTool assembles the tool around the sandbox it runs scripts in.
func newCodemodeTool(reg *Registry, cfg CodemodeConfig, factory CodemodePolicyFactory) Tool {
	description := codemodeDescription(reg, cfg)
	sandbox := newCodemodeSandbox(cfg)
	stores := &codemodeStores{values: make(map[string]map[string]json.RawMessage)}

	exec := func(ctx context.Context, params json.RawMessage, ui UIBridge) (Result, error) {
		var args struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(params, &args); err != nil {
			//nolint:nilerr // folded into the in-band rejection so the model sees a retryable message
			return Result{Content: "codemode call failed: invalid parameters: " + err.Error(), IsError: true, ErrorKind: "invalid_params"}, nil
		}
		if strings.TrimSpace(args.Code) == "" {
			return Result{Content: "codemode call failed: code is required", IsError: true, ErrorKind: "invalid_params"}, nil
		}

		sessionID := ""
		if ui != nil {
			sessionID = ui.SessionID()
		}
		policy := factory(sessionID)

		// The callable set is rebuilt per call so plugin tools that arrived or
		// left since the last turn are reachable, and denied tools aren't.
		sandbox.SetTools(codemodeCallableTools(reg, policy, cfg.DenyTools))

		res, err := sandbox.Execute(ctx, args.Code, codemode.ExecOptions{
			Store:           stores.get(sessionID),
			MaxOutputTokens: cfg.MaxOutputTokens,
			OnCall:          codemodeProgress(ui),
		})
		if err != nil {
			//nolint:nilerr // folded into an in-band tool error so the model sees a retryable message
			return codemodeExecuteError(err), nil
		}
		if res.StoreWrites != nil {
			stores.apply(sessionID, res.StoreWrites)
		}

		content, truncated := res.Format(cfg.MaxOutputTokens)
		if truncated {
			// Same contract as shell: the model sees the start and end, and the
			// full text is on disk for it to grep or read if the middle mattered.
			if path, saveErr := saveOutputFile("tau-codemode-*.log", res.Render()); saveErr == nil {
				content += "\n[full script output saved to: " + path + "]"
			}
		}
		out := Result{
			Content:      content,
			Details:      codemodeDetails(args.Code, res, truncated),
			IsError:      !res.OK,
			Truncated:    truncated,
			MetricLabels: map[string]string{"codemode_calls": strconv.Itoa(len(res.Calls))},
		}
		if !res.OK && res.Error != nil {
			out.ErrorKind = "codemode_" + string(res.Error.Kind)
		}
		return out, nil
	}

	return Tool{
		Schema: Schema{
			Name:        "codemode",
			Description: description,
			Parameters: json.RawMessage(`{
				"type": "object",
				"properties": {
					"code": {
						"type": "string",
						"description": "Async JS body (await/return work). Optional first line only: // @options: {\"max_output_tokens\": 2000, \"timeout_ms\": 60000}"
					}
				},
				"required": ["code"]
			}`),
		},
		Source:  "builtin",
		Execute: exec,
	}
}

// codemodePartitionTools splits registered tools into the specs rendered inline
// in the codemode description and the count of hidden plugin/MCP tools that
// remain reachable inside a codemode script.
func codemodePartitionTools(reg *Registry, cfg CodemodeConfig) (declared []codemode.ToolSpec, hiddenPlugins int) {
	keep := make(map[string]bool, len(cfg.DeclareTools))
	for _, name := range cfg.DeclareTools {
		keep[name] = true
	}
	denied := make(map[string]bool, len(cfg.DenyTools))
	for _, name := range cfg.DenyTools {
		denied[name] = true
	}

	for _, tool := range reg.All() {
		name := tool.Schema.Name
		if name == "codemode" || denied[name] {
			continue
		}
		if strings.HasPrefix(tool.Source, codemodePluginToolPrefix) && !keep[name] {
			hiddenPlugins++
			continue
		}
		declared = append(declared, codemodeDeclaredSpec(tool))
	}
	return declared, hiddenPlugins
}

// codemodeDeclaredSpec converts a tool into a compact declaration-only spec
// for the codemode description: it keeps a concise first-sentence description
// and strips verbose nested property descriptions from InputSchema while
// preserving parameter names, types, enums, required keys, and constraints.
// Runtime calls still use codemodeSpec with full descriptions so searchTools
// and describeTool return complete documentation.
func codemodeDeclaredSpec(tool Tool) codemode.ToolSpec {
	spec := codemodeSpec(tool, nil)
	spec.Description = firstSentenceOrLine(tool.Schema.Description)
	spec.InputSchema = stripSchemaDescriptions(tool.Schema.Parameters)
	return spec
}

func firstSentenceOrLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if idx := strings.Index(s, ". "); idx > 0 {
		return s[:idx+1]
	}
	return s
}

func stripSchemaDescriptions(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw
	}
	deleteSchemaDescriptions(doc)
	out, err := json.Marshal(doc)
	if err != nil {
		return raw
	}
	return out
}

func deleteSchemaDescriptions(schema map[string]any) {
	delete(schema, "description")
	if props, ok := schema["properties"].(map[string]any); ok {
		for _, rawProp := range props {
			if prop, ok := rawProp.(map[string]any); ok {
				deleteSchemaDescriptions(prop)
			}
		}
	}
	if defs, ok := schema["$defs"].(map[string]any); ok {
		for _, rawDef := range defs {
			if def, ok := rawDef.(map[string]any); ok {
				deleteSchemaDescriptions(def)
			}
		}
	}
	if items, ok := schema["items"].(map[string]any); ok {
		deleteSchemaDescriptions(items)
	}
	if extra, ok := schema["additionalProperties"].(map[string]any); ok {
		deleteSchemaDescriptions(extra)
	}
	for _, key := range []string{"oneOf", "anyOf", "allOf"} {
		if list, ok := schema[key].([]any); ok {
			for _, rawItem := range list {
				if item, ok := rawItem.(map[string]any); ok {
					deleteSchemaDescriptions(item)
				}
			}
		}
	}
}

// codemodeCallableTools returns every tool a script may call, routed through
// the policy so the coordinator keeps deciding what is allowed.
func codemodeCallableTools(reg *Registry, policy NestedCallPolicy, denyList []string) []codemode.ToolSpec {
	denied := make(map[string]bool, len(denyList))
	for _, name := range denyList {
		denied[name] = true
	}
	var specs []codemode.ToolSpec
	for _, tool := range reg.All() {
		name := tool.Schema.Name
		if denied[name] || policy == nil {
			continue
		}
		specs = append(specs, codemodeSpec(tool, policy))
	}
	return specs
}

// codemodeSpec converts a registered tool into a sandbox tool. A nil policy
// leaves it uncallable, which is what the declaration-only set needs.
func codemodeSpec(tool Tool, policy NestedCallPolicy) codemode.ToolSpec {
	spec := codemode.ToolSpec{
		Name:         tool.Schema.Name,
		Description:  tool.Schema.Description,
		InputSchema:  tool.Schema.Parameters,
		OutputSchema: json.RawMessage(`{"type":"string"}`),
	}
	if policy == nil {
		spec.Execute = func(context.Context, json.RawMessage) (any, error) {
			return nil, errors.New("codemode: tool is not callable")
		}
		return spec
	}
	spec.Execute = func(ctx context.Context, args json.RawMessage) (any, error) {
		return policy.Call(ctx, tool.Schema.Name, args)
	}
	return spec
}

// codemodeProgress streams one line per nested call into the frontend while
// the script runs, so the row stays alive instead of freezing until it
// returns. The calls happen on worker goroutines; the bridge's Log publishes
// on the event bus, which serialises them.
func codemodeProgress(ui UIBridge) func(codemode.Call) {
	if ui == nil {
		return nil
	}
	return func(call codemode.Call) {
		ui.Log(CodemodeCall{
			Name:       call.Name,
			Status:     string(call.Status),
			DurationMs: call.Duration.Milliseconds(),
			Error:      call.Error,
		}.Line())
	}
}

// codemodeDetails summarises an execution for the frontend.
func codemodeDetails(script string, res codemode.Result, truncated bool) CodemodeDetails {
	details := CodemodeDetails{
		Script:     script,
		Output:     len(res.Output),
		DurationMs: res.Duration.Milliseconds(),
		Truncated:  truncated,
	}
	for _, call := range res.Calls {
		details.Calls = append(details.Calls, CodemodeCall{
			Name:       call.Name,
			Status:     string(call.Status),
			DurationMs: call.Duration.Milliseconds(),
			Error:      call.Error,
		})
	}
	return details
}

// codemodeStores keeps one store map per session. It is in memory only: a
// restarted session starts with an empty store (persistence is a follow-up).
type codemodeStores struct {
	mu     sync.Mutex
	values map[string]map[string]json.RawMessage
}

func (s *codemodeStores) get(sessionID string) map[string]json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.values[sessionID]
}

// apply merges a successful script's writes into its session's store.
func (s *codemodeStores) apply(sessionID string, writes *codemode.StoreWrites) {
	s.mu.Lock()
	defer s.mu.Unlock()
	values, ok := s.values[sessionID]
	if !ok {
		values = make(map[string]json.RawMessage)
		s.values[sessionID] = values
	}
	maps.Copy(values, writes.Set)
	for _, key := range writes.Delete {
		delete(values, key)
	}
}
