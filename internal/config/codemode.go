package config

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Codemode exposure modes.
const (
	// CodemodeModeOn declares the registered tools to the model and lists them
	// in the codemode description as well.
	CodemodeModeOn = "on"
	// CodemodeModeOnly hides every tool except codemode (and keep_declared)
	// from the model, so tools are reachable only from a script.
	CodemodeModeOnly = "only"
)

// Built-in codemode defaults. These are sandbox bounds as much as user policy:
// they keep one script from running away with the turn.
const (
	DefaultCodemodeTimeout            = 120 * time.Second
	DefaultCodemodeOutputTokens       = 10000
	DefaultCodemodeInlineBudgetTokens = 3000
	DefaultCodemodeMaxToolCalls       = 100
	DefaultCodemodeMaxConcurrency     = 4
	DefaultCodemodeMemoryBytes        = int64(64 << 20)
	DefaultCodemodeMaxScripts         = 2
	DefaultCodemodeAdmissionWait      = 60 * time.Second
	// MinCodemodeTimeout is the floor a configured deadline must clear. Below
	// it every script fails before it can call a tool.
	MinCodemodeTimeout = 5 * time.Second
)

// CodemodeConfig controls the codemode tool: model-written JavaScript that
// calls tau's own tools, with only the script's output reaching the model.
type CodemodeConfig struct {
	// Enabled turns the tool on. Off by default: a new tool in every prompt is
	// a behaviour change, and its description is the expensive part.
	Enabled bool `yaml:"enabled" json:"enabled"`
	// Mode is "on" or "only". Empty means "on".
	Mode string `yaml:"mode" json:"mode"`
	// Timeout is the per-script deadline, including time spent in tools.
	Timeout time.Duration `yaml:"timeout" json:"timeout"`
	// MaxOutputTokens caps the model-facing output of one call. A longer
	// result keeps its start and end and says how much it dropped.
	MaxOutputTokens int `yaml:"max_output_tokens" json:"max_output_tokens"`
	// InlineBudgetTokens caps the tool declarations embedded in the codemode
	// description. Tools left out are still callable and discoverable with
	// searchTools().
	InlineBudgetTokens int `yaml:"inline_budget_tokens" json:"inline_budget_tokens"`
	// MaxToolCalls caps nested tool calls per script.
	MaxToolCalls int `yaml:"max_tool_calls" json:"max_tool_calls"`
	// MaxConcurrency caps in-flight nested tool calls per script.
	MaxConcurrency int `yaml:"max_concurrency" json:"max_concurrency"`
	// MemoryBytes caps the guest VM heap per script.
	MemoryBytes int64 `yaml:"memory_bytes" json:"memory_bytes"`
	// MaxScripts caps concurrent codemode scripts across the process.
	MaxScripts int `yaml:"max_scripts" json:"max_scripts"`
	// AdmissionWait caps how long a script queues for a free worker slot
	// before failing with codemode_no_capacity.
	AdmissionWait time.Duration `yaml:"admission_wait" json:"admission_wait"`
	// DenyTools names tools a script may not call, which is how recursion is
	// prevented: codemode calling codemode has no sane bound.
	DenyTools []string `yaml:"deny_tools" json:"deny_tools"`
	// KeepDeclared names tools that stay declared to the model in mode "only".
	KeepDeclared []string `yaml:"keep_declared" json:"keep_declared"`
}

// WithDefaults fills every unset field with its built-in default.
func (c CodemodeConfig) WithDefaults() CodemodeConfig {
	if strings.TrimSpace(c.Mode) == "" {
		c.Mode = CodemodeModeOn
	}
	if c.Timeout <= 0 {
		c.Timeout = DefaultCodemodeTimeout
	}
	if c.MaxOutputTokens <= 0 {
		c.MaxOutputTokens = DefaultCodemodeOutputTokens
	}
	if c.InlineBudgetTokens <= 0 {
		c.InlineBudgetTokens = DefaultCodemodeInlineBudgetTokens
	}
	if c.MaxToolCalls <= 0 {
		c.MaxToolCalls = DefaultCodemodeMaxToolCalls
	}
	if c.MaxConcurrency <= 0 {
		c.MaxConcurrency = DefaultCodemodeMaxConcurrency
	}
	if c.MemoryBytes <= 0 {
		c.MemoryBytes = DefaultCodemodeMemoryBytes
	}
	if c.MaxScripts <= 0 {
		c.MaxScripts = DefaultCodemodeMaxScripts
	}
	if c.AdmissionWait <= 0 {
		c.AdmissionWait = DefaultCodemodeAdmissionWait
	}
	if c.DenyTools == nil {
		c.DenyTools = DefaultCodemodeDenyTools()
	}
	return c
}

