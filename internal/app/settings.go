package app

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"

	tauchat "github.com/samcharles93/tau/internal/chat"
	tauconfig "github.com/samcharles93/tau/internal/config"
)

const (
	settingsGroupUI      = "UI"
	settingsGroupContext = "Context & Tools"
	settingsGroupUpdates = "Updates & Diagnostics"

	noteLocalOverride = "local .tau.yaml"
	noteCodemodeEnv   = "TAU_CODEMODE env"
)

type autoCompactToggler interface {
	SetAutoCompactEnabled(bool)
}

type settingsControllerConfig struct {
	ConfigPath  string
	WorkingDir  string
	Coordinator autoCompactToggler
	UpdatesMode *atomic.Pointer[string]
}

// settingsController backs the SettingsController interface with the global
// YAML configuration file and live runtime hooks.
type settingsController struct {
	mu          sync.Mutex
	configPath  string
	workingDir  string
	coordinator autoCompactToggler
	updatesMode *atomic.Pointer[string]
}

var _ tauchat.SettingsController = (*settingsController)(nil)

func newSettingsController(cfg settingsControllerConfig) *settingsController {
	return &settingsController{
		configPath:  strings.TrimSpace(cfg.ConfigPath),
		workingDir:  cfg.WorkingDir,
		coordinator: cfg.Coordinator,
		updatesMode: cfg.UpdatesMode,
	}
}

