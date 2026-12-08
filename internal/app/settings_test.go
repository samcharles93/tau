package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	tauchat "github.com/samcharles93/tau/internal/chat"
	tauconfig "github.com/samcharles93/tau/internal/config"
)

type stubAutoCompactToggler struct {
	calls []bool
}

func (s *stubAutoCompactToggler) SetAutoCompactEnabled(enabled bool) {
	s.calls = append(s.calls, enabled)
}

func findSettingItem(t *testing.T, snap tauchat.SettingsSnapshot, key string) tauchat.SettingItem {
	t.Helper()
	for _, item := range snap.Items {
		if item.Key == key {
			return item
		}
	}
	t.Fatalf("setting %q not found in snapshot", key)
	return tauchat.SettingItem{}
}

func TestSettingsControllerLoadDefaultsAndInventory(t *testing.T) {
	dir := setTestConfigDir(t)
	cwd := t.TempDir()
	t.Setenv("TAU_CODEMODE", "")

	ctrl := newSettingsController(settingsControllerConfig{
		WorkingDir:  cwd,
		Coordinator: &stubAutoCompactToggler{},
		UpdatesMode: newUpdatesModeState(tauconfig.UpdatesModeWarn),
	})

	snap, err := ctrl.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "config.yaml"), snap.ConfigPath)

	wantOrder := []string{
		tauconfig.SettingUIReasoning,
		tauconfig.SettingUIToolCallsDefaultCollapsed,
		tauconfig.SettingAutoCompactEnabled,
		tauconfig.SettingCodemodeEnabled,
		tauconfig.SettingCodemodeMode,
		tauconfig.SettingUpdatesMode,
		tauconfig.SettingDebug,
	}
	gotOrder := make([]string, 0, len(snap.Items))
	for _, item := range snap.Items {
		gotOrder = append(gotOrder, item.Key)
	}
	assert.Equal(t, wantOrder, gotOrder)

	reasoning := findSettingItem(t, snap, tauconfig.SettingUIReasoning)
	assert.Equal(t, settingsGroupUI, reasoning.Group)
	assert.Equal(t, tauchat.SettingKindEnum, reasoning.Kind)
	assert.Equal(t, tauchat.SettingScopeLive, reasoning.Scope)
	assert.Equal(t, tauconfig.ReasoningPeek, reasoning.StringValue)
	assert.Equal(t, []string{"peek", "full", "off"}, reasoning.Options)

	collapsed := findSettingItem(t, snap, tauconfig.SettingUIToolCallsDefaultCollapsed)
	assert.Equal(t, tauchat.SettingKindBool, collapsed.Kind)
	assert.Equal(t, tauchat.SettingScopeLive, collapsed.Scope)
	assert.False(t, collapsed.BoolValue)

	autoCompact := findSettingItem(t, snap, tauconfig.SettingAutoCompactEnabled)
	assert.Equal(t, settingsGroupContext, autoCompact.Group)
	assert.Equal(t, tauchat.SettingScopeLive, autoCompact.Scope)
	assert.False(t, autoCompact.BoolValue)

	cmEnabled := findSettingItem(t, snap, tauconfig.SettingCodemodeEnabled)
	assert.Equal(t, tauchat.SettingScopeNextSession, cmEnabled.Scope)
	assert.False(t, cmEnabled.BoolValue)
	assert.Empty(t, cmEnabled.Note)

	cmMode := findSettingItem(t, snap, tauconfig.SettingCodemodeMode)
	assert.Equal(t, tauchat.SettingScopeNextSession, cmMode.Scope)
	assert.Equal(t, tauconfig.CodemodeModeOn, cmMode.StringValue)
	assert.True(t, cmMode.Dimmed, "codemode.mode should be dimmed while codemode.enabled is false")

	updates := findSettingItem(t, snap, tauconfig.SettingUpdatesMode)
	assert.Equal(t, settingsGroupUpdates, updates.Group)
	assert.Equal(t, tauchat.SettingScopeLive, updates.Scope)
	assert.Equal(t, tauconfig.UpdatesModeWarn, updates.StringValue)
	assert.Equal(t, []string{"warn", "disabled"}, updates.Options)

	debugItem := findSettingItem(t, snap, tauconfig.SettingDebug)
	assert.Equal(t, tauchat.SettingScopeNextSession, debugItem.Scope)
	assert.False(t, debugItem.BoolValue)
}

