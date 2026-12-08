package config

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const localConfigName = ".tau.yaml"

// Config holds Tau user preferences loaded from global and project config files.
type Config struct {
	DefaultProvider string `yaml:"default_provider"`
	DefaultModel    string `yaml:"default_model"`
	// DefaultReasoningEffort sets the default thinking effort for models that
	// support reasoning ("auto", "low", "medium", or "high"). Empty falls back
	// to the model's default.
	DefaultReasoningEffort string           `yaml:"default_reasoning_effort,omitempty" json:"default_reasoning_effort,omitempty"`
	Providers              []ProviderConfig `yaml:"providers"`
	UI                     UIConfig         `yaml:"ui"`
	Debug                  bool             `yaml:"debug"`
	// Registry configures the plugin registry connection.
	Registry RegistryConfig `yaml:"registry"`
	// Plugins holds per-plugin config blocks (`plugins.<name>:`), passed through
	// to plugins via the HostService.GetConfig reverse RPC.
	Plugins map[string]map[string]any `yaml:"plugins"`
	// DisabledSkills lists skill names to exclude from the active catalog.
	DisabledSkills []string `yaml:"disabled_skills,omitempty"`
	// SkillPaths lists additional directories to scan for skills.
	SkillPaths []string `yaml:"skill_paths,omitempty"`
	// ModelModes maps tier names (e.g. "fast", "smart", "deep") to
	// concrete provider/model pairs. Keys are case-insensitive unique.
	ModelModes map[string]ModeConfig `yaml:"model_modes"`
	// Agents holds default limits and caps for agent processes.
	Agents AgentsConfig `yaml:"agents"`
	// Metrics configures observability export and tracking.
	Metrics     MetricsConfig     `yaml:"metrics"`
	AutoCompact AutoCompactConfig `yaml:"auto_compact"`
	// Codemode configures the codemode scripting tool.
	Codemode CodemodeConfig `yaml:"codemode"`
	// Updates configures background update check behaviour.
	Updates UpdatesConfig `yaml:"updates"`
}

// MetricsConfig controls observability export and session cost tracking.
type MetricsConfig struct {
	// Dir is the path where metrics JSONL files are written. Empty disables
	// file export. syncConfigSchema backfills this to MetricsDir() the first
	// time it finds it missing/empty in an existing config file, so file
	// export is on by default - set it explicitly to "" to opt back out.
	Dir string `yaml:"dir"`
	// Session enables always-on per-session cost and token aggregation.
	// When true, session summaries include cost metadata.
	Session bool `yaml:"session"`
	// TUI enables the TUI cost status bar widget. Ignored in headless mode.
	TUI bool `yaml:"tui"`
}

// UpdatesConfig controls automatic update check behaviour.
type UpdatesConfig struct {
	// Mode controls how update checks are performed:
	//   "warn" (default) – `tau update` works; tau may notify when an update is available
	//   "disabled" – no update checks (including manual `tau update`; dev builds are always excluded)
	//   "auto" (reserved) – accepted but behaves as "warn" with a logged warning; reserved for future background auto-update
	Mode string `yaml:"mode"`
}

// DefaultAutoCompactReserveTokens is the reply headroom the reserve trigger
// leaves when the config doesn't set one. 16384 matches the reserve pi uses.
const DefaultAutoCompactReserveTokens = 16384

// AutoCompactConfig controls automatic conversation-history compaction before
// an LLM request when the active session approaches the model context window.
type AutoCompactConfig struct {
	Enabled        bool    `yaml:"enabled"`
	ThresholdRatio float64 `yaml:"threshold_ratio,omitempty"`
	TargetRatio    float64 `yaml:"target_ratio,omitempty"`
	Model          string  `yaml:"model,omitempty"`

	// ReserveTokens is the absolute alternative to ThresholdRatio: compact
	// once the estimated request size passes the model's context window minus
	// this reserve. A ratio can't express "leave room for the largest reply
	// this model will produce", a reserve can. Unset means
	// DefaultAutoCompactReserveTokens; an explicit 0 disables the reserve
	// trigger and leaves the ratio in charge.
	ReserveTokens int `yaml:"reserve_tokens,omitempty" json:"reserve_tokens,omitempty"`
	// ModelOverrides is a per-model reserve keyed by "provider/model", so a
	// large-window model can keep a large reserve without shrinking the
	// trigger for smaller ones.
	ModelOverrides map[string]int `yaml:"model_overrides,omitempty" json:"model_overrides,omitempty"`

	enabledSet       bool
	reserveTokensSet bool
}

// WithReserveTokens returns a copy of the config with the reserve set
// explicitly, which is how a caller expresses "0 means the ratio only"
// outside YAML decoding (an unset reserve means
// DefaultAutoCompactReserveTokens).
func (c AutoCompactConfig) WithReserveTokens(tokens int) AutoCompactConfig {
	c.ReserveTokens = tokens
	c.reserveTokensSet = true
	return c
}

// EffectiveReserve returns the reply headroom to leave for provider/model and
// whether the reserve trigger applies at all. A per-model override wins over
// the global reserve; an override or global reserve of 0 disables the
// trigger, leaving the ratio in charge (unchanged behaviour).
func (c AutoCompactConfig) EffectiveReserve(provider, model string) (tokens int, ok bool) {
	if key := strings.TrimSpace(provider) + "/" + strings.TrimSpace(model); key != "/" {
		if override, found := c.ModelOverrides[key]; found {
			if override <= 0 {
				return 0, false
			}
			return override, true
		}
	}
	if !c.reserveTokensSet {
		return DefaultAutoCompactReserveTokens, true
	}
	if c.ReserveTokens <= 0 {
		return 0, false
	}
	return c.ReserveTokens, true
}

// ModeConfig maps a tier name to a concrete provider/model pair.
type ModeConfig struct {
	Provider string `yaml:"provider" json:"provider"`
	Model    string `yaml:"model" json:"model"`
}

// AgentsConfig holds default limits and caps for agent processes.
// Zero values mean "defer to the built-in defaults".
type AgentsConfig struct {
	// DefaultMaxDepth is the spawn-tree depth when a spec doesn't say
	// otherwise. Default 2 if unset.
	DefaultMaxDepth int `yaml:"default_max_depth" json:"default_max_depth"`
	// DepthCeiling is the hard maximum a spec may raise its depth to.
	// Default 4 if unset.
	DepthCeiling int `yaml:"depth_ceiling" json:"depth_ceiling"`
	// DefaultMaxTurns is the per-assigned-task turn cap when a spec
	// doesn't say otherwise. Default 30 if unset.
	DefaultMaxTurns int `yaml:"default_max_turns" json:"default_max_turns"`
	// DefaultTimeout is the per-assigned-task wall-clock limit when a
	// spec doesn't say otherwise. Default 10m if unset.
	DefaultTimeout time.Duration `yaml:"default_timeout" json:"default_timeout"`
	// CancelGrace is how long the parent waits after sending agent.cancel
	// before escalating to SIGTERM on the child's process group. Default
	// 5s if unset. See docs/specs/agents/02-spawning-and-lifecycle.md
	// (Tree-wide cancellation).
	CancelGrace time.Duration `yaml:"cancel_grace" json:"cancel_grace"`
	// KillGrace is how long the parent waits after SIGTERM before
	// escalating to SIGKILL on the child's process group. Default 5s if
	// unset.
	KillGrace time.Duration `yaml:"kill_grace" json:"kill_grace"`
	// MaxActiveChildren is the per-parent-instance concurrent active child
	// limit. Excess spawns are queued (if queue has room) or rejected.
	// Default 4 if unset. See docs/specs/agents/02-spawning-and-lifecycle.md
	// (Concurrency and resource ceilings).
	MaxActiveChildren int `yaml:"max_active_children" json:"max_active_children"`
	// MaxTotalChildren is the process-wide concurrent active child limit
	// across all agents in this OS process. Spawn is rejected immediately
	// when exceeded. Default 16 if unset.
	MaxTotalChildren int `yaml:"max_total_children" json:"max_total_children"`
	// MaxQueuedSpawns is the per-parent-instance spawn queue depth. Spawn
	// is rejected with "spawn queue full" when exceeded. Default 8 if
	// unset.
	MaxQueuedSpawns int `yaml:"max_queued_spawns" json:"max_queued_spawns"`
	// OrphanStaleAge bounds how long an instance row may sit with
	// ended_at IS NULL before the orphan sweep unconditionally closes it,
	// regardless of what the PID check finds - the backstop against a
	// hung or zombie process holding a row open forever. Default 24h if
	// unset. See docs/specs/agents/04-storage-and-sessions.md (Orphan
	// sweep: Stale-age bound).
	OrphanStaleAge time.Duration `yaml:"orphan_stale_age" json:"orphan_stale_age"`
}

