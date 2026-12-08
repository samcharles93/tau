package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestUpdateSettingPreservesCommentsKeyOrderAndPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := `# top comment
default_provider: acme # provider note
providers:
  - name: acme
    base_url: https://acme.example
    auth:
      type: none

# ui section
ui:
  tool_calls_default_collapsed: false # keep expanded by default
  reasoning: peek # reasoning inline comment

# bottom section
updates:
  mode: warn # warn on startup
`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	if err := UpdateSettingBool(path, SettingUIToolCallsDefaultCollapsed, true); err != nil {
		t.Fatalf("UpdateSettingBool() error = %v", err)
	}
	if err := UpdateSettingEnum(path, SettingUIReasoning, ReasoningFull); err != nil {
		t.Fatalf("UpdateSettingEnum(ui.reasoning) error = %v", err)
	}
	if err := UpdateSettingEnum(path, SettingUpdatesMode, UpdatesModeDisabled); err != nil {
		t.Fatalf("UpdateSettingEnum(updates.mode) error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	got := string(out)

	for _, want := range []string{
		"# top comment",
		"# provider note",
		"# ui section",
		"# keep expanded by default",
		"# reasoning inline comment",
		"# bottom section",
		"# warn on startup",
		"base_url: https://acme.example",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q to survive in:\n%s", want, got)
		}
	}

	// Verify key ordering stays unchanged.
	order := []int{
		strings.Index(got, "default_provider:"),
		strings.Index(got, "providers:"),
		strings.Index(got, "ui:"),
		strings.Index(got, "tool_calls_default_collapsed:"),
		strings.Index(got, "reasoning:"),
		strings.Index(got, "updates:"),
	}
	if order[0] < 0 || !slices.IsSorted(order) {
		t.Fatalf("expected original key ordering to be preserved, got:\n%s", got)
	}

	// Verify permissions were preserved.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if gotPerm := info.Mode().Perm(); gotPerm != 0o600 {
		t.Fatalf("file perm = %o, want 0600", gotPerm)
	}

	// Verify parsed values.
	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !cfg.UI.ToolCallsDefaultCollapsed {
		t.Error("expected ui.tool_calls_default_collapsed = true")
	}
	if cfg.UI.Reasoning != ReasoningFull {
		t.Errorf("ui.reasoning = %q, want %q", cfg.UI.Reasoning, ReasoningFull)
	}
	if cfg.Updates.Mode != UpdatesModeDisabled {
		t.Errorf("updates.mode = %q, want %q", cfg.Updates.Mode, UpdatesModeDisabled)
	}
}

