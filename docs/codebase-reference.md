# Codebase Reference

Developer reference for Tau's package layout, key interfaces, TUI architecture, provider wiring, and task-oriented file pointers. For workflow rules, commits, linting, and high-level dependency boundaries, see `AGENTS.md`.

## Project Organisation

Tau uses a layered architecture with a command/event boundary between the TUI and the chat runtime. All internal packages live under `internal/`.

### Layers (top to bottom)

| Layer          | Packages                                                                                                                   | Role                                                               |
| -------------- | -------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------ |
| Entry point    | `cmd/tau/`                                                                                                                 | Binary bootstrap; delegates to `cli`                               |
| CLI            | `internal/cli/`                                                                                                            | Command definitions and flag parsing (thin handlers)               |
| Coordination   | `internal/app/`                                                                                                            | Wires subsystems together for each use case (chat, token, models)  |
| Domain         | `internal/chat/`, `internal/skills/`, `internal/agent/`                                                                    | Core business logic, commands, events                              |
| Presentation   | `internal/tui2/`, `internal/tui/`                                                                                          | Default Bubbletea v2 TUI (`tui2`) and legacy taui inline TUI       |
| Infrastructure | `internal/config/`, `internal/eventbus/`, `internal/store/`, `internal/sessions/`, `internal/indexing/`, `internal/providers/` | Config, event bus, persistence, search indexing, provider state |

### Package Responsibilities

- **`app`** - Service layer. Resolves tokens through the `ai-sdk` runtime, discovers models, builds the coordinator, command registry, and skill manager, and starts the TUI or headless stream. CLI commands call `app.*` functions.
- **`app/child.go`** - Headless child entry point for agent processes. `RunChild(ctx, opts)` writes `agent.ready` on stdout, reads `agent.assign` on stdin (JSONL-framed), loads its instance and session, runs the coordinator headless, and exits after writing `agent.result`. Hidden behind `--child`. Stderr is reserved for logs; protocol traffic stays on stdout. Exit codes: `0` after result, `1` protocol error, `2` fatal runtime error. See `docs/specs/agents/03-wire-protocol.md`.
- **`app/execute`** - Standalone `Runner` for headless `-p` mode. Drains `ChatEvent` and dispatches to a `Renderer` interface. `PlainRenderer` emits human-readable stdout/stderr; `JSONLRenderer` writes framed JSONL on stdout through `bridge.Envelope`. Selected by `ChatOptions.OutputFormat` (`""` or `"plain"` -> `PlainRenderer`, `"jsonl"` -> `JSONLRenderer`).
- **`cli`** - Thin command definitions built with `urfave/cli`. Parses flags and delegates to `app`.
- **`chat`** - Shared chat types and contracts. Defines `ChatCommand`, `ChatEvent`, `ChatRuntime`, `ChatSessionState`, `ChatSessionConfig`, `ChatSessionPatch`, `ChatModelRef` (with provider-qualified `SelectionID` and `ResolveModelSelection` helpers), `ChatParameters`, `ChatUsage`, `ChatToolCall`, `ChatToolDef`, `CommandRef`, `ExtensionCommand`, `ExtensionReloader`, `SessionSummary`, and all concrete event/command types. Exports types only.
- **`chat/commands`** - Custom markdown command loading from `~/.config/tau/commands/` and `.tau/commands/`.
- **`eventbus`** - In-process event bus adapted from Tailscale's `util/eventbus` (BSD-3-Clause). Routes by Go type (`Publisher[ChatEvent]` -> `Subscriber[ChatEvent]`) instead of string topics. A single pump goroutine serializes all publications in total order. Named `Client` handles own their publishers and subscribers; `Client.Close()` cascades cleanup.
- **`agent`** - Coordinator runtime: agentic turn loop, tool execution, plugin lifecycle dispatch, and session persistence. Receives `ChatCommand` on its command channel and publishes `ChatEvent` on the event bus. Defines `Streamer` and `TokenSource`.
- **`tui2`** - Default Bubbletea v2 interactive terminal UI (`--legacy-tui` falls back to `internal/tui`). Subscribes to `ChatEvent` on the event bus and implements its own rendering, input handling, overlays, and command dispatch.
- **`tui`** - Legacy taui-based inline terminal UI (`inline_*` files) backed by `pkg/taui`. Includes `internal/tui/notify/`, a shared queue-based notification leaf package usable by both frontends.
- **`providerui`** - Shared TUI helpers for provider OAuth login (device-code flow formatting, best-effort browser opening and clipboard copy).
- **`config`** - Loads `~/.config/tau/config.yaml` (global) and `.tau.yaml` (project-local). Leaf package with zero internal imports.
- **`skills`** - Skill discovery from `SKILL.md` files, lifecycle management, and activation tracking. Publishes `skills.Event` on the event bus when refreshed.
- **`store`** - SQLite session persistence (`SessionStore` interface, migrations, FTS5 search, JSONL and Markdown export).
- **`indexing`** - Language-neutral workspace codesearch acceleration. Maintains mmap-friendly trigram sidecars under the Tau config directory and lifecycle metadata in a separate SQLite database. Runs upstream codesearch through the hidden `workspace-codesearch` child command so panics, fatal exits, and mmap lifetime stay isolated from the agent process. The built-in `grep` tool remains the authoritative matcher and falls back to ripgrep or pure-Go search when indexing is unavailable.
- **`sessions`** - Session lifecycle management (create, update, close, branch) wrapping the coordinator and store.
- **`providers`** - Provider catalog and writable auth state: `catalog.go` (built-in catalog), `state.go` (`~/.config/tau/auth.yaml`), `oauth.go` (device-code OAuth), `resolve.go` (merges config, state, and env), `effective.go`, and `manage.go` (`Manage` service shared by CLI, both TUIs, and the setup wizard).
- **`plugin`** - gRPC plugin/extension runtime using HashiCorp `go-plugin`.
- **`registry`** - Command registry for built-in, custom markdown, skill, and extension commands. Publishes `CommandsChangedEvent` on the event bus.
- **`bridge`** - JSON wire types (`wire.go`, `agent_wire.go`): the `{ "type", "payload" }` envelope, command/event type registries, and agent-process messages for child agents and `--output-format jsonl`. Run `task specgen` to regenerate `docs/asyncapi/tau.yaml`.

