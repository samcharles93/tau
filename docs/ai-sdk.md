# Tau AI SDK Integration

Tau delegates LLM provider protocol handling to `github.com/samcharles93/ai-sdk`, a Go library modelled on the Vercel AI
SDK. This document describes the current integration: how providers are resolved, how models are discovered, and how the
streamer works.

## Architecture

```
internal/providers/          ← tau's provider catalogue and auth state
    catalog.go               ← well-known providers: IDs, base URLs, auth kind
    state.go                 ← ~/.config/tau/auth.yaml (enabled/disabled/OAuth)
    resolve.go               ← merges config + state + env → usable provider set
    effective.go             ← Effective() entry point

internal/providers/snapshot/
    snapshot.go              ← //go:embed models.json; Catalog() → runtime.Catalog
    models.json              ← offline curated catalogue (14 providers, ~570 models)
    gen/main.go              ← regenerate from models.dev (go generate)

internal/app/
    chat.go                  ← newRuntimeForProviders(), aggregateModelRefs()
    provider_runtime.go      ← live-reloadable runtime wrapper (providerRuntime)
    streamer.go              ← Streamer / NewDynamicStreamer - agent.Streamer impl
    live_models.go           ← liveModelRefs() for dynamic providers (Ollama)

github.com/samcharles93/ai-sdk (external)
    pkg/runtime              ← Runtime, Catalog, ProviderConfig, ModelInfo
    pkg/chat                 ← Provider, Request, Response interfaces
    pkg/provider/openai      ← OpenAI-compatible HTTP client (default)
    pkg/provider/anthropic   ← Native Anthropic Messages API client
```

The coordinator, event bus, tool registry, and session store are all tau-internal - ai-sdk only handles the raw provider
streaming protocol.

## Provider Catalogue

`internal/providers/catalog.go` contains the built-in list of well-known providers. Each `CatalogEntry` carries:

| Field          | Purpose                                                                   |
| -------------- | ------------------------------------------------------------------------- |
| `ID`           | tau's canonical name (for example `"deepseek"`)                           |
| `DisplayName`  | Human-readable label shown in `/provider` menus                           |
| `BaseURL`      | Default API endpoint                                                      |
| `EnvVars`      | Environment variables to probe for the API key (first set wins)           |
| `Auth`         | `AuthAPIKey`, `AuthOAuth`, or `AuthNone`                                  |
| `OAuthHandler` | Provider-specific managed login/refresh handler                           |
| `Headers`      | Static request headers merged into provider calls                         |
| `Class`        | ai-sdk runtime class; empty → `"openai-compatible"`                       |
| `CatalogID`    | models.dev key when it differs from tau's `ID` (for example Gemini → `"google"`) |
| `LiveModels`   | When `true`, model list is fetched from `/v1/models` at runtime           |

### Built-in providers

| tau ID           | Display name       | Auth                           | Notes                                                                                 |
| ---------------- | ------------------ | ------------------------------ | ------------------------------------------------------------------------------------- |
| `openai`         | OpenAI             | API key (`OPENAI_API_KEY`)     |                                                                                       |
| `anthropic`      | Anthropic (Claude) | API key (`ANTHROPIC_API_KEY`)  | Native Messages API, class `"anthropic"`                                              |
| `deepseek`       | DeepSeek           | API key (`DEEPSEEK_API_KEY`)   |                                                                                       |
| `openrouter`     | OpenRouter         | API key (`OPENROUTER_API_KEY`) |                                                                                       |
| `gemini`         | Google Gemini      | API key (`GEMINI_API_KEY`)     | models.dev key `"google"`                                                             |
| `groq`           | Groq               | API key (`GROQ_API_KEY`)       |                                                                                       |
| `mistral`        | Mistral            | API key (`MISTRAL_API_KEY`)    |                                                                                       |
| `together`       | Together AI        | API key (`TOGETHER_API_KEY`)   |                                                                                       |
| `xai`            | xAI (Grok)         | API key (`XAI_API_KEY`)        |                                                                                       |
| `cerebras`       | Cerebras           | API key (`CEREBRAS_API_KEY`)   |                                                                                       |
| `minimax`        | MiniMax            | API key (`MINIMAX_API_KEY`)    |                                                                                       |
| `ollama`         | Ollama (local)     | None                           | Live model discovery from localhost:11434                                             |
| `ollama-cloud`   | Ollama (cloud)     | API key (`OLLAMA_API_KEY`)     |                                                                                       |
| `github-copilot` | GitHub Copilot     | OAuth                          | Device-code login; Copilot token exchange supplies token/base URL/account model IDs   |
| `openai-codex`   | OpenAI Codex       | OAuth                          | Device-code login; ChatGPT backend Responses transport and live Codex model discovery |