func TestUpdateSettingCreatesMissingParentWithoutSiblingZeroValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeFile(t, path, "default_provider: acme\n")

	if err := UpdateSettingBool(path, SettingAutoCompactEnabled, true); err != nil {
		t.Fatalf("UpdateSettingBool(auto_compact.enabled) error = %v", err)
	}
	if err := UpdateSettingEnum(path, SettingCodemodeMode, CodemodeModeOnly); err != nil {
		t.Fatalf("UpdateSettingEnum(codemode.mode) error = %v", err)
	}
	if err := UpdateSettingBool(path, SettingDebug, true); err != nil {
		t.Fatalf("UpdateSettingBool(debug) error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	got := string(out)

	// Must not stamp sibling zero-value keys into newly created blocks.
	for _, forbidden := range []string{
		"threshold_ratio",
		"target_ratio",
		"reserve_tokens",
		"max_output_tokens",
		"timeout",
		"deny_tools",
		"show_reasoning",
		"metrics:",
	} {
		if strings.Contains(got, forbidden) {
			t.Errorf("unexpected sibling key %q stamped into config:\n%s", forbidden, got)
		}
	}

	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !cfg.AutoCompact.Enabled {
		t.Error("expected auto_compact.enabled = true")
	}
	if cfg.Codemode.Mode != CodemodeModeOnly {
		t.Errorf("codemode.mode = %q, want %q", cfg.Codemode.Mode, CodemodeModeOnly)
	}
	if cfg.Codemode.Enabled {
		t.Error("expected codemode.enabled to remain false")
	}
	if !cfg.Debug {
		t.Error("expected debug = true")
	}
}

func TestUpdateSettingConvertsNullParentMappingInPlace(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	writeFile(t, path, `# header
ui: # empty ui block
default_provider: acme
`)

	if err := UpdateSettingEnum(path, SettingUIReasoning, ReasoningOff); err != nil {
		t.Fatalf("UpdateSettingEnum() error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	got := string(out)
	if !strings.Contains(got, "# empty ui block") {
		t.Errorf("expected comment on null parent to survive, got:\n%s", got)
	}
	if strings.Contains(got, "show_reasoning") {
		t.Errorf("expected show_reasoning not to be inserted when absent, got:\n%s", got)
	}

	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.UI.Reasoning != ReasoningOff {
		t.Errorf("ui.reasoning = %q, want %q", cfg.UI.Reasoning, ReasoningOff)
	}
}

func TestUpdateSettingUIReasoningSyncsShowReasoningOnlyWhenPresent(t *testing.T) {
	t.Run("syncs existing show_reasoning in place", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		writeFile(t, path, `ui:
  show_reasoning: true # legacy toggle
`)

		if err := UpdateSettingEnum(path, SettingUIReasoning, ReasoningOff); err != nil {
			t.Fatalf("UpdateSettingEnum(off) error = %v", err)
		}
		out, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}
		got := string(out)
		if !strings.Contains(got, "# legacy toggle") {
			t.Errorf("expected inline comment on show_reasoning to survive, got:\n%s", got)
		}
		var cfg Config
		if err := yaml.Unmarshal(out, &cfg); err != nil {
			t.Fatalf("Unmarshal() error = %v", err)
		}
		if cfg.UI.Reasoning != ReasoningOff || cfg.UI.ShowReasoning {
			t.Fatalf("got reasoning=%q show_reasoning=%v, want off/false", cfg.UI.Reasoning, cfg.UI.ShowReasoning)
		}

		if err := UpdateSettingEnum(path, SettingUIReasoning, ReasoningPeek); err != nil {
			t.Fatalf("UpdateSettingEnum(peek) error = %v", err)
		}
		out, err = os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}
		if err := yaml.Unmarshal(out, &cfg); err != nil {
			t.Fatalf("Unmarshal() error = %v", err)
		}
		if cfg.UI.Reasoning != ReasoningPeek || !cfg.UI.ShowReasoning {
			t.Fatalf("got reasoning=%q show_reasoning=%v, want peek/true", cfg.UI.Reasoning, cfg.UI.ShowReasoning)
		}
	})

	t.Run("does not insert show_reasoning when absent", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		writeFile(t, path, `ui:
  reasoning: peek
`)

		if err := UpdateSettingEnum(path, SettingUIReasoning, ReasoningOff); err != nil {
			t.Fatalf("UpdateSettingEnum(off) error = %v", err)
		}
		out, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}
		if strings.Contains(string(out), "show_reasoning") {
			t.Fatalf("expected show_reasoning not to be inserted, got:\n%s", out)
		}
	})
}

func TestUpdateSettingCreatesFileWhenMissingAndDefaultsToGlobalPath(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", dir)

	if err := UpdateSettingBool("", SettingCodemodeEnabled, true); err != nil {
		t.Fatalf("UpdateSettingBool() error = %v", err)
	}

	out, err := os.ReadFile(GlobalPath())
	if err != nil {
		t.Fatalf("ReadFile(GlobalPath()) error = %v", err)
	}
	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if !cfg.Codemode.Enabled {
		t.Fatal("expected codemode.enabled = true")
	}
}