---

## Where to Look (By Task)

### ChatRuntime, Commands, and Events

- `internal/chat/types.go` - All public types:
  - **Commands** (TUI -> Runtime): `ChatCommand`, `StartChatSessionCommand`, `SubmitChatPromptCommand`, `SteerChatPromptCommand`, `UpdateChatSessionCommand`, `CancelChatRequestCommand`, `ResetChatSessionCommand`, `CloseChatSessionCommand`, `ReloadExtensionsCommand`, `RunExtensionCommandCommand`, `RespondInteractivePromptCommand`, `ListSessionsCommand`, `SearchSessionsCommand`, `LoadSessionCommand`, `DeleteSessionCommand`, `ExportSessionCommand`, `SummarizeSessionCommand` (non-destructive `/summarize [N]`), `ConfigCheckCommand` (`/config check`).
  - **Events** (Runtime -> TUI): `ChatEvent`, `ChatSessionSnapshotEvent`, `ChatResponseStartedEvent`, `ChatResponseDeltaEvent`, `ChatReasoningDeltaEvent`, `ChatToolCallDeltaEvent`, `ChatToolOutputEvent`, `ChatToolExecutionStartedEvent`, `ChatToolExecutionCompletedEvent`, `ChatResponseCompletedEvent`, `ChatResponseCancelledEvent`, `ChatRuntimeErrorEvent`, `ChatNotificationEvent`, `ExtensionsReloadedEvent`, `ExtensionCommandsChangedEvent`, `CommandsChangedEvent`, `ExtensionCommandResultEvent`, `InteractivePromptRequestedEvent`, `SessionsListedEvent`, `SearchResultsEvent`, `SessionLoadedEvent`, `SessionDeletedEvent`, `SessionExportedEvent`, `SessionSummarizedEvent` (ephemeral display-only result), `ConfigCheckedEvent`.
  - Every new command or event type must be registered in `internal/bridge/wire.go` (`CommandTypes` / `EventTypes`), followed by `task specgen`.
  - **Non-ChatEvent bus types**: `ScheduleTickEvent`, `PluginLifecycleEvent`.
  - **Tool metadata**: tool-result messages persist authoritative status, error kind, duration, truncation, byte count, and execution timestamps in `ToolResultMetadata`. Analytics must read `ToolResultMetadata` rather than parsing result text.
- `internal/chat/stream.go` - `CompletionResult`, `StreamCallbacks` (`OnDelta`, `OnReasoningDelta`, `OnToolCallDelta`), `CloneChatSessionState`.
- `internal/chat/settings.go` - Dependency-free settings domain contract: `SettingKind`, `SettingScope`, `SettingItem`, `SettingsSnapshot`, and `SettingsController` (`Load`, `SetBool`, `SetEnum`).
- `internal/chat/attachments.go` - `ChatAttachment` (placeholder, media type, raw bytes) on `ChatMessage.Attachments`, `SubmitChatPromptCommand`, and `SteerChatPromptCommand`. Helpers: `ImagePlaceholder`, `FindImagePlaceholder`, `ImagePlaceholderSpans`, `ImagePlaceholderRefs`, `ResolveImageAttachments`, `BeginTurnWithAttachments`, `RollbackLastUserMessage`.

### Agent Coordinator (Turn Loop)

