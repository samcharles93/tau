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
		tauconfig.SettingDefaultReasoningEffort,
		tauconfig.SettingUIMessageMode,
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
	assert.Equal(t, "Reasoning mode", reasoning.Label)
	assert.Equal(t, tauchat.SettingKindEnum, reasoning.Kind)
	assert.Equal(t, tauchat.SettingScopeLive, reasoning.Scope)
	assert.Equal(t, tauconfig.ReasoningPeek, reasoning.StringValue)
	assert.Equal(t, []string{"peek", "full", "off"}, reasoning.Options)

	effort := findSettingItem(t, snap, tauconfig.SettingDefaultReasoningEffort)
	assert.Equal(t, settingsGroupUI, effort.Group)
	assert.Equal(t, "Default effort", effort.Label)
	assert.Equal(t, "Default thinking effort for models that support reasoning", effort.Description)
	assert.Equal(t, tauchat.SettingKindEnum, effort.Kind)
	assert.Equal(t, tauchat.SettingScopeLive, effort.Scope)
	assert.Equal(t, tauconfig.ReasoningEffortAuto, effort.StringValue)
	assert.Equal(t, []string{"auto", "low", "medium", "high"}, effort.Options)

	msgMode := findSettingItem(t, snap, tauconfig.SettingUIMessageMode)
	assert.Equal(t, settingsGroupUI, msgMode.Group)
	assert.Equal(t, "Message mode", msgMode.Label)
	assert.Equal(t, "Enter while busy: queue for next turn, or steer before the next step", msgMode.Description)
	assert.Equal(t, tauchat.SettingKindEnum, msgMode.Kind)
	assert.Equal(t, tauchat.SettingScopeLive, msgMode.Scope)
	assert.Equal(t, tauconfig.MessageModeQueue, msgMode.StringValue)
	assert.Equal(t, []string{"queue", "steer"}, msgMode.Options)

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

	snap, err = ctrl.SetEnum(t.Context(), tauconfig.SettingUIMessageMode, tauconfig.MessageModeSteer)
	require.NoError(t, err)
	assert.Equal(t, tauconfig.MessageModeSteer, findSettingItem(t, snap, tauconfig.SettingUIMessageMode).StringValue)

	snap, err = ctrl.SetEnum(t.Context(), tauconfig.SettingDefaultReasoningEffort, tauconfig.ReasoningEffortHigh)
	require.NoError(t, err)
	assert.Equal(t, tauconfig.ReasoningEffortHigh, findSettingItem(t, snap, tauconfig.SettingDefaultReasoningEffort).StringValue)

	data, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "reasoning: off")
	assert.Contains(t, string(data), "message_mode: steer")
	assert.Contains(t, string(data), "default_reasoning_effort: high")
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
	require.NoError(t, os.WriteFile(filepath.Join(cwd, ".tau.yaml"), []byte(`default_reasoning_effort: high
ui:
  reasoning: full
  message_mode: steer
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

	effort := findSettingItem(t, snap, tauconfig.SettingDefaultReasoningEffort)
	assert.Equal(t, tauconfig.ReasoningEffortHigh, effort.StringValue)
	assert.Equal(t, noteLocalOverride, effort.Note)

	msgMode := findSettingItem(t, snap, tauconfig.SettingUIMessageMode)
	assert.Equal(t, tauconfig.MessageModeSteer, msgMode.StringValue)
	assert.Equal(t, noteLocalOverride, msgMode.Note)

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

func TestResolveStartupReasoningEffort(t *testing.T) {
	reasoningModel := tauchat.ChatModelRef{
		ID: "reason-1",
		Config: tauconfig.ModelConfig{
			Reasoning:        true,
			ReasoningEffort:  "medium",
			ReasoningEfforts: []string{"low", "medium", "high"},
		},
	}
	limitedModel := tauchat.ChatModelRef{
		ID: "reason-limited",
		Config: tauconfig.ModelConfig{
			Reasoning:        true,
			ReasoningEfforts: []string{"low", "high"},
		},
	}
	plainModel := tauchat.ChatModelRef{ID: "plain-1"}

	tests := []struct {
		name              string
		cliEffort         string
		cfgDefaultEffort  string
		model             tauchat.ChatModelRef
		wantStartupEffort string
		wantSessionEffort string
	}{
		{
			name:              "explicit CLI flag overrides config default",
			cliEffort:         "low",
			cfgDefaultEffort:  "high",
			model:             reasoningModel,
			wantStartupEffort: "low",
			wantSessionEffort: "low",
		},
		{
			name:              "config default applies when CLI unset and model supports it",
			cfgDefaultEffort:  "high",
			model:             reasoningModel,
			wantStartupEffort: "high",
			wantSessionEffort: "high",
		},
		{
			name:              "config default ignored when unsupported by model",
			cfgDefaultEffort:  "medium",
			model:             limitedModel,
			wantStartupEffort: "",
			wantSessionEffort: "low",
		},
		{
			name:              "config default ignored for non-reasoning model",
			cfgDefaultEffort:  "high",
			model:             plainModel,
			wantStartupEffort: "",
			wantSessionEffort: "",
		},
		{
			name:              "config auto falls back to model default",
			cfgDefaultEffort:  "auto",
			model:             reasoningModel,
			wantStartupEffort: "",
			wantSessionEffort: "medium",
		},
		{
			name:              "empty config falls back to model default",
			model:             reasoningModel,
			wantStartupEffort: "",
			wantSessionEffort: "medium",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			opts := ChatOptions{
				ReasoningEffort: tc.cliEffort,
				Config: tauconfig.Config{
					DefaultReasoningEffort: tc.cfgDefaultEffort,
				},
			}
			got := resolveStartupReasoningEffort(opts, tc.model)
			assert.Equal(t, tc.wantStartupEffort, got)

			sessionOpts := opts
			sessionOpts.ReasoningEffort = got
			sessionCfg := buildSessionConfig(sessionOpts, tc.model, "", nil)
			assert.Equal(t, tc.wantSessionEffort, sessionCfg.Parameters.ReasoningEffort)
		})
	}
}

func TestBuildTUIConfigPopulatesMessageModeAndDefaultReasoningEffort(t *testing.T) {
	setTestConfigDir(t)
	model := tauchat.ChatModelRef{
		ID: "reason-1",
		Config: tauconfig.ModelConfig{
			Reasoning:        true,
			ReasoningEfforts: []string{"low", "medium", "high"},
		},
	}

	opts := ChatOptions{
		Config: tauconfig.Config{
			DefaultReasoningEffort: tauconfig.ReasoningEffortHigh,
			UI: tauconfig.UIConfig{
				MessageMode: tauconfig.MessageModeSteer,
			},
		},
		Provider: tauconfig.ProviderConfig{Name: "acme"},
	}
	tuiCfg := buildTUIConfig(opts, t.TempDir(), nil, "sess-1", model, nil, nil, nil, nil, nil, nil)
	assert.Equal(t, tauconfig.MessageModeSteer, tuiCfg.MessageMode)
	assert.Equal(t, tauconfig.ReasoningEffortHigh, tuiCfg.DefaultReasoningEffort)
	assert.Equal(t, tauconfig.ReasoningEffortHigh, tuiCfg.ReasoningEffort)

	// Default message mode falls back to queue when unset, and unsupported
	// startup models leave ReasoningEffort empty while still forwarding
	// DefaultReasoningEffort for later /model switches.
	plainModel := tauchat.ChatModelRef{ID: "plain-1"}
	defaultOpts := ChatOptions{
		Config: tauconfig.Config{
			DefaultReasoningEffort: tauconfig.ReasoningEffortHigh,
		},
		Provider: tauconfig.ProviderConfig{Name: "acme"},
	}
	plainCfg := buildTUIConfig(defaultOpts, t.TempDir(), nil, "sess-2", plainModel, nil, nil, nil, nil, nil, nil)
	assert.Equal(t, tauconfig.MessageModeQueue, plainCfg.MessageMode)
	assert.Equal(t, tauconfig.ReasoningEffortHigh, plainCfg.DefaultReasoningEffort)
	assert.Empty(t, plainCfg.ReasoningEffort)
}