// Load reads the effective settings snapshot from global config, project-local
// .tau.yaml overrides, and environment overrides without modifying disk.
func (c *settingsController) Load(ctx context.Context) (tauchat.SettingsSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return tauchat.SettingsSnapshot{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	snap, _, err := c.loadLocked()
	return snap, err
}

// SetBool persists a boolean setting to the global config file, applies live
// runtime hooks when wired, and returns the refreshed settings snapshot.
func (c *settingsController) SetBool(ctx context.Context, key string, value bool) (tauchat.SettingsSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return tauchat.SettingsSnapshot{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := tauconfig.UpdateSettingBool(c.resolvedConfigPath(), key, value); err != nil {
		return tauchat.SettingsSnapshot{}, err
	}
	snap, cfg, err := c.loadLocked()
	if err != nil {
		return tauchat.SettingsSnapshot{}, err
	}
	if key == tauconfig.SettingAutoCompactEnabled && c.coordinator != nil {
		c.coordinator.SetAutoCompactEnabled(cfg.AutoCompact.Enabled)
	}
	return snap, nil
}

// SetEnum persists an enum setting to the global config file, applies live
// runtime hooks when wired, and returns the refreshed settings snapshot.
func (c *settingsController) SetEnum(ctx context.Context, key, value string) (tauchat.SettingsSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return tauchat.SettingsSnapshot{}, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := tauconfig.UpdateSettingEnum(c.resolvedConfigPath(), key, value); err != nil {
		return tauchat.SettingsSnapshot{}, err
	}
	snap, cfg, err := c.loadLocked()
	if err != nil {
		return tauchat.SettingsSnapshot{}, err
	}
	if key == tauconfig.SettingUpdatesMode && c.updatesMode != nil {
		setUpdatesModeState(c.updatesMode, effectiveUpdatesMode(cfg.Updates))
	}
	return snap, nil
}

func (c *settingsController) resolvedConfigPath() string {
	if c.configPath != "" {
		return c.configPath
	}
	return tauconfig.GlobalPath()
}

func (c *settingsController) loadLocked() (tauchat.SettingsSnapshot, tauconfig.Config, error) {
	path := c.resolvedConfigPath()
	cfg, localOverrides, err := tauconfig.LoadSettingsState(path, c.workingDir)
	if err != nil {
		return tauchat.SettingsSnapshot{}, tauconfig.Config{}, err
	}

	items := make([]tauchat.SettingItem, 0, 9)
	items = append(items, uiSettingItems(cfg, localOverrides)...)
	items = append(items, c.contextSettingItems(cfg, localOverrides)...)
	items = append(items, c.updatesSettingItems(cfg, localOverrides)...)

	return tauchat.SettingsSnapshot{
		ConfigPath: path,
		Items:      items,
	}, cfg, nil
}

func uiSettingItems(cfg tauconfig.Config, localOverrides map[string]bool) []tauchat.SettingItem {
	return []tauchat.SettingItem{
		{
			Key:         tauconfig.SettingUIReasoning,
			Group:       settingsGroupUI,
			Label:       "Reasoning mode",
			Description: "How model reasoning blocks appear in chat",
			Kind:        tauchat.SettingKindEnum,
			Scope:       tauchat.SettingScopeLive,
			Options:     []string{tauconfig.ReasoningPeek, tauconfig.ReasoningFull, tauconfig.ReasoningOff},
			StringValue: cfg.UI.ReasoningMode(),
			Note:        localOverrideNote(localOverrides, tauconfig.SettingUIReasoning),
		},
		{
			Key:         tauconfig.SettingDefaultReasoningEffort,
			Group:       settingsGroupUI,
			Label:       "Default effort",
			Description: "Default thinking effort for models that support reasoning",
			Kind:        tauchat.SettingKindEnum,
			Scope:       tauchat.SettingScopeLive,
			Options: []string{
				tauconfig.ReasoningEffortAuto,
				tauconfig.ReasoningEffortLow,
				tauconfig.ReasoningEffortMedium,
				tauconfig.ReasoningEffortHigh,
			},
			StringValue: effectiveDefaultReasoningEffort(cfg.DefaultReasoningEffort),
			Note:        localOverrideNote(localOverrides, tauconfig.SettingDefaultReasoningEffort),
		},
		{
			Key:         tauconfig.SettingUIMessageMode,
			Group:       settingsGroupUI,
			Label:       "Message mode",
			Description: "Enter while busy: queue for next turn, or steer before the next step",
			Kind:        tauchat.SettingKindEnum,
			Scope:       tauchat.SettingScopeLive,
			Options:     []string{tauconfig.MessageModeQueue, tauconfig.MessageModeSteer},
			StringValue: cfg.UI.EffectiveMessageMode(),
			Note:        localOverrideNote(localOverrides, tauconfig.SettingUIMessageMode),
		},
		{
			Key:         tauconfig.SettingUIToolCallsDefaultCollapsed,
			Group:       settingsGroupUI,
			Label:       "Collapse tool groups",
			Description: "Start live tool-call groups folded to one line",
			Kind:        tauchat.SettingKindBool,
			Scope:       tauchat.SettingScopeLive,
			BoolValue:   cfg.UI.ToolCallsDefaultCollapsed,
			Note:        localOverrideNote(localOverrides, tauconfig.SettingUIToolCallsDefaultCollapsed),
		},
	}
}

func (c *settingsController) contextSettingItems(cfg tauconfig.Config, localOverrides map[string]bool) []tauchat.SettingItem {
	autoCompactScope := tauchat.SettingScopeNextSession
	if c.coordinator != nil {
		autoCompactScope = tauchat.SettingScopeLive
	}

	codemodeEnabled := cfg.Codemode.Enabled
	codemodeNote := ""
	if envEnabled, ok := tauconfig.CodemodeEnabledFromEnv(); ok {
		codemodeEnabled = envEnabled
		codemodeNote = noteCodemodeEnv
	}

	return []tauchat.SettingItem{
		{
			Key:         tauconfig.SettingAutoCompactEnabled,
			Group:       settingsGroupContext,
			Label:       "Auto-compact history",
			Description: "Summarize older turns before hitting the context limit",
			Kind:        tauchat.SettingKindBool,
			Scope:       autoCompactScope,
			BoolValue:   cfg.AutoCompact.Enabled,
			Note:        localOverrideNote(localOverrides, tauconfig.SettingAutoCompactEnabled),
		},
		{
			Key:         tauconfig.SettingCodemodeEnabled,
			Group:       settingsGroupContext,
			Label:       "Codemode scripting",
			Description: "Expose the JavaScript tool for batching tool calls",
			Kind:        tauchat.SettingKindBool,
			Scope:       tauchat.SettingScopeNextSession,
			BoolValue:   codemodeEnabled,
			Note:        codemodeNote,
		},
		{
			Key:         tauconfig.SettingCodemodeMode,
			Group:       settingsGroupContext,
			Label:       "Codemode tool exposure",
			Description: "Keep standard tools alongside codemode, or expose codemode only",
			Kind:        tauchat.SettingKindEnum,
			Scope:       tauchat.SettingScopeNextSession,
			Options:     []string{tauconfig.CodemodeModeOn, tauconfig.CodemodeModeOnly},
			StringValue: effectiveCodemodeMode(cfg.Codemode),
			Dimmed:      !codemodeEnabled,
		},
	}
}

func (c *settingsController) updatesSettingItems(cfg tauconfig.Config, localOverrides map[string]bool) []tauchat.SettingItem {
	updatesScope := tauchat.SettingScopeNextSession
	if c.updatesMode != nil {
		updatesScope = tauchat.SettingScopeLive
	}

	return []tauchat.SettingItem{
		{
			Key:         tauconfig.SettingUpdatesMode,
			Group:       settingsGroupUpdates,
			Label:       "Update checks",
			Description: "Check GitHub releases on startup and via /update",
			Kind:        tauchat.SettingKindEnum,
			Scope:       updatesScope,
			Options:     []string{tauconfig.UpdatesModeWarn, tauconfig.UpdatesModeDisabled},
			StringValue: effectiveUpdatesMode(cfg.Updates),
			Note:        localOverrideNote(localOverrides, tauconfig.SettingUpdatesMode),
		},
		{
			Key:         tauconfig.SettingDebug,
			Group:       settingsGroupUpdates,
			Label:       "Debug logging",
			Description: "Enable verbose diagnostics and debug mode on startup",
			Kind:        tauchat.SettingKindBool,
			Scope:       tauchat.SettingScopeNextSession,
			BoolValue:   cfg.Debug,
			Note:        localOverrideNote(localOverrides, tauconfig.SettingDebug),
		},
	}
}

func localOverrideNote(overrides map[string]bool, key string) string {
	if overrides[key] {
		return noteLocalOverride
	}
	return ""
}

func effectiveCodemodeMode(cfg tauconfig.CodemodeConfig) string {
	if cfg.IsOnly() {
		return tauconfig.CodemodeModeOnly
	}
	return tauconfig.CodemodeModeOn
}

func effectiveDefaultReasoningEffort(effort string) string {
	switch e := strings.ToLower(strings.TrimSpace(effort)); e {
	case tauconfig.ReasoningEffortAuto, tauconfig.ReasoningEffortLow, tauconfig.ReasoningEffortMedium, tauconfig.ReasoningEffortHigh:
		return e
	default:
		return tauconfig.ReasoningEffortAuto
	}
}

func effectiveUpdatesMode(cfg tauconfig.UpdatesConfig) string {
	if strings.EqualFold(strings.TrimSpace(cfg.Mode), tauconfig.UpdatesModeDisabled) {
		return tauconfig.UpdatesModeDisabled
	}
	return tauconfig.UpdatesModeWarn
}