- `internal/agent/coordinator.go` - `Coordinator` implementing `ChatRuntime`:
  - **Config**: `CoordinatorConfig` (`TokenSource`, `Streamer`, `Registry`, `MaxToolIterations`, `ParallelToolCalls`, `ShowReasoning`, `ExtensionReloader`, `SessionStore`, `OnPluginEvent`, `ScheduleInterval`, `SubagentExecutor`, `AppConfig`).
  - **Lifecycle**: `NewCoordinator()`, `Send()`, `Close()`, `loop()`, `runTurn()`.
  - **Command handlers**: `handleStart()`, `handleSubmit()`, `handleSteer()`, `handleUpdate()`, `handleCancel()`, `handleReset()`, `handleClose()`, `handleReloadExtensions()`, `handleRunExtensionCommand()`, `handleListSessions()`, `handleLoadSession()`, `handleDeleteSession()`, `handleExportSession()`, `handleInteractiveResponse()`, `handleSummarizeSession()` (`coordinator_summarize.go`), `handleConfigCheck()` (`coordinator_config.go`).
  - **Cancel semantics** (`handleCancel`): permissive on `request_id` mismatches because client state can briefly diverge from `state.ActiveRequestID`. A non-matching cancel stops the active turn and emits a `ChatNotificationEvent` warning. A cancel with no active request succeeds silently and re-emits a snapshot.
  - **Tool execution**: `executeToolsParallel()`, `mergeToolCallDelta()`, `emitToolCompleted()` (forwards `result.Details` as `ChatToolExecutionCompletedEvent.Details`).
  - **Event emission**: `emit()` (non-blocking) and `emitMustDeliver()` (bounded-blocking for terminal events).
  - **Plugin dispatch**: `dispatchPluginEvent()`, `broadcastTurnLifecycle()`, `applyPluginMessageModifications()`.
- `internal/agent/prompt.go` - System prompt construction: `PromptConfig`, `BuildSystemPrompt()`, `BuildSystemPromptWithParts()`, `DiscoverContextFiles()` (workspace-clamped with per-file and total byte caps), `RenderAgentPrompt()`.
- `internal/agent/templates/agent.md.tpl` - Base Go `text/template` system prompt scaffolding.
- `internal/agent/prompttmpl/` - Shared spec-body template data and function map used by root and child prompts, including the bounded workspace tree.
- `internal/agent/instance/` - Root, fresh-child, and resumed-child instantiation semantics: resolved model selection, depth enforcement, effective-tool attenuation, immutable spec snapshot/hash construction, and collision-safe instance persistence.
- `internal/agent/spec/` - Declarative built-in agent commands (`/plan`, `/research`, etc.) defined as `*.agent.md` files under `internal/agent/spec/templates/`. Dependency-free leaf package consumed by both the coordinator and command registry. Frontmatter separates `user-invocable` (slash command exposure) from `mode-switcher` (Shift-Tab cycle exposure).
- `internal/agent/ui_bridge.go` - `coordinatorUIBridge` implementing `tools.UIBridge` (`Confirm`, `Select`, `Input`, `Notify`).

### Tool Registry and Built-in Tools

- `internal/agent/tools/registry.go` - `Registry`, `Tool`, `Schema`, `Result`, `DiffDetails`, `UIBridge`. Supports built-in and plugin tools (`RegisterPluginTool`, `UnregisterPluginTools`, `SetPluginToolExecutor`). `Result.Details` carries structured data such as `DiffDetails` (`Path`, `OldContent`, `NewContent`) for diff rendering.
- `internal/agent/tools/builtin.go` - `RegisterBuiltins()` registers all built-in tools.
- `internal/agent/tools/codemode.go` - `codemode` tool running model-written JavaScript in `github.com/samcharles93/ai-sdk/codemode` (QuickJS-WASI under wazero). Every nested call stays host-side and routes through `NestedCallPolicy` (`internal/agent/coordinator_codemode.go`: `resolveToolName`, registry lookup, `CodemodeDenyTools`, `toolAllowed`, plugin `before_tool_exec`, `tool.Execute`). `Result.Details` carries `CodemodeDetails`; over-budget output spills to a temp file; `codemode.ErrNoCapacity` maps to `codemode_no_capacity`.
- `internal/agent/tools/read.go`, `read_outline.go`, `read_tracker.go` - File reading, outlines, and read tracking.
- `internal/agent/tools/write.go`, `edit.go` - File writing and editing, serialized through `MutationQueue` (`mutation.go`).
- `internal/agent/tools/shell.go` - Shell command execution (`procgroup_unix.go`, `procgroup_windows.go`, `stderr_redact.go`).
- `internal/agent/tools/find.go`, `grep.go` - File discovery and content search.
- `internal/agent/tools/docs.go` - Embedded Tau documentation search and read tool.
- `internal/agent/tools/skill.go` - `skill` tool for activating a skill by name from the catalog.
- `internal/agent/tools/agent.go`, `spawn_admission.go` - Child agent process spawning and admission control.
- `internal/agent/tools/subagent.go` - `subagent` delegation tool backed by `CoordinatorConfig.SubagentExecutor` (`internal/app/subagent.go`), running a nested agent with read-only and shell tools. Disabled when the executor is nil.
- `internal/agent/tools/fsutil.go`, `pathutil.go`, `path_grants.go`, `truncate.go`, `bridge.go` - Filesystem, path-grant, truncation, and UIBridge helpers.
- `internal/indexing/codesearch.go` and `internal/cli/codesearch.go` - Trigram search indexing and isolated child helper commands.

### Interactive TUI

#### Default Bubbletea v2 TUI (`internal/tui2/`)