func (a *AgentsConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawAgentsConfig struct {
		DefaultMaxDepth        int    `yaml:"default_max_depth"`
		DefaultMaxDepthCamel   int    `yaml:"defaultMaxDepth"`
		DepthCeiling           int    `yaml:"depth_ceiling"`
		DepthCeilingCamel      int    `yaml:"depthCeiling"`
		DefaultMaxTurns        int    `yaml:"default_max_turns"`
		DefaultMaxTurnsCamel   int    `yaml:"defaultMaxTurns"`
		DefaultTimeout         string `yaml:"default_timeout"`
		DefaultTimeoutCamel    string `yaml:"defaultTimeout"`
		CancelGrace            string `yaml:"cancel_grace"`
		CancelGraceCamel       string `yaml:"cancelGrace"`
		KillGrace              string `yaml:"kill_grace"`
		KillGraceCamel         string `yaml:"killGrace"`
		MaxActiveChildren      int    `yaml:"max_active_children"`
		MaxActiveChildrenCamel int    `yaml:"maxActiveChildren"`
		MaxTotalChildren       int    `yaml:"max_total_children"`
		MaxTotalChildrenCamel  int    `yaml:"maxTotalChildren"`
		MaxQueuedSpawns        int    `yaml:"max_queued_spawns"`
		MaxQueuedSpawnsCamel   int    `yaml:"maxQueuedSpawns"`
		OrphanStaleAge         string `yaml:"orphan_stale_age"`
		OrphanStaleAgeCamel    string `yaml:"orphanStaleAge"`
	}
	var raw rawAgentsConfig
	if err := value.Decode(&raw); err != nil {
		return err
	}
	a.DefaultMaxDepth = firstNonZero(raw.DefaultMaxDepth, raw.DefaultMaxDepthCamel)
	a.DepthCeiling = firstNonZero(raw.DepthCeiling, raw.DepthCeilingCamel)
	a.DefaultMaxTurns = firstNonZero(raw.DefaultMaxTurns, raw.DefaultMaxTurnsCamel)
	a.MaxActiveChildren = firstNonZero(raw.MaxActiveChildren, raw.MaxActiveChildrenCamel)
	a.MaxTotalChildren = firstNonZero(raw.MaxTotalChildren, raw.MaxTotalChildrenCamel)
	a.MaxQueuedSpawns = firstNonZero(raw.MaxQueuedSpawns, raw.MaxQueuedSpawnsCamel)
	if timeout := firstNonEmpty(raw.DefaultTimeout, raw.DefaultTimeoutCamel); timeout != "" {
		d, err := time.ParseDuration(timeout)
		if err != nil {
			return fmt.Errorf("agents.default_timeout: %w", err)
		}
		a.DefaultTimeout = d
	}
	if grace := firstNonEmpty(raw.CancelGrace, raw.CancelGraceCamel); grace != "" {
		d, err := time.ParseDuration(grace)
		if err != nil {
			return fmt.Errorf("agents.cancel_grace: %w", err)
		}
		a.CancelGrace = d
	}
	if grace := firstNonEmpty(raw.KillGrace, raw.KillGraceCamel); grace != "" {
		d, err := time.ParseDuration(grace)
		if err != nil {
			return fmt.Errorf("agents.kill_grace: %w", err)
		}
		a.KillGrace = d
	}
	if age := firstNonEmpty(raw.OrphanStaleAge, raw.OrphanStaleAgeCamel); age != "" {
		d, err := time.ParseDuration(age)
		if err != nil {
			return fmt.Errorf("agents.orphan_stale_age: %w", err)
		}
		a.OrphanStaleAge = d
	}
	return nil
}

// DefaultAgentsConfig returns the built-in defaults when nothing is
// configured. These are applied at resolve time, not at load time, so
// zero values in the parsed config mean "use the defaults".
func DefaultAgentsConfig() AgentsConfig {
	return AgentsConfig{
		DefaultMaxDepth:   2,
		DepthCeiling:      4,
		DefaultMaxTurns:   30,
		DefaultTimeout:    10 * time.Minute,
		CancelGrace:       5 * time.Second,
		KillGrace:         5 * time.Second,
		MaxActiveChildren: 4,
		MaxTotalChildren:  16,
		MaxQueuedSpawns:   8,
		OrphanStaleAge:    24 * time.Hour,
	}
}

func (c *AutoCompactConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawAutoCompactConfig struct {
		Enabled             *bool   `yaml:"enabled"`
		ThresholdRatio      float64 `yaml:"threshold_ratio"`
		ThresholdRatioCamel float64 `yaml:"thresholdRatio"`
		TargetRatio         float64 `yaml:"target_ratio"`
		TargetRatioCamel    float64 `yaml:"targetRatio"`
		Model               string  `yaml:"model"`
		// Pointers so an explicit `reserve_tokens: 0` (disable the reserve
		// trigger) is distinguishable from the key being absent (use the
		// default reserve).
		ReserveTokens       *int           `yaml:"reserve_tokens"`
		ReserveTokensCamel  *int           `yaml:"reserveTokens"`
		ModelOverrides      map[string]int `yaml:"model_overrides"`
		ModelOverridesCamel map[string]int `yaml:"modelOverrides"`
	}
	var raw rawAutoCompactConfig
	if err := value.Decode(&raw); err != nil {
		return err
	}
	if raw.Enabled != nil {
		c.Enabled = *raw.Enabled
		c.enabledSet = true
	}
	c.ThresholdRatio = firstNonZeroFloat(raw.ThresholdRatio, raw.ThresholdRatioCamel)
	c.TargetRatio = firstNonZeroFloat(raw.TargetRatio, raw.TargetRatioCamel)
	c.Model = strings.TrimSpace(raw.Model)
	if raw.ReserveTokens != nil {
		c.ReserveTokens = *raw.ReserveTokens
		c.reserveTokensSet = true
	} else if raw.ReserveTokensCamel != nil {
		c.ReserveTokens = *raw.ReserveTokensCamel
		c.reserveTokensSet = true
	}
	if len(raw.ModelOverrides) > 0 {
		c.ModelOverrides = raw.ModelOverrides
	} else if len(raw.ModelOverridesCamel) > 0 {
		c.ModelOverrides = raw.ModelOverridesCamel
	}
	return nil
}

// RegistryConfig configures the plugin registry connection.
type RegistryConfig struct {
	URL   string `yaml:"url" json:"url"`
	Token string `yaml:"token" json:"token,omitempty"`
}

// DO NOT add exported YAML-tagged fields to Config without also adding them
// to rawConfig. TestConfigStructParityRoundTrip (config_parity_test.go)
// decodes a YAML literal and then walks Config via reflection to assert
// every exported YAML-tagged field is non-zero; a field missing from
// rawConfig decodes to its zero value and the test catches that directly,
// with no separate checklist to keep in sync.
func (c *Config) UnmarshalYAML(value *yaml.Node) error {
	type rawConfig struct {
		DefaultProvider        string                    `yaml:"default_provider"`
		DefaultModel           string                    `yaml:"default_model"`
		DefaultReasoningEffort string                    `yaml:"default_reasoning_effort"`
		Providers              yaml.Node                 `yaml:"providers"`
		ModelModes             map[string]ModeConfig     `yaml:"model_modes"`
		Agents                 AgentsConfig              `yaml:"agents"`
		UI                     UIConfig                  `yaml:"ui"`
		Debug                  bool                      `yaml:"debug"`
		Registry               RegistryConfig            `yaml:"registry"`
		Plugins                map[string]map[string]any `yaml:"plugins"`
		DisabledSkills         []string                  `yaml:"disabled_skills"`
		SkillPaths             []string                  `yaml:"skill_paths"`
		Metrics                MetricsConfig             `yaml:"metrics"`
		AutoCompact            AutoCompactConfig         `yaml:"auto_compact"`
		Codemode               CodemodeConfig            `yaml:"codemode"`
		Updates                UpdatesConfig             `yaml:"updates"`
	}
	var raw rawConfig
	if err := value.Decode(&raw); err != nil {
		return err
	}
	c.DefaultProvider = raw.DefaultProvider
	c.DefaultModel = raw.DefaultModel
	c.DefaultReasoningEffort = raw.DefaultReasoningEffort
	c.ModelModes = normalizeModelModesKeys(raw.ModelModes)
	c.Agents = raw.Agents
	c.UI = raw.UI
	c.Debug = raw.Debug
	c.Registry = raw.Registry
	c.Plugins = raw.Plugins
	c.DisabledSkills = raw.DisabledSkills
	c.SkillPaths = raw.SkillPaths
	c.Metrics = raw.Metrics
	c.AutoCompact = raw.AutoCompact
	c.Codemode = raw.Codemode
	c.Updates = raw.Updates
	if raw.Providers.Kind != 0 {
		providers, err := decodeProviders(raw.Providers)
		if err != nil {
			return err
		}
		c.Providers = providers
	}
	return nil
}

// Default reasoning effort levels for the default_reasoning_effort config key.
const (
	ReasoningEffortAuto   = "auto"
	ReasoningEffortLow    = "low"
	ReasoningEffortMedium = "medium"
	ReasoningEffortHigh   = "high"
)

// UIConfig controls terminal UI observability and presentation.
type UIConfig struct {
	// Reasoning selects how tui2 shows model reasoning: "peek" (a live
	// tail while a turn runs, collapsed in scrollback), "full" (the whole
	// trace inline) or "off". Empty falls back to ShowReasoning.
	Reasoning string `yaml:"reasoning,omitempty" json:"reasoning,omitempty"`
	// MessageMode controls what Enter does while a turn is running: "queue"
	// (default, send after the current turn finishes) or "steer" (inject
	// mid-turn before the next tool or model step).
	MessageMode               string `yaml:"message_mode,omitempty" json:"message_mode,omitempty"`
	ShowReasoning             bool   `yaml:"show_reasoning" json:"show_reasoning"`
	ToolCallsDefaultCollapsed bool   `yaml:"tool_calls_default_collapsed" json:"tool_calls_default_collapsed"`

	showReasoningSet             bool
	toolCallsDefaultCollapsedSet bool
}

// Reasoning display modes for UIConfig.Reasoning.
const (
	ReasoningPeek = "peek"
	ReasoningFull = "full"
	ReasoningOff  = "off"
)

// Mid-turn Enter modes for the ui.message_mode config key.
const (
	MessageModeQueue = "queue"
	MessageModeSteer = "steer"
)

// EffectiveMessageMode resolves the effective mid-turn message mode.
// Defaults to MessageModeQueue when unset or unrecognized.
func (u UIConfig) EffectiveMessageMode() string {
	switch m := strings.ToLower(strings.TrimSpace(u.MessageMode)); m {
	case MessageModeQueue, MessageModeSteer:
		return m
	default:
		return MessageModeQueue
	}
}

// ReasoningMode resolves the effective reasoning display mode. An explicit
// Reasoning value wins; otherwise an explicit show_reasoning: false means
// off, and everything else defaults to peek.
func (c UIConfig) ReasoningMode() string {
	switch m := strings.ToLower(strings.TrimSpace(c.Reasoning)); m {
	case ReasoningPeek, ReasoningFull, ReasoningOff:
		return m
	}
	if c.showReasoningSet && !c.ShowReasoning {
		return ReasoningOff
	}
	return ReasoningPeek
}

func (c *UIConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawUIConfig struct {
		Reasoning                 string `yaml:"reasoning"`
		MessageMode               string `yaml:"message_mode"`
		ShowReasoning             *bool  `yaml:"show_reasoning"`
		ToolCallsDefaultCollapsed *bool  `yaml:"tool_calls_default_collapsed"`
	}
	var raw rawUIConfig
	if err := value.Decode(&raw); err != nil {
		return err
	}
	c.Reasoning = raw.Reasoning
	c.MessageMode = raw.MessageMode
	if raw.ShowReasoning != nil {
		c.ShowReasoning = *raw.ShowReasoning
		c.showReasoningSet = true
	}
	if raw.ToolCallsDefaultCollapsed != nil {
		c.ToolCallsDefaultCollapsed = *raw.ToolCallsDefaultCollapsed
		c.toolCallsDefaultCollapsedSet = true
	}
	return nil
}

