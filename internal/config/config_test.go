package config

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// TestConfigUnmarshalYAMLPopulatesMetrics guards against a real bug:
// Config.UnmarshalYAML's internal rawConfig struct omitted the Metrics
// field entirely, so metrics.dir/session/tui in a user's config.yaml were
// silently discarded on every load - cfg.Metrics always ended up as the Go
// zero value in memory regardless of what was actually written to disk.
func TestConfigUnmarshalYAMLPopulatesMetrics(t *testing.T) {
	var cfg Config
	err := yaml.Unmarshal([]byte(`
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
metrics:
  dir: /custom/metrics/path
  session: true
  tui: true
`), &cfg)
	if err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.Metrics.Dir != "/custom/metrics/path" {
		t.Fatalf("Metrics.Dir = %q, want %q", cfg.Metrics.Dir, "/custom/metrics/path")
	}
	if !cfg.Metrics.Session {
		t.Fatal("Metrics.Session = false, want true")
	}
	if !cfg.Metrics.TUI {
		t.Fatal("Metrics.TUI = false, want true")
	}
}

func TestConfigUnmarshalYAMLPopulatesAutoCompact(t *testing.T) {
	var cfg Config
	err := yaml.Unmarshal([]byte(`
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
auto_compact:
  enabled: true
  threshold_ratio: 0.8
  targetRatio: 0.25
  model: compact-model
`), &cfg)
	if err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !cfg.AutoCompact.Enabled {
		t.Fatal("AutoCompact.Enabled = false, want true")
	}
	if cfg.AutoCompact.ThresholdRatio != 0.8 {
		t.Fatalf("AutoCompact.ThresholdRatio = %v, want 0.8", cfg.AutoCompact.ThresholdRatio)
	}
	if cfg.AutoCompact.TargetRatio != 0.25 {
		t.Fatalf("AutoCompact.TargetRatio = %v, want 0.25", cfg.AutoCompact.TargetRatio)
	}
	if cfg.AutoCompact.Model != "compact-model" {
		t.Fatalf("AutoCompact.Model = %q, want compact-model", cfg.AutoCompact.Model)
	}
}

func TestConfigUnmarshalYAMLPopulatesUpdates(t *testing.T) {
	var cfg Config
	err := yaml.Unmarshal([]byte(`
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
updates:
  mode: warn
`), &cfg)
	if err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.Updates.Mode != "warn" {
		t.Fatalf("Updates.Mode = %q, want warn", cfg.Updates.Mode)
	}
}

func TestLoadConfigAutoCompactLocalCanDisableGlobal(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)

	writeFile(t, filepath.Join(configDir, "config.yaml"), `default_provider: acme
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
auto_compact:
  enabled: true
  threshold_ratio: 0.8
`)
	writeFile(t, filepath.Join(projectDir, ".tau.yaml"), `auto_compact:
  enabled: false
  target_ratio: 0.25
`)

	cfg, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() error = %v", err)
	}
	if cfg.AutoCompact.Enabled {
		t.Fatal("AutoCompact.Enabled = true, want local false override")
	}
	if cfg.AutoCompact.ThresholdRatio != 0.8 {
		t.Fatalf("AutoCompact.ThresholdRatio = %v, want inherited 0.8", cfg.AutoCompact.ThresholdRatio)
	}
	if cfg.AutoCompact.TargetRatio != 0.25 {
		t.Fatalf("AutoCompact.TargetRatio = %v, want local 0.25", cfg.AutoCompact.TargetRatio)
	}
}

func TestLoadConfigMergesGlobalAndLocal(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)

	writeFile(t, filepath.Join(configDir, "config.yaml"), `default_provider: global
default_model: global-model
providers:
  - name: global
    base_url: https://global.example
    auth:
      type: api_key
      api_key_env: GLOBAL_TOKEN
  - name: shared
    base_url: https://global-shared.example
    auth:
      type: none
`)
	writeFile(t, filepath.Join(projectDir, ".tau.yaml"), `default_provider: local
providers:
  - name: shared
    base_url: https://local-shared.example
    auth:
      type: api_key
      api_key: local-token
  - name: local
    base_url: https://local.example
    auth:
      type: none
`)

	cfg, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() error = %v", err)
	}
	if cfg.DefaultProvider != "local" {
		t.Fatalf("DefaultProvider = %q, want local", cfg.DefaultProvider)
	}
	if cfg.DefaultModel != "global-model" {
		t.Fatalf("DefaultModel = %q, want global-model", cfg.DefaultModel)
	}
	if len(cfg.Providers) != 3 {
		t.Fatalf("providers = %d, want 3", len(cfg.Providers))
	}
	shared, err := ResolveProvider(cfg, "shared")
	if err != nil {
		t.Fatalf("ResolveProvider(shared) error = %v", err)
	}
	if shared.BaseURL != "https://local-shared.example" || shared.Auth.APIKey != "local-token" {
		t.Fatalf("shared provider did not use local override: %#v", shared)
	}
}

func TestLoadConfigUIShowReasoningDefaultAndLocalOverride(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)

	writeFile(t, filepath.Join(configDir, "config.yaml"), `default_provider: local
ui:
  show_reasoning: true
providers:
  - name: local
    base_url: http://localhost:11434
    auth:
      type: none
`)
	cfg, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() error = %v", err)
	}
	if !cfg.UI.ShowReasoning {
		t.Fatal("UI.ShowReasoning = false, want global true")
	}

	writeFile(t, filepath.Join(projectDir, ".tau.yaml"), `ui:
  show_reasoning: false
`)
	cfg, err = LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() with local override error = %v", err)
	}
	if cfg.UI.ShowReasoning {
		t.Fatal("UI.ShowReasoning = true, want local override false")
	}

	writeFile(t, filepath.Join(configDir, "config.yaml"), `default_provider: local
providers:
  - name: local
    base_url: http://localhost:11434
    auth:
      type: none
`)
	if err := os.Remove(filepath.Join(projectDir, ".tau.yaml")); err != nil {
		t.Fatalf("remove local config: %v", err)
	}
	cfg, err = LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() default error = %v", err)
	}
	if !cfg.UI.ShowReasoning {
		t.Fatal("UI.ShowReasoning default = false, want true")
	}
}

func TestLoadConfigUIToolCallsDefaultCollapsedDefaultAndLocalOverride(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)

	writeFile(t, filepath.Join(configDir, "config.yaml"), `default_provider: local
ui:
  tool_calls_default_collapsed: true
providers:
  - name: local
    base_url: http://localhost:11434
    auth:
      type: none
`)
	cfg, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() error = %v", err)
	}
	if !cfg.UI.ToolCallsDefaultCollapsed {
		t.Fatal("UI.ToolCallsDefaultCollapsed = false, want global true")
	}

	writeFile(t, filepath.Join(projectDir, ".tau.yaml"), `ui:
  tool_calls_default_collapsed: false
`)
	cfg, err = LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() with local override error = %v", err)
	}
	if cfg.UI.ToolCallsDefaultCollapsed {
		t.Fatal("UI.ToolCallsDefaultCollapsed = true, want local override false")
	}

	writeFile(t, filepath.Join(configDir, "config.yaml"), `default_provider: local
providers:
  - name: local
    base_url: http://localhost:11434
    auth:
      type: none
`)
	if err := os.Remove(filepath.Join(projectDir, ".tau.yaml")); err != nil {
		t.Fatalf("remove local config: %v", err)
	}
	cfg, err = LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() default error = %v", err)
	}
	if cfg.UI.ToolCallsDefaultCollapsed {
		t.Fatal("UI.ToolCallsDefaultCollapsed default = true, want false")
	}
}

