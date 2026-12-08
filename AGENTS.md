# TAU Project Guidelines

## Repository Profile

This repository uses the **team-maintainer** profile. Agents commit finished work in conventional-commit form and push (`git push`) without asking first. Never force-push; if a push is rejected, stop and report it.

Tau is a TUI-only terminal agent. The Web UI was removed on 2026-11-07; do not reintroduce browser or HTTP frontends.

## Git Commits IMPORTANT

Use `git commit -m ""` for all commits so Git signing runs correctly. ONLY EVER COMMIT USING THIS APPROACH.

All commit messages MUST use conventional commit format (`<type>: <description>` or `<type>(<scope>): <description>`) for automated `release-please` releases:

| Prefix | Bump | Use When |
| --- | --- | --- |
| `feat:` | minor | Adding new functionality |
| `fix:` | patch | Fixing a bug |
| `perf:` | patch | Performance improvements |
| `refactor:` | patch | Code changes with no feature or bug fix |
| `docs:` | patch | Documentation only |
| `test:` | patch | Adding or updating tests |
| `chore:` | patch | Maintenance, dependencies, tooling |
| `ci:` / `build:` / `revert:` | patch | CI/CD, build system, or reverting commits |

For breaking changes (major bump), add `!` after the type (`feat!: remove deprecated API`) or add `BREAKING CHANGE:` in the commit body.

```shell
git commit -m "feat: add custom slash command support"
git commit -m "fix(agent): correct tool loop iteration count"
```

## GitHub Issues

File issues with `gh issue create --template <file>` using `.github/ISSUE_TEMPLATE/`:

| Template | File | Use For |
| --- | --- | --- |
| Bug Report | `bug-report.yml` | Bug, crash, or unexpected behaviour |
| Feature Request | `feature-request.yml` | New feature, enhancement, or capability |
| Plugin / Extension / Skill | `extension.yml` | gRPC plugins, custom slash commands, or `SKILL.md` templates |
| Maintenance / Chore | `chore.yml` | Refactoring, CI/CD, dependency updates, internal tooling |

Fall back to a blank issue (`gh issue create`) only when no template fits.

### Tracking Work

Track all work in GitHub Issues on `samcharles93/tau` using `gh` (`gh issue list`, `gh issue create`, `gh issue close`). Do not add a second tracker or markdown TODO list.

- **Labels**: Type (`bug`, `enhancement`, `task`, `chore`, `epic`, `docs`, `spike`), Priority (`P0` drop everything to `P3` minor), Area (free-form, such as `tui2`, `agent`, `plugins`, `providers`).
- **Epics and blockers**: Label epics `epic` and attach children as GitHub sub-issues (`addSubIssue` GraphQL mutation). Link blockers with `blocked by` rather than prose notes.
- **Closing**: Always pass `--reason completed` for shipped work or `--reason "not planned"` for obsolete or superseded work.

## Code Style & Linting

Run all three checks before committing Go changes:

```bash
gofumpt -w .         # Formatting
go fix ./...         # Go language/library modernization
golangci-lint run    # Static analysis
```

## Strict Requirements

- Never hard-code values, paths, or configuration in code; use environment variables or config files.
- Keep sensitive data (API keys, tokens, passwords) out of the repository and logs, and ignore local secrets in `.gitignore`.
- Never hard-code colour values (hex literals like `"#DA1710"`) or local colour variables; import shared styles from `internal/theme` (or create it if missing).

## Architecture

Tau is a provider-agnostic coding agent with a Bubbletea v2 interactive TUI (`internal/tui2/`, default; `--legacy-tui` falls back to `internal/tui/`), an agentic tool-calling loop, gRPC plugins, skill discovery, and SQLite session persistence.

```flow
cmd/tau/main.go -> internal/cli/ -> internal/app/ (wires subsystems as eventbus Clients)
  ├─► eventbus.Bus (type-routed, single-pump total ordering)
  │     ├─► Client("coordinator")  internal/agent/coordinator.go
  │     ├─► Client("tui2")         internal/tui2/ (default) / internal/tui/ (legacy)
  │     ├─► Client("skills")       internal/skills/
  │     └─► Client("registry")     internal/registry/
  ├─► internal/agent/tools/ + github.com/samcharles93/ai-sdk/codemode (QuickJS-WASI)
  ├─► internal/plugin/ (go-plugin gRPC) + internal/chat/ (types, commands, events)
  └─► internal/app/streamer.go + internal/providers/ (ai-sdk runtime + auth state)
```