// DefaultCodemodeDenyTools returns the tools a script may not call unless the
// config says otherwise. A script must not start another script, and starting
// a child agent from a script hides a whole agent run behind one tool call.
func DefaultCodemodeDenyTools() []string {
	return []string{"codemode", "agent"}
}

// IsOnly reports whether the model-facing tool list is reduced to codemode.
func (c CodemodeConfig) IsOnly() bool {
	return strings.EqualFold(strings.TrimSpace(c.Mode), CodemodeModeOnly)
}

// Denies reports whether a script may not call the named tool.
func (c CodemodeConfig) Denies(name string) bool {
	return slices.Contains(c.DenyTools, name)
}

// CodemodeEnabledFromEnv reports the TAU_CODEMODE override for headless runs.
// It returns ok false when the variable is unset, so config stays the default.
func CodemodeEnabledFromEnv() (enabled, ok bool) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TAU_CODEMODE"))) {
	case "1", "true", "yes", "on":
		return true, true
	case "0", "false", "no", "off":
		return false, true
	default:
		return false, false
	}
}

// CodemodeMaxWorkersFromEnv reports the TAU_CODEMODE_MAX_WORKERS override for
// concurrent codemode scripts. It returns ok false when unset or invalid.
func CodemodeMaxWorkersFromEnv() (int, bool) {
	raw := strings.TrimSpace(os.Getenv("TAU_CODEMODE_MAX_WORKERS"))
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// UnmarshalYAML decodes the block, accepting the camelCase aliases every other
// block supports and parsing the deadline from a duration string.
func (c *CodemodeConfig) UnmarshalYAML(value *yaml.Node) error {
	type rawCodemodeConfig struct {
		Enabled              *bool    `yaml:"enabled"`
		Mode                 string   `yaml:"mode"`
		Timeout              string   `yaml:"timeout"`
		MaxOutputTokens      int      `yaml:"max_output_tokens"`
		MaxOutputTokensCamel int      `yaml:"maxOutputTokens"`
		InlineBudgetTokens   int      `yaml:"inline_budget_tokens"`
		InlineBudgetCamel    int      `yaml:"inlineBudgetTokens"`
		MaxToolCalls         int      `yaml:"max_tool_calls"`
		MaxToolCallsCamel    int      `yaml:"maxToolCalls"`
		MaxConcurrency       int      `yaml:"max_concurrency"`
		MaxConcurrencyCamel  int      `yaml:"maxConcurrency"`
		MemoryBytes          int64    `yaml:"memory_bytes"`
		MemoryBytesCamel     int64    `yaml:"memoryBytes"`
		MaxScripts           int      `yaml:"max_scripts"`
		MaxScriptsCamel      int      `yaml:"maxScripts"`
		AdmissionWait        string   `yaml:"admission_wait"`
		AdmissionWaitCamel   string   `yaml:"admissionWait"`
		DenyTools            []string `yaml:"deny_tools"`
		DenyToolsCamel       []string `yaml:"denyTools"`
		KeepDeclared         []string `yaml:"keep_declared"`
		KeepDeclaredCamel    []string `yaml:"keepDeclared"`
	}
	var raw rawCodemodeConfig
	if err := value.Decode(&raw); err != nil {
		return err
	}
	if raw.Enabled != nil {
		c.Enabled = *raw.Enabled
	}
	c.Mode = strings.ToLower(strings.TrimSpace(raw.Mode))
	c.MaxOutputTokens = firstNonZero(raw.MaxOutputTokens, raw.MaxOutputTokensCamel)
	c.InlineBudgetTokens = firstNonZero(raw.InlineBudgetTokens, raw.InlineBudgetCamel)
	c.MaxToolCalls = firstNonZero(raw.MaxToolCalls, raw.MaxToolCallsCamel)
	c.MaxConcurrency = firstNonZero(raw.MaxConcurrency, raw.MaxConcurrencyCamel)
	c.MemoryBytes = raw.MemoryBytes
	if c.MemoryBytes == 0 {
		c.MemoryBytes = raw.MemoryBytesCamel
	}
	c.MaxScripts = firstNonZero(raw.MaxScripts, raw.MaxScriptsCamel)
	if len(raw.DenyTools) > 0 {
		c.DenyTools = raw.DenyTools
	} else if len(raw.DenyToolsCamel) > 0 {
		c.DenyTools = raw.DenyToolsCamel
	}
	c.KeepDeclared = make([]string, 0, len(raw.KeepDeclared)+len(raw.KeepDeclaredCamel))
	c.KeepDeclared = append(c.KeepDeclared, raw.KeepDeclared...)
	c.KeepDeclared = append(c.KeepDeclared, raw.KeepDeclaredCamel...)
	if raw.Timeout != "" {
		d, err := time.ParseDuration(strings.TrimSpace(raw.Timeout))
		if err != nil {
			return fmt.Errorf("codemode.timeout: %w", err)
		}
		c.Timeout = d
	}
	if admissionWait := firstNonEmpty(raw.AdmissionWait, raw.AdmissionWaitCamel); admissionWait != "" {
		d, err := time.ParseDuration(strings.TrimSpace(admissionWait))
		if err != nil {
			return fmt.Errorf("codemode.admission_wait: %w", err)
		}
		c.AdmissionWait = d
	}
	return nil
}

// codemodeWarnings reports codemode settings that can't work as written.
// Everything here is a warning: an unusable block must not stop tau loading,
// it just means the tool behaves with defaults or not at all.
func codemodeWarnings(cfg CodemodeConfig) []ConfigIssue {
	var issues []ConfigIssue
	warn := func(format string, args ...any) {
		issues = append(issues, ConfigIssue{Severity: IssueSeverityWarning, Message: fmt.Sprintf(format, args...)})
	}

	switch cfg.Mode {
	case "", CodemodeModeOn, CodemodeModeOnly:
	default:
		warn("codemode.mode %q is not a known mode; use %q or %q", cfg.Mode, CodemodeModeOn, CodemodeModeOnly)
	}
	if cfg.Timeout < 0 {
		warn("codemode.timeout is negative; the default applies")
	}
	if cfg.Timeout > 0 && cfg.Timeout < MinCodemodeTimeout {
		warn("codemode.timeout %s is below the %s minimum; scripts will fail before they can call a tool", cfg.Timeout, MinCodemodeTimeout)
	}
	for _, field := range []struct {
		name  string
		value int
	}{
		{"max_output_tokens", cfg.MaxOutputTokens},
		{"inline_budget_tokens", cfg.InlineBudgetTokens},
		{"max_tool_calls", cfg.MaxToolCalls},
		{"max_concurrency", cfg.MaxConcurrency},
		{"max_scripts", cfg.MaxScripts},
	} {
		if field.value < 0 {
			warn("codemode.%s is negative; the default applies", field.name)
		}
	}
	if cfg.MemoryBytes < 0 {
		warn("codemode.memory_bytes is negative; the default applies")
	}
	if cfg.AdmissionWait < 0 {
		warn("codemode.admission_wait is negative; the default applies")
	}
	codemodeEnvWarnings(warn)
	if slices.Contains(cfg.DenyTools, "") {
		warn("codemode.deny_tools contains an empty entry")
	}
	if cfg.IsOnly() && len(cfg.KeepDeclared) == 0 {
		warn("codemode.mode is %q with codemode.keep_declared empty; the model will only see the codemode tool", CodemodeModeOnly)
	}
	return issues
}

func codemodeEnvWarnings(warn func(string, ...any)) {
	if raw := strings.TrimSpace(os.Getenv("TAU_CODEMODE_MAX_WORKERS")); raw != "" {
		if n, err := strconv.Atoi(raw); err != nil || n <= 0 {
			warn("TAU_CODEMODE_MAX_WORKERS %q is not a positive integer; ignored", raw)
		}
	}
	if strings.TrimSpace(os.Getenv("AI_SDK_CODEMODE_MAX_WORKERS")) != "" {
		warn("AI_SDK_CODEMODE_MAX_WORKERS is set and overrides codemode.max_scripts and TAU_CODEMODE_MAX_WORKERS in the sandbox; prefer TAU_CODEMODE_MAX_WORKERS")
	}
}