func TestLoadConfigAcceptsProviderMapAndAliases(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)

	writeFile(t, filepath.Join(configDir, "config.yaml"), `default_provider: deepseek
default_model: deepseek-v4-pro
providers:
  deepseek:
    baseUrl: https://api.deepseek.com
    api: openai-completions
    apiKey: $DEEPSEEK_API_KEY
    models:
      deepseek-v4-pro:
        name: DeepSeek V4 Pro
        contextWindow: 128000
        defaultMaxTokens: 8192
        maxTokens: 32768
        input: [text]
        canReason: true
        thinking:
          min_level: low
          max_level: high
          mode: effort
        cost:
          input: 0.1
          output: 0.2
          cache_read: 0.01
          cache_write: 0.02
        compat:
          maxTokensField: max_tokens
          supportsDeveloperRole: false
          supportsReasoningEffort: true
          supportsToolChoice: false
          thinkingFormat: deepseek
          reasoningEffortMap:
            low: low
            high: high
            xhigh: max
          extraBody:
            thinking:
              type: enabled
          requiresAssistantContentForToolCalls: true
          requiresReasoningContentForToolCalls: true
          requiresReasoningContentOnAssistantMessages: true
`)

	cfg, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() error = %v", err)
	}
	provider, err := ResolveProvider(cfg, "deepseek")
	if err != nil {
		t.Fatalf("ResolveProvider() error = %v", err)
	}
	if provider.Name != "deepseek" || provider.BaseURL != "https://api.deepseek.com" {
		t.Fatalf("provider map did not normalize name/base URL: %#v", provider)
	}
	if provider.API != "openai-completions" || provider.Auth.Type != AuthTypeAPIKey || provider.Auth.APIKeyEnv != "DEEPSEEK_API_KEY" {
		t.Fatalf("provider metadata/auth = %#v", provider)
	}
	if len(provider.Models) != 1 {
		t.Fatalf("models = %d, want 1", len(provider.Models))
	}
	model := provider.Models[0]
	if model.ID != "deepseek-v4-pro" || model.ContextWindow != 128000 || !model.Reasoning {
		t.Fatalf("model metadata did not decode aliases: %#v", model)
	}
	if model.Thinking.Mode != "effort" {
		t.Fatalf("thinking mode = %q, want effort", model.Thinking.Mode)
	}
	if model.Compat.MaxTokensField != "max_tokens" || model.Compat.SupportsToolChoice == nil || *model.Compat.SupportsToolChoice {
		t.Fatalf("model compat did not decode aliases: %#v", model.Compat)
	}
	if model.Compat.SupportsDeveloperRole == nil || *model.Compat.SupportsDeveloperRole || !model.Compat.SupportsReasoningEffort {
		t.Fatalf("developer/reasoning effort compat did not decode aliases: %#v", model.Compat)
	}
	if model.Compat.ReasoningEffortMap["xhigh"] != "max" {
		t.Fatalf("reasoning effort map = %#v, want xhigh=max", model.Compat.ReasoningEffortMap)
	}
	if model.Compat.ExtraBody["thinking"] == nil ||
		!model.Compat.RequiresAssistantContentForToolCalls ||
		!model.Compat.RequiresReasoningContentForToolCalls ||
		!model.Compat.RequiresReasoningContentOnAssistantMessages {
		t.Fatalf("model compat extra body/requirements = %#v", model.Compat)
	}
}

func TestLoadConfigRejectsTopLevelLiteralAPIKey(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)

	writeFile(t, filepath.Join(configDir, "config.yaml"), `default_provider: deepseek
providers:
  deepseek:
    baseUrl: https://api.deepseek.com
    apiKey: literal-secret
`)

	_, err := LoadConfigFrom(projectDir)
	if err == nil {
		t.Fatal("LoadConfigFrom() error = nil, want top-level apiKey rejection")
	}
	if !containsAll(err.Error(), "top-level api_key/apiKey", "$DEEPSEEK_API_KEY", "auth.api_key") {
		t.Fatalf("error = %q, want clear top-level literal apiKey guidance", err)
	}
}

func TestLoadConfigLocalMapOverridesGlobalListProviderByName(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)

	writeFile(t, filepath.Join(configDir, "config.yaml"), `default_provider: deepseek
providers:
  - name: deepseek
    base_url: https://global.example
    auth:
      type: none
`)
	writeFile(t, filepath.Join(projectDir, ".tau.yaml"), `providers:
  deepseek:
    baseUrl: https://local.example
    apiKey: $DEEPSEEK_API_KEY
`)

	cfg, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() error = %v", err)
	}
	provider, err := ResolveProvider(cfg, "deepseek")
	if err != nil {
		t.Fatalf("ResolveProvider() error = %v", err)
	}
	if provider.BaseURL != "https://local.example" || provider.Auth.APIKeyEnv != "DEEPSEEK_API_KEY" {
		t.Fatalf("local map provider did not override global list provider: %#v", provider)
	}
}

func TestLoadConfigRequiresProviders(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)

	_, err := LoadConfigFrom(projectDir)
	if err == nil {
		t.Fatal("LoadConfigFrom() error = nil, want missing provider error")
	}
	if got := err.Error(); !containsAll(got, filepath.Join(configDir, "config.yaml"), filepath.Join(projectDir, ".tau.yaml")) {
		t.Fatalf("error = %q, want both config paths", got)
	}
}

func TestValidateAuthTypes(t *testing.T) {
	cfg := Config{Providers: []ProviderConfig{
		{
			Name:    "example-api",
			BaseURL: "https://provider.example",
			Auth:    AuthConfig{Type: AuthTypeAPIKey, APIKeyEnv: "EXAMPLE_PROVIDER_TOKEN"},
		},
		{
			Name:    "local",
			BaseURL: "http://localhost:11434",
			Auth:    AuthConfig{Type: AuthTypeNone},
		},
		{
			Name:    "browser",
			BaseURL: "https://browser.example",
			Auth: AuthConfig{
				Type:         AuthTypeOAuthPKCE,
				AuthorizeURL: "https://auth.example/authorize",
				TokenURL:     "https://auth.example/token",
				ClientID:     "tau",
			},
		},
	}}
	if err := Validate(cfg); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
}

func TestSyncConfigSchemaAddsMissingBlocksPreservesExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeFile(t, path, `default_provider: acme
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
ui:
  show_reasoning: true
`)

	if err := syncConfigSchema(path); err != nil {
		t.Fatalf("syncConfigSchema() error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if !containsAll(string(out), "metrics:", "registry:") {
		t.Fatalf("expected missing schema blocks to be added, got:\n%s", out)
	}

	// The existing ui.show_reasoning value must survive untouched.
	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !cfg.UI.ShowReasoning {
		t.Fatalf("expected ui.show_reasoning to remain true, got %+v", cfg.UI)
	}
	if cfg.DefaultProvider != "acme" {
		t.Fatalf("expected default_provider to remain acme, got %q", cfg.DefaultProvider)
	}
}