// ProviderConfig describes an OpenAI-compatible chat provider.
type ProviderConfig struct {
	Name    string            `yaml:"name" json:"name"`
	Type    string            `yaml:"type,omitempty" json:"type,omitempty"`
	API     string            `yaml:"api,omitempty" json:"api,omitempty"`
	BaseURL string            `yaml:"base_url" json:"base_url"`
	Auth    AuthConfig        `yaml:"auth" json:"auth"`
	Headers map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	Models  []ModelConfig     `yaml:"models,omitempty" json:"models,omitempty"`
}

func (p *ProviderConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawProviderConfig struct {
		Name         string            `yaml:"name"`
		Type         string            `yaml:"type"`
		API          string            `yaml:"api"`
		BaseURL      string            `yaml:"base_url"`
		BaseURLCamel string            `yaml:"baseUrl"`
		Auth         AuthConfig        `yaml:"auth"`
		Headers      map[string]string `yaml:"headers"`
		APIKey       string            `yaml:"api_key"`
		APIKeyCamel  string            `yaml:"apiKey"`
		APIKeyEnv    string            `yaml:"api_key_env"`
		Models       modelConfigs      `yaml:"models"`
	}
	var raw rawProviderConfig
	if err := value.Decode(&raw); err != nil {
		return err
	}
	p.Name = raw.Name
	p.Type = raw.Type
	p.API = raw.API
	p.BaseURL = firstNonEmpty(raw.BaseURL, raw.BaseURLCamel)
	p.Auth = raw.Auth
	p.Headers = cleanStringMap(raw.Headers)
	p.Models = []ModelConfig(raw.Models)

	apiKey := firstNonEmpty(raw.APIKey, raw.APIKeyCamel)
	if strings.TrimSpace(apiKey) != "" {
		env, ok := envReference(apiKey)
		if !ok {
			return errors.New("top-level api_key/apiKey must reference an environment variable like $DEEPSEEK_API_KEY; use auth.api_key for literal secrets")
		}
		if strings.TrimSpace(p.Auth.Type) == "" {
			p.Auth.Type = AuthTypeAPIKey
		}
		p.Auth.APIKeyEnv = env
	}
	if strings.TrimSpace(raw.APIKeyEnv) != "" {
		if strings.TrimSpace(p.Auth.Type) == "" {
			p.Auth.Type = AuthTypeAPIKey
		}
		p.Auth.APIKeyEnv = raw.APIKeyEnv
	}
	return nil
}

// AuthConfig describes how Tau obtains a bearer token for a provider.
type AuthConfig struct {
	Type            string `yaml:"type" json:"type"`
	APIKeyEnv       string `yaml:"api_key_env" json:"api_key_env,omitempty"`
	APIKey          string `yaml:"api_key" json:"api_key,omitempty"`
	AuthorizeURL    string `yaml:"authorize_url" json:"authorize_url,omitempty"`
	TokenURL        string `yaml:"token_url" json:"token_url,omitempty"`
	ClientID        string `yaml:"client_id" json:"client_id,omitempty"`
	IDP             string `yaml:"idp" json:"idp,omitempty"`
	TokenAuthMethod string `yaml:"token_auth_method" json:"token_auth_method,omitempty"`
}

func (a *AuthConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawAuthConfig struct {
		Type                 string `yaml:"type"`
		APIKeyEnv            string `yaml:"api_key_env"`
		APIKeyEnvCamel       string `yaml:"apiKeyEnv"`
		APIKey               string `yaml:"api_key"`
		APIKeyCamel          string `yaml:"apiKey"`
		AuthorizeURL         string `yaml:"authorize_url"`
		AuthorizeURLCamel    string `yaml:"authorizeUrl"`
		TokenURL             string `yaml:"token_url"`
		TokenURLCamel        string `yaml:"tokenUrl"`
		ClientID             string `yaml:"client_id"`
		ClientIDCamel        string `yaml:"clientId"`
		IDP                  string `yaml:"idp"`
		TokenAuthMethod      string `yaml:"token_auth_method"`
		TokenAuthMethodCamel string `yaml:"tokenAuthMethod"`
	}
	var raw rawAuthConfig
	if err := value.Decode(&raw); err != nil {
		return err
	}
	a.Type = raw.Type
	a.APIKeyEnv = firstNonEmpty(raw.APIKeyEnv, raw.APIKeyEnvCamel)
	a.APIKey = firstNonEmpty(raw.APIKey, raw.APIKeyCamel)
	a.AuthorizeURL = firstNonEmpty(raw.AuthorizeURL, raw.AuthorizeURLCamel)
	a.TokenURL = firstNonEmpty(raw.TokenURL, raw.TokenURLCamel)
	a.ClientID = firstNonEmpty(raw.ClientID, raw.ClientIDCamel)
	a.IDP = raw.IDP
	a.TokenAuthMethod = firstNonEmpty(raw.TokenAuthMethod, raw.TokenAuthMethodCamel)
	return nil
}

// ModelConfig stores optional configured model metadata for a provider.
type ModelConfig struct {
	ID               string   `yaml:"id" json:"id"`
	Name             string   `yaml:"name,omitempty" json:"name,omitempty"`
	URL              string   `yaml:"url,omitempty" json:"url,omitempty"`
	ContextWindow    int      `yaml:"context_window,omitempty" json:"context_window,omitempty"`
	DefaultMaxTokens int      `yaml:"default_max_tokens,omitempty" json:"default_max_tokens,omitempty"`
	MaxTokens        int      `yaml:"max_tokens,omitempty" json:"max_tokens,omitempty"`
	Input            []string `yaml:"input,omitempty" json:"input,omitempty"`
	Reasoning        bool     `yaml:"reasoning,omitempty" json:"reasoning,omitempty"`
	ReasoningEffort  string   `yaml:"reasoning_effort,omitempty" json:"reasoning_effort,omitempty"`
	// ReasoningEfforts are the effort levels the model accepts (from models.dev
	// reasoning_options), e.g. [low medium high]. Empty when the model exposes
	// no selectable effort (reasoning is fixed) or isn't a reasoning model.
	ReasoningEfforts []string `yaml:"reasoning_efforts,omitempty" json:"reasoning_efforts,omitempty"`
	// ReasoningBudgetMax is the ceiling (in tokens) used to compute
	// budget-based effort levels for reasoning models that don't
	// advertise explicit effort-type options. Zero means not applicable.
	ReasoningBudgetMax int            `json:"reasoning_budget_max,omitempty"`
	Thinking           ThinkingConfig `yaml:"thinking,omitempty" json:"thinking"`
	Cost               CostConfig     `yaml:"cost,omitempty" json:"cost"`
	Compat             CompatConfig   `yaml:"compat,omitempty" json:"compat"`
}

// SupportsInputModality reports whether the model accepts the given input
// modality (e.g. "image", "text", "pdf"). known is false when the model's
// input modalities are unknown (empty list) - callers should fail open in
// that case rather than guessing.
func (m *ModelConfig) SupportsInputModality(modality string) (supported, known bool) {
	if len(m.Input) == 0 {
		return false, false
	}
	for _, in := range m.Input {
		if strings.EqualFold(strings.TrimSpace(in), modality) {
			return true, true
		}
	}
	return false, true
}

// rawModelConfig is the YAML wire form of ModelConfig, carrying both kebab-case
// and camelCase spellings of every field.
type rawModelConfig struct {
	ID                                               string            `yaml:"id"`
	Name                                             string            `yaml:"name"`
	URL                                              string            `yaml:"url"`
	ContextWindow                                    int               `yaml:"context_window"`
	ContextWindowCamel                               int               `yaml:"contextWindow"`
	DefaultMaxTokens                                 int               `yaml:"default_max_tokens"`
	DefaultMaxTokensCamel                            int               `yaml:"defaultMaxTokens"`
	MaxTokens                                        int               `yaml:"max_tokens"`
	MaxTokensCamel                                   int               `yaml:"maxTokens"`
	Input                                            []string          `yaml:"input"`
	Reasoning                                        bool              `yaml:"reasoning"`
	CanReason                                        bool              `yaml:"can_reason"`
	CanReasonCamel                                   bool              `yaml:"canReason"`
	ReasoningEfforts                                 []string          `yaml:"reasoning_efforts"`
	ReasoningEffortsCamel                            []string          `yaml:"reasoningEfforts"`
	Thinking                                         ThinkingConfig    `yaml:"thinking"`
	ReasoningEffort                                  string            `yaml:"reasoning_effort"`
	ReasoningEffortCamel                             string            `yaml:"reasoningEffort"`
	Cost                                             CostConfig        `yaml:"cost"`
	Compat                                           CompatConfig      `yaml:"compat"`
	MaxTokensField                                   string            `yaml:"max_tokens_field"`
	MaxTokensFieldCamel                              string            `yaml:"maxTokensField"`
	SupportsToolChoice                               *bool             `yaml:"supports_tool_choice"`
	SupportsToolChoiceCamel                          *bool             `yaml:"supportsToolChoice"`
	RequiresAssistantContentForToolCalls             bool              `yaml:"requires_assistant_content_for_tool_calls"`
	RequiresAssistantContentForToolCallsCamel        bool              `yaml:"requiresAssistantContentForToolCalls"`
	RequiresReasoningContentForToolCalls             bool              `yaml:"requires_reasoning_content_for_tool_calls"`
	RequiresReasoningContentForToolCallsCamel        bool              `yaml:"requiresReasoningContentForToolCalls"`
	RequiresReasoningContentOnAssistantMessages      bool              `yaml:"requires_reasoning_content_on_assistant_messages"`
	RequiresReasoningContentOnAssistantMessagesCamel bool              `yaml:"requiresReasoningContentOnAssistantMessages"`
	ThinkingFormat                                   string            `yaml:"thinking_format"`
	ThinkingFormatCamel                              string            `yaml:"thinkingFormat"`
	ReasoningEffortMap                               map[string]string `yaml:"reasoning_effort_map"`
	ReasoningEffortMapCamel                          map[string]string `yaml:"reasoningEffortMap"`
	ExtraBody                                        map[string]any    `yaml:"extra_body"`
	ExtraBodyCamel                                   map[string]any    `yaml:"extraBody"`
}