Providers are activated either by the user's hand-written `config.yaml`, by the managed `auth.yaml` (via `/provider`),
or by auto-detecting a set API key in the environment.

## Model Catalogue (Embedded Snapshot and Local Overlay)

Interactive mode (`RunChat`) and the TUI's `/model` picker load models through `loadModelCatalog()` in
`internal/app/chat.go`. It starts from the **embedded offline snapshot** (`internal/providers/snapshot/models.json`) and
merges `~/.config/tau/models-catalog.json` over it when that file exists and parses cleanly:

- No network request is needed at startup.
- Only models with `tool_call: true` are included (tau requires tool calling).
- The embedded snapshot is curated to tau's built-in provider set, and persisted `models.dev` provider IDs are re-keyed
  onto tau provider IDs during merge (for example, `google` maps to `gemini`).
- A missing or unreadable `~/.config/tau/models-catalog.json` falls back to the embedded snapshot without error.

The snapshot is generated by:

```bash
go generate ./internal/providers/snapshot/...
# or directly:
go run ./internal/providers/snapshot/gen -o internal/providers/snapshot/models.json
```

The generator fetches `models.dev`, filters to tau providers and tool-capable models, then writes deterministic JSON.
Commit the updated `models.json` after running the generator.

**`tau refresh` and the TUI `/refresh` command** fetch the latest `models.dev` catalog and write it to
`~/.config/tau/models-catalog.json`, so interactive mode uses the refreshed model metadata and pricing over the embedded
snapshot. **`tau models`** also queries the network catalog to inspect what a provider offers.

## Model Discovery Flow (Interactive Mode)

1. `providers.Effective()` → merged `[]ProviderConfig` from config + auth state + env.
2. `newRuntimeForProviders(provs)` → builds `runtime.Runtime` loaded via `loadModelCatalog()` (embedded
   `snapshot.Catalog()` overlaid with `~/.config/tau/models-catalog.json` when present).
3. `aggregateModelRefs(ctx, rt, insecure, provs)` iterates providers:
   - `openai-codex` → `codexModelRefs()` → ChatGPT backend Codex models endpoint
   - `LiveModels: true` (Ollama local) → `liveModelRefs()` → GET `/v1/models`
   - others → `rt.Models(providerID)` from snapshot, filtered by `toolCapable()`
   - every `ChatModelRef` carries `Provider: providerID` so the UI can route correctly.
4. `pickModel(...)` selects the model from `--model` flag or `default_model` config; returns a zero ref (empty ID) if
   neither is set - the session starts unselected and the user chooses with `/model`.

## Dynamic Streamer

A single `Streamer` serves all providers for the lifetime of a session. It resolves the provider **per turn** using a
`providerResolver` closure:

```go
// On each turn, reads the session's current provider + model
ref := session.Provider.Name + "/" + session.Model.ID
provider, modelID, err := providerRuntime.runtime().ChatProvider(ctx, ref)
```

This means switching model or provider (via `/model` or `/provider`) takes effect on the next turn without rebuilding
the coordinator.

`providerRuntime.reload(ctx)` is called after `/provider` to rebuild the underlying runtime with the updated provider
set, so newly enabled providers are immediately available.

## URL Normalisation Rule

ai-sdk's openai client applies the following rule to base URLs:

- URL with a path (for example `https://api.deepseek.com/v1`) → used as-is.
- Host-only URL (for example `https://api.anthropic.com`) → `/v1` is appended.
- Endpoint path is `/chat/completions` (no `/v1` prefix). Final URL: `baseURL + "/chat/completions"`.