func TestSyncConfigSchemaNoopWhenAllBlocksPresentAndMetricsDirSet(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := `default_provider: acme
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
ui:
  show_reasoning: false
registry:
  url: https://registry.example
  token: ""
auto_compact:
  enabled: false
agents:
  default_max_depth: 0
  default_max_turns: 0
  default_timeout: 0s
  depth_ceiling: 0
metrics:
  dir: /custom/metrics/path
  session: false
  tui: false
codemode:
  enabled: false
  mode: ""
  timeout: 0s
  max_output_tokens: 0
  inline_budget_tokens: 0
  max_tool_calls: 0
  max_concurrency: 0
  deny_tools: []
  keep_declared: []
updates:
  mode: ""
`
	writeFile(t, path, original)

	if err := syncConfigSchema(path); err != nil {
		t.Fatalf("syncConfigSchema() error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if string(out) != original {
		t.Fatalf("expected file to be left untouched when metrics.dir is already set, got:\n%s", out)
	}
}

// TestSyncConfigSchemaBackfillsEmptyMetricsDir guards against a real gap: an
// empty metrics.dir in an existing config almost always means the "metrics:"
// block was auto-added by an earlier run of syncConfigSchema itself (back
// when this field had no non-zero default), not a user deliberately opting
// out of metrics export - so it must be healed to MetricsDir() rather than
// left silently disabling every metrics.jsonl consumer forever.
func TestSyncConfigSchemaBackfillsEmptyMetricsDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeFile(t, path, `default_provider: acme
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
ui:
  show_reasoning: false
registry:
  url: https://registry.example
  token: ""
metrics:
  dir: ""
  session: false
  tui: false
`)

	if err := syncConfigSchema(path); err != nil {
		t.Fatalf("syncConfigSchema() error = %v", err)
	}

	var cfg Config
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.Metrics.Dir == "" {
		t.Fatal("expected metrics.dir to be backfilled to a non-empty default")
	}
	if cfg.Metrics.Dir != MetricsDir() {
		t.Fatalf("metrics.dir = %q, want %q", cfg.Metrics.Dir, MetricsDir())
	}
	// Unrelated existing values must survive untouched.
	if cfg.DefaultProvider != "acme" {
		t.Fatalf("expected default_provider to remain acme, got %q", cfg.DefaultProvider)
	}
}

func TestSyncConfigSchemaSkipsMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")

	if err := syncConfigSchema(path); err != nil {
		t.Fatalf("syncConfigSchema() error = %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected syncConfigSchema not to create a file, stat err = %v", err)
	}
}

// TestSyncConfigSchemaPreservesCommentsAndFormatting guards against the
// original CAT-165 bug: syncConfigSchema used to round-trip the whole file
// through yaml.Unmarshal → yaml.Marshal(map[string]any{...}), which silently
// discards comments, key order, and formatting. The first time a user runs
// tau after a schema change, their hand-edited config was getting rewritten
// as the encoder's view of the world.
func TestSyncConfigSchemaPreservesCommentsAndFormatting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := `# my personal tau config, hand-tuned over months
default_provider: acme # was the cheapest option at the time

# provider block follows
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none

ui:
  show_reasoning: true # I like seeing the thinking
`
	writeFile(t, path, original)

	if err := syncConfigSchema(path); err != nil {
		t.Fatalf("syncConfigSchema() error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	got := string(out)

	// Every existing comment and key must survive untouched.
	if !containsAll(
		got,
		"# my personal tau config, hand-tuned over months",
		"# was the cheapest option at the time",
		"# provider block follows",
		"# I like seeing the thinking",
		"base_url: https://acme.example",
	) {
		t.Fatalf("expected existing comments and keys to survive, got:\n%s", got)
	}

	// Missing schema blocks should still have been appended.
	if !containsAll(got, "metrics:", "registry:") {
		t.Fatalf("expected missing schema blocks to be added, got:\n%s", got)
	}

	// Parsing the rewritten file must yield identical values for everything
	// the user already had.
	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.DefaultProvider != "acme" {
		t.Fatalf("DefaultProvider = %q, want acme", cfg.DefaultProvider)
	}
	if !cfg.UI.ShowReasoning {
		t.Fatal("expected ui.show_reasoning to remain true")
	}
	if len(cfg.Providers) != 1 || cfg.Providers[0].Name != "acme" {
		t.Fatalf("expected the acme provider to survive untouched, got %+v", cfg.Providers)
	}
}

// TestSyncConfigSchemaPreservesFilePermissions guards against atomicWriteFile
// silently widening a config file's permissions back to its default mode on
// every rewrite, which would undo a user's deliberate `chmod 600` on a file
// holding a plaintext secret (e.g. a literal auth.api_key).
func TestSyncConfigSchemaPreservesFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("os.Chmod perm bits are POSIX-only")
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeFile(t, path, `default_provider: acme
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
`)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatalf("Chmod() error = %v", err)
	}

	if err := syncConfigSchema(path); err != nil {
		t.Fatalf("syncConfigSchema() error = %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("file permissions = %o, want 0600 to be preserved", got)
	}
}

// TestSaveDefaultProviderAndModelPreservesFilePermissions is the
// SaveDefaultProviderAndModel equivalent of
// TestSyncConfigSchemaPreservesFilePermissions.
func TestSaveDefaultProviderAndModelPreservesFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("os.Chmod perm bits are POSIX-only")
	}

	dir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", dir)
	path := GlobalPath()
	writeFile(t, path, `providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
`)
	if err := os.Chmod(path, 0o600); err != nil {
		t.Fatalf("Chmod() error = %v", err)
	}

	if err := SaveDefaultProviderAndModel("", "openrouter", "gpt-5.6"); err != nil {
		t.Fatalf("SaveDefaultProviderAndModel() error = %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("file permissions = %o, want 0600 to be preserved", got)
	}
}