func (m *ModelConfig) UnmarshalYAML(value *yaml.Node) error {
	var raw rawModelConfig
	if err := value.Decode(&raw); err != nil {
		return err
	}
	m.applyRaw(raw)
	return nil
}

// applyRaw copies the decoded wire form onto m, preferring the kebab-case
// spelling and falling back to the camelCase one.
func (m *ModelConfig) applyRaw(raw rawModelConfig) {
	m.ID = raw.ID
	m.Name = raw.Name
	m.URL = raw.URL
	m.ContextWindow = firstNonZero(raw.ContextWindow, raw.ContextWindowCamel)
	m.DefaultMaxTokens = firstNonZero(raw.DefaultMaxTokens, raw.DefaultMaxTokensCamel)
	m.MaxTokens = firstNonZero(raw.MaxTokens, raw.MaxTokensCamel)
	m.Input = append([]string(nil), raw.Input...)
	m.Reasoning = raw.Reasoning || raw.CanReason || raw.CanReasonCamel
	if efforts := firstNonEmptyStringSlice(raw.ReasoningEfforts, raw.ReasoningEffortsCamel); efforts != nil {
		m.ReasoningEfforts = append([]string(nil), efforts...)
	}
	m.Thinking = raw.Thinking
	m.ReasoningEffort = firstNonEmpty(raw.ReasoningEffort, raw.ReasoningEffortCamel)
	m.Cost = raw.Cost
	m.applyCompat(raw)
}

// applyCompat merges the compat fields from the wire form into m.Compat.
func (m *ModelConfig) applyCompat(raw rawModelConfig) {
	m.Compat = raw.Compat
	if field := firstNonEmpty(raw.MaxTokensField, raw.MaxTokensFieldCamel); field != "" {
		m.Compat.MaxTokensField = field
	}
	if supportsToolChoice := firstNonNilBool(raw.SupportsToolChoice, raw.SupportsToolChoiceCamel); supportsToolChoice != nil {
		m.Compat.SupportsToolChoice = supportsToolChoice
	}
	m.Compat.RequiresAssistantContentForToolCalls = m.Compat.RequiresAssistantContentForToolCalls ||
		raw.RequiresAssistantContentForToolCalls ||
		raw.RequiresAssistantContentForToolCallsCamel
	m.Compat.RequiresReasoningContentForToolCalls = m.Compat.RequiresReasoningContentForToolCalls ||
		raw.RequiresReasoningContentForToolCalls ||
		raw.RequiresReasoningContentForToolCallsCamel
	m.Compat.RequiresReasoningContentOnAssistantMessages = m.Compat.RequiresReasoningContentOnAssistantMessages ||
		raw.RequiresReasoningContentOnAssistantMessages ||
		raw.RequiresReasoningContentOnAssistantMessagesCamel
	if format := firstNonEmpty(raw.ThinkingFormat, raw.ThinkingFormatCamel); format != "" {
		m.Compat.ThinkingFormat = format
	}
	if effortMap := firstNonNilStringMap(raw.ReasoningEffortMap, raw.ReasoningEffortMapCamel); effortMap != nil {
		m.Compat.ReasoningEffortMap = effortMap
	}
	if extraBody := firstNonNilAnyMap(raw.ExtraBody, raw.ExtraBodyCamel); extraBody != nil {
		m.Compat.ExtraBody = extraBody
	}
}

// ThinkingConfig stores provider-specific thinking controls without applying them.
type ThinkingConfig struct {
	MinLevel string `yaml:"min_level,omitempty" json:"min_level,omitempty"`
	MaxLevel string `yaml:"max_level,omitempty" json:"max_level,omitempty"`
	Mode     string `yaml:"mode,omitempty" json:"mode,omitempty"`
}

func (t *ThinkingConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawThinkingConfig struct {
		MinLevel      string `yaml:"min_level"`
		MinLevelCamel string `yaml:"minLevel"`
		MaxLevel      string `yaml:"max_level"`
		MaxLevelCamel string `yaml:"maxLevel"`
		Mode          string `yaml:"mode"`
	}
	var raw rawThinkingConfig
	if err := value.Decode(&raw); err != nil {
		return err
	}
	t.MinLevel = firstNonEmpty(raw.MinLevel, raw.MinLevelCamel)
	t.MaxLevel = firstNonEmpty(raw.MaxLevel, raw.MaxLevelCamel)
	t.Mode = raw.Mode
	return nil
}

// CostConfig stores optional per-token pricing metadata.
type CostConfig struct {
	Input      float64 `yaml:"input,omitempty" json:"input,omitempty"`
	Output     float64 `yaml:"output,omitempty" json:"output,omitempty"`
	CacheRead  float64 `yaml:"cache_read,omitempty" json:"cache_read,omitempty"`
	CacheWrite float64 `yaml:"cache_write,omitempty" json:"cache_write,omitempty"`
}

func (c *CostConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawCostConfig struct {
		Input           float64 `yaml:"input"`
		Output          float64 `yaml:"output"`
		CacheRead       float64 `yaml:"cache_read"`
		CacheReadCamel  float64 `yaml:"cacheRead"`
		CacheWrite      float64 `yaml:"cache_write"`
		CacheWriteCamel float64 `yaml:"cacheWrite"`
	}
	var raw rawCostConfig
	if err := value.Decode(&raw); err != nil {
		return err
	}
	c.Input = raw.Input
	c.Output = raw.Output
	c.CacheRead = firstNonZeroFloat(raw.CacheRead, raw.CacheReadCamel)
	c.CacheWrite = firstNonZeroFloat(raw.CacheWrite, raw.CacheWriteCamel)
	return nil
}

// CompatConfig stores provider/model compatibility metadata for request shaping.
type CompatConfig struct {
	MaxTokensField                              string            `yaml:"max_tokens_field,omitempty" json:"max_tokens_field,omitempty"`
	SupportsDeveloperRole                       *bool             `yaml:"supports_developer_role,omitempty" json:"supports_developer_role,omitempty"`
	SupportsReasoningEffort                     bool              `yaml:"supports_reasoning_effort,omitempty" json:"supports_reasoning_effort,omitempty"`
	SupportsToolChoice                          *bool             `yaml:"supports_tool_choice,omitempty" json:"supports_tool_choice,omitempty"`
	RequiresAssistantContentForToolCalls        bool              `yaml:"requires_assistant_content_for_tool_calls,omitempty" json:"requires_assistant_content_for_tool_calls,omitempty"`
	RequiresReasoningContentForToolCalls        bool              `yaml:"requires_reasoning_content_for_tool_calls,omitempty" json:"requires_reasoning_content_for_tool_calls,omitempty"`
	RequiresReasoningContentOnAssistantMessages bool              `yaml:"requires_reasoning_content_on_assistant_messages,omitempty" json:"requires_reasoning_content_on_assistant_messages,omitempty"`
	ThinkingFormat                              string            `yaml:"thinking_format,omitempty" json:"thinking_format,omitempty"`
	ReasoningEffortMap                          map[string]string `yaml:"reasoning_effort_map,omitempty" json:"reasoning_effort_map,omitempty"`
	ExtraBody                                   map[string]any    `yaml:"extra_body,omitempty" json:"extra_body,omitempty"`
}

func (c *CompatConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawCompatConfig struct {
		MaxTokensField                                   string            `yaml:"max_tokens_field"`
		MaxTokensFieldCamel                              string            `yaml:"maxTokensField"`
		SupportsDeveloperRole                            *bool             `yaml:"supports_developer_role"`
		SupportsDeveloperRoleCamel                       *bool             `yaml:"supportsDeveloperRole"`
		SupportsReasoningEffort                          bool              `yaml:"supports_reasoning_effort"`
		SupportsReasoningEffortCamel                     bool              `yaml:"supportsReasoningEffort"`
		SupportsToolChoice                               *bool             `yaml:"supports_tool_choice"`
		SupportsToolChoiceCamel                          *bool             `yaml:"supportsToolChoice"`
		RequiresAssistantContentForToolCalls             bool              `yaml:"requires_assistant_content_for_tool_calls"`
		RequiresAssistantContentForToolCallsCamel        bool              `yaml:"requiresAssistantContentForToolCalls"`
		RequiresReasoningContentForToolCalls             bool              `yaml:"requires_reasoning_content_for_tool_calls"`
		RequiresReasoningContentForToolCallsCamel        bool              `yaml:"requiresReasoningContentForToolCalls"`
		RequiresReasoningContentOnAssistantMessages      bool              `yaml:"requires_reasoning_content_on_assistant_messages"`
		RequiresReasoningContentOnAssistantMessagesCamel bool              `yaml:"requiresReasoningContentOnAssistantMessages"`
		ThinkingFormat                                   string            `yaml:"thinking_format"`
		ThinkingFormatCamel                              string            `yaml:"thinkingFormat"`
		ReasoningEffortMap                               map[string]string `yaml:"reasoning_effort_map"`
		ReasoningEffortMapCamel                          map[string]string `yaml:"reasoningEffortMap"`
		ExtraBody                                        map[string]any    `yaml:"extra_body"`
		ExtraBodyCamel                                   map[string]any    `yaml:"extraBody"`
	}
	var raw rawCompatConfig
	if err := value.Decode(&raw); err != nil {
		return err
	}
	c.MaxTokensField = firstNonEmpty(raw.MaxTokensField, raw.MaxTokensFieldCamel)
	c.SupportsDeveloperRole = firstNonNilBool(raw.SupportsDeveloperRole, raw.SupportsDeveloperRoleCamel)
	c.SupportsReasoningEffort = raw.SupportsReasoningEffort || raw.SupportsReasoningEffortCamel
	c.SupportsToolChoice = firstNonNilBool(raw.SupportsToolChoice, raw.SupportsToolChoiceCamel)
	c.RequiresAssistantContentForToolCalls = raw.RequiresAssistantContentForToolCalls || raw.RequiresAssistantContentForToolCallsCamel
	c.RequiresReasoningContentForToolCalls = raw.RequiresReasoningContentForToolCalls || raw.RequiresReasoningContentForToolCallsCamel
	c.RequiresReasoningContentOnAssistantMessages = raw.RequiresReasoningContentOnAssistantMessages || raw.RequiresReasoningContentOnAssistantMessagesCamel
	c.ThinkingFormat = firstNonEmpty(raw.ThinkingFormat, raw.ThinkingFormatCamel)
	c.ReasoningEffortMap = firstNonNilStringMap(raw.ReasoningEffortMap, raw.ReasoningEffortMapCamel)
	c.ExtraBody = firstNonNilAnyMap(raw.ExtraBody, raw.ExtraBodyCamel)
	return nil
}