- `internal/tui2/run.go` - `Run()` entry point. Creates the `"tui2"` bus client, subscribes to `ChatEvent`, wires metrics tracking (`UsageTracker` and `FileSubscriber`), invokes `OnReady` for deferred plugin loading, and runs `tea.NewProgram`.
- `internal/tui2/model.go` - Root `model`, constructor, Bubbletea `Init`/`Update`/`View`, and layout coordination (`layout.go`).
- `internal/tui2/events.go` - `ChatEvent` reduction, snapshot replay, response finalization, markdown rendering, and notifications.
- `internal/tui2/input.go`, `textfield.go`, `attachments.go` - Input editing, history, modes, submission, queueing, and image paste handling (`[Image #N]` placeholders and vision-capability gate).
- `internal/tui2/keybindings.go` - Key dispatch, steering, bash mode, cancellation, and quit handling.
- `internal/tui2/msgs.go` - Bubbletea messages and commands bridging runtime events and commands.
- `internal/tui2/tools.go`, `codemode.go`, `childtranscript.go` - Tool state, live and committed tool groups, codemode details, and child-agent transcripts.
- `internal/tui2/reasoning.go` - Live and committed reasoning rendering, collapse state, and scrollback splicing.
- `internal/tui2/selection.go` - Mouse routing, text selection, copying, and viewport hit-testing.
- `internal/tui2/overlays.go`, `overlay.go`, `palette.go`, `picker.go`, `mode_menu.go`, `prompt.go`, `sessiontree.go`, `help.go` - Context menus, plugin panels, pickers, session tree, interactive prompts, and help overlays.
- `internal/tui2/diff.go` - Unified diff viewer overlay (`go-difflib`, glamour markdown, lipgloss compositor) opened from edit/write `DiffDetails`.
- `internal/tui2/commands.go`, `completions.go`, `fuzzy.go` - Slash command table, tab-completion engine, and fuzzy matching.
- `internal/tui2/statusbar.go`, `render.go`, `styles.go`, `highlight.go`, `wrap.go`, `views.go`, `animation.go` - Status bar, shared rendering, lipgloss styles, syntax highlighting, wrapping, and plugin widget views.
- **Flag gating**: `--legacy-tui` in `internal/cli/root.go` inverts to `ChatOptions.NewTUI` (true by default) -> `TUIConfig.NewTUI` -> `internal/tui/run.go` routes to `tui2.Run()` unless false.
- **Dependency direction**: `internal/tui/run.go` imports `internal/tui2`, while `internal/tui2` never imports `internal/tui` (arguments are passed individually rather than via `TUIConfig`).

#### Legacy taui TUI (`internal/tui/`)

- `internal/tui/run.go` - `Run()` entry point; delegates to `tui2.Run()` by default or `RunInline()` (`run_taui.go`) under `--legacy-tui`.
- `internal/tui/api.go` - `TUIConfig`, `ModelRefresher`.
- `internal/tui/inline_chat.go`, `inline_events.go`, `inline_commands.go`, `inline_completions.go`, `inline_views.go`, `inline_providers.go`, `statusbar.go` - Legacy `pkg/taui` inline renderer, slash command table, completions, and modal `taui.Prompt` queue.
- `internal/tui/notify/notify.go` - Shared FIFO notification queue with expiry.

### Command Registry, Custom Commands, and Skills

- `internal/registry/registry.go`, `sources.go` - `Registry` (`New`, `Discover`, `Commands`, `Register`, `Unregister`, `Publish`) and built-in command definitions. Publishes `chat.CommandsChangedEvent`.
- `internal/chat/commands/commands.go` - Markdown custom command loader (`user:` from `~/.config/tau/commands/`, `project:` from `.tau/commands/`).
- `internal/skills/skills.go`, `manager.go`, `tracker.go` - Skill discovery (`Discover`, `UserSources`, `ProjectSources`, `DefaultSources`), frontmatter parsing, filtering (`FilterDisabled`, `FilterUserInvocable`), prompt rendering (`ToPromptIndex`, `ToPromptXML`), runtime lifecycle manager, and activation tracker.

### Configuration

- `internal/config/config.go` - `Config`, `ProviderConfig`, `AuthConfig`, `ModelConfig`, `UIConfig`, `AutoCompactConfig`:
  - **Loading**: `LoadConfig()`, `LoadConfigFrom()`, `LoadConfigAllowEmpty()`, `LoadConfigUnvalidated()` (for `tau config check`), `mergeConfigs()`. Supports both kebab-case and camelCase YAML keys.
  - **Validation**: `Validate()` fails fast on the first error; `ValidateAll()` collects all errors; `CheckAll()` returns `[]ConfigIssue` (errors and warnings, with provider reference checks as warnings because providers can be auto-detected from environment variables).
  - **Paths**: `Dir()`, `GlobalPath()`, `LocalPath()`, `SessionsDir()`, `SessionsDBPath()`, `ModelsCatalogPath()`.
  - **Compaction**: `clampToolResultsForCompaction` (`internal/agent/compact.go`) caps each tool result at `compactionToolResultChars` (2000) before summarization. `autoCompactThreshold` evaluates proportional (`threshold_ratio`) and absolute (`contextWindow - reserve`) triggers, taking whichever fires first and reporting the winner on `session.auto_compacted`. Reserves at or above the context window are ignored with a warning.