// TestSyncConfigSchemaPreservesKeyOrder guards specifically against
// reordering of user-authored top-level keys, which a naive
// map[string]any rewrite would also corrupt. Key order matters to users
// who group related settings visually in their config file.
func TestSyncConfigSchemaPreservesKeyOrder(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := `ui:
  show_reasoning: false
default_provider: acme
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
debug: false
`
	writeFile(t, path, original)

	if err := syncConfigSchema(path); err != nil {
		t.Fatalf("syncConfigSchema() error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	got := string(out)

	// The four user-authored keys must still appear in the order the user
	// wrote them, before any newly-added schema blocks.
	userOrder := []string{"ui:", "default_provider:", "providers:", "debug:"}
	lastIdx := -1
	for _, key := range userOrder {
		idx := strings.Index(got, key)
		if idx < 0 {
			t.Fatalf("expected %q to be present after sync, got:\n%s", key, got)
		}
		if idx <= lastIdx {
			t.Fatalf("expected user-authored keys to keep their order; %q appeared at offset %d but earlier key was at %d\n%s",
				key, idx, lastIdx, got)
		}
		lastIdx = idx
	}
}

// TestSyncConfigSchemaBackfillsMetricsDirWithoutLosingComments proves the
// backfill path - which writes inside an existing block, not just at the
// top level - also preserves comments. Previously, even a metrics.dir
// backfill rewrote the whole file.
func TestSyncConfigSchemaBackfillsMetricsDirWithoutLosingComments(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", dir)
	path := filepath.Join(dir, "config.yaml")
	writeFile(t, path, `# top-level config comment
ui:
  show_reasoning: false
metrics:
  # default export directory - leave blank to disable
  dir: ""
  session: false
  tui: false
`)

	if err := syncConfigSchema(path); err != nil {
		t.Fatalf("syncConfigSchema() error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	got := string(out)

	if !containsAll(
		got,
		"# top-level config comment",
		"# default export directory - leave blank to disable",
	) {
		t.Fatalf("expected comments to survive metrics.dir backfill, got:\n%s", got)
	}

	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.Metrics.Dir == "" {
		t.Fatal("expected metrics.dir to be backfilled to a non-empty default")
	}
	if cfg.Metrics.Dir != MetricsDir() {
		t.Fatalf("metrics.dir = %q, want %q", cfg.Metrics.Dir, MetricsDir())
	}
}

// TestSyncConfigSchemaBackfillDoesNotDuplicateMetricsDir guards against a
// subtle regression where the backfill path would insert a fresh
// `dir:` key alongside an existing one (because the old map-based code
// didn't distinguish "key present but empty" from "key missing"). The
// yaml.Node-based update should mutate the existing scalar in place.
func TestSyncConfigSchemaBackfillDoesNotDuplicateMetricsDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeFile(t, path, `metrics:
  dir: ""
  session: false
  tui: false
`)

	if err := syncConfigSchema(path); err != nil {
		t.Fatalf("syncConfigSchema() error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if n := strings.Count(string(out), "dir:"); n != 1 {
		t.Fatalf("expected exactly one `dir:` key, got %d in:\n%s", n, out)
	}
}

// TestSyncConfigSchemaPreservesInlineCommentOnMetricsDir ensures the
// comment that sits on the same line as a metrics.dir entry survives
// when backfill rewrites the scalar. The yaml.Node update path mutates
// the scalar's .Value but leaves the surrounding LineComment intact.
func TestSyncConfigSchemaPreservesInlineCommentOnMetricsDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeFile(t, path, `metrics:
  dir: "" # legacy placeholder from auto-schema, please backfill
  session: false
  tui: false
`)

	if err := syncConfigSchema(path); err != nil {
		t.Fatalf("syncConfigSchema() error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	got := string(out)
	if !strings.Contains(got, "# legacy placeholder from auto-schema, please backfill") {
		t.Fatalf("expected inline comment to survive backfill, got:\n%s", got)
	}

	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.Metrics.Dir == "" || cfg.Metrics.Dir != MetricsDir() {
		t.Fatalf("metrics.dir = %q, want %q", cfg.Metrics.Dir, MetricsDir())
	}
}

func TestLoadConfigFromSyncsGlobalSchemaOnLoad(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)
	globalPath := filepath.Join(configDir, "config.yaml")

	writeFile(t, globalPath, `default_provider: acme
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
`)

	if _, err := LoadConfigFrom(projectDir); err != nil {
		t.Fatalf("LoadConfigFrom() error = %v", err)
	}

	out, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if !containsAll(string(out), "metrics:", "registry:", "ui:") {
		t.Fatalf("expected LoadConfigFrom to sync missing schema blocks into global config, got:\n%s", out)
	}
}

func TestSyncConfigSchemaPreservesReasoningPeekDefaultAcrossReload(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)
	globalPath := filepath.Join(configDir, "config.yaml")

	writeFile(t, globalPath, `default_provider: acme
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
`)

	// First load triggers syncConfigSchema to backfill the missing ui block.
	first, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("first LoadConfigFrom() error = %v", err)
	}
	if !first.UI.ShowReasoning || first.UI.ReasoningMode() != ReasoningPeek {
		t.Fatalf("first load UI = %+v (mode=%q), want ShowReasoning=true and ReasoningPeek", first.UI, first.UI.ReasoningMode())
	}

	// Second load reads back the synced file; it must preserve ReasoningPeek
	// rather than stamping show_reasoning: false.
	second, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("second LoadConfigFrom() error = %v", err)
	}
	if !second.UI.ShowReasoning || second.UI.ReasoningMode() != ReasoningPeek {
		t.Fatalf("second load UI = %+v (mode=%q), want ShowReasoning=true and ReasoningPeek", second.UI, second.UI.ReasoningMode())
	}

	// A project-local override still disables reasoning when requested.
	writeFile(t, filepath.Join(projectDir, ".tau.yaml"), "ui:\n  show_reasoning: false\n")
	overridden, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("overridden LoadConfigFrom() error = %v", err)
	}
	if overridden.UI.ShowReasoning || overridden.UI.ReasoningMode() != ReasoningOff {
		t.Fatalf("overridden UI = %+v (mode=%q), want ShowReasoning=false and ReasoningOff", overridden.UI, overridden.UI.ReasoningMode())
	}

	// An explicit global show_reasoning: false must never be overwritten.
	writeFile(t, globalPath, `default_provider: acme
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
ui:
  show_reasoning: false
`)
	if err := os.Remove(filepath.Join(projectDir, ".tau.yaml")); err != nil {
		t.Fatalf("remove local config: %v", err)
	}
	explicitOff, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("explicit-off LoadConfigFrom() error = %v", err)
	}
	if explicitOff.UI.ShowReasoning || explicitOff.UI.ReasoningMode() != ReasoningOff {
		t.Fatalf("explicit-off UI = %+v (mode=%q), want ShowReasoning=false and ReasoningOff", explicitOff.UI, explicitOff.UI.ReasoningMode())
	}
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
}

func containsAll(s string, needles ...string) bool {
	for _, needle := range needles {
		if !strings.Contains(s, needle) {
			return false
		}
	}
	return true
}

// --- ResolveModelMode ---

// TestResolveModelMode_InheritedProviderWithoutModelFallsThroughToDefault
// proves an inherited provider with no inherited model does NOT win over
// the config defaults - a non-empty provider paired with an empty model
// would otherwise produce an unusable empty model reference downstream
// (this exact case broke agent-tool spawns: the provider is populated
// from the session's already-selected provider, but no model override was
// ever given).
func TestResolveModelMode_InheritedProviderWithoutModelFallsThroughToDefault(t *testing.T) {
	provider, model := ResolveModelMode(
		"", "", "", // no spawn override, no spec model/provider
		"openai", "", // inherited: provider set, model NOT set
		"anthropic", "claude-default", // defaults
		nil,
	)
	if model != "claude-default" {
		t.Errorf("model = %q, want the default model (inherited model was empty)", model)
	}
	if provider != "anthropic" {
		t.Errorf("provider = %q, want the default provider", provider)
	}
}

// TestResolveModelMode_InheritedPairUsedWhenBothPresent proves a genuinely
// usable inherited pair still wins over defaults.
func TestResolveModelMode_InheritedPairUsedWhenBothPresent(t *testing.T) {
	provider, model := ResolveModelMode(
		"", "", "",
		"openai", "gpt-5.6-luna",
		"anthropic", "claude-default",
		nil,
	)
	if provider != "openai" || model != "gpt-5.6-luna" {
		t.Errorf("got (%q, %q), want the inherited pair (openai, gpt-5.6-luna)", provider, model)
	}
}

// TestResolveModelMode_SpawnOverrideWins proves the spawn-call parameter
// still takes precedence over everything else, tier or concrete.
func TestResolveModelMode_SpawnOverrideWins(t *testing.T) {
	provider, model := ResolveModelMode(
		"fast", "", "",
		"openai", "gpt-5.6-luna",
		"anthropic", "claude-default",
		map[string]ModeConfig{"fast": {Provider: "groq", Model: "llama-fast"}},
	)
	if provider != "groq" || model != "llama-fast" {
		t.Errorf("got (%q, %q), want the tier-mapped pair (groq, llama-fast)", provider, model)
	}
}

// --- mergeModelModes ---

// TestMergeModelModes_NilGlobalWithLocalEntriesDoesNotPanic proves a
// project-local model_modes entry doesn't crash when the global config has
// none at all (normalizeModelModesKeys(nil) returns nil, and assigning
// into that nil map previously panicked).
func TestMergeModelModes_NilGlobalWithLocalEntriesDoesNotPanic(t *testing.T) {
	merged := mergeModelModes(nil, map[string]ModeConfig{
		"fast": {Provider: "openai", Model: "gpt-5.6-luna"},
	})
	if merged["fast"].Model != "gpt-5.6-luna" {
		t.Errorf("merged[fast].Model = %q, want gpt-5.6-luna", merged["fast"].Model)
	}
}

func TestMergeModelModes_BothNilReturnsNil(t *testing.T) {
	if merged := mergeModelModes(nil, nil); merged != nil {
		t.Errorf("expected nil, got %v", merged)
	}
}

func TestMergeModelModes_LocalOverridesGlobal(t *testing.T) {
	merged := mergeModelModes(
		map[string]ModeConfig{"fast": {Provider: "groq", Model: "llama"}},
		map[string]ModeConfig{"fast": {Provider: "openai", Model: "gpt-5.6-luna"}},
	)
	if merged["fast"].Provider != "openai" {
		t.Errorf("local should override global, got provider=%q", merged["fast"].Provider)
	}
}

