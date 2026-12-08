package app

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	tauchat "github.com/samcharles93/tau/internal/chat"
	"github.com/samcharles93/tau/internal/eventbus"
	"github.com/samcharles93/tau/internal/plugin"
)

type stubSentinelReloader struct {
	calls atomic.Int32
}

func (s *stubSentinelReloader) ReloadExtensions(context.Context, bool) (tauchat.ExtensionReloadResult, error) {
	s.calls.Add(1)
	return tauchat.ExtensionReloadResult{}, nil
}

func TestLoadPluginExtensionsClearsStaleSentinel(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("TAU_CONFIG_DIR", cfgDir)

	sentinelPath := filepath.Join(cfgDir, plugin.SentinelFile)
	if err := os.WriteFile(sentinelPath, []byte("stale\n"), 0o600); err != nil {
		t.Fatalf("write stale sentinel: %v", err)
	}

	mgr, err := plugin.NewManager(plugin.Config{
		PluginsDir: filepath.Join(cfgDir, "plugins"),
	})
	if err != nil {
		t.Fatalf("plugin.NewManager: %v", err)
	}
	defer mgr.Unload(context.Background())

	bus := eventbus.New()
	defer bus.Close()
	pub := eventbus.Publish[tauchat.ChatEvent](bus.Client("test-plugin-load"))

	loadPluginExtensions(context.Background(), mgr, pub, slog.Default())

	if _, err := os.Stat(sentinelPath); !os.IsNotExist(err) {
		t.Fatalf("expected stale sentinel %s to be removed after initial plugin load, stat err = %v", sentinelPath, err)
	}
}

func TestWatchPluginSentinelIgnoresClearedStartupSentinelAndReloadsLaterChange(t *testing.T) {
	sentinelPath := filepath.Join(t.TempDir(), plugin.SentinelFile)
	if err := os.WriteFile(sentinelPath, []byte("stale\n"), 0o600); err != nil {
		t.Fatalf("write stale sentinel: %v", err)
	}

	// Clearing the stale sentinel at startup prevents the watcher from
	// reloading every plugin on its first tick.
	clearPluginSentinel(sentinelPath)

	reloader := &stubSentinelReloader{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchPluginSentinelLoop(ctx, reloader, sentinelPath, 5*time.Millisecond)
	}()

	time.Sleep(30 * time.Millisecond)
	if got := reloader.calls.Load(); got != 0 {
		cancel()
		<-done
		t.Fatalf("expected 0 reloads after clearing stale startup sentinel, got %d", got)
	}

	// A new sentinel written after startup must still trigger a reload and be removed.
	if err := os.WriteFile(sentinelPath, []byte("installed\n"), 0o600); err != nil {
		cancel()
		<-done
		t.Fatalf("write fresh sentinel: %v", err)
	}

	deadline := time.Now().Add(time.Second)
	for reloader.calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done

	if got := reloader.calls.Load(); got != 1 {
		t.Fatalf("expected 1 reload for post-startup sentinel, got %d", got)
	}
	if _, err := os.Stat(sentinelPath); !os.IsNotExist(err) {
		t.Fatalf("expected post-startup sentinel to be removed after reload, stat err = %v", err)
	}
}
