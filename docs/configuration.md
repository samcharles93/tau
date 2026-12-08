# Configuration

Tau loads configuration from two YAML files, merged in order (later wins):

1. **Global**: `~/.config/tau/config.yaml`
2. **Project-local**: `.tau.yaml` (in the current working directory)

## Config Structure

```go
type Config struct {
    DefaultProvider string                    `yaml:"default_provider"`
    DefaultModel    string                    `yaml:"default_model"`
    Providers       []ProviderConfig          `yaml:"providers"`
    UI              UIConfig                  `yaml:"ui"`
    Debug           bool                      `yaml:"debug"`
    Plugins         map[string]map[string]any `yaml:"plugins"`
}
```

## ProviderConfig

```go
type ProviderConfig struct {
    Name    string            `yaml:"name"`
    Type    string            `yaml:"type,omitempty"`
    BaseURL string            `yaml:"base_url"`
    Auth    AuthConfig        `yaml:"auth"`
    Headers map[string]string `yaml:"headers,omitempty"`
}

type AuthConfig struct {
    Type      string `yaml:"type"`        // "api_key", "none", "oauth_pkce"
    APIKeyEnv string `yaml:"api_key_env"` // env var for API key
    APIKey    string `yaml:"api_key"`     // literal key; prefer api_key_env
}
```

### Auth Types

| Type         | Description                                              |
| ------------ | -------------------------------------------------------- |
| `api_key`    | Static API key from environment variable (`api_key_env`) |
| `none`       | No credential required                                   |
| `oauth_pkce` | Browser OAuth PKCE for hand-written config providers     |

Tau-managed catalog OAuth logins, currently `github-copilot` and `openai-codex`, are handled with
`/provider login <name>` and persisted in `~/.config/tau/auth.yaml`, not in `config.yaml`.

## UIConfig

```go
type UIConfig struct {
    Reasoning     string `yaml:"reasoning"`      // peek | full | off, default: peek
    ShowReasoning bool   `yaml:"show_reasoning"` // legacy; false means off when reasoning is unset
}
```

Controls terminal UI presentation:

- `reasoning: peek` (default) - while a turn runs, show the last few lines of the model's reasoning so you can see
  where it's heading and steer or stop it. Finished reasoning folds to one line in scrollback; Ctrl+R expands it.
- `reasoning: full` - show the whole reasoning trace inline as it streams.
- `reasoning: off` - hide reasoning entirely.

`/reasoning [peek|full|off]` changes the mode for the current session; with no argument it cycles through them.
The older `show_reasoning: false` still means `off` when `reasoning` isn't set.

## Plugin Config

The `plugins` section is free-form YAML passed through to plugins by name:

```yaml
plugins:
  my-plugin:
    api_key_env: MY_PLUGIN_API_KEY
    endpoint: https://api.example.com
```

Tau does not validate or interpret plugin config - each plugin parses its own section.

## Updates

The `updates` section controls how tau checks for new releases:

```yaml
updates:
  mode: warn
```

| `updates.mode` | Behavior |
|:---|:---|
| `warn` (default) | `tau update` works; tau may notify when an update is available. |
| `disabled` | No update checks at all — `tau update` is also disabled. |
| `auto` (reserved) | Accepted but behaves as `warn` with a logged warning. Reserved for future background auto-update. |

> **Note:** Dev builds (`go build` from source, version `dev`) are always excluded
> from update checks. Only release builds downloaded from GitHub releases are
> eligible. See `tau update --help` for the manual update flow.

## Auto-Compaction

The `auto_compact` section summarises conversation history before an LLM request once the request is estimated to
approach the model's context window. Byte counts are rough estimates at four characters per token; the system prompt and
tool schemas count towards the estimate and can't be compacted away.

```yaml
auto_compact:
  enabled: true
  threshold_ratio: 0.75
  target_ratio: 0.35
  reserve_tokens: 16384
  model: small-summariser
  model_overrides:
    openai/gpt-5.4: 400000
```

| Key | Default | Meaning |
|:---|:---|:---|
| `enabled` | `false` | Turns auto-compaction on. |
| `threshold_ratio` | `0.75` | Compact when the estimate passes this share of the window. |
| `target_ratio` | `0.35` | Size of the summary, as a share of the window. |
| `reserve_tokens` | `16384` | Compact when the estimate passes `context_window - reserve_tokens`, leaving room for the largest reply the model produces. `0` disables this trigger and leaves the ratio in charge. |
| `model` | session model | Model that writes the summary. |
| `model_overrides` | none | Per-model `reserve_tokens`, keyed `provider/model`. |

Both triggers are evaluated and whichever fires first wins, so a small window compacts earlier than 75% (a 32k window
with the default reserve compacts at 16k, leaving 16k for the reply) while a 1M window keeps the ratio. A reserve at or
greater than the window would compact on every turn: it is ignored, the ratio takes over, and both `tau config check`
and a once-per-session notification say so. The `trigger` label on the `session.auto_compacted` metric records which rule
actually fired.

## Codemode

The `codemode` section configures the scripting tool: model-written JavaScript that calls tau's own tools, with only the
script's output reaching the model. It's off by default.

```yaml
codemode:
  enabled: true
  mode: on
  timeout: 120s
  max_output_tokens: 10000
  inline_budget_tokens: 3000
  max_tool_calls: 100
  max_concurrency: 4
  memory_bytes: 67108864
  max_scripts: 2
  admission_wait: 60s
  deny_tools: [codemode, agent]
  keep_declared: []
```