// --- SaveDefaultProviderAndModel ---

// TestSaveDefaultProviderAndModelPreservesCommentsAndFormatting guards
// against the original bug: SaveDefaultProviderAndModel used to round-trip
// the whole file through a map[string]any, which discards comments, key
// order, and every YAML formatting choice. Setup writes defaults during
// first-run onboarding, so destroying a user's hand-edited config there is
// unacceptable.
func TestSaveDefaultProviderAndModelPreservesCommentsAndFormatting(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", dir)
	path := GlobalPath()
	writeFile(t, path, `# my personal tau config, hand-tuned
default_provider: acme # was the cheapest option

providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none

ui:
  show_reasoning: true # I like seeing the thinking
`)

	if err := SaveDefaultProviderAndModel("", "openrouter", "gpt-5.6"); err != nil {
		t.Fatalf("SaveDefaultProviderAndModel() error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	got := string(out)
	if !containsAll(
		got,
		"# my personal tau config, hand-tuned",
		"# was the cheapest option",
		"# I like seeing the thinking",
		"base_url: https://acme.example",
	) {
		t.Fatalf("expected comments and other fields to survive, got:\n%s", got)
	}

	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.DefaultProvider != "openrouter" {
		t.Fatalf("DefaultProvider = %q, want openrouter", cfg.DefaultProvider)
	}
	if cfg.DefaultModel != "gpt-5.6" {
		t.Fatalf("DefaultModel = %q, want gpt-5.6", cfg.DefaultModel)
	}
	if !cfg.UI.ShowReasoning {
		t.Fatal("expected ui.show_reasoning to remain true")
	}
	if len(cfg.Providers) != 1 || cfg.Providers[0].Name != "acme" {
		t.Fatalf("expected the acme provider to survive untouched, got %+v", cfg.Providers)
	}
}

// TestSaveDefaultProviderAndModelUpdatesOnlyTargetKeys guards against
// inserting a duplicate default_provider/default_model pair alongside an
// existing one instead of updating in place.
func TestSaveDefaultProviderAndModelUpdatesOnlyTargetKeys(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", dir)
	path := GlobalPath()
	writeFile(t, path, `default_provider: acme
default_model: acme-fast
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
`)

	if err := SaveDefaultProviderAndModel("", "openrouter", "gpt-5.6"); err != nil {
		t.Fatalf("SaveDefaultProviderAndModel() error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if n := strings.Count(string(out), "default_provider:"); n != 1 {
		t.Fatalf("expected exactly one default_provider key, got %d in:\n%s", n, out)
	}
	if n := strings.Count(string(out), "default_model:"); n != 1 {
		t.Fatalf("expected exactly one default_model key, got %d in:\n%s", n, out)
	}

	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.DefaultProvider != "openrouter" || cfg.DefaultModel != "gpt-5.6" {
		t.Fatalf("got provider=%q model=%q, want openrouter/gpt-5.6", cfg.DefaultProvider, cfg.DefaultModel)
	}
}

func TestSaveDefaultProviderAndModelCreatesFileWhenMissing(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", dir)
	path := GlobalPath()

	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no config file yet, stat err = %v", err)
	}

	if err := SaveDefaultProviderAndModel("", "openrouter", "gpt-5.6"); err != nil {
		t.Fatalf("SaveDefaultProviderAndModel() error = %v", err)
	}

	var cfg Config
	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.DefaultProvider != "openrouter" || cfg.DefaultModel != "gpt-5.6" {
		t.Fatalf("got provider=%q model=%q, want openrouter/gpt-5.6", cfg.DefaultProvider, cfg.DefaultModel)
	}
}

// TestSaveDefaultProviderAndModelAddsKeysToConfigWithoutThem guards the
// fourth acceptance criterion: an existing config with no default_provider/
// default_model yet gets them appended, not rejected or ignored.
func TestSaveDefaultProviderAndModelAddsKeysToConfigWithoutThem(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", dir)
	path := GlobalPath()
	writeFile(t, path, `providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
`)

	if err := SaveDefaultProviderAndModel("", "openrouter", "gpt-5.6"); err != nil {
		t.Fatalf("SaveDefaultProviderAndModel() error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.DefaultProvider != "openrouter" || cfg.DefaultModel != "gpt-5.6" {
		t.Fatalf("got provider=%q model=%q, want openrouter/gpt-5.6", cfg.DefaultProvider, cfg.DefaultModel)
	}
	if len(cfg.Providers) != 1 || cfg.Providers[0].Name != "acme" {
		t.Fatalf("expected the acme provider to survive untouched, got %+v", cfg.Providers)
	}
}

func TestSaveDefaultProviderAndModelEmptyArgsIsNoop(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", dir)
	path := GlobalPath()

	if err := SaveDefaultProviderAndModel("", "", ""); err != nil {
		t.Fatalf("SaveDefaultProviderAndModel() error = %v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no file to be created for empty provider/model, stat err = %v", err)
	}
}

func TestSaveDefaultProviderAndModelPartialUpdateLeavesOtherKeyAlone(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", dir)
	path := GlobalPath()
	writeFile(t, path, `default_provider: acme
default_model: acme-fast
`)

	if err := SaveDefaultProviderAndModel("", "", "gpt-5.6"); err != nil {
		t.Fatalf("SaveDefaultProviderAndModel() error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.DefaultProvider != "acme" {
		t.Fatalf("DefaultProvider = %q, want it left as acme when provider arg is empty", cfg.DefaultProvider)
	}
	if cfg.DefaultModel != "gpt-5.6" {
		t.Fatalf("DefaultModel = %q, want gpt-5.6", cfg.DefaultModel)
	}
}

// TestAgentsConfigDefaults verifies DefaultAgentsConfig() produces
// non-zero values for all fields (Gap A3).
func TestAgentsConfigDefaults(t *testing.T) {
	d := DefaultAgentsConfig()
	if d.DefaultMaxDepth != 2 {
		t.Errorf("DefaultMaxDepth = %d, want 2", d.DefaultMaxDepth)
	}
	if d.DepthCeiling != 4 {
		t.Errorf("DepthCeiling = %d, want 4", d.DepthCeiling)
	}
	if d.DefaultMaxTurns != 30 {
		t.Errorf("DefaultMaxTurns = %d, want 30", d.DefaultMaxTurns)
	}
	if d.DefaultTimeout != 10*time.Minute {
		t.Errorf("DefaultTimeout = %v, want 10m", d.DefaultTimeout)
	}
	if d.MaxActiveChildren != 4 {
		t.Errorf("MaxActiveChildren = %d, want 4", d.MaxActiveChildren)
	}
	if d.MaxTotalChildren != 16 {
		t.Errorf("MaxTotalChildren = %d, want 16", d.MaxTotalChildren)
	}
	if d.MaxQueuedSpawns != 8 {
		t.Errorf("MaxQueuedSpawns = %d, want 8", d.MaxQueuedSpawns)
	}
	if d.OrphanStaleAge != 24*time.Hour {
		if d.CancelGrace != 5*time.Second {
			t.Errorf("CancelGrace = %v, want 5s", d.CancelGrace)
		}
		if d.KillGrace != 5*time.Second {
			t.Errorf("KillGrace = %v, want 5s", d.KillGrace)
		}
		t.Errorf("OrphanStaleAge = %v, want 24h", d.OrphanStaleAge)
	}
	// Verify a zero-value AgentsConfig does NOT match defaults (callers
	// must explicitly merge).
	var zero AgentsConfig
	if zero.DefaultMaxTurns == d.DefaultMaxTurns {
		t.Error("zero AgentsConfig should not match Defaults (caller must merge)")
	}
}

// TestAgentsConfigUnmarshalYAML verifies snake_case field parsing (Gap A3).
func TestAgentsConfigUnmarshalYAML(t *testing.T) {
	projectDir := t.TempDir()
	writeFile(t, filepath.Join(projectDir, ".tau.yaml"), `
default_provider: test
providers:
  - name: test
    base_url: https://test.example
    auth:
      type: none
agents:
  default_max_depth: 3
  depth_ceiling: 6
  default_max_turns: 50
  default_timeout: 5m
  max_active_children: 6
  max_total_children: 32
`)
	cfg, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom: %v", err)
	}
	a := cfg.Agents
	if a.DefaultMaxDepth != 3 {
		t.Errorf("DefaultMaxDepth = %d, want 3", a.DefaultMaxDepth)
	}
	if a.DepthCeiling != 6 {
		t.Errorf("DepthCeiling = %d, want 6", a.DepthCeiling)
	}
	if a.DefaultMaxTurns != 50 {
		t.Errorf("DefaultMaxTurns = %d, want 50", a.DefaultMaxTurns)
	}
	if a.DefaultTimeout != 5*time.Minute {
		t.Errorf("DefaultTimeout = %v, want 5m", a.DefaultTimeout)
	}
	if a.MaxActiveChildren != 6 {
		t.Errorf("MaxActiveChildren = %d, want 6", a.MaxActiveChildren)
	}
	if a.MaxTotalChildren != 32 {
		t.Errorf("MaxTotalChildren = %d, want 32", a.MaxTotalChildren)
	}
}

func TestUpdatesConfigValidate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		yaml      string
		wantMode  string
		wantError bool
	}{
		{
			name:     "warn is valid",
			yaml:     "updates:\n  mode: warn\n",
			wantMode: "warn",
		},
		{
			name:     "disabled is valid",
			yaml:     "updates:\n  mode: disabled\n",
			wantMode: "disabled",
		},
		{
			name:     "auto is accepted but reserved",
			yaml:     "updates:\n  mode: auto\n",
			wantMode: "auto",
		},
		{
			name:      "invalid mode fails",
			yaml:      "updates:\n  mode: invalid\n",
			wantMode:  "invalid",
			wantError: true,
		},
		{
			name:     "missing updates block defaults to empty",
			yaml:     "",
			wantMode: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			fullYAML := "providers:\n  - name: acme\n    base_url: https://acme.example\n    auth:\n      type: none\n" + tt.yaml
			var cfg Config
			err := yaml.Unmarshal([]byte(fullYAML), &cfg)
			if err != nil {
				t.Fatalf("Unmarshal() error = %v", err)
			}

			if cfg.Updates.Mode != tt.wantMode {
				t.Fatalf("Updates.Mode = %q, want %q", cfg.Updates.Mode, tt.wantMode)
			}

			validateErr := Validate(cfg)
			if tt.wantError && validateErr == nil {
				t.Fatal("expected Validate to fail, but it passed")
			}
			if !tt.wantError && validateErr != nil {
				t.Fatalf("Validate() unexpected error = %v", validateErr)
			}
		})
	}
}