- `internal/config/codemode.go` - `CodemodeConfig` (`WithDefaults()`, `CodemodeEnabledFromEnv()`, `CodemodeMaxWorkersFromEnv()`, `codemodeWarnings()`).
- `internal/config/settings.go` - Comment-preserving `yaml.Node` single-setting persistence (`UpdateSettingBool`, `UpdateSettingEnum`, `LoadSettingsState`) with allowlist validation, round-trip `Validate`, and atomic writes.
- Files: `~/.config/tau/config.yaml` (global) and `.tau.yaml` (project-local).

### Event Bus

- `internal/eventbus/bus.go` - `Bus` (`New`, `Client`, `Close`), single pump goroutine, type-based routing via `reflect.Type`.
- `internal/eventbus/publish.go` - `Publisher[T]` (`Publish`, `ShouldPublish`, `Close`), thin generic wrapper over non-generic `publisherCore`.
- `internal/eventbus/subscribe.go` - `Subscriber[T]`, `SubscriberFunc[T]` (`Events`, `Done`, `Close`), slow-subscriber warning after 5 seconds.
- `internal/eventbus/queue.go` - Generic bounded ring buffer (16 events) used by the bus pump and per-client dispatch pumps.

#### Event Bus Usage Table

| Client                | Publisher Type              | Subscriber Type                             | Where Created          | Where Subscribed                           |
| --------------------- | --------------------------- | ------------------------------------------- | ---------------------- | ------------------------------------------ |
| `"coordinator"`       | `ChatEvent`                 | -                                           | `agent.NewCoordinator` | -                                          |
| `"coordinator"`       | `chat.PluginLifecycleEvent` | -                                           | `agent.NewCoordinator` | -                                          |
| `"tui2"`              | -                           | `ChatEvent`                                 | `tui2.Run`             | `model.Init` -> `readNextEvent`            |
| `"tui2-metrics"`      | -                           | `MetricEvent`                               | `tui2.Run`             | `metrics.NewUsageTracker`                  |
| `"tui2-metrics-file"` | -                           | `MetricEvent`                               | `tui2.Run`             | `metrics.NewFileSubscriber`                |
| `"tui"`               | -                           | `ChatEvent`                                 | `tui.RunInline`        | `inlineChat.eventLoop`                     |
| `"plugin-host"`       | `ChatEvent`                 | -                                           | `app.buildCoordinator` | - (plugin notifications)                   |
| `"plugin-manager"`    | -                           | `PluginLifecycleEvent`, `ScheduleTickEvent` | `app.buildCoordinator` | plugin event dispatch                      |
| `"skills"`            | `skills.Event`              | -                                           | `skills.NewManager`    | -                                          |
| `"registry"`          | `chat.CommandsChangedEvent` | -                                           | `registry.New`         | -                                          |
| `"command-registry"`  | -                           | -                                           | `app.newCoordinator`   | -                                          |

#### Event Bus Rules

- Use the bus for one-to-many typed broadcasts (for example, coordinator -> TUI). Use direct channels or method calls for point-to-point commands (`ChatCommand` -> coordinator).
- Create one named `Client` per subsystem and define shared event types in a shared package (`chat` or `skills`).
- Never register two subscribers for the same type on the same `Client` (panics).
- Never block for extended periods inside a `SubscribeFunc` callback; it stalls that client's dispatch goroutine.

### App Layer, CLI, Sessions, and Plugins

- **App (`internal/app/`)**: `chat.go` (`ChatOptions`, `buildCoordinator`, `buildSessionConfig`, `buildAgentSystemPrompt`, `pickModel`, `buildModelRefresher`, `buildDynamicStreamer`, `aggregateModelRefs`, `toolCapable`, `newRuntimeForProviders`, `resolveProviderClass`), `run.go` (`RunChat`), `settings.go` (`settingsController` implementing `chat.SettingsController` with live `Coordinator.SetAutoCompactEnabled` and dynamic `updates.mode` hooks), `update_check.go` (`StartBackgroundUpdateCheck`, `NewUpdateFunc`, `NewUpdateFuncWithMode`), `stdin.go` (`RunStdIn`), `child.go` (`RunChild`), `execute/` (`Runner`, `PlainRenderer`, `JSONLRenderer`), `streamer.go` (`Streamer`, `buildRequest`, `attachmentParts`), `provider_runtime.go` (`providerRuntime`), `provider.go` (non-TUI provider commands), `live_models.go`, `codex_provider.go`, `codex_models.go`, `platform.go`, `id.go`, `doc.go`.
- **CLI (`internal/cli/`)**: `root.go` (`NewRootCommand`, flags), `commands.go` (`token`, `models`, `refresh`, `sessions`), `config.go` (`tau config check` / `validate`), `provider.go` (`tau provider list/login/logout`), `update.go` + `internal/updater/` (in-house SHA-256 checksum self-update over TLS; never pull in `x/crypto/openpgp`, GO-2026-5932), `plugin_source.go`, `codesearch.go`.
- **Sessions (`internal/store/`, `internal/sessions/`)**: `sqlite_store.go` (`SQLiteStore`), `session.go` (`SessionStore`), `migrate.go` (v10 `messages.attachments`, v11 `messages_fts` FTS5 index with sync triggers), `jsonl_export.go`, `markdown_export.go` (`/session export <id> [jsonl|md] [path]`), `internal/sessions/manager.go`. `Search()` quotes user terms for FTS5 safety and backs `/search <query>` (`SearchSessionsCommand` -> `SearchResultsEvent`).
- **Plugins (`internal/plugin/`, `pkg/plugin/api/`, `plugins/`)**: `internal/plugin/manager.go` (`Load`, `Unload`, `ReloadExtensions`, `ExtensionCommands`, `RunExtensionCommand`, `DispatchEvent`, `ExecutePluginTool`), `exec_unix.go`/`exec_windows.go`, `pkg/plugin/api/plugin.go`, `adapters.go`, `extension.pb.go`, `extension_grpc.pb.go`, and `plugins/tau-plugin-mcp/main.go` (grouped commands `/mcp list`, `/mcp reconnect <server>`, `/mcp reload`, plus Streamable HTTP and stdio transports).
- **Extension command sub-actions**: `chat.ExtensionCommand` carries `ArgsHint` and `Subcommands []ExtensionCommand`. Prefer one grouped command with sub-actions over multiple hyphenated top-level commands so completions surface the group first and its sub-actions second.