| Key | Default | Meaning |
|:---|:---|:---|
| `enabled` | `false` | Registers the tool. |
| `mode` | `on` | `on` declares tools normally; `only` hides every tool except codemode and `keep_declared`, so tools are reachable only from a script. |
| `timeout` | `120s` | Per-script deadline, including time in tools. Minimum `5s`. |
| `max_output_tokens` | `10000` | Model-facing output budget per call. |
| `inline_budget_tokens` | `3000` | Tool declarations embedded in the codemode description. |
| `max_tool_calls` | `100` | Nested calls per script. |
| `max_concurrency` | `4` | In-flight nested calls per script. |
| `memory_bytes` | `67108864` | Guest VM heap cap per script (64 MiB). |
| `max_scripts` | `2` | Concurrent codemode scripts across the process. |
| `admission_wait` | `60s` | How long a script queues for a free worker slot before failing with `codemode_no_capacity`. |
| `deny_tools` | `codemode`, `agent` | Tools a script may not call. |
| `keep_declared` | none | Tools that stay declared to the model in mode `only`. |

Full behaviour, the script globals and the limits are in [codemode](codemode.md).

## Example Configurations

### Minimal (API Key)

```yaml
default_provider: deepseek
default_model: deepseek-v4-flash

providers:
  - name: deepseek
    base_url: https://api.deepseek.com
    auth:
      type: api_key
      api_key_env: DEEPSEEK_API_KEY
```

### Multiple Providers

```yaml
default_provider: openai
default_model: gpt-5.5

providers:
  - name: openai
    auth:
      type: api_key
      api_key_env: OPENAI_API_KEY

  - name: anthropic
    auth:
      type: api_key
      api_key_env: ANTHROPIC_API_KEY

  - name: ollama
    base_url: http://localhost:11434/v1

ui:
  reasoning: peek
```

### With Plugin Config

```yaml
default_provider: openrouter
default_model: openai/gpt-5.5

providers:
  - name: openrouter
    base_url: https://openrouter.ai/api/v1
    auth:
      type: api_key
      api_key_env: OPENROUTER_API_KEY

plugins:
  github:
    token_env: GITHUB_TOKEN
    poll_interval: 5m
```

## Environment Variables

| Variable                      | Purpose                                                 |
| ----------------------------- | ------------------------------------------------------- |
| `TAU_PROVIDER`                | Default provider (overrides config)                     |
| `TAU_INSECURE`                | Skip TLS verification                                   |
| `TAU_VERBOSE`                 | Enable verbose logging                                  |
| `TAU_MODELS_CATALOG_URL`      | Override models.dev catalog URL                         |
| `TAU_MODELS_CATALOG_TTL`      | Override catalog cache TTL                              |
| `TAU_SCHEDULE_INTERVAL`       | Set plugin schedule tick interval                       |
| `TAU_CODEMODE`                | Enable or disable codemode for this run (`1`/`0`)       |
| `TAU_CODEMODE_MAX_WORKERS`    | Override `codemode.max_scripts` for this run            |
| Provider-specific `*_API_KEY` | API key for each provider (configured in `api_key_env`) |

## CLI Flags

CLI flags override configuration:

| Flag                | Config Equivalent           |
| ------------------- | --------------------------- |
| `--provider <name>` | `default_provider`          |
| `--model <id>`      | `default_model`             |
| `--max-tokens <n>`  | Session parameter           |
| `--temperature <f>` | Session parameter           |
| `--insecure`        | `TAU_INSECURE`              |
| `--verbose`         | `TAU_VERBOSE`               |
| `--prompt <text>`   | One-shot stdin mode         |
| `--resume <id>`     | Resume saved session        |

## Config Resolution

1. Load `~/.config/tau/config.yaml`.
2. If `./.tau.yaml` exists, merge it (project values override global).
3. Apply environment variable overrides.
4. Apply CLI flag overrides.

The merge is a shallow merge at the top level. Provider lists are merged by name - a provider in `.tau.yaml` with the
same name as one in `config.yaml` replaces it entirely.

## Models.dev Catalog

Model metadata (context windows, pricing, capabilities) comes from the [models.dev](https://models.dev) catalog, cached
at `~/.config/tau/models.json`. See [Providers](providers.md) for details.

### Catalog Overrides

Create `~/.config/tau/api.overrides.json` to override model metadata:

```json
{
  "providers": {
    "deepseek": {
      "models": {
        "deepseek-v4-flash": {
          "output": 16384
        }
      }
    }
  }
}
```

Refresh the catalog with `tau refresh` or `/refresh` in the TUI.

## Config Directory

Tau's config directory is `~/.config/tau/`:

```
~/.config/tau/
├── config.yaml           # Global config
├── auth.yaml             # Managed provider credentials (API keys, OAuth tokens)
├── models.json           # models.dev catalog cache
├── api.overrides.json    # Model metadata overrides (optional)
├── sessions.db           # SQLite session store
├── plugins/              # Plugin binaries
├── commands/             # User custom commands
├── skills/               # User skills
└── tau.log               # Application logs
```

API keys entered via `tau setup` or `tau provider login` are stored in `auth.yaml`, not
`config.yaml`, so hand-edited config never contains secrets. See
[Providers > Credential Sources](providers.md#credential-sources) for details on managed keys vs
env vars vs OAuth.

## Programmatic Access

The config package (`internal/config`) provides:

```go
func Dir() string                           // ~/.config/tau
func GlobalPath() string                    // ~/.config/tau/config.yaml
func LocalPath() string                     // ./.tau.yaml
func SessionsDir() string                   // ~/.config/tau/sessions
func SessionsDBPath() string                // ~/.config/tau/sessions.db
func LoadConfig() (*Config, error)          // Load global config
func LoadConfigFrom(paths ...string) (*Config, error) // Load from custom paths
func ResolveProvider(config, name) (ProviderConfig, error)
func ProviderNames(config) []string
func (c *Config) Validate() error
```

YAML field names support both kebab-case and camelCase variants.