**Common mistake:** a `base_url` that already contains `/v1` must be left as-is. Adding `/v1` again creates double-path
URLs like `/v1/v1/chat/completions` and causes 404 errors.

All built-in catalog entries already use the correct form. Only hand-written provider configs in `config.yaml` can hit
this issue.

## Provider Classes

| Class                                  | Used for                                     | Protocol                                                                  |
| -------------------------------------- | -------------------------------------------- | ------------------------------------------------------------------------- |
| `openai-compatible` (default)          | Standard OpenAI-compatible providers         | OpenAI Chat Completions API over HTTPS                                    |
| `anthropic`                            | Anthropic (`anthropic`), Kimi (`kimi-for-coding`) | Native Messages API; `x-api-key` header; host-only base URL          |
| `deepseek`                             | DeepSeek (`deepseek`)                        | Native DeepSeek class; `runtimeProviderBaseURL()` strips a trailing `/v1` |
| `openai-codex`                         | OpenAI Codex (`openai-codex`)                | Custom `codexClass` registered by tau; ChatGPT backend Responses API      |
| Other `runtime.GetClass()` types       | Providers declaring a registered `type`      | Any built-in `ai-sdk` runtime class (for example `gemini`)                |

`newRuntimeForProviders()` registers `ai-sdk`'s built-in classes (`runtime.RegisterBuiltinClasses()`) along with tau's
custom `codexClass` (`openai-codex`). `resolveProviderClass()` in `internal/app/chat.go` checks `provider.Type` against
`runtime.GetClass()` first, preserves compatibility for older `name: deepseek` configs by resolving them to
`"deepseek"`, and falls back to `"openai-compatible"` for empty, unrecognized, or deployment-kind types (`hosted`,
`local`). Built-in catalog entries set their non-default class automatically; hand-written `config.yaml` providers using
a non-default protocol must set `type` explicitly (for example `type: anthropic`).

## Recommended Minimal Configuration

The provider catalogue and embedded model snapshot supply defaults for every well-known provider. A minimal config only
needs auth:

```yaml
# ~/.config/tau/config.yaml

providers:
  - name: deepseek
    base_url: https://api.deepseek.com/v1
    auth:
      type: api_key
      api_key_env: DEEPSEEK_API_KEY

default_provider: deepseek
default_model: deepseek-chat
```

Alternatively, set `DEEPSEEK_API_KEY` in your environment and run `tau` without any config - the auto-detection path
will pick it up.

Model metadata (context window, pricing, reasoning capabilities) comes from the embedded snapshot; you do not need to
repeat it in `config.yaml` unless you are overriding a specific value.

## Enabling Providers Without config.yaml

Tau auto-detects API keys from the environment. Exporting any of the env vars listed in the provider catalogue above is
enough to enable that provider. The TUI's `/provider` command toggles a provider on and persists the key to
`~/.config/tau/auth.yaml`.

## Adding a New Provider

1. Add a `CatalogEntry` to the `catalog` slice in `internal/providers/catalog.go`.
2. Set `Class` if the provider is not OpenAI-compatible.
3. Set `CatalogID` if models.dev uses a different key than tau's `ID`.
4. Set `LiveModels: true` if the model list is dynamic (local servers).
5. Run `go generate ./internal/providers/snapshot/...` to update `models.json`.
6. Update tests in `internal/providers/providers_test.go`.

## Reasoning / Effort

Models that support adjustable reasoning effort advertise `reasoning_options` in the models.dev catalog. The snapshot
generator carries these through to `ModelInfo.ReasoningOptions`. At runtime:

- `modelInfoToModelConfig()` extracts effort levels into `ModelConfig.ReasoningEfforts`.
- The TUI's `/effort` command offers only the levels the model advertises.
- When `session.Parameters.ReasoningEffort` is non-empty and not `"auto"`, `Streamer.buildRequest()` in
  `internal/app/streamer.go` passes `"reasoning_effort": session.Parameters.ReasoningEffort` directly in
  `req.ProviderOptions[provider.Name()]`.