const (
	AuthTypeAPIKey    = "api_key"
	AuthTypeNone      = "none"
	AuthTypeOAuthPKCE = "oauth_pkce"

	// TokenAuthMethodPost sends client_id in the form body (standard OAuth 2.0, default).
	TokenAuthMethodPost = "post"
	// TokenAuthMethodBasic sends client_id and client_secret via HTTP Basic auth.
	TokenAuthMethodBasic = "basic"
)

// Dir returns the Tau configuration directory.
func Dir() string {
	return configDir()
}

// GlobalPath returns the global Tau configuration file path.
func GlobalPath() string {
	return filepath.Join(configDir(), "config.yaml")
}

// LocalPath returns the project-local Tau configuration file path for cwd.
func LocalPath(cwd string) string {
	if strings.TrimSpace(cwd) == "" {
		cwd, _ = os.Getwd()
	}
	return filepath.Join(cwd, localConfigName)
}

// SessionsDir returns the directory where session JSONL exports are stored.
func SessionsDir() string {
	return filepath.Join(Dir(), "sessions")
}

// SessionsDBPath returns the path to the SQLite session store.
func SessionsDBPath() string {
	return filepath.Join(Dir(), "sessions.db")
}

// WorkspaceIndexDir returns the directory containing language-neutral
// codesearch sidecars, one per workspace root.
func WorkspaceIndexDir() string {
	return filepath.Join(Dir(), "indexes")
}

// WorkspaceIndexDBPath returns the SQLite lifecycle metadata database for
// workspace indexes. Posting data remains in mmap-friendly sidecar files.
func WorkspaceIndexDBPath() string {
	return filepath.Join(Dir(), "workspace-indexes.db")
}

// MetricsDir returns the default directory for metrics.jsonl export - used
// by syncConfigSchema to backfill MetricsConfig.Dir when it's missing/empty
// in an existing config file.
func MetricsDir() string {
	return filepath.Join(Dir(), "metrics")
}

// ModelsCatalogPath returns the path of the persisted models.dev catalog. It
// is written by a successful `tau refresh` (or the TUI /refresh) and preferred
// over the embedded snapshot at startup when present, so the model picker sees
// freshly published models between releases.
func ModelsCatalogPath() string {
	return filepath.Join(Dir(), "models-catalog.json")
}

// ScheduleIntervalFromEnv returns the schedule interval from TAU_SCHEDULE_INTERVAL.
// Returns 0 if unset or invalid.
func ScheduleIntervalFromEnv() time.Duration {
	raw := os.Getenv("TAU_SCHEDULE_INTERVAL")
	if raw == "" {
		return 0
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0
	}
	return d
}

func configDir() string {
	if dir := os.Getenv("TAU_CONFIG_DIR"); dir != "" {
		return dir
	}
	dir, _ := os.UserConfigDir()
	return filepath.Join(dir, "tau")
}

// LoadConfig loads and merges global and project-local configuration.
func LoadConfig() (Config, error) {
	cwd, _ := os.Getwd()
	return LoadConfigFrom(cwd)
}

// LoadConfigFrom loads and merges global config and .tau.yaml from cwd,
// requiring at least one configured provider.
func LoadConfigFrom(cwd string) (Config, error) {
	return loadConfigFrom(cwd, true, true)
}

// LoadConfigAllowEmpty loads and merges configuration without requiring any
// providers. It is used by the provider-management layer, which supplements
// hand-written config with auto-detected and OAuth providers; an empty config
// is a valid starting point there rather than a fatal error.
func LoadConfigAllowEmpty() (Config, error) {
	cwd, _ := os.Getwd()
	return loadConfigFrom(cwd, false, true)
}

// LoadConfigUnvalidated loads and merges global and project-local config
// like LoadConfigAllowEmpty but WITHOUT running Validate, so callers such as
// `tau config check` can inspect a broken config and report every problem
// instead of failing on the first one.
func LoadConfigUnvalidated() (Config, error) {
	cwd, _ := os.Getwd()
	return loadConfigFrom(cwd, false, false)
}

func loadConfigFrom(cwd string, requireProviders, validate bool) (Config, error) {
	globalPath := GlobalPath()
	localPath := LocalPath(cwd)

	globalCfg, globalFound, err := readConfigFile(globalPath)
	if err != nil {
		return Config{}, err
	}
	if globalFound {
		if err := syncConfigSchema(globalPath); err != nil {
			slog.Warn("config: syncing schema defaults into config file", "path", globalPath, "err", err)
		}
	}
	localCfg, localFound, err := readConfigFile(localPath)
	if err != nil {
		return Config{}, err
	}
	cfg := mergeConfigs(globalCfg, localCfg)
	if !cfg.UI.showReasoningSet {
		cfg.UI.ShowReasoning = true
	}
	if len(cfg.Providers) == 0 && requireProviders {
		if !globalFound && !localFound {
			return Config{}, fmt.Errorf("no Tau providers configured; create %s or %s", globalPath, localPath)
		}
		return Config{}, fmt.Errorf("no Tau providers configured in %s or %s", globalPath, localPath)
	}
	if validate {
		if err := Validate(cfg); err != nil {
			return Config{}, err
		}
	}
	return cfg, nil
}

func readConfigFile(path string) (Config, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Config{}, false, nil
		}
		return Config{}, false, fmt.Errorf("read config %s: %w", path, err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return Config{}, true, nil
	}
	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return Config{}, true, fmt.Errorf("parse config %s: %w", path, err)
	}
	return cfg, true, nil
}

// schemaBlock is a top-level, struct-typed Config field: a named block of
// related settings (e.g. "metrics", "registry", "ui") as opposed to a
// scalar or a user-authored collection like providers/plugins.
type schemaBlock struct {
	key  string
	zero any
}

// defaultSchemaConfig returns the Config value used to seed missing top-level
// struct blocks in syncConfigSchema. Most fields keep their Go zero value so
// runtime defaults apply, while tri-state booleans whose effective default is
// true (such as UI.ShowReasoning) carry that default so schema sync does not
// stamp an explicit false that defeats loadConfigFrom on the next load.
func defaultSchemaConfig() Config {
	return Config{
		UI: UIConfig{
			ShowReasoning: true,
		},
	}
}

// schemaBlocks reflects over Config's fields to discover every top-level
// struct-typed block the current binary knows about, along with each
// block's default value encoded as a plain YAML-decodable value. Discovering
// blocks via reflection (rather than a hand-maintained list) means a newly
// added struct field on Config is picked up automatically the next time
// this runs, so the schema-sync stays correct without further changes here.
func schemaBlocks() []schemaBlock {
	defaults := defaultSchemaConfig()
	v := reflect.ValueOf(defaults)
	t := v.Type()
	blocks := make([]schemaBlock, 0, t.NumField())
	for field := range t.Fields() {
		if field.Type.Kind() != reflect.Struct {
			continue
		}
		key, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")
		if key == "" || key == "-" {
			continue
		}
		defaultVal := v.FieldByIndex(field.Index).Interface()
		encoded, err := yaml.Marshal(defaultVal)
		if err != nil {
			continue
		}
		var decoded any
		if err := yaml.Unmarshal(encoded, &decoded); err != nil {
			continue
		}
		blocks = append(blocks, schemaBlock{key: key, zero: decoded})
	}
	return blocks
}

// syncConfigSchema ensures the config file at path contains every top-level
// struct-typed block known to the current schema (e.g. "metrics",
// "registry", "ui"), adding any that are entirely missing with their
// zero-value defaults so the file's schema stays discoverable across Tau
// upgrades. It never touches a key that's already present, even if it's set
// to a zero value, and it never creates a file that doesn't exist or touches
// user-authored collections like providers/plugins. The one exception is
// metrics.dir (see backfillMetricsDirNode): an empty/missing dir there almost
// always means the block was auto-generated by an earlier run of this same
// function, at a time when this field had no non-zero default - not a user
// deliberately disabling metrics export - so it gets backfilled to
// MetricsDir(). It is a no-op if nothing is missing.
//
// Implementation note: rather than round-tripping the file through
// yaml.Unmarshal → yaml.Marshal (which silently destroys comments, key
// order, and formatting), the file is parsed as a yaml.Node tree and
// mutated in place. Only the missing top-level keys are appended, and
// backfillMetricsDirNode updates metrics.dir through the same setMappingString
// path that SaveDefaultProviderAndModel uses, so every other key, comment,
// and formatting choice in a hand-edited config survives untouched. The
// write is atomic (temp file + rename), matching the pattern already used by
// provider state.
func syncConfigSchema(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("read config %s: %w", path, err)
	}
	if strings.TrimSpace(string(data)) == "" {
		return nil
	}

	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("parse config %s: %w", path, err)
	}
	root := configMappingNode(&doc)

	changed := false
	for _, block := range schemaBlocks() {
		if mappingHasKey(root, block.key) {
			continue
		}
		valueNode, err := blockZeroNode(block.zero)
		if err != nil {
			return fmt.Errorf("build zero node for %s: %w", block.key, err)
		}
		root.Content = append(
			root.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: block.key},
			valueNode,
		)
		changed = true
	}
	if backfillMetricsDirNode(root) {
		changed = true
	}
	if !changed {
		return nil
	}

	out, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("marshal config %s: %w", path, err)
	}
	return atomicWriteFile(path, out, 0o644)
}

// mappingHasKey reports whether mapping contains key at the top level.
// Mapping keys live at even indices of mapping.Content (paired with their
// value at i+1), so we walk pairs rather than relying on the YAML decoder's
// own view.
func mappingHasKey(mapping *yaml.Node, key string) bool {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return true
		}
	}
	return false
}