func TestUpdateSettingRejectsInvalidKeysValuesAndStructureWithoutTouchingDisk(t *testing.T) {
	t.Run("rejects unknown key and invalid values without modifying existing file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "config.yaml")
		original := "debug: false\n"
		writeFile(t, path, original)

		cases := []struct {
			name string
			fn   func() error
		}{
			{"unknown bool key", func() error { return UpdateSettingBool(path, "metrics.tui", true) }},
			{"unknown enum key", func() error { return UpdateSettingEnum(path, "unknown.key", "foo") }},
			{"bool call on enum key", func() error { return UpdateSettingBool(path, SettingUIReasoning, true) }},
			{"enum call on bool key", func() error { return UpdateSettingEnum(path, SettingDebug, "true") }},
			{"invalid reasoning enum", func() error { return UpdateSettingEnum(path, SettingUIReasoning, "verbose") }},
			{"bool call on message_mode", func() error { return UpdateSettingBool(path, SettingUIMessageMode, true) }},
			{"invalid message_mode enum", func() error { return UpdateSettingEnum(path, SettingUIMessageMode, "cancel") }},
			{"bool call on default_reasoning_effort", func() error { return UpdateSettingBool(path, SettingDefaultReasoningEffort, true) }},
			{"invalid default_reasoning_effort enum", func() error { return UpdateSettingEnum(path, SettingDefaultReasoningEffort, "turbo") }},
			{"invalid codemode mode", func() error { return UpdateSettingEnum(path, SettingCodemodeMode, "off") }},
			{"reserved auto updates mode", func() error { return UpdateSettingEnum(path, SettingUpdatesMode, "auto") }},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if err := tc.fn(); err == nil {
					t.Fatalf("expected error for %s, got nil", tc.name)
				}
				got, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("ReadFile() error = %v", err)
				}
				if string(got) != original {
					t.Fatalf("file was modified on error:\ngot:\n%s\nwant:\n%s", got, original)
				}
			})
		}
	})

	t.Run("rejects unknown key without creating missing file", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "missing.yaml")
		if err := UpdateSettingBool(path, "metrics.session", true); err == nil {
			t.Fatal("expected error for unknown setting")
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected missing file not to be created, stat err = %v", err)
		}
	})

	t.Run("rejects non-mapping intermediate parent without touching disk", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		original := "ui: true\n"
		writeFile(t, path, original)

		if err := UpdateSettingEnum(path, SettingUIReasoning, ReasoningFull); err == nil {
			t.Fatal("expected error for non-mapping intermediate")
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}
		if string(got) != original {
			t.Fatalf("file was modified on error: got %q, want %q", got, original)
		}
	})

	t.Run("rejects non-mapping root document without touching disk", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		original := "- item1\n- item2\n"
		writeFile(t, path, original)

		if err := UpdateSettingBool(path, SettingDebug, true); err == nil {
			t.Fatal("expected error for sequence root")
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}
		if string(got) != original {
			t.Fatalf("file was modified on error: got %q, want %q", got, original)
		}
	})

	t.Run("rejects file failing Validate without touching disk", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "config.yaml")
		original := "auto_compact:\n  reserve_tokens: -5\n"
		writeFile(t, path, original)

		if err := UpdateSettingBool(path, SettingDebug, true); err == nil {
			t.Fatal("expected validation error")
		}
		got, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile() error = %v", err)
		}
		if string(got) != original {
			t.Fatalf("file was modified on validation failure: got %q, want %q", got, original)
		}
	})
}