func TestLoadConfigMergesUpdates(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)

	writeFile(t, filepath.Join(configDir, "config.yaml"), `default_provider: acme
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
updates:
  mode: disabled
`)
	writeFile(t, filepath.Join(projectDir, ".tau.yaml"), `updates:
  mode: warn
`)

	cfg, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() error = %v", err)
	}
	if cfg.Updates.Mode != "warn" {
		t.Fatalf("Updates.Mode = %q, want warn (local overrides global)", cfg.Updates.Mode)
	}
}

func TestUIConfigReasoningMode(t *testing.T) {
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"unset defaults to peek", ``, ReasoningPeek},
		{"show_reasoning true is peek", "show_reasoning: true\n", ReasoningPeek},
		{"show_reasoning false is off", "show_reasoning: false\n", ReasoningOff},
		{"explicit full", "reasoning: full\n", ReasoningFull},
		{"explicit mode beats show_reasoning", "reasoning: peek\nshow_reasoning: false\n", ReasoningPeek},
		{"case and space tolerant", "reasoning: ' OFF '\n", ReasoningOff},
		{"unknown value falls back", "reasoning: loud\n", ReasoningPeek},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var ui UIConfig
			if err := yaml.Unmarshal([]byte(tc.yaml), &ui); err != nil {
				t.Fatalf("Unmarshal: %v", err)
			}
			if got := ui.ReasoningMode(); got != tc.want {
				t.Fatalf("ReasoningMode() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMergeUIConfigsReasoning(t *testing.T) {
	merged := mergeUIConfigs(UIConfig{Reasoning: ReasoningFull}, UIConfig{})
	if merged.Reasoning != ReasoningFull {
		t.Fatalf("global reasoning lost: %q", merged.Reasoning)
	}
	merged = mergeUIConfigs(UIConfig{Reasoning: ReasoningFull}, UIConfig{Reasoning: ReasoningOff})
	if merged.Reasoning != ReasoningOff {
		t.Fatalf("local reasoning should win: %q", merged.Reasoning)
	}
}

func TestModelConfigSupportsInputModality(t *testing.T) {
	vision := ModelConfig{Input: []string{"text", "image", "pdf"}}
	if supported, known := vision.SupportsInputModality("image"); !known || !supported {
		t.Fatalf("vision model: supported=%v known=%v", supported, known)
	}
	if supported, known := vision.SupportsInputModality("IMAGE"); !known || !supported {
		t.Fatalf("case-insensitive: supported=%v known=%v", supported, known)
	}
	textOnly := ModelConfig{Input: []string{"text"}}
	if supported, known := textOnly.SupportsInputModality("image"); !known || supported {
		t.Fatalf("text-only model: supported=%v known=%v, want (false, true)", supported, known)
	}
	unknown := ModelConfig{}
	if supported, known := unknown.SupportsInputModality("image"); known || supported {
		t.Fatalf("unknown model: supported=%v known=%v, want (false, false) fail-open", supported, known)
	}
}

func TestValidateAllCollectsEveryError(t *testing.T) {
	t.Parallel()
	cfg := Config{
		Providers: []ProviderConfig{
			{Name: "", BaseURL: "https://a.example"}, // missing name
			{Name: "dup", BaseURL: ""},               // missing base_url
			{Name: "dup", BaseURL: "https://dup.example", Auth: AuthConfig{Type: AuthTypeAPIKey}},        // duplicate + missing key
			{Name: "oauth", BaseURL: "https://oauth.example", Auth: AuthConfig{Type: AuthTypeOAuthPKCE}}, // missing all oauth fields
			{Name: "bad", BaseURL: "https://bad.example", Auth: AuthConfig{Type: "kerberos"}},            // unsupported auth
		},
		ModelModes: map[string]ModeConfig{
			"fast": {Provider: "", Model: ""}, // provider + model required
		},
		Agents:  AgentsConfig{DefaultMaxDepth: -1, MaxActiveChildren: -2},
		Updates: UpdatesConfig{Mode: "sometimes"},
	}

	errs := ValidateAll(cfg)
	msgs := make([]string, len(errs))
	for i, err := range errs {
		msgs[i] = err.Error()
	}
	want := []string{
		"provider name is required",
		`provider "dup" base_url is required`,
		`provider "dup" has unsupported auth type ""`,
		`duplicate provider "dup"`,
		`provider "dup" api_key auth requires api_key_env or api_key`,
		`provider "oauth" oauth_pkce auth requires authorize_url`,
		`provider "oauth" oauth_pkce auth requires token_url`,
		`provider "oauth" oauth_pkce auth requires client_id`,
		`provider "bad" has unsupported auth type "kerberos"`,
		`model_mode "fast": provider is required`,
		`model_mode "fast": model is required`,
		"agents.default_max_depth must be >= 0",
		"agents.max_active_children must be >= 0",
		`updates.mode: unsupported mode "sometimes" (valid: warn, disabled, auto)`,
	}
	if len(msgs) != len(want) {
		t.Fatalf("ValidateAll returned %d errors, want %d:\n%s", len(msgs), len(want), strings.Join(msgs, "\n"))
	}
	for i, w := range want {
		if msgs[i] != w {
			t.Errorf("errs[%d] = %q, want %q", i, msgs[i], w)
		}
	}

	// Validate still fails fast on the FIRST collected error.
	if err := Validate(cfg); err == nil || err.Error() != want[0] {
		t.Errorf("Validate() = %v, want first ValidateAll error %q", err, want[0])
	}
}

func TestValidateAllEmptyForValidConfig(t *testing.T) {
	t.Parallel()
	cfg := Config{
		Providers: []ProviderConfig{
			{Name: "local", BaseURL: "http://localhost:11434", Auth: AuthConfig{Type: AuthTypeNone}},
		},
		ModelModes: map[string]ModeConfig{"fast": {Provider: "local", Model: "llama3"}},
		Updates:    UpdatesConfig{Mode: "warn"},
	}
	if errs := ValidateAll(cfg); len(errs) != 0 {
		t.Fatalf("ValidateAll() = %v, want no errors", errs)
	}
	if err := Validate(cfg); err != nil {
		t.Fatalf("Validate() = %v, want nil", err)
	}
}

func TestCheckAllReportsErrorsAndWarnings(t *testing.T) {
	t.Setenv("TAU_TEST_UNSET_KEY", "")
	_ = os.Unsetenv("TAU_TEST_UNSET_KEY")

	missingPath := filepath.Join(t.TempDir(), "does-not-exist")
	cfg := Config{
		DefaultProvider: "ghost",
		Providers: []ProviderConfig{
			{
				Name:    "needs-key",
				BaseURL: "https://needs-key.example",
				Auth:    AuthConfig{Type: AuthTypeAPIKey, APIKeyEnv: "TAU_TEST_UNSET_KEY"},
			},
			{Name: "broken", BaseURL: "", Auth: AuthConfig{Type: AuthTypeNone}}, // error: missing base_url
		},
		ModelModes: map[string]ModeConfig{
			"fast": {Provider: "ghost", Model: "m"},
		},
		Plugins: map[string]map[string]any{
			"my-plugin": {"path": missingPath, "endpoint": "https://x.example"},
		},
	}

	issues := CheckAll(cfg)
	var errs, warnings []ConfigIssue
	for _, issue := range issues {
		switch issue.Severity {
		case IssueSeverityError:
			errs = append(errs, issue)
		case IssueSeverityWarning:
			warnings = append(warnings, issue)
		default:
			t.Errorf("unexpected severity %q", issue.Severity)
		}
	}

	if len(errs) != 1 || errs[0].Message != `provider "broken" base_url is required` {
		t.Errorf("error issues = %+v, want the single base_url error", errs)
	}

	warningTexts := make([]string, len(warnings))
	for i, w := range warnings {
		warningTexts[i] = w.Message
	}
	wantWarnings := []string{
		`provider "needs-key" api_key_env TAU_TEST_UNSET_KEY is not set in the environment`,
		`model_mode "fast" references provider "ghost" which is not in the providers list`,
		`default_provider "ghost" is not in the providers list`,
		"plugins.my-plugin.path points to \"" + missingPath + "\" which does not exist",
	}
	if strings.Join(warningTexts, "\n") != strings.Join(wantWarnings, "\n") {
		t.Errorf("warnings =\n%s\nwant:\n%s", strings.Join(warningTexts, "\n"), strings.Join(wantWarnings, "\n"))
	}
}

func TestCheckAllNoIssuesForCleanConfig(t *testing.T) {
	t.Setenv("TAU_TEST_SET_KEY", "secret")
	cfg := Config{
		DefaultProvider: "local",
		Providers: []ProviderConfig{
			{
				Name:    "local",
				BaseURL: "http://localhost:11434",
				Auth:    AuthConfig{Type: AuthTypeAPIKey, APIKeyEnv: "TAU_TEST_SET_KEY"},
			},
		},
	}
	if issues := CheckAll(cfg); len(issues) != 0 {
		t.Fatalf("CheckAll() = %+v, want no issues", issues)
	}
}

func TestLoadConfigUnvalidatedReportsAllIssuesInsteadOfFirst(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)

	// Two independent validation errors: missing base_url AND bad updates mode.
	cfgYAML := "providers:\n  - name: broken\n    auth:\n      type: none\nupdates:\n  mode: bogus\n"
	if err := os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	// The validating loader still fails on the first error only.
	if _, err := LoadConfigFrom(projectDir); err == nil {
		t.Fatal("LoadConfigFrom() error = nil, want validation error")
	}

	// The unvalidated loader succeeds and CheckAll surfaces BOTH problems.
	cfg, err := LoadConfigUnvalidated()
	if err != nil {
		t.Fatalf("LoadConfigUnvalidated() error = %v, want nil", err)
	}
	errs := ValidateAll(cfg)
	if len(errs) != 2 {
		t.Fatalf("ValidateAll() returned %d errors, want 2: %v", len(errs), errs)
	}
	if errs[0].Error() != `provider "broken" base_url is required` {
		t.Errorf("errs[0] = %q, want base_url error", errs[0])
	}
	if !strings.Contains(errs[1].Error(), "unsupported mode") {
		t.Errorf("errs[1] = %q, want updates mode error", errs[1])
	}
}