// mappingChild returns the value node paired with key in mapping, or nil if
// key is not present. Use alongside mappingHasKey when the caller needs to
// inspect the value node (not just whether the key exists).
func mappingChild(mapping *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

// blockZeroNode renders a Go zero value (already YAML-decoded into any) as
// a single yaml.Node suitable for splicing into a parent mapping node. It
// round-trips through yaml.Marshal + yaml.Unmarshal so the encoder handles
// struct tag bookkeeping, omitempty, and other reflection details we don't
// want to re-implement here. The returned node is the inner block (mapping
// or scalar), not the document wrapper - the caller is expected to attach
// it as the value half of a key/value pair.
func blockZeroNode(zero any) (*yaml.Node, error) {
	encoded, err := yaml.Marshal(zero)
	if err != nil {
		return nil, err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(encoded, &doc); err != nil {
		return nil, err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		return nil, fmt.Errorf("zero value did not decode to a document node")
	}
	return doc.Content[0], nil
}

// backfillMetricsDirNode sets raw["metrics"]["dir"] to MetricsDir() when the
// metrics block is present but its dir is missing or empty, so file export
// is on by default for existing configs (not just newly-generated ones -
// see syncConfigSchema's doc comment). Reports whether it changed anything.
// Operates on the yaml.Node tree directly so surrounding comments and
// formatting on the metrics block survive.
func backfillMetricsDirNode(root *yaml.Node) bool {
	metricsNode := mappingChild(root, "metrics")
	if metricsNode == nil || metricsNode.Kind != yaml.MappingNode {
		return false
	}
	if dirNode := mappingChild(metricsNode, "dir"); dirNode != nil && dirNode.Kind == yaml.ScalarNode && dirNode.Value != "" {
		return false
	}
	setMappingString(metricsNode, "dir", MetricsDir())
	return true
}

type modelConfigs []ModelConfig

func (m *modelConfigs) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.SequenceNode:
		var models []ModelConfig
		if err := value.Decode(&models); err != nil {
			return err
		}
		*m = models
		return nil
	case yaml.MappingNode:
		models := make([]ModelConfig, 0, len(value.Content)/2)
		for i := 0; i+1 < len(value.Content); i += 2 {
			key := strings.TrimSpace(value.Content[i].Value)
			var model ModelConfig
			if err := value.Content[i+1].Decode(&model); err != nil {
				return err
			}
			if strings.TrimSpace(model.ID) == "" {
				model.ID = key
			}
			models = append(models, model)
		}
		*m = models
		return nil
	case 0:
		return nil
	default:
		return fmt.Errorf("providers.models must be a list or map")
	}
}

func decodeProviders(node yaml.Node) ([]ProviderConfig, error) {
	switch node.Kind {
	case yaml.SequenceNode:
		var providers []ProviderConfig
		if err := node.Decode(&providers); err != nil {
			return nil, err
		}
		return providers, nil
	case yaml.MappingNode:
		providers := make([]ProviderConfig, 0, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := strings.TrimSpace(node.Content[i].Value)
			var provider ProviderConfig
			if err := node.Content[i+1].Decode(&provider); err != nil {
				return nil, err
			}
			if strings.TrimSpace(provider.Name) == "" {
				provider.Name = key
			}
			providers = append(providers, provider)
		}
		return providers, nil
	default:
		return nil, fmt.Errorf("providers must be a list or map")
	}
}

func envReference(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "$") {
		return "", false
	}
	env := strings.TrimPrefix(value, "$")
	env = strings.TrimPrefix(env, "{")
	env = strings.TrimSuffix(env, "}")
	if strings.TrimSpace(env) == "" {
		return "", false
	}
	return env, true
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func firstNonZero(values ...int) int {
	for _, value := range values {
		if value != 0 {
			return value
		}
	}
	return 0
}

func firstNonZeroFloat(values ...float64) float64 {
	for _, value := range values {
		if value != 0 {
			return value
		}
	}
	return 0
}

