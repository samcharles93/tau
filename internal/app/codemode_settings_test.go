package app

import (
	"testing"

	tauconfig "github.com/samcharles93/tau/internal/config"
)

func TestCodemodeSettingsMaxWorkersEnvPrecedence(t *testing.T) {
	baseCfg := coordinatorConfig{
		ChatOptions: ChatOptions{
			Config: tauconfig.Config{
				Codemode: tauconfig.CodemodeConfig{
					MaxScripts: 3,
				},
			},
		},
	}

	t.Run("uses config max_scripts when env unset", func(t *testing.T) {
		t.Setenv("TAU_CODEMODE_MAX_WORKERS", "")
		got := codemodeSettings(baseCfg)
		if got.MaxScripts != 3 {
			t.Fatalf("MaxScripts = %d, want 3", got.MaxScripts)
		}
	})

	t.Run("TAU_CODEMODE_MAX_WORKERS overrides config max_scripts", func(t *testing.T) {
		t.Setenv("TAU_CODEMODE_MAX_WORKERS", "5")
		got := codemodeSettings(baseCfg)
		if got.MaxScripts != 5 {
			t.Fatalf("MaxScripts = %d, want 5", got.MaxScripts)
		}
	})
}