---

## Key Interfaces

### ChatRuntime (`internal/chat/types.go`)

```go
type ChatRuntime interface {
    Send(cmd ChatCommand) error
    Close()
}
```

Implemented by `agent.Coordinator`. The TUI sends commands through `ChatRuntime` and subscribes to events on the event bus.

### EventBus (`internal/eventbus/`)

```go
type Bus struct { ... }
func New() *Bus
func (b *Bus) Client(name string) *Client
func (b *Bus) Close()

func Publish[T any](c *Client) *Publisher[T]
type Publisher[T any] struct { ... }
func (p *Publisher[T]) Publish(v T)
func (p *Publisher[T]) ShouldPublish() bool
func (p *Publisher[T]) Close()

func Subscribe[T any](c *Client) *Subscriber[T]
func SubscribeFunc[T any](c *Client, f func(T)) *SubscriberFunc[T]
type Subscriber[T any] struct { ... }
func (s *Subscriber[T]) Events() <-chan T
func (s *Subscriber[T]) Done() <-chan struct{}
func (s *Subscriber[T]) Close()
```

### ChatCommand, ChatEvent, and Non-ChatEvent Bus Types (`internal/chat/types.go`)

```go
type ChatCommand interface{ IsChatCommand() }
type ChatEvent interface{ IsChatEvent() }

// Published on the event bus at a configurable interval for background work.
type ScheduleTickEvent struct { OccurredAt time.Time }

// Published for plugin lifecycle notifications (separate topic from ChatEvent).
type PluginLifecycleEvent struct {
    Event     string
    SessionID string
    Payload   any // *api.EventPayload at rest
}
```

### Streamer and TokenSource (`internal/agent/coordinator.go`)

```go
type Streamer interface {
    StreamChatCompletionFull(
        ctx context.Context,
        session chat.ChatSessionState,
        bearerToken string,
        extraHeaders map[string]string,
        cb chat.StreamCallbacks,
    ) (chat.CompletionResult, error)
}

type TokenSource func(ctx context.Context, provider config.ProviderConfig) (string, error)
```

### UIBridge (`internal/agent/tools/registry.go`)

```go
type UIBridge interface {
    Confirm(ctx context.Context, title, description string) (bool, error)
    Select(ctx context.Context, title string, options []string) (string, error)
    Input(ctx context.Context, title, placeholder string) (string, error)
    Notify(title, level string)
}
```

### SessionStore (`internal/store/session.go`)

```go
type SessionStore interface {
    Save(ctx context.Context, state chat.ChatSessionState, duration time.Duration) error
    Load(ctx context.Context, sessionID string) (chat.ChatSessionState, error)
    List(ctx context.Context, limit int, cursor string) ([]SessionSummary, string, error)
    Summary(ctx context.Context, id string) (SessionSummary, error)
    Search(ctx context.Context, query string, limit, offset int) ([]SearchHit, error)
    Delete(ctx context.Context, sessionID string) error
    ExportMessages(ctx context.Context, sessionID string) (<-chan []byte, <-chan error)
    Close() error
}
```

### ExtensionReloader (`internal/chat/types.go`)

```go
type ExtensionReloader interface {
    ReloadExtensions(ctx context.Context, idle bool) (ExtensionReloadResult, error)
    ExtensionCommands(ctx context.Context) []ExtensionCommand
    RunExtensionCommand(ctx context.Context, name, args string, uiBridge any) (string, error)
}
```

---

## Design Patterns

