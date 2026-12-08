# Tool System

Tau's tool system lets the LLM call functions during a turn - reading files, executing shell commands, searching code,
and more. Tools are registered in a `Registry` and exposed to the LLM as function-calling schemas.

## Architecture

```
agent.Coordinator
    │
    ├── Registry.Schemas() → sent to LLM as tools[]
    │
    ├── LLM returns tool calls
    │
    ├── Registry.Get(name).Execute(params, uiBridge) → Result
    │
    └── executeToolsParallel() or sequential execution
```

## Registry

The `Registry` (`internal/agent/tools/registry.go`) is a thread-safe map of tool name → `Tool`. Key types:

```go
type Tool struct {
    Schema  Schema
    Execute Executor
    Source  string  // "builtin" or "plugin:<name>"
}

type Schema struct {
    Name        string          `json:"name"`
    Description string          `json:"description"`
    Parameters  json.RawMessage `json:"parameters"` // JSON Schema
}

type Executor func(ctx context.Context, params json.RawMessage, ui UIBridge) (Result, error)

type Result struct {
    Content string `json:"content"`
    Details any    `json:"details,omitempty"`
    IsError bool   `json:"is_error,omitempty"`
}
```

### Registry Methods

| Method                                      | Description                             |
| ------------------------------------------- | --------------------------------------- |
| `Register(Tool) error`                      | Add a tool (returns error on duplicate) |
| `Replace(Tool) error`                       | Add or override a tool                  |
| `Unregister(name)`                          | Remove a tool                           |
| `Get(name) (Tool, bool)`                    | Look up a tool by name                  |
| `All() []Tool`                              | All tools in insertion order            |
| `Schemas() []Schema`                        | All tool schemas (sent to LLM)          |
| `Names() []string`                          | All tool names                          |
| `Count() int`                               | Number of registered tools              |
| `RegisterPluginTool(pluginName, def) error` | Register a plugin tool with prefix      |
| `UnregisterPluginTools(pluginName)`         | Remove all tools from a plugin          |
| `SetPluginToolExecutor(executor)`           | Set the executor for plugin tools       |

## Built-in Tools

Registered via `RegisterBuiltins()` in `internal/agent/tools/builtin.go`:

| Tool    | File       | Description                                                                        |
| ------- | ---------- | ---------------------------------------------------------------------------------- |
| `read`  | `read.go`  | Read file contents with line-range support                                         |
| `write` | `write.go` | Create or overwrite files (queued in MutationQueue)                                |
| `edit`  | `edit.go`  | Precise text replacements in files (queued)                                        |
| `shell` | `shell.go` | Execute shell commands with timeout                                                |
| `grep`  | `grep.go`  | Search file contents with regex (regex by default; `literal: true` for plain text) |
| `find`  | `find.go`  | Find files by glob pattern or list a directory                                     |
| `docs`  | `docs.go`  | Search, read, or list tau's embedded documentation                                 |

Two more tools are registered outside `RegisterBuiltins()`: `agent` (delegation, see [agents](agent.md)) and `codemode`
(model-written JavaScript that calls the other tools, see [codemode](codemode.md)). Both are gated on config.

The codemode tool is the one exception to the one-job rule above, on purpose: it is a composition primitive rather than
another way to read a file. It runs scripts in `github.com/samcharles93/ai-sdk/codemode` (QuickJS-WASI under wazero), and routes every
nested call back through the coordinator's `NestedCallPolicy` (`internal/agent/coordinator_codemode.go`) so a call made
from a script passes the same permission filter and plugin hooks as one the model made directly.

The set is deliberately small: each tool has one clear job and no two tools overlap, so models pick the right one
without deliberating. Session analysis showed that redundant tools (`patch`, `glob`, `ls`, split doc tools) went unused
or pushed models to shell out instead.

## MutationQueue

Write and edit operations share a `MutationQueue` (`internal/agent/tools/mutation.go`). This enforces sequential
execution of file mutations to prevent race conditions when tools run in parallel.

The queue:

- Serializes all write/edit operations
- Returns results in order
- Prevents interleaved writes to the same file

## UIBridge

Tools that need user interaction use `UIBridge`:

```go
type UIBridge interface {
    Confirm(ctx context.Context, title, description string) (bool, error)
    Select(ctx context.Context, title string, options []string) (string, error)
    Input(ctx context.Context, title, placeholder string) (string, error)
    Notify(title, level string)
}
```

The bridge implementation (`internal/agent/ui_bridge.go`) translates these calls into `InteractivePromptRequestedEvent`
on the event bus. The TUI renders the prompt inline. The user's response comes back as
`RespondInteractivePromptCommand`.

## Path Utilities

`internal/agent/tools/pathutil.go` provides safe path resolution:

- All paths are resolved relative to the configured working directory
- Paths outside the working directory are blocked, including through symlinks; `read`, `grep` and `find` may also
  read the Go module cache
- Home directory expansion (`~/`) is supported

### Access outside the project

In an interactive session, when `read`, `grep`, `find`, `edit` or `write` reaches a path outside the project, Tau asks
before allowing it (`path_grants.go`). A "yes" covers that directory, or the file's parent directory, for the rest of
the session. An edit grant also covers reads, but a read grant doesn't cover edits. A "no" is remembered for the
session, so the agent can't keep asking. Headless runs (`-p`) and child agents can't prompt, so for them these paths
stay blocked.

## Content Truncation

`internal/agent/tools/truncate.go` provides content size management:

- Tool output is truncated to 2000 lines or 50KB, whichever is hit first
- `read` truncation appends an actionable continuation notice ("Use offset=N to continue") so the model can page through
  large files
- `shell` saves the full untruncated output to a temp file and includes the path in the notice, letting the model
  grep/tail it instead of re-running the command
- `grep` additionally caps output at 100 matches (adjustable via `limit`) and truncates individual lines to 500 chars so
  minified/generated files cannot blow out the context window

## Filesystem Utilities

`internal/agent/tools/fsutil.go` provides shared filesystem operations:

- Safe file reading with size limits
- Directory walking with pattern filtering
- File existence and permission checks

## Measuring Tool Usage

`task tool-stats` (or `go run ./scripts/tool-stats`) analyses saved session files and reports per-tool call counts,
estimated result tokens, size percentiles, and heuristic error rates, plus a breakdown of what shell commands actually
run. When `metrics.dir` is configured (or `--metrics-dir` is passed), the script joins `metrics.jsonl` in for
ground-truth per-call error status and duration percentiles, restricted to the sessions being analysed. It prints a
summary table and writes a self-contained HTML report. Use it to spot tools that models avoid, bypass via shell, or fail
against - the current toolset shape was derived from exactly this analysis.

## Adding a Custom Tool

Custom tools are typically added via plugins (see [Plugin SDK](plugins.md)). For built-in tools:

1. Create a `Tool` with a JSON Schema and `Executor`.
2. Call `registry.Register(tool)` in `RegisterBuiltins()`.
3. The tool's name is what the LLM sees and uses in function calls.

Plugin tools are registered as `plugin:<name>:<tool>`. The `Registry.RegisterPluginTool()` method handles the prefixing
and executor delegation.
