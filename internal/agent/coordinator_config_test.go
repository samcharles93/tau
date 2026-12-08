package agent

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/samcharles93/tau/internal/chat"
	"github.com/samcharles93/tau/internal/config"
	"github.com/samcharles93/tau/internal/eventbus"
)

func TestConfigCheckMetricAttachesSessionID(t *testing.T) {
	appCfg := &config.Config{
		DefaultProvider: "local",
		Providers: []config.ProviderConfig{
			{Name: "local", BaseURL: "http://localhost:11434", Auth: config.AuthConfig{Type: config.AuthTypeNone}},
		},
	}

	c, _ := newSummarizeTestCoordinator(t, &summarizeTestStreamer{}, appCfg)
	metricsSub := eventbus.Subscribe[chat.MetricEvent](c.bus.Client("test-config-check-metrics"))

	// Explicit SessionID on ConfigCheckCommand is attached to config.checked.
	require.NoError(t, c.Send(chat.ConfigCheckCommand{
		SessionID:   "sess-explicit",
		RequestedAt: time.Now().UTC(),
	}))
	metric := drainMetricUntil(t, metricsSub, 3*time.Second, func(e chat.MetricEvent) bool {
		return e.Name == "config.checked"
	})
	require.Equal(t, "sess-explicit", metric.SessionID)

	// When a single session is active and cmd.SessionID is empty, the active
	// session ID is attached instead of "".
	require.NoError(t, c.Send(chat.StartChatSessionCommand{
		SessionID: "sess-active",
		Config: chat.ChatSessionConfig{
			Provider: config.ProviderConfig{Name: "local", BaseURL: "http://localhost:11434", Auth: config.AuthConfig{Type: config.AuthTypeNone}},
			Model:    chat.ChatModelRef{ID: "test-model"},
		},
	}))
	require.NoError(t, c.Send(chat.ConfigCheckCommand{
		RequestedAt: time.Now().UTC(),
	}))
	metric = drainMetricUntil(t, metricsSub, 3*time.Second, func(e chat.MetricEvent) bool {
		return e.Name == "config.checked"
	})
	require.Equal(t, "sess-active", metric.SessionID)
}

func drainMetricUntil(t *testing.T, sub *eventbus.Subscriber[chat.MetricEvent], timeout time.Duration, pred func(chat.MetricEvent) bool) chat.MetricEvent {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case evt, ok := <-sub.Events():
			if !ok {
				t.Fatal("metrics subscriber closed before matching event")
			}
			if pred(evt) {
				return evt
			}
		case <-deadline:
			t.Fatal("timed out waiting for matching MetricEvent")
		}
	}
}