- **Command/Event Boundary**: The TUI sends `ChatCommand` point-to-point; the coordinator publishes `ChatEvent` on the event bus. Neither side imports the other, only `eventbus` and `chat`.
- **Type-as-Topic**: The event bus routes by `reflect.Type` of the publisher's type parameter, not string constants, so interface types (`Publisher[ChatEvent]`) route to matching interface subscribers.
- **Non-generic Core + Typed Facade**: `publisherCore` and `subscriberCore` are non-generic to avoid per-type stencil overhead; `Publisher[T]` and `Subscriber[T]` are thin typed wrappers.
- **Client Lifecycle**: Each subsystem creates a named `Client`. `Client.Close()` cascades to its publishers and subscribers; `Bus.Close()` closes all clients.
- **Bounded Backpressure**: The bus pump queue is bounded (16 events). Slow subscribers cause backpressure by design and must be fixed rather than buffered around.
- **Elm/Bubbletea Loop (`internal/tui2`)**: `model.Init()` arms the event-bus drain command; `model.Update()` reduces Bubbletea messages and `ChatEvent` values into immutable view state; `model.View()` lays out the viewport and composites active overlays.
- **Single-Source Slash Command Table**: Both `tui2` (`commands.go`) and legacy `tui` (`inline_commands.go`) derive dispatch, help, and tab completions from one command table.
- **Leaf Infrastructure**: `config` and `eventbus` have zero internal imports.
- **Legacy taui Patterns (`internal/tui`)**: Functional options on `taui.TUI` and widgets, inline scrollback rendering via a `taui.Element` widget tree, `eventLoop()` channel watcher calling `engine.RequestRender()`.

---

## TUI Architecture

### Default Bubbletea v2 TUI (`internal/tui2/`)

```tree
internal/tui2/
├── run.go              # Run() entry point - bus clients, metrics, tea.NewProgram
├── model.go            # Root Bubbletea model, Init/Update/View
├── layout.go           # Viewport and panel layout computation
├── events.go           # ChatEvent reduction, snapshots, notifications
├── input.go            # Input editing, history, modes, turn submission
├── textfield.go        # Multi-line text input primitive
├── attachments.go      # Image paste sniffing, [Image #N] placeholders, vision gate
├── keybindings.go      # Key dispatch, steering, bash mode, cancellation
├── msgs.go             # Bubbletea/runtime bridge messages and commands
├── tools.go            # Tool state, live/committed groups, focus, expansion
├── codemode.go         # Codemode script and nested call rendering
├── childtranscript.go  # Child agent transcript view
├── reasoning.go        # Live and committed reasoning rendering and collapse state
├── selection.go        # Mouse routing, text selection, copying, hit-testing
├── overlays.go         # Context menus and plugin panels
├── overlay.go          # Shared overlay compositing helpers
├── palette.go          # Command palette overlay
├── picker.go           # Model/provider/session picker overlay
├── mode_menu.go        # Input mode switcher menu
├── prompt.go           # Interactive confirm/select/input prompt modal
├── sessiontree.go      # Session tree browser overlay
├── diff.go             # Unified diff viewer overlay (go-difflib + glamour)
├── help.go             # Help overlay
├── commands.go         # Slash command table and dispatch
├── completions.go      # Tab-completion engine
├── fuzzy.go            # Fuzzy matching for completions
├── statusbar.go        # Priority-drop status bar with live metrics
├── views.go            # Plugin widget to lipgloss/v2 renderer
├── render.go           # Shared message and completion rendering
├── styles.go           # Shared lipgloss styles
├── highlight.go        # Syntax highlighting
├── wrap.go             # ANSI-aware text wrapping
└── animation.go        # Spinner and animation ticks
```

### Legacy taui TUI (`internal/tui/`)

```tree
internal/tui/
├── run.go                # Run() entry point, delegates to tui2.Run or RunInline
├── run_taui.go           # RunInline - taui bootstrap, event subscription, cleanup
├── api.go                # TUIConfig, ModelRefresher
├── inline_chat.go        # Root taui component, event loop, rendering
├── inline_events.go      # ChatEvent handling
├── inline_commands.go    # Slash command table
├── inline_completions.go # Tab-completion engine
├── inline_views.go       # Plugin Widget union renderer
├── inline_providers.go   # /provider menu (toggle, login, logout)
├── statusbar.go          # Priority-drop status bar
└── notify/
    └── notify.go         # Queue-based notification system (shared)
```

### Lifecycle and Event Flow (`tui2`)

1. `app.RunChat()` creates the coordinator and `TUIConfig`, then calls `tui.Run()`.
2. Unless `--legacy-tui` is set, `tui.Run()` delegates to `tui2.Run()`, which subscribes to `ChatEvent` and starts the Bubbletea program.
3. `model.submitInput()` routes `/` input to the slash-command table, `!` input to bash execution, and all other input to `SubmitChatPromptCommand`.

```flow
User types "/model gpt-5.4" -> Enter
        │
        ▼
tui2 model.submitInput() -> commands.go: model command handler
        │
        ▼
runtime.Send(UpdateChatSessionCommand{SessionID, Patch: {Model: &ref}})
        │
        ▼
Coordinator.handleUpdate() -> session.state.ApplyPatch() -> emit(ChatSessionSnapshotEvent)
        │
        ▼
tui2 events.go: applySnapshot() -> updates model state and context window
        │
        ▼
tui2 model.View() renders updated status bar with new model name
```

---

## Provider and Model System

LLM provider integration runs on `github.com/samcharles93/ai-sdk` (`v0.11.0`, with `github.com/samcharles93/ai-sdk/codemode` `v0.10.0`).

### File Layout