func TestSettingsControllerSetPersistsAndTriggersLiveHooks(t *testing.T) {
	dir := setTestConfigDir(t)
	cwd := t.TempDir()
	t.Setenv("TAU_CODEMODE", "")

	toggler := &stubAutoCompactToggler{}
	updatesMode := newUpdatesModeState(tauconfig.UpdatesModeWarn)
	ctrl := newSettingsController(settingsControllerConfig{
		WorkingDir:  cwd,
		Coordinator: toggler,
		UpdatesMode: updatesMode,
	})

	snap, err := ctrl.SetBool(t.Context(), tauconfig.SettingAutoCompactEnabled, true)
	require.NoError(t, err)
	assert.True(t, findSettingItem(t, snap, tauconfig.SettingAutoCompactEnabled).BoolValue)
	assert.Equal(t, []bool{true}, toggler.calls)

	snap, err = ctrl.SetEnum(t.Context(), tauconfig.SettingUpdatesMode, tauconfig.UpdatesModeDisabled)
	require.NoError(t, err)
	assert.Equal(t, tauconfig.UpdatesModeDisabled, findSettingItem(t, snap, tauconfig.SettingUpdatesMode).StringValue)
	assert.Equal(t, tauconfig.UpdatesModeDisabled, currentUpdatesMode(updatesMode))

	snap, err = ctrl.SetBool(t.Context(), tauconfig.SettingCodemodeEnabled, true)
	require.NoError(t, err)
	assert.True(t, findSettingItem(t, snap, tauconfig.SettingCodemodeEnabled).BoolValue)
	assert.False(t, findSettingItem(t, snap, tauconfig.SettingCodemodeMode).Dimmed)

	snap, err = ctrl.SetEnum(t.Context(), tauconfig.SettingUIReasoning, tauconfig.ReasoningOff)
	require.NoError(t, err)
	assert.Equal(t, tauconfig.ReasoningOff, findSettingItem(t, snap, tauconfig.SettingUIReasoning).StringValue)

	data, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "reasoning: off")
	assert.Contains(t, string(data), "enabled: true")
	assert.Contains(t, string(data), "mode: disabled")
}

func TestSettingsControllerEnvAndLocalOverrides(t *testing.T) {
	dir := setTestConfigDir(t)
	cwd := t.TempDir()
	t.Setenv("TAU_CODEMODE", "1")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(`updates:
  mode: auto
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(cwd, ".tau.yaml"), []byte(`ui:
  reasoning: full
  tool_calls_default_collapsed: true
debug: true
`), 0o644))

	ctrl := newSettingsController(settingsControllerConfig{
		WorkingDir: cwd,
	})

	snap, err := ctrl.Load(t.Context())
	require.NoError(t, err)

	reasoning := findSettingItem(t, snap, tauconfig.SettingUIReasoning)
	assert.Equal(t, tauconfig.ReasoningFull, reasoning.StringValue)
	assert.Equal(t, noteLocalOverride, reasoning.Note)

	collapsed := findSettingItem(t, snap, tauconfig.SettingUIToolCallsDefaultCollapsed)
	assert.True(t, collapsed.BoolValue)
	assert.Equal(t, noteLocalOverride, collapsed.Note)

	cmEnabled := findSettingItem(t, snap, tauconfig.SettingCodemodeEnabled)
	assert.True(t, cmEnabled.BoolValue)
	assert.Equal(t, noteCodemodeEnv, cmEnabled.Note)
	assert.False(t, findSettingItem(t, snap, tauconfig.SettingCodemodeMode).Dimmed)

	// Reserved "auto" normalizes to "warn" in the displayed snapshot.
	updates := findSettingItem(t, snap, tauconfig.SettingUpdatesMode)
	assert.Equal(t, tauconfig.UpdatesModeWarn, updates.StringValue)
	assert.Equal(t, tauchat.SettingScopeNextSession, updates.Scope, "nil updatesMode falls back to next_session scope")

	// Nil coordinator falls back to next_session scope.
	autoCompact := findSettingItem(t, snap, tauconfig.SettingAutoCompactEnabled)
	assert.Equal(t, tauchat.SettingScopeNextSession, autoCompact.Scope)

	debugItem := findSettingItem(t, snap, tauconfig.SettingDebug)
	assert.True(t, debugItem.BoolValue)
	assert.Equal(t, noteLocalOverride, debugItem.Note)
}

func TestSettingsControllerRejectsInvalidAndCancelledContext(t *testing.T) {
	setTestConfigDir(t)
	ctrl := newSettingsController(settingsControllerConfig{
		WorkingDir: t.TempDir(),
	})

	_, err := ctrl.SetBool(t.Context(), "metrics.tui", true)
	require.Error(t, err)

	_, err = ctrl.SetEnum(t.Context(), tauconfig.SettingUpdatesMode, "auto")
	require.Error(t, err)

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = ctrl.Load(cancelled)
	require.ErrorIs(t, err, context.Canceled)
	_, err = ctrl.SetBool(cancelled, tauconfig.SettingDebug, true)
	require.ErrorIs(t, err, context.Canceled)
	_, err = ctrl.SetEnum(cancelled, tauconfig.SettingUIReasoning, tauconfig.ReasoningFull)
	require.ErrorIs(t, err, context.Canceled)
}
