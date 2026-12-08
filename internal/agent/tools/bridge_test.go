package tools

import (
	"strings"
	"sync"
	"testing"
)

func TestNonInteractiveBridgeLog(t *testing.T) {
	var bridge UIBridge = NonInteractiveBridge{}
	// This will fail to compile until Log is added to UIBridge and NonInteractiveBridge
	bridge.Log("test chunk")
}

// logRecordingBridge is a UIBridge that records Log chunks, for asserting
// tools forward live progress when a bridge is supplied.
type logRecordingBridge struct {
	NonInteractiveBridge
	mu   sync.Mutex
	logs []string
}

func (b *logRecordingBridge) Log(chunk string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.logs = append(b.logs, chunk)
}

func (b *logRecordingBridge) joined() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.logs, "")
}
