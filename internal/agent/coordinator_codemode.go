package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/samcharles93/tau/internal/agent/tools"
	api "github.com/samcharles93/tau/pkg/plugin/api"
)

// codemodePolicy is how a codemode script reaches a tool. Every nested call
// goes through the coordinator so it passes the same gates as a call the model
// made directly: name normalisation, the tool permission filter, the deny list
// and the plugin before_tool_exec hook. Anywhere else would be a second,
// unguarded path into the registry.
type codemodePolicy struct {
	c         *Coordinator
	sessionID string
	denied    map[string]bool
}

// CodemodePolicy returns the policy the codemode tool uses for calls made in
// this session. It satisfies tools.CodemodePolicyFactory.
func (c *Coordinator) CodemodePolicy(sessionID string) tools.NestedCallPolicy {
	denied := make(map[string]bool, len(c.codemodeDenyTools))
	for _, name := range c.codemodeDenyTools {
		denied[name] = true
	}
	return &codemodePolicy{c: c, sessionID: sessionID, denied: denied}
}

// Call runs one nested tool call on behalf of a script.
func (p *codemodePolicy) Call(ctx context.Context, name string, args json.RawMessage) (any, error) {
	name = p.c.resolveToolName(name)

	tool, ok := p.c.registry.Get(name)
	if !ok {
		return nil, fmt.Errorf("codemode: no tool named %q", name)
	}
	if p.denied[name] {
		return nil, fmt.Errorf("codemode: a script may not call %q", name)
	}
	if !p.c.toolAllowed(name) {
		return nil, fmt.Errorf("codemode: tool %q is not available in this mode", name)
	}

	// Plugins see the call exactly as they would a direct one, so a policy that
	// blocks or rewrites arguments blocks or rewrites them here too.
	effective, blocked, reason := p.beforeToolExec(name, args)
	if blocked {
		return nil, errors.New(reason)
	}

	result, err := tool.Execute(ctx, effective, p.c.uiBridge)
	if err != nil {
		return nil, err
	}
	if result.IsError {
		return nil, errors.New(result.Content)
	}
	return result.Content, nil
}

// beforeToolExec runs the plugin before_tool_exec hook for a nested call. A
// blocked call is reported to the script as a rejection so it can branch on it;
// rewritten arguments replace what the script passed.
func (p *codemodePolicy) beforeToolExec(name string, args json.RawMessage) (json.RawMessage, bool, string) {
	resp := p.c.dispatchPluginRequestResponse("before_tool_exec", p.sessionID, &api.EventPayload{
		Kind: &api.EventPayload_BeforeToolExec{
			BeforeToolExec: &api.ToolCallPayload{
				ToolName:  name,
				Arguments: string(args),
			},
		},
	})
	if resp == nil {
		return args, false, ""
	}
	if resp.GetBlockToolExecution() {
		reason := resp.GetBlockReason()
		if reason == "" {
			reason = "tool execution blocked by plugin"
		}
		return args, true, reason
	}
	if modified := resp.GetModifiedToolArguments(); modified != "" {
		if !json.Valid([]byte(modified)) {
			return args, true, "plugin returned invalid modified_tool_arguments (not valid JSON)"
		}
		return json.RawMessage(modified), false, ""
	}
	return args, false, ""
}