func firstNonNilBool(values ...*bool) *bool {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func firstNonEmptyStringSlice(values ...[]string) []string {
	for _, value := range values {
		if len(value) > 0 {
			return value
		}
	}
	return nil
}

func firstNonNilStringMap(values ...map[string]string) map[string]string {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func cleanStringMap(value map[string]string) map[string]string {
	if len(value) == 0 {
		return nil
	}
	out := make(map[string]string, len(value))
	for k, v := range value {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || v == "" {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func firstNonNilAnyMap(values ...map[string]any) map[string]any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

// mergeMetricsConfigs merges local metrics config on top of global.
func mergeMetricsConfigs(globalCfg, localCfg MetricsConfig) MetricsConfig {
	merged := globalCfg
	if strings.TrimSpace(localCfg.Dir) != "" {
		merged.Dir = localCfg.Dir
	}
	if localCfg.Session {
		merged.Session = true
	}
	if localCfg.TUI {
		merged.TUI = true
	}
	return merged
}

// mergeAutoCompactConfigs merges project-local auto-compaction config over
// global config, preserving false as an explicit override for enabled.
func mergeAutoCompactConfigs(globalCfg, localCfg AutoCompactConfig) AutoCompactConfig {
	merged := globalCfg
	if localCfg.enabledSet {
		merged.Enabled = localCfg.Enabled
		merged.enabledSet = true
	}
	if localCfg.ThresholdRatio > 0 {
		merged.ThresholdRatio = localCfg.ThresholdRatio
	}
	if localCfg.TargetRatio > 0 {
		merged.TargetRatio = localCfg.TargetRatio
	}
	if strings.TrimSpace(localCfg.Model) != "" {
		merged.Model = localCfg.Model
	}
	if localCfg.reserveTokensSet {
		merged.ReserveTokens = localCfg.ReserveTokens
		merged.reserveTokensSet = true
	}
	if len(localCfg.ModelOverrides) > 0 {
		if merged.ModelOverrides == nil {
			merged.ModelOverrides = make(map[string]int, len(localCfg.ModelOverrides))
		}
		maps.Copy(merged.ModelOverrides, localCfg.ModelOverrides)
	}
	return merged
}

// mergeStringSlices combines two slices, deduplicating entries. Local
// entries are appended after global entries; duplicates are dropped so the
// local config can add to the global list without repeating items.
func mergeStringSlices(global, local []string) []string {
	if len(global) == 0 {
		if len(local) == 0 {
			return nil
		}
		out := make([]string, len(local))
		copy(out, local)
		return out
	}
	if len(local) == 0 {
		out := make([]string, len(global))
		copy(out, global)
		return out
	}
	seen := make(map[string]struct{}, len(global)+len(local))
	out := make([]string, 0, len(global)+len(local))
	for _, v := range global {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		seen[strings.ToLower(trimmed)] = struct{}{}
		out = append(out, v)
	}
	for _, v := range local {
		trimmed := strings.TrimSpace(v)
		if trimmed == "" {
			continue
		}
		if _, exists := seen[strings.ToLower(trimmed)]; exists {
			continue
		}
		out = append(out, v)
	}
	return out
}

func mergeConfigs(globalCfg, localCfg Config) Config {
	merged := globalCfg
	if strings.TrimSpace(localCfg.DefaultProvider) != "" {
		merged.DefaultProvider = localCfg.DefaultProvider
	}
	if strings.TrimSpace(localCfg.DefaultModel) != "" {
		merged.DefaultModel = localCfg.DefaultModel
	}
	if strings.TrimSpace(localCfg.DefaultReasoningEffort) != "" {
		merged.DefaultReasoningEffort = localCfg.DefaultReasoningEffort
	}
	merged.Debug = globalCfg.Debug || localCfg.Debug
	merged.Metrics = mergeMetricsConfigs(merged.Metrics, localCfg.Metrics)
	merged.AutoCompact = mergeAutoCompactConfigs(merged.AutoCompact, localCfg.AutoCompact)

	// Local registry config overrides global (URL and token).
	if strings.TrimSpace(localCfg.Registry.URL) != "" {
		merged.Registry.URL = localCfg.Registry.URL
	}
	if strings.TrimSpace(localCfg.Registry.Token) != "" {
		merged.Registry.Token = localCfg.Registry.Token
	}

	// Merge disabled skills: local appends to global (project-local can add
	// more disabled skills but cannot re-enable globally disabled ones).
	merged.DisabledSkills = mergeStringSlices(globalCfg.DisabledSkills, localCfg.DisabledSkills)
	// Merge skill paths: local appends to global.
	merged.SkillPaths = mergeStringSlices(globalCfg.SkillPaths, localCfg.SkillPaths)

	providers := make(map[string]ProviderConfig, len(globalCfg.Providers)+len(localCfg.Providers))
	order := make([]string, 0, len(globalCfg.Providers)+len(localCfg.Providers))
	for _, provider := range globalCfg.Providers {
		name := strings.TrimSpace(provider.Name)
		if name == "" {
			continue
		}
		providers[name] = provider
		order = append(order, name)
	}
	for _, provider := range localCfg.Providers {
		name := strings.TrimSpace(provider.Name)
		if name == "" {
			continue
		}
		if _, exists := providers[name]; !exists {
			order = append(order, name)
		}
		providers[name] = provider
	}

	merged.Providers = make([]ProviderConfig, 0, len(order))
	for _, name := range order {
		merged.Providers = append(merged.Providers, providers[name])
	}
	merged.UI = mergeUIConfigs(merged.UI, localCfg.UI)
	merged.ModelModes = mergeModelModes(merged.ModelModes, localCfg.ModelModes)
	merged.Agents = mergeAgentsConfigs(merged.Agents, localCfg.Agents)
	merged.Updates = mergeUpdatesConfigs(merged.Updates, localCfg.Updates)
	return merged
}

func mergeUIConfigs(globalCfg, localCfg UIConfig) UIConfig {
	merged := globalCfg
	if localCfg.Reasoning != "" {
		merged.Reasoning = localCfg.Reasoning
	}
	if strings.TrimSpace(localCfg.MessageMode) != "" {
		merged.MessageMode = localCfg.MessageMode
	}
	if localCfg.showReasoningSet {
		merged.ShowReasoning = localCfg.ShowReasoning
		merged.showReasoningSet = true
	}
	if localCfg.toolCallsDefaultCollapsedSet {
		merged.ToolCallsDefaultCollapsed = localCfg.ToolCallsDefaultCollapsed
		merged.toolCallsDefaultCollapsedSet = true
	}
	return merged
}

// mergeModelModes merges local model_modes on top of global. Local entries
// override global entries with the same case-insensitive key.
func mergeModelModes(global, local map[string]ModeConfig) map[string]ModeConfig {
	if global == nil && local == nil {
		return nil
	}
	merged := normalizeModelModesKeys(global)
	if merged == nil {
		merged = make(map[string]ModeConfig, len(local))
	}
	for k, v := range local {
		merged[strings.ToLower(k)] = v
	}
	return merged
}

// normalizeModelModesKeys returns a new map with all keys lowercased.
// Returns nil if the input is nil. A duplicate after lowercasing means
// one entry silently overwrites another (which is fine - validate catches
// missing provider/model, and merge picks the last).
func normalizeModelModesKeys(modes map[string]ModeConfig) map[string]ModeConfig {
	if modes == nil {
		return nil
	}
	out := make(map[string]ModeConfig, len(modes))
	for k, v := range modes {
		out[strings.ToLower(k)] = v
	}
	return out
}

// mergeAgentsConfigs merges project-local agent config over global config.
// Non-zero local values override global; zero means "unchanged".
func mergeAgentsConfigs(globalCfg, localCfg AgentsConfig) AgentsConfig {
	merged := globalCfg
	if localCfg.DefaultMaxDepth > 0 {
		merged.DefaultMaxDepth = localCfg.DefaultMaxDepth
	}
	if localCfg.DepthCeiling > 0 {
		merged.DepthCeiling = localCfg.DepthCeiling
	}
	if localCfg.DefaultMaxTurns > 0 {
		merged.DefaultMaxTurns = localCfg.DefaultMaxTurns
	}
	if localCfg.DefaultTimeout > 0 {
		merged.DefaultTimeout = localCfg.DefaultTimeout
	}
	if localCfg.CancelGrace > 0 {
		merged.CancelGrace = localCfg.CancelGrace
	}
	if localCfg.KillGrace > 0 {
		merged.KillGrace = localCfg.KillGrace
	}
	if localCfg.MaxActiveChildren > 0 {
		merged.MaxActiveChildren = localCfg.MaxActiveChildren
	}
	if localCfg.MaxTotalChildren > 0 {
		merged.MaxTotalChildren = localCfg.MaxTotalChildren
	}
	if localCfg.MaxQueuedSpawns > 0 {
		merged.MaxQueuedSpawns = localCfg.MaxQueuedSpawns
	}
	if localCfg.OrphanStaleAge > 0 {
		merged.OrphanStaleAge = localCfg.OrphanStaleAge
	}
	return merged
}

func mergeUpdatesConfigs(globalCfg, localCfg UpdatesConfig) UpdatesConfig {
	merged := globalCfg
	if strings.TrimSpace(localCfg.Mode) != "" {
		merged.Mode = localCfg.Mode
	}
	return merged
}

// Issue severity values used by ConfigIssue.Severity.
const (
	IssueSeverityError   = "error"
	IssueSeverityWarning = "warning"
)

// ConfigIssue is one problem found by CheckAll. An error-severity issue
// fails Validate (and therefore config load); a warning is informational
// only - e.g. an API-key env var that isn't currently set, or a reference
// to a provider that may be supplied by env auto-detection at runtime.
type ConfigIssue struct {
	Severity string `json:"severity" yaml:"severity"`
	Message  string `json:"message" yaml:"message"`
}

// IsError reports whether this issue is an error (fails validation) rather
// than a warning.
func (i ConfigIssue) IsError() bool {
	return i.Severity == IssueSeverityError
}

// Validate checks the config and returns the first problem found, if any.
// Use ValidateAll (all errors) or CheckAll (errors + warnings) to get the
// full report instead - load-time callers keep the fail-fast behaviour.
func Validate(cfg Config) error {
	if errs := ValidateAll(cfg); len(errs) > 0 {
		return errs[0]
	}
	return nil
}

// ValidateAll collects EVERY validation error in cfg - not just the first -
// in a stable domain order: providers, model_modes, agents, updates. The
// per-domain messages are identical to what Validate used to return on
// first failure; Validate is now ValidateAll's first element.
func ValidateAll(cfg Config) []error {
	var errs []error
	errs = append(errs, validateProvidersAll(cfg.Providers)...)
	errs = append(errs, validateModelModesAll(cfg.ModelModes)...)
	errs = append(errs, validateAgentsAll(cfg.Agents)...)
	errs = append(errs, validateUpdatesModeAll(cfg.Updates.Mode)...)
	errs = append(errs, validateAutoCompactAll(cfg.AutoCompact)...)
	errs = append(errs, validateDefaultReasoningEffortAll(cfg.DefaultReasoningEffort)...)
	errs = append(errs, validateUIConfigAll(cfg.UI)...)
	return errs
}

func validateDefaultReasoningEffortAll(effort string) []error {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "", ReasoningEffortAuto, ReasoningEffortLow, ReasoningEffortMedium, ReasoningEffortHigh:
		return nil
	default:
		return []error{fmt.Errorf("default_reasoning_effort: unsupported effort %q (valid: auto, low, medium, high)", effort)}
	}
}

func validateUIConfigAll(ui UIConfig) []error {
	switch strings.ToLower(strings.TrimSpace(ui.MessageMode)) {
	case "", MessageModeQueue, MessageModeSteer:
		return nil
	default:
		return []error{fmt.Errorf("ui.message_mode: unsupported mode %q (valid: queue, steer)", ui.MessageMode)}
	}
}

// validateAutoCompactAll rejects auto-compaction settings that can never do
// anything useful: a negative reserve, and per-model override keys that don't
// name a model. The "reserve leaves no room" case is a warning, not an error
// (see autoCompactWarnings), because the window it depends on may only be
// known at runtime.
func validateAutoCompactAll(cfg AutoCompactConfig) []error {
	var errs []error
	if cfg.ReserveTokens < 0 {
		errs = append(errs, fmt.Errorf("auto_compact.reserve_tokens: %d is negative", cfg.ReserveTokens))
	}
	for _, key := range sortedKeys(cfg.ModelOverrides) {
		provider, model, ok := strings.Cut(strings.TrimSpace(key), "/")
		if !ok || strings.TrimSpace(provider) == "" || strings.TrimSpace(model) == "" {
			errs = append(errs, fmt.Errorf("auto_compact.model_overrides: key %q must be provider/model", key))
			continue
		}
		if reserve := cfg.ModelOverrides[key]; reserve < 0 {
			errs = append(errs, fmt.Errorf("auto_compact.model_overrides[%q]: %d is negative", key, reserve))
		}
	}
	return errs
}

// autoCompactWarnings reports reserves that would compact on every turn for a
// model the config declares a context window for. A reserve at or above the
// window leaves no room at all, so the reserve trigger is ignored at runtime
// and the ratio takes over - silently, unless it shows up here.
func autoCompactWarnings(cfg Config) []ConfigIssue {
	var issues []ConfigIssue
	for _, provider := range cfg.Providers {
		for _, model := range provider.Models {
			if model.ContextWindow <= 0 {
				continue
			}
			reserve, ok := cfg.AutoCompact.EffectiveReserve(provider.Name, model.ID)
			if !ok || reserve < model.ContextWindow {
				continue
			}
			issues = append(issues, ConfigIssue{
				Severity: IssueSeverityWarning,
				Message: fmt.Sprintf(
					"auto_compact.reserve_tokens %d leaves no room in %s/%s's %d-token context window, so the reserve trigger is ignored and the ratio is used instead",
					reserve, provider.Name, model.ID, model.ContextWindow,
				),
			})
		}
	}
	return issues
}

// CheckAll returns every config problem - all ValidateAll errors plus
// warnings (unset API-key env vars, model_modes/default_provider references
// to providers not in the explicit list, plugin path/dir values that don't
// exist) - for the `tau config check` report and the /config check command.
// Reference checks are warnings, not errors, because providers can also be
// supplied by env auto-detection/OAuth state at runtime, which Validate
// must not reject at load time.
func CheckAll(cfg Config) []ConfigIssue {
	issues := make([]ConfigIssue, 0, 8)
	for _, err := range ValidateAll(cfg) {
		issues = append(issues, ConfigIssue{Severity: IssueSeverityError, Message: err.Error()})
	}
	return append(issues, configWarnings(cfg)...)
}

// configWarnings collects the non-fatal diagnostics for CheckAll.
func configWarnings(cfg Config) []ConfigIssue {
	var issues []ConfigIssue
	warn := func(format string, args ...any) {
		issues = append(issues, ConfigIssue{Severity: IssueSeverityWarning, Message: fmt.Sprintf(format, args...)})
	}

	providerNames := make(map[string]bool, len(cfg.Providers))
	for _, provider := range cfg.Providers {
		providerNames[strings.TrimSpace(provider.Name)] = true
		if env := strings.TrimSpace(provider.Auth.APIKeyEnv); env != "" &&
			strings.TrimSpace(provider.Auth.APIKey) == "" && os.Getenv(env) == "" {
			warn("provider %q api_key_env %s is not set in the environment", provider.Name, env)
		}
	}

	for _, name := range sortedKeys(cfg.ModelModes) {
		mode := cfg.ModelModes[name]
		if strings.TrimSpace(mode.Provider) != "" && !providerNames[strings.TrimSpace(mode.Provider)] {
			warn("model_mode %q references provider %q which is not in the providers list", name, mode.Provider)
		}
	}

	if def := strings.TrimSpace(cfg.DefaultProvider); def != "" && !providerNames[def] {
		warn("default_provider %q is not in the providers list", def)
	}

	issues = append(issues, codemodeWarnings(cfg.Codemode)...)
	issues = append(issues, autoCompactWarnings(cfg)...)

	// Plugin config blocks are free-form YAML, so only well-known path-like
	// keys are checked, and only when they hold a string. Paths resolve
	// against the process working directory.
	for _, plugin := range sortedKeys(cfg.Plugins) {
		block := cfg.Plugins[plugin]
		for _, key := range []string{"path", "dir"} {
			value, ok := block[key].(string)
			if !ok || strings.TrimSpace(value) == "" {
				continue
			}
			if _, err := os.Stat(value); err != nil {
				warn("plugins.%s.%s points to %q which does not exist", plugin, key, value)
			}
		}
	}
	return issues
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func validateProvidersAll(providers []ProviderConfig) []error {
	var errs []error
	seen := make(map[string]struct{}, len(providers))
	for _, provider := range providers {
		name := strings.TrimSpace(provider.Name)
		if name == "" {
			errs = append(errs, errors.New("provider name is required"))
			continue
		}
		if _, exists := seen[name]; exists {
			errs = append(errs, fmt.Errorf("duplicate provider %q", name))
		}
		seen[name] = struct{}{}
		if strings.TrimSpace(provider.BaseURL) == "" {
			errs = append(errs, fmt.Errorf("provider %q base_url is required", name))
		}
		errs = append(errs, validateProviderAuthAll(name, provider.Auth)...)
	}
	return errs
}

func validateProviderAuthAll(name string, auth AuthConfig) []error {
	var errs []error
	switch strings.TrimSpace(auth.Type) {
	case AuthTypeAPIKey:
		if strings.TrimSpace(auth.APIKeyEnv) == "" && strings.TrimSpace(auth.APIKey) == "" {
			errs = append(errs, fmt.Errorf("provider %q api_key auth requires api_key_env or api_key", name))
		}
	case AuthTypeNone:
	case AuthTypeOAuthPKCE:
		if strings.TrimSpace(auth.AuthorizeURL) == "" {
			errs = append(errs, fmt.Errorf("provider %q oauth_pkce auth requires authorize_url", name))
		}
		if strings.TrimSpace(auth.TokenURL) == "" {
			errs = append(errs, fmt.Errorf("provider %q oauth_pkce auth requires token_url", name))
		}
		if strings.TrimSpace(auth.ClientID) == "" {
			errs = append(errs, fmt.Errorf("provider %q oauth_pkce auth requires client_id", name))
		}
	default:
		errs = append(errs, fmt.Errorf("provider %q has unsupported auth type %q", name, auth.Type))
	}
	return errs
}

func validateModelModesAll(modes map[string]ModeConfig) []error {
	var errs []error
	for _, name := range sortedKeys(modes) {
		mode := modes[name]
		if strings.TrimSpace(name) == "" {
			errs = append(errs, errors.New("model_modes key must not be empty"))
			continue
		}
		if strings.TrimSpace(mode.Provider) == "" {
			errs = append(errs, fmt.Errorf("model_mode %q: provider is required", name))
		}
		if strings.TrimSpace(mode.Model) == "" {
			errs = append(errs, fmt.Errorf("model_mode %q: model is required", name))
		}
	}
	return errs
}

func validateAgentsAll(a AgentsConfig) []error {
	var errs []error
	if a.DefaultMaxDepth < 0 {
		errs = append(errs, errors.New("agents.default_max_depth must be >= 0"))
	}
	if a.DepthCeiling < 0 {
		errs = append(errs, errors.New("agents.depth_ceiling must be >= 0"))
	}
	if a.DefaultMaxTurns < 0 {
		errs = append(errs, errors.New("agents.default_max_turns must be >= 0"))
	}
	if a.DefaultTimeout < 0 {
		errs = append(errs, errors.New("agents.default_timeout must be >= 0"))
	}
	if a.DefaultMaxDepth > 0 && a.DepthCeiling > 0 && a.DefaultMaxDepth > a.DepthCeiling {
		errs = append(errs, fmt.Errorf("agents.default_max_depth (%d) must not exceed agents.depth_ceiling (%d)",
			a.DefaultMaxDepth, a.DepthCeiling))
	}
	if a.MaxActiveChildren < 0 {
		errs = append(errs, errors.New("agents.max_active_children must be >= 0"))
	}
	if a.MaxTotalChildren < 0 {
		errs = append(errs, errors.New("agents.max_total_children must be >= 0"))
	}
	if a.MaxQueuedSpawns < 0 {
		errs = append(errs, errors.New("agents.max_queued_spawns must be >= 0"))
	}
	if a.OrphanStaleAge < 0 {
		errs = append(errs, errors.New("agents.orphan_stale_age must be >= 0"))
	}
	return errs
}

// validateUpdatesModeAll checks updates.mode: warn (default), disabled, or
// auto (reserved, behaves as warn).
func validateUpdatesModeAll(mode string) []error {
	switch mode {
	case "":
		// default
	case "warn", "disabled":
	case "auto":
		slog.Warn("updates.mode 'auto' is reserved; behaving as 'warn'")
	default:
		return []error{fmt.Errorf("updates.mode: unsupported mode %q (valid: warn, disabled, auto)", mode)}
	}
	return nil
}

// ResolveProvider returns a provider selected by flag or default_provider.
func ResolveProvider(cfg Config, providerName string) (ProviderConfig, error) {
	name := strings.TrimSpace(providerName)
	if name == "" {
		name = strings.TrimSpace(cfg.DefaultProvider)
	}
	if name == "" {
		return ProviderConfig{}, errors.New("provider is required; pass --provider or set default_provider")
	}
	for _, provider := range cfg.Providers {
		if provider.Name == name {
			return provider, nil
		}
	}
	return ProviderConfig{}, fmt.Errorf("unknown provider %q (available: %s)", name, strings.Join(ProviderNames(cfg), ", "))
}

// SaveDefaultProviderAndModel writes default_provider and/or default_model
// to the global Tau config file (config dir + config.yaml) so the selection
// persists across restarts. Unlike a naive map-based rewrite, this parses the
// file as a yaml.Node tree and updates or inserts only those two keys in
// place: every other key, comment, and formatting choice in a hand-edited
// config survives untouched. The file is created if it doesn't already
// exist. An empty provider or model string is silently skipped.
func SaveDefaultProviderAndModel(cwd, provider, model string) error {
	path := GlobalPath()
	_ = cwd // kept for API compatibility

	provider = strings.TrimSpace(provider)
	model = strings.TrimSpace(model)
	if provider == "" && model == "" {
		return nil
	}

	var doc yaml.Node
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if strings.TrimSpace(string(data)) != "" {
			if err := yaml.Unmarshal(data, &doc); err != nil {
				return fmt.Errorf("parse config %s: %w", path, err)
			}
		}
	case errors.Is(err, os.ErrNotExist):
		// No existing file: doc stays zero-valued and configMappingNode below
		// builds a fresh empty mapping for it.
	default:
		return fmt.Errorf("read config %s: %w", path, err)
	}

	root := configMappingNode(&doc)
	if provider != "" {
		setMappingString(root, "default_provider", provider)
	}
	if model != "" {
		setMappingString(root, "default_model", model)
	}

	out, err := yaml.Marshal(&doc)
	if err != nil {
		return fmt.Errorf("marshal config %s: %w", path, err)
	}
	return atomicWriteFile(path, out, 0o644)
}

// atomicWriteFile writes data to path via a sibling temp file + rename, so a
// crash mid-write can never leave the config file truncated or missing.
// Existing files are replaced atomically; the parent directory is created
// with mode 0o700 if it doesn't already exist. The caller passes the file
// mode to use for a newly created file; if path already exists, its current
// mode is preserved instead, so a user who has tightened permissions on a
// config file (e.g. because it holds a plaintext secret) doesn't have them
// silently widened back out on the next rewrite.
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	if info, err := os.Stat(path); err == nil {
		perm = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once renamed
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp config file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config file: %w", err)
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return fmt.Errorf("chmod temp config file: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace config file: %w", err)
	}
	return nil
}

// configMappingNode returns doc's root mapping node, building an empty
// document and mapping node in place first if doc is zero-valued (parsed
// from a missing or empty file) or otherwise not already a mapping document.
func configMappingNode(doc *yaml.Node) *yaml.Node {
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		doc.Kind = yaml.DocumentNode
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		root.Kind = yaml.MappingNode
		root.Tag = ""
		root.Content = nil
	}
	return root
}

// setMappingString sets key to a scalar string value within a YAML mapping
// node: updates the value node in place (preserving its comments) if key
// already exists, or appends a new key/value pair at the end otherwise.
func setMappingString(mapping *yaml.Node, key, value string) {
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			mapping.Content[i+1].SetString(value)
			return
		}
	}
	keyNode := &yaml.Node{Kind: yaml.ScalarNode, Value: key}
	valueNode := &yaml.Node{Kind: yaml.ScalarNode}
	valueNode.SetString(value)
	mapping.Content = append(mapping.Content, keyNode, valueNode)
}