// TestAutoCompactEffectiveReserve pins the reserve semantics: unset means the
// default headroom, an explicit 0 disables the reserve trigger, and a
// per-model override wins over the global reserve for that model alone.
func TestAutoCompactEffectiveReserve(t *testing.T) {
	var unset AutoCompactConfig
	// Built through YAML, the way a real config arrives.
	if err := yaml.Unmarshal([]byte("enabled: true\n"), &unset); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}

	var disabled AutoCompactConfig
	if err := yaml.Unmarshal([]byte("enabled: true\nreserve_tokens: 0\n"), &disabled); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}

	var overridden AutoCompactConfig
	if err := yaml.Unmarshal([]byte(`
enabled: true
reserve_tokens: 8192
model_overrides:
  openai/big: 400000
  openai/off: 0
`), &overridden); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}

	tests := []struct {
		name     string
		cfg      AutoCompactConfig
		provider string
		model    string
		want     int
		wantOK   bool
	}{
		{"unset uses the default reserve", unset, "deepseek", "flash", DefaultAutoCompactReserveTokens, true},
		{"explicit zero disables the reserve trigger", disabled, "deepseek", "flash", 0, false},
		{"global reserve applies to an unlisted model", overridden, "deepseek", "flash", 8192, true},
		{"override wins for its own model", overridden, "openai", "big", 400000, true},
		{"an override of zero disables it for that model", overridden, "openai", "off", 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := tc.cfg.EffectiveReserve(tc.provider, tc.model)
			if got != tc.want || ok != tc.wantOK {
				t.Errorf("EffectiveReserve(%q, %q) = (%d, %v), want (%d, %v)", tc.provider, tc.model, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

// TestCheckAllValidatesAutoCompactReserve covers the rejection cases and the
// "reserve leaves no room" warning tau config check has to report.
func TestCheckAllValidatesAutoCompactReserve(t *testing.T) {
	var cfg Config
	err := yaml.Unmarshal([]byte(`
auto_compact:
  enabled: true
  reserve_tokens: -5
  model_overrides:
    no-slash: 100
    deepseek/flash: -1
`), &cfg)
	if err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}

	msgs := make([]string, 0, 3)
	for _, issue := range CheckAll(cfg) {
		msgs = append(msgs, issue.Message)
	}
	joined := strings.Join(msgs, "\n")
	for _, want := range []string{
		"reserve_tokens: -5 is negative",
		`key "no-slash" must be provider/model`,
		`model_overrides["deepseek/flash"]: -1 is negative`,
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("CheckAll() issues missing %q; got:\n%s", want, joined)
		}
	}

	// A reserve that swallows a configured model's whole window is a warning,
	// because the reserve trigger would never find a threshold to fire at.
	var small Config
	err = yaml.Unmarshal([]byte(`
auto_compact:
  enabled: true
providers:
  - name: local
    base_url: https://localhost.test
    auth:
      type: none
    models:
      - id: tiny
        context_window: 8192
`), &small)
	if err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	var warned bool
	for _, issue := range CheckAll(small) {
		if issue.Severity == IssueSeverityWarning && strings.Contains(issue.Message, "leaves no room in local/tiny") {
			warned = true
		}
	}
	if !warned {
		t.Errorf("CheckAll() should warn that the default reserve leaves no room in a 8192-token window; got %+v", CheckAll(small))
	}
}

// TestLoadConfigMergesAutoCompactReserve checks local overrides for the reserve
// and per-model reserves reach the merged config.
func TestLoadConfigMergesAutoCompactReserve(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)
	if err := os.WriteFile(filepath.Join(configDir, "config.yaml"), []byte(`
providers:
  - name: deepseek
    base_url: https://api.deepseek.test
    auth:
      type: none
auto_compact:
  enabled: true
  reserve_tokens: 4096
  model_overrides:
    deepseek/flash: 2048
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, ".tau.yaml"), []byte(`
auto_compact:
  reserve_tokens: 1024
  model_overrides:
    openai/big: 200000
`), 0o600); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() error = %v", err)
	}
	if got, _ := cfg.AutoCompact.EffectiveReserve("deepseek", "flash"); got != 2048 {
		t.Errorf("global override lost: reserve for deepseek/flash = %d, want 2048", got)
	}
	if got, _ := cfg.AutoCompact.EffectiveReserve("openai", "big"); got != 200000 {
		t.Errorf("local override missing: reserve for openai/big = %d, want 200000", got)
	}
	if got, _ := cfg.AutoCompact.EffectiveReserve("other", "model"); got != 1024 {
		t.Errorf("local reserve should win: reserve = %d, want 1024", got)
	}
}

func TestConfigMarshalUnmarshalRoundTripDefaultReasoningEffortAndMessageMode(t *testing.T) {
	t.Parallel()

	in := Config{
		DefaultProvider:        "acme",
		DefaultModel:           "acme-reason",
		DefaultReasoningEffort: ReasoningEffortHigh,
		UI: UIConfig{
			Reasoning:     ReasoningFull,
			MessageMode:   MessageModeSteer,
			ShowReasoning: true,
		},
	}

	raw, err := yaml.Marshal(in)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}

	var out Config
	if err := yaml.Unmarshal(raw, &out); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if out.DefaultReasoningEffort != ReasoningEffortHigh {
		t.Errorf("DefaultReasoningEffort = %q, want %q", out.DefaultReasoningEffort, ReasoningEffortHigh)
	}
	if out.UI.MessageMode != MessageModeSteer {
		t.Errorf("UI.MessageMode = %q, want %q", out.UI.MessageMode, MessageModeSteer)
	}
	if out.UI.EffectiveMessageMode() != MessageModeSteer {
		t.Errorf("EffectiveMessageMode() = %q, want %q", out.UI.EffectiveMessageMode(), MessageModeSteer)
	}
}

func TestUIConfigEffectiveMessageMode(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"unset defaults to queue", ``, MessageModeQueue},
		{"explicit queue", "message_mode: queue\n", MessageModeQueue},
		{"explicit steer", "message_mode: steer\n", MessageModeSteer},
		{"case and space tolerant", "message_mode: ' STEER '\n", MessageModeSteer},
		{"unknown value falls back to queue", "message_mode: interrupt\n", MessageModeQueue},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var ui UIConfig
			if err := yaml.Unmarshal([]byte(tc.yaml), &ui); err != nil {
				t.Fatalf("Unmarshal() error = %v", err)
			}
			if got := ui.EffectiveMessageMode(); got != tc.want {
				t.Fatalf("EffectiveMessageMode() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestValidateDefaultReasoningEffortAndMessageMode(t *testing.T) {
	t.Parallel()

	for _, effort := range []string{"", ReasoningEffortAuto, ReasoningEffortLow, ReasoningEffortMedium, ReasoningEffortHigh} {
		cfg := Config{DefaultReasoningEffort: effort}
		if err := Validate(cfg); err != nil {
			t.Errorf("Validate(effort=%q) unexpected error = %v", effort, err)
		}
	}
	for _, mode := range []string{"", MessageModeQueue, MessageModeSteer} {
		cfg := Config{UI: UIConfig{MessageMode: mode}}
		if err := Validate(cfg); err != nil {
			t.Errorf("Validate(message_mode=%q) unexpected error = %v", mode, err)
		}
	}

	invalid := Config{
		DefaultReasoningEffort: "turbo",
		UI:                     UIConfig{MessageMode: "cancel"},
	}
	errs := ValidateAll(invalid)
	if len(errs) != 2 {
		t.Fatalf("ValidateAll() returned %d errors, want 2: %v", len(errs), errs)
	}
	if !strings.Contains(errs[0].Error(), "default_reasoning_effort") {
		t.Errorf("errs[0] = %q, want default_reasoning_effort error", errs[0])
	}
	if !strings.Contains(errs[1].Error(), "ui.message_mode") {
		t.Errorf("errs[1] = %q, want ui.message_mode error", errs[1])
	}
}

func TestLoadConfigMergesAndSyncsDefaultReasoningEffortAndMessageMode(t *testing.T) {
	configDir := t.TempDir()
	projectDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", configDir)
	globalPath := filepath.Join(configDir, "config.yaml")

	writeFile(t, globalPath, `default_provider: acme
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
`)

	// Sync should not stamp message_mode or default_reasoning_effort into an
	// existing config without them, and defaults must remain clean on reload.
	cfg, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() error = %v", err)
	}
	if cfg.DefaultReasoningEffort != "" {
		t.Errorf("DefaultReasoningEffort = %q, want empty", cfg.DefaultReasoningEffort)
	}
	if cfg.UI.EffectiveMessageMode() != MessageModeQueue {
		t.Errorf("EffectiveMessageMode() = %q, want %q", cfg.UI.EffectiveMessageMode(), MessageModeQueue)
	}
	synced, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if strings.Contains(string(synced), "message_mode") || strings.Contains(string(synced), "default_reasoning_effort") {
		t.Fatalf("syncConfigSchema unexpectedly stamped new optional keys:\n%s", synced)
	}

	// Global values survive, and local overrides win.
	writeFile(t, globalPath, `default_provider: acme
default_reasoning_effort: low
ui:
  message_mode: queue
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none
`)
	writeFile(t, filepath.Join(projectDir, ".tau.yaml"), `default_reasoning_effort: high
ui:
  message_mode: steer
`)
	merged, err := LoadConfigFrom(projectDir)
	if err != nil {
		t.Fatalf("LoadConfigFrom() merged error = %v", err)
	}
	if merged.DefaultReasoningEffort != ReasoningEffortHigh {
		t.Errorf("merged.DefaultReasoningEffort = %q, want %q", merged.DefaultReasoningEffort, ReasoningEffortHigh)
	}
	if merged.UI.EffectiveMessageMode() != MessageModeSteer {
		t.Errorf("merged.UI.EffectiveMessageMode() = %q, want %q", merged.UI.EffectiveMessageMode(), MessageModeSteer)
	}
}