func TestLoadSettingsStateMergesWithoutMutatingDisk(t *testing.T) {
	globalDir := t.TempDir()
	globalPath := filepath.Join(globalDir, "config.yaml")
	globalContent := `default_reasoning_effort: low
ui:
  reasoning: full
  message_mode: queue
auto_compact:
  enabled: true
updates:
  mode: warn
`
	writeFile(t, globalPath, globalContent)

	cwd := t.TempDir()
	localPath := filepath.Join(cwd, localConfigName)
	writeFile(t, localPath, `default_reasoning_effort: high
ui:
  message_mode: steer
  tool_calls_default_collapsed: true
auto_compact:
  enabled: false
updates:
  mode: disabled
debug: true
`)

	cfg, overrides, err := LoadSettingsState(globalPath, cwd)
	if err != nil {
		t.Fatalf("LoadSettingsState() error = %v", err)
	}

	// Global file must remain untouched (no syncConfigSchema backfill).
	afterGlobal, err := os.ReadFile(globalPath)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	if string(afterGlobal) != globalContent {
		t.Fatalf("LoadSettingsState mutated global config:\ngot:\n%s\nwant:\n%s", afterGlobal, globalContent)
	}

	if cfg.UI.ReasoningMode() != ReasoningFull {
		t.Errorf("ReasoningMode = %q, want %q", cfg.UI.ReasoningMode(), ReasoningFull)
	}
	if cfg.UI.EffectiveMessageMode() != MessageModeSteer {
		t.Errorf("EffectiveMessageMode = %q, want %q", cfg.UI.EffectiveMessageMode(), MessageModeSteer)
	}
	if cfg.DefaultReasoningEffort != ReasoningEffortHigh {
		t.Errorf("DefaultReasoningEffort = %q, want %q", cfg.DefaultReasoningEffort, ReasoningEffortHigh)
	}
	if !cfg.UI.ToolCallsDefaultCollapsed {
		t.Error("expected ToolCallsDefaultCollapsed = true from local override")
	}
	if cfg.AutoCompact.Enabled {
		t.Error("expected AutoCompact.Enabled = false from local override")
	}
	if cfg.Updates.Mode != UpdatesModeDisabled {
		t.Errorf("Updates.Mode = %q, want %q", cfg.Updates.Mode, UpdatesModeDisabled)
	}
	if !cfg.Debug {
		t.Error("expected Debug = true from local override")
	}

	if overrides[SettingUIReasoning] {
		t.Error("did not expect ui.reasoning to be marked as local override")
	}
	for _, key := range []string{
		SettingUIMessageMode,
		SettingDefaultReasoningEffort,
		SettingUIToolCallsDefaultCollapsed,
		SettingAutoCompactEnabled,
		SettingUpdatesMode,
		SettingDebug,
	} {
		if !overrides[key] {
			t.Errorf("expected %s to be marked as local override", key)
		}
	}
}

func TestUpdateSettingMessageModeAndDefaultReasoningEffortPreserveComments(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	original := `# header comment
default_provider: acme
default_reasoning_effort: auto # preferred effort

ui:
  reasoning: peek # reasoning display
  message_mode: queue # mid-turn behavior
`
	if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}

	if err := UpdateSettingEnum(path, SettingUIMessageMode, MessageModeSteer); err != nil {
		t.Fatalf("UpdateSettingEnum(ui.message_mode) error = %v", err)
	}
	if err := UpdateSettingEnum(path, SettingDefaultReasoningEffort, ReasoningEffortHigh); err != nil {
		t.Fatalf("UpdateSettingEnum(default_reasoning_effort) error = %v", err)
	}

	out, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile() error = %v", err)
	}
	got := string(out)
	for _, want := range []string{
		"# header comment",
		"# preferred effort",
		"# reasoning display",
		"# mid-turn behavior",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("expected comment %q to survive in:\n%s", want, got)
		}
	}

	var cfg Config
	if err := yaml.Unmarshal(out, &cfg); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
	if cfg.UI.MessageMode != MessageModeSteer {
		t.Errorf("ui.message_mode = %q, want %q", cfg.UI.MessageMode, MessageModeSteer)
	}
	if cfg.DefaultReasoningEffort != ReasoningEffortHigh {
		t.Errorf("default_reasoning_effort = %q, want %q", cfg.DefaultReasoningEffort, ReasoningEffortHigh)
	}
}