### Dependency Rules

1. **CLI -> App -> Domain/Infra** - never the reverse.
2. **Domain** (`chat`, `skills`, `agent`) may import infrastructure (`config`, `eventbus`) but never `cli`, `app`, or `tui`/`tui2`.
3. **TUI** (`tui`, `tui2`) imports `chat`, `eventbus`, and TUI-local packages only - never `app`, `cli`, or `config` directly.
4. **Leaf infrastructure** (`config`, `eventbus`) has zero internal imports.
5. **`app`** is the only layer that imports both domain and infrastructure to wire them together.
6. **`pkg/taui`** has zero Tau-internal imports.

### Communication Pattern

- TUI sends `chat.ChatCommand` point-to-point to `Coordinator` via `ChatRuntime.Send()`.
- `Coordinator` publishes `chat.ChatEvent` on `eventbus.Bus`; TUI subscribes via `eventbus.Subscriber[ChatEvent]`.
- `skills.Manager` publishes `skills.Event`; `registry.Registry` publishes `chat.CommandsChangedEvent`.
- Subsystems communicate through the typed bus without importing each other.

## Core Principles

- **Extensible** - Build primitives (session tree, event dispatch, tool registry, plugin API), not one-off products. Before hard-coding a feature, ask whether it belongs in a plugin.
- **Playful** - Keep interactions responsive and error messages clear and actionable.
- **Constant** - Keep sessions deterministic within their context, tool loops predictable, and prompts versioned as templates.

## Anti-Duplication & Architectural Integrity

1. **Investigate before implementing**: Search the codebase before adding a new package, type, or event; reuse and adapt existing primitives.
2. **Wire immediately (no dead code)**: Connect new managers or packages into `internal/app` and the coordinator lifecycle in the same change.
3. **Single source of truth**: Consolidate overlapping streams, parsers, or registries into one path.
4. **Respect the command/event boundary**: Route user/TUI input through `chat.ChatCommand` and runtime output through `chat.ChatEvent` on the event bus.
5. **Keep docs current in `docs/`**: Keep `AGENTS.md` concise (workflow rules, top-level architecture, and boundaries only). Put package/file inventories, interface listings, provider tables, and subsystem details in `docs/codebase-reference.md` or the relevant `docs/*.md` guide whenever you add or change a documented contract.

## Building & Testing

```bash
go test ./...                  # All tests
go test -race ./...            # Race detector
go build -o tau ./cmd/tau      # Build binary
```

## Reference Documentation

Read these on demand (or query them with the `docs` tool) instead of duplicating them here:

- [docs/codebase-reference.md](docs/codebase-reference.md) - Package layout, file map, key interfaces, design patterns, TUI and provider internals
- [docs/security-external-triggers.md](docs/security-external-triggers.md) - Trust-boundary rules for webhooks, cron, and external plugin triggers
- [docs/architecture.md](docs/architecture.md) - High-level architecture and subsystem index
- [docs/agent.md](docs/agent.md), [docs/tools.md](docs/tools.md), [docs/codemode.md](docs/codemode.md) - Agent loop, built-in tools, codemode
- [docs/chat-types.md](docs/chat-types.md), [docs/eventbus.md](docs/eventbus.md), [docs/specs/agents/03-wire-protocol.md](docs/specs/agents/03-wire-protocol.md) - Chat types, event bus, wire protocol
- [docs/providers.md](docs/providers.md), [docs/ai-sdk.md](docs/ai-sdk.md), [docs/configuration.md](docs/configuration.md), [docs/sessions.md](docs/sessions.md) - Providers, AI SDK integration, configuration, sessions
- [docs/plugins.md](docs/plugins.md), [docs/skills.md](docs/skills.md), [docs/commands.md](docs/commands.md), [docs/tui.md](docs/tui.md) - Plugins, skills, commands, TUI