```tree
internal/providers/          # Tau's writable provider layer
├── catalog.go               # Built-in catalog (IDs, base URLs, env vars, auth, OAuth, headers)
├── oauth.go                 # Device-code OAuth login/refresh for GitHub Copilot and OpenAI Codex
├── state.go                 # ~/.config/tau/auth.yaml (enabled/disabled, OAuth, managed API keys)
├── resolve.go               # Merges config + state + env -> ResolvedProvider list
├── effective.go             # Effective() -> usable []ProviderConfig for the runtime
└── manage.go                # Manage service (Toggle, LoginComplete, Logout, StoreAPIKey, Enable, Effective)

internal/providers/snapshot/
├── snapshot.go              # //go:embed models.json; Catalog() -> *runtime.Catalog
├── models.json              # 570 curated, tool-capable models across 14 providers (offline)
└── gen/main.go              # Generator: fetches models.dev, filters by catalog + tool_call=true

internal/app/
├── provider_runtime.go      # providerRuntime: mutex-guarded runtime + provider set; reload()
├── provider.go              # Non-TUI provider use cases (list, login, logout)
├── live_models.go           # liveModelRefs() - queries /models for dynamic providers (Ollama)
├── codex_models.go          # codexModelRefs() - queries ChatGPT backend for Codex model slugs
├── codex_provider.go        # openai-codex runtime class (Responses-style SSE)
└── chat.go                  # aggregateModelRefs(), toolCapable(), newRuntimeForProviders()
```

### Model Discovery and Caching

At startup (`RunChat`):

1. `providers.Effective()` resolves usable `[]ProviderConfig` from config, `auth.yaml`, and environment variables.
2. `newRuntimeForProviders(provs)` builds `runtime.Runtime` and loads the catalog via `loadModelCatalog` (`internal/app/chat.go`), merging `~/.config/tau/models-catalog.json` (written by `tau refresh` / `/refresh` and re-keyed through `CatalogEntry.SnapshotID()`, for example `google` -> `gemini`) over the embedded `snapshot.Catalog()`. Missing or corrupt cache files fall back to the embedded snapshot. `~/.config/tau/models.json` is no longer used.
3. `aggregateModelRefs(ctx, rt, insecure, provs)` queries:
   - `codexModelRefs()` for `openai-codex` (never hard-code Codex slugs),
   - `liveModelRefs()` for providers with `LiveModels: true` (such as `ollama`),
   - `rt.Models(providerName)` filtered by `toolCapable()` for snapshot-backed providers.
   Each `ChatModelRef` carries `Provider: providerID` for routing.
4. `pickModel()` accepts an empty ID so interactive sessions can start unselected.

### Dynamic Streamer and Provider Classes

`buildDynamicStreamer` (`internal/app/streamer.go`) resolves the provider per turn from `session.Provider.Name + "/" + session.Model.ID`, so `/model` and provider changes take effect on the next turn without restarting the coordinator. `providerRuntime.reload(ctx)` rebuilds the runtime after `/provider` mutations.

| Provider                           | ai-sdk Class        | Notes                                                                                                    |
| ---------------------------------- | ------------------- | -------------------------------------------------------------------------------------------------------- |
| openai, deepseek, mistral, groq, … | `openai-compatible` | Default; OpenAI Chat Completions API                                                                     |
| anthropic                          | `anthropic`         | Native Messages API; `x-api-key` header; base URL must be host-only (no `/v1`)                           |
| gemini                             | `openai-compatible` | Google OpenAI-compatible endpoint                                                                        |
| ollama (local)                     | `openai-compatible` | Live `/models` discovery; no API key required                                                            |
| github-copilot                     | `openai-compatible` | OAuth device-code login; token exchange provides token, base URL, and model IDs; requires Copilot headers |
| openai-codex                       | `openai-codex`      | OAuth device-code login; live Codex model discovery; ChatGPT backend Responses-style SSE                 |

`resolveProviderClass()` in `internal/app/chat.go` maps `provider.Type` to an ai-sdk class and defaults to `"openai-compatible"`.

### URL Normalisation Rule (`ai-sdk`)

`github.com/samcharles93/ai-sdk/provider/openai` applies:

- Base URL with a path (for example `https://api.deepseek.com/v1`) -> used as-is.
- Host-only base URL (for example `https://api.anthropic.com`) -> `/v1` appended automatically.
- Endpoint paths omit `/v1` (for example `/chat/completions`, not `/v1/chat/completions`). Appending `/v1` to an already-pathed URL doubles to `/v1/v1/...` and returns 404.

### Adding a Provider and Regenerating `models.json`

1. Add a `CatalogEntry` to `catalog` in `internal/providers/catalog.go` (`Class`, `CatalogID`, `LiveModels` as needed).
2. For OAuth providers, add an `OAuthHandler` in `internal/providers/oauth.go`; keep credentials in `~/.config/tau/auth.yaml`, never `config.yaml`.
3. Update `internal/providers/providers_test.go`.
4. Regenerate the embedded snapshot for snapshot-backed providers:

```bash
go generate ./internal/providers/snapshot/...
# or directly (pass -input /path/to/models.json to use a local models.dev dump):
go run ./internal/providers/snapshot/gen -o internal/providers/snapshot/models.json
```