// ResolveModelMode resolves a tier name or concrete model string to a
// provider/model pair using the full precedence chain:
//  1. Spawn-call model parameter (tier or concrete) - passed via modeOrModel
//  2. Spec model field (tier or concrete, with spec provider for concrete)
//  3. The invoking instance's already-resolved pair - inherited{Provider,Model}
//  4. Config default_provider / default_model
//
// Tier names are looked up case-insensitively in modelModes first; a miss
// treats the value as a concrete model name. Returns the resolved provider
// and model, which may be empty if nothing matched.
func ResolveModelMode(
	modeOrModel string,
	specModel string,
	specProvider string,
	inheritedProvider string,
	inheritedModel string,
	defaultProvider string,
	defaultModel string,
	modelModes map[string]ModeConfig,
) (provider, model string) {
	// 1. Spawn-call parameter: tier lookup first, then concrete.
	if s := strings.TrimSpace(modeOrModel); s != "" {
		if mode, ok := modelModes[strings.ToLower(s)]; ok {
			return mode.Provider, mode.Model
		}
		return "", s
	}

	// 2. Spec model: tier lookup first, then concrete with optional provider.
	if s := strings.TrimSpace(specModel); s != "" {
		if mode, ok := modelModes[strings.ToLower(s)]; ok {
			return mode.Provider, mode.Model
		}
		p := strings.TrimSpace(specProvider)
		return p, s
	}

	// 3. Inherited pair from the invoking instance. Gated on the model
	// specifically, not "either field" - the provider is very often
	// already populated (a provider must be selected before any session
	// starts) even when no model was ever resolved, and returning that
	// provider paired with an empty model produces an unusable empty
	// model reference instead of falling through to the config defaults
	// below.
	if strings.TrimSpace(inheritedModel) != "" {
		return inheritedProvider, inheritedModel
	}

	// 4. Global defaults.
	return defaultProvider, defaultModel
}

// ProviderNames returns configured provider names in resolution order.
func ProviderNames(cfg Config) []string {
	names := make([]string, 0, len(cfg.Providers))
	for _, provider := range cfg.Providers {
		if strings.TrimSpace(provider.Name) != "" {
			names = append(names, provider.Name)
		}
	}
	return names
}
