package tui2

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	tauchat "github.com/samcharles93/tau/internal/chat"
)

type fakeSettingsController struct {
	snapshot tauchat.SettingsSnapshot
	loadErr  error
	saveErr  error
	calls    []string
}

func newFakeSettingsController() *fakeSettingsController {
	return &fakeSettingsController{
		snapshot: tauchat.SettingsSnapshot{
			ConfigPath: "/tmp/tau-test/config.yaml",
			Items: []tauchat.SettingItem{
				{
					Key:         "ui.reasoning",
					Group:       "UI",
					Label:       "Reasoning display",
					Description: "Show model reasoning blocks",
					Kind:        tauchat.SettingKindEnum,
					Scope:       tauchat.SettingScopeLive,
					StringValue: "peek",
					Options:     []string{"peek", "full", "off"},
				},
				{
					Key:         "ui.tool_calls_default_collapsed",
					Group:       "UI",
					Label:       "Collapse tool calls",
					Description: "Start tool groups folded",
					Kind:        tauchat.SettingKindBool,
					Scope:       tauchat.SettingScopeLive,
					BoolValue:   true,
				},
				{
					Key:         "codemode.enabled",
					Group:       "Context & Tools",
					Label:       "Code mode",
					Description: "Run scripts in QuickJS sandbox",
					Kind:        tauchat.SettingKindBool,
					Scope:       tauchat.SettingScopeNextSession,
					BoolValue:   false,
					Note:        "TAU_CODEMODE env",
					Dimmed:      true,
				},
				{
					Key:         "updates.check",
					Group:       "Updates & Diagnostics",
					Label:       "Check for updates",
					Description: "Check releases on startup",
					Kind:        tauchat.SettingKindBool,
					Scope:       tauchat.SettingScopeNextSession,
					BoolValue:   true,
					Note:        ".tau.yaml",
				},
			},
		},
	}
}

func (f *fakeSettingsController) Load(_ context.Context) (tauchat.SettingsSnapshot, error) {
	if f.loadErr != nil {
		return tauchat.SettingsSnapshot{}, f.loadErr
	}
	return f.cloneSnapshot(), nil
}

func (f *fakeSettingsController) SetBool(_ context.Context, key string, value bool) (tauchat.SettingsSnapshot, error) {
	f.calls = append(f.calls, fmt.Sprintf("bool:%s=%v", key, value))
	if f.saveErr != nil {
		return tauchat.SettingsSnapshot{}, f.saveErr
	}
	for i := range f.snapshot.Items {
		if f.snapshot.Items[i].Key == key {
			f.snapshot.Items[i].BoolValue = value
			break
		}
	}
	return f.cloneSnapshot(), nil
}

func (f *fakeSettingsController) SetEnum(_ context.Context, key, value string) (tauchat.SettingsSnapshot, error) {
	f.calls = append(f.calls, fmt.Sprintf("enum:%s=%s", key, value))
	if f.saveErr != nil {
		return tauchat.SettingsSnapshot{}, f.saveErr
	}
	for i := range f.snapshot.Items {
		if f.snapshot.Items[i].Key == key {
			f.snapshot.Items[i].StringValue = value
			break
		}
	}
	return f.cloneSnapshot(), nil
}

func (f *fakeSettingsController) cloneSnapshot() tauchat.SettingsSnapshot {
	items := make([]tauchat.SettingItem, len(f.snapshot.Items))
	copy(items, f.snapshot.Items)
	return tauchat.SettingsSnapshot{
		ConfigPath: f.snapshot.ConfigPath,
		Items:      items,
	}
}

func openTestSettings(t *testing.T, width, height int) (*model, *fakeSettingsController) {
	t.Helper()
	m := newTestModel(&fakeRuntime{}, nil)
	m.width = width
	m.height = height
	ctrl := newFakeSettingsController()
	m.settings = ctrl

	cmd := m.cmdSettings("")
	if cmd == nil {
		t.Fatal("cmdSettings returned nil cmd")
	}
	if m.settingsOverlay == nil || !m.settingsOverlay.loading {
		t.Fatal("expected settings overlay in loading state")
	}
	m.Update(cmd())
	if m.settingsOverlay.loading {
		t.Fatal("expected settings overlay to finish loading")
	}
	return m, ctrl
}

func TestSettingsCmdWithoutControllerNotifies(t *testing.T) {
	m := newTestModel(&fakeRuntime{}, nil)
	m.settings = nil

	m.cmdSettings("")

	if m.settingsOverlay != nil {
		t.Fatal("expected overlay to stay closed when controller is nil")
	}
	if !strings.Contains(m.notification, "not available") {
		t.Fatalf("notification = %q, want unavailable message", m.notification)
	}
}

func TestSettingsEntryPoints(t *testing.T) {
	t.Run("slash settings", func(t *testing.T) {
		m := newTestModel(&fakeRuntime{}, nil)
		m.settings = newFakeSettingsController()
		m.input = "/settings"
		m.inputCursor = len(m.input)

		cmd := m.submitInput()
		if m.settingsOverlay == nil {
			t.Fatal("expected /settings to open overlay")
		}
		if cmd == nil {
			t.Fatal("expected async load cmd")
		}
	})

	t.Run("slash prefs alias", func(t *testing.T) {
		m := newTestModel(&fakeRuntime{}, nil)
		m.settings = newFakeSettingsController()
		m.input = "/prefs"
		m.inputCursor = len(m.input)

		m.submitInput()
		if m.settingsOverlay == nil {
			t.Fatal("expected /prefs alias to open overlay")
		}
	})

	t.Run("ctrl+p palette opens directly", func(t *testing.T) {
		m := newTestModel(&fakeRuntime{}, nil)
		m.settings = newFakeSettingsController()
		m.input = "keep draft"
		m.inputCursor = len(m.input)

		m.dispatchKey(key('p', tea.ModCtrl))
		for _, r := range "settings" {
			m.dispatchKey(charKey(r))
		}
		cmd := m.dispatchKey(key(tea.KeyEnter, 0))

		if m.settingsOverlay == nil {
			t.Fatal("expected palette accept to open settings overlay")
		}
		if m.palette != nil {
			t.Fatal("expected command palette to close")
		}
		if m.input != "keep draft" {
			t.Fatalf("input = %q, want composer untouched", m.input)
		}
		if cmd == nil {
			t.Fatal("expected async load cmd from palette")
		}
	})
}

func TestSettingsRenderLayoutAndResponsiveEnum(t *testing.T) {
	m, _ := openTestSettings(t, 120, 40)
	rendered, _, _, hits := m.settingsLayout()
	plain := stripANSI(rendered)

	for _, want := range []string{
		"Settings",
		"UI",
		"CONTEXT & TOOLS",
		"UPDATES & DIAGNOSTICS",
		"▸ Reasoning display",
		"·",
		"◉ peek",
		"○ full",
		"○ off",
		"[●─ on ]",
		"[─○ off]",
		"[next session]",
		"[TAU_CODEMODE env]",
		"[.tau.yaml]",
		"/tmp/tau-test/config.yaml",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("wide settings render missing %q\n%s", want, plain)
		}
	}
	if len(hits) != 4 {
		t.Fatalf("hits = %d, want 4", len(hits))
	}
	if len(hits[0].optionHits) != 3 {
		t.Fatalf("enum optionHits = %d, want 3", len(hits[0].optionHits))
	}

	// Narrow terminal collapses inline enum pills into compact ‹ value ›.
	m.width = 60
	narrow, _, _, narrowHits := m.settingsLayout()
	narrowPlain := stripANSI(narrow)
	if !strings.Contains(narrowPlain, "‹ peek ›") {
		t.Errorf("narrow render missing compact enum control:\n%s", narrowPlain)
	}
	if strings.Contains(narrowPlain, "◉ peek") {
		t.Errorf("narrow render should not use wide inline radio:\n%s", narrowPlain)
	}
	if len(narrowHits[0].optionHits) != 0 {
		t.Fatalf("narrow optionHits = %d, want 0", len(narrowHits[0].optionHits))
	}
}

func TestSettingsKeyboardNavigationAndMutations(t *testing.T) {
	m, ctrl := openTestSettings(t, 120, 40)

	// Unhandled key is swallowed without editing composer.
	m.dispatchKey(charKey('x'))
	if m.input != "" {
		t.Fatalf("input = %q, want empty", m.input)
	}

	// Cycle enum forward with Space: peek -> full.
	cmd := m.dispatchKey(charKey(' '))
	if cmd == nil {
		t.Fatal("expected save cmd on Space")
	}
	m.Update(cmd())

	// Cycle enum backward with Left: full -> peek.
	cmd = m.dispatchKey(key(tea.KeyLeft, 0))
	if cmd == nil {
		t.Fatal("expected save cmd on Left")
	}
	m.Update(cmd())

	// Wrap backward with 'h': peek -> off.
	cmd = m.dispatchKey(charKey('h'))
	if cmd == nil {
		t.Fatal("expected save cmd on h")
	}
	m.Update(cmd())

	// Move down to bool item (currently true).
	m.dispatchKey(charKey('j'))
	if m.settingsOverlay.selected != 1 {
		t.Fatalf("selected = %d, want 1", m.settingsOverlay.selected)
	}
	// Right on already-true bool is a no-op.
	if cmd := m.dispatchKey(key(tea.KeyRight, 0)); cmd != nil {
		t.Fatal("expected no-op when setting already-true bool to true")
	}
	// Left sets bool to false.
	cmd = m.dispatchKey(key(tea.KeyLeft, 0))
	if cmd == nil {
		t.Fatal("expected save cmd on Left for true bool")
	}
	m.Update(cmd())

	// End jumps to last item, Home jumps back to 0.
	m.dispatchKey(key(tea.KeyEnd, 0))
	if m.settingsOverlay.selected != 3 {
		t.Fatalf("selected after End = %d, want 3", m.settingsOverlay.selected)
	}
	m.dispatchKey(key(tea.KeyHome, 0))
	if m.settingsOverlay.selected != 0 {
		t.Fatalf("selected after Home = %d, want 0", m.settingsOverlay.selected)
	}

	wantCalls := []string{
		"enum:ui.reasoning=full",
		"enum:ui.reasoning=peek",
		"enum:ui.reasoning=off",
		"bool:ui.tool_calls_default_collapsed=false",
	}
	if strings.Join(ctrl.calls, ",") != strings.Join(wantCalls, ",") {
		t.Fatalf("calls = %v, want %v", ctrl.calls, wantCalls)
	}

	// q closes the overlay.
	m.dispatchKey(charKey('q'))
	if m.settingsOverlay != nil {
		t.Fatal("expected q to close settings overlay")
	}
}

func TestSettingsLiveApplyFlashAndErrorHandling(t *testing.T) {
	m, ctrl := openTestSettings(t, 120, 40)

	// Toggle ui.reasoning -> full applies live and starts 3-tick flash.
	cmd := m.dispatchKey(key(tea.KeyEnter, 0))
	m.Update(cmd())

	if got := m.reasoningMode(); got != "full" {
		t.Fatalf("reasoningMode = %q, want %q", got, "full")
	}
	if !strings.Contains(m.settingsOverlay.statusText, "Saved to /tmp/tau-test/config.yaml") {
		t.Fatalf("statusText = %q, want Saved to config path", m.settingsOverlay.statusText)
	}
	if m.settingsOverlay.flashFrames != settingsFlashTicks || !m.animating() {
		t.Fatalf("flashFrames = %d animating = %v, want %d and true", m.settingsOverlay.flashFrames, m.animating(), settingsFlashTicks)
	}
	for range settingsFlashTicks {
		m.handleTickMsg()
	}
	if m.settingsOverlay.flashFrames != 0 || m.animating() {
		t.Fatalf("after %d ticks: flashFrames = %d animating = %v, want 0 and false", settingsFlashTicks, m.settingsOverlay.flashFrames, m.animating())
	}

	// Toggle ui.tool_calls_default_collapsed applies live.
	m.dispatchKey(key(tea.KeyDown, 0))
	cmd = m.dispatchKey(key(tea.KeyEnter, 0))
	m.Update(cmd())
	if m.toolCallsDefaultCollapsed {
		t.Fatal("expected toolCallsDefaultCollapsed to update live to false")
	}

	// Toggle next-session setting updates footer to next-session note.
	m.dispatchKey(key(tea.KeyDown, 0))
	cmd = m.dispatchKey(key(tea.KeyEnter, 0))
	m.Update(cmd())
	if m.settingsOverlay.statusText != "Saved · applies next session" {
		t.Fatalf("statusText = %q, want next-session confirmation", m.settingsOverlay.statusText)
	}

	// Save failure keeps overlay open and surfaces inline error.
	ctrl.saveErr = errors.New("permission denied")
	cmd = m.dispatchKey(key(tea.KeyEnter, 0))
	m.Update(cmd())
	if m.settingsOverlay == nil {
		t.Fatal("expected overlay to remain open on save error")
	}
	if !m.settingsOverlay.statusIsErr || !strings.Contains(m.settingsOverlay.statusText, "permission denied") {
		t.Fatalf("status = (%q, err=%v), want permission denied error", m.settingsOverlay.statusText, m.settingsOverlay.statusIsErr)
	}
}

func TestSettingsMouseWheelClickPillAndOutside(t *testing.T) {
	m, ctrl := openTestSettings(t, 120, 40)
	// Seed scrollback so we can confirm wheel does not scroll background chat.
	lines := make([]string, 60)
	for i := range lines {
		lines[i] = fmt.Sprintf("line %d", i)
	}
	m.renderedLines = lines
	m.viewport.SetHeight(15)
	m.viewport.SetContent(strings.Join(lines, "\n"))
	m.viewport.GotoBottom()
	beforeY := m.viewport.YOffset()

	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 60, Y: 20})
	if m.settingsOverlay.selected != 1 {
		t.Fatalf("selected after wheel down = %d, want 1", m.settingsOverlay.selected)
	}
	if m.viewport.YOffset() != beforeY {
		t.Fatalf("background viewport scrolled from %d to %d", beforeY, m.viewport.YOffset())
	}

	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp, X: 60, Y: 20})
	if m.settingsOverlay.selected != 0 {
		t.Fatalf("selected after wheel up = %d, want 0", m.settingsOverlay.selected)
	}

	// Click directly on the "off" option pill of row 0.
	_, bx, by, hits := m.settingsLayout()
	var offOpt settingsOptionHit
	for _, opt := range hits[0].optionHits {
		if opt.value == "off" {
			offOpt = opt
		}
	}
	if offOpt.value != "off" {
		t.Fatalf("missing off optionHit in %+v", hits[0].optionHits)
	}

	cmd := m.handleSettingsClick(bx+offOpt.startX+1, by+hits[0].controlY)
	if cmd == nil {
		t.Fatal("expected clicking off pill to trigger save cmd")
	}
	m.Update(cmd())
	if len(ctrl.calls) != 1 || ctrl.calls[0] != "enum:ui.reasoning=off" {
		t.Fatalf("calls = %v, want [enum:ui.reasoning=off]", ctrl.calls)
	}

	// Clicking the already-selected "off" pill again is a no-op.
	if cmd := m.handleSettingsClick(bx+offOpt.startX+1, by+hits[0].controlY); cmd != nil {
		t.Fatal("expected clicking active enum option to be a no-op")
	}

	// Clicking bool row 1 toggles it.
	cmd = m.handleSettingsClick(bx+4, by+hits[1].startY)
	if cmd == nil {
		t.Fatal("expected clicking bool row to toggle it")
	}
	m.Update(cmd())
	if len(ctrl.calls) != 2 || ctrl.calls[1] != "bool:ui.tool_calls_default_collapsed=false" {
		t.Fatalf("calls = %v, want bool toggle", ctrl.calls)
	}

	// Clicking outside the modal closes it.
	m.handleSettingsClick(0, 0)
	if m.settingsOverlay != nil {
		t.Fatal("expected click outside to close settings overlay")
	}
}

func TestSettingsCompositeScrimAndHelpEntry(t *testing.T) {
	m, _ := openTestSettings(t, 100, 32)
	view := m.View().Content
	if !strings.Contains(view, "\x1b[2m") {
		t.Fatal("expected settings modal view to dim background with SGR 2 scrim")
	}
	if !strings.Contains(stripANSI(view), "Settings") {
		t.Fatal("expected settings modal title in View()")
	}

	foundHelp := false
	for _, sec := range helpSections {
		for _, item := range sec.rows {
			if item.key == "/settings" {
				foundHelp = true
			}
		}
	}
	if !foundHelp {
		t.Fatal("expected /settings to be listed in helpSections()")
	}
}

func TestSettingsDescriptionsWrapWithoutTruncation(t *testing.T) {
	longDesc := "Keep standard tools alongside codemode, or expose codemode only for scripted workflows"
	for _, width := range []int{60, 90} {
		t.Run(fmt.Sprintf("width_%d", width), func(t *testing.T) {
			m, ctrl := openTestSettings(t, width, 40)
			ctrl.snapshot.Items[2].Description = longDesc
			m.settingsOverlay.snapshot = ctrl.cloneSnapshot()

			rendered, bx, by, hits := m.settingsLayout()
			plain := stripANSI(rendered)
			lines := strings.Split(plain, "\n")

			// Footer status/hints are the last 2 content lines before bottom border;
			// every body line above the divider must contain zero ellipsis truncation.
			for i := 1; i < len(lines)-4; i++ {
				if strings.Contains(lines[i], "…") {
					t.Errorf("width=%d body line %d truncated with ellipsis: %q", width, i, lines[i])
				}
			}
			// Every word of the long description must be present in the body.
			for word := range strings.FieldsSeq(longDesc) {
				if !strings.Contains(plain, word) {
					t.Errorf("width=%d missing description word %q\n%s", width, word, plain)
				}
			}
			// Clicking the last wrapped line of item 2 still activates item 2.
			hit := hits[2]
			if width == 60 && hit.endY <= hit.startY+1 {
				t.Fatalf("width=60 expected multi-line wrapped hit for long description, got startY=%d endY=%d", hit.startY, hit.endY)
			}
			cmd := m.handleSettingsClick(bx+4, by+hit.endY)
			if cmd == nil {
				t.Fatalf("width=%d clicking bottom wrapped line of item 2 returned nil cmd", width)
			}
			m.Update(cmd())
			if len(ctrl.calls) == 0 || ctrl.calls[len(ctrl.calls)-1] != "bool:codemode.enabled=true" {
				t.Fatalf("width=%d calls = %v, want codemode.enabled toggled", width, ctrl.calls)
			}
		})
	}
}

func TestSettingsLiveApplyMessageModeAndDefaultEffort(t *testing.T) {
	rt := &fakeRuntime{}
	m := newTestModel(rt, nil)
	m.sessionID = "sess-live"
	m.modelName = "reasoner"
	m.provider = "openai"
	reasoner := tauchat.ChatModelRef{ID: "reasoner", Provider: "openai"}
	reasoner.Config.ReasoningEfforts = []string{"low", "medium", "high"}
	m.availableModels = []tauchat.ChatModelRef{
		reasoner,
		{ID: "plain", Provider: "openai"},
	}

	ctrl := &fakeSettingsController{
		snapshot: tauchat.SettingsSnapshot{
			ConfigPath: "/tmp/tau-test/config.yaml",
			Items: []tauchat.SettingItem{
				{
					Key:         "ui.message_mode",
					Group:       "UI",
					Label:       "Message mode",
					Kind:        tauchat.SettingKindEnum,
					Scope:       tauchat.SettingScopeLive,
					StringValue: "queue",
					Options:     []string{"queue", "steer"},
				},
				{
					Key:         "default_reasoning_effort",
					Group:       "UI",
					Label:       "Default effort",
					Kind:        tauchat.SettingKindEnum,
					Scope:       tauchat.SettingScopeLive,
					StringValue: "auto",
					Options:     []string{"auto", "low", "medium", "high"},
				},
			},
		},
	}
	m.settings = ctrl
	m.Update(m.cmdSettings("")())

	applySaved := func(cmd tea.Cmd) {
		t.Helper()
		if cmd == nil {
			t.Fatal("expected save cmd")
		}
		saved, ok := cmd().(settingsSavedMsg)
		if !ok {
			t.Fatalf("expected settingsSavedMsg")
		}
		drainCmd(m.handleSettingsSavedMsg(saved))
	}

	// Toggle ui.message_mode: queue -> steer.
	applySaved(m.dispatchKey(key(tea.KeyEnter, 0)))
	if m.effectiveMessageMode() != messageModeSteer {
		t.Fatalf("messageMode = %q, want steer", m.effectiveMessageMode())
	}

	// Move to default_reasoning_effort and cycle: auto -> low (supported).
	m.dispatchKey(key(tea.KeyDown, 0))
	applySaved(m.dispatchKey(key(tea.KeyEnter, 0)))
	if m.defaultReasoningEffort != "low" || m.reasoningEffort != "low" {
		t.Fatalf("efforts = (default=%q, active=%q), want (low, low)", m.defaultReasoningEffort, m.reasoningEffort)
	}
	if len(rt.sent) != 1 {
		t.Fatalf("sent = %d commands, want 1 UpdateChatSessionCommand", len(rt.sent))
	}
	upd, ok := rt.sent[0].(tauchat.UpdateChatSessionCommand)
	if !ok || upd.Patch.ReasoningEffort == nil || *upd.Patch.ReasoningEffort != "low" {
		t.Fatalf("sent[0] = %#v, want UpdateChatSessionCommand{ReasoningEffort: low}", rt.sent[0])
	}

	// Switch to a model without reasoning effort support: saving "medium" updates
	// preference without pushing an unsupported effort to the active model.
	rt.sent = nil
	m.modelName = "plain"
	applySaved(m.dispatchKey(key(tea.KeyEnter, 0)))
	if m.defaultReasoningEffort != "medium" {
		t.Fatalf("defaultReasoningEffort = %q, want medium", m.defaultReasoningEffort)
	}
	if len(rt.sent) != 0 {
		t.Fatalf("sent = %d commands for unsupported effort, want 0", len(rt.sent))
	}
}

func TestMessageModeSteerVsQueueMidTurn(t *testing.T) {
	t.Run("steer mode composer cue and Enter vs Ctrl+S", func(t *testing.T) {
		rt := &fakeRuntime{}
		m := newTestModel(rt, nil)
		m.messageMode = messageModeSteer
		m.agentState = agentStreaming

		// Plain prompt while busy shows steer badge and prompt cue.
		m.input = "focus on tests"
		if got := m.inputModeTitle(); got != "steer" {
			t.Fatalf("inputModeTitle = %q, want steer", got)
		}
		if prefix, strip := m.inputPromptSpec(); !strings.Contains(stripANSI(prefix), "(steer) > ") || strip != 0 {
			t.Fatalf("inputPromptSpec = (%q, %d), want (steer) > , 0", stripANSI(prefix), strip)
		}

		// Slash and shell inputs keep their own chrome even in steer mode.
		m.input = "/help"
		if got := m.inputModeTitle(); got != "command" {
			t.Fatalf("slash inputModeTitle = %q, want command", got)
		}
		m.input = "!ls"
		if got := m.inputModeTitle(); got != "shell" {
			t.Fatalf("shell inputModeTitle = %q, want shell", got)
		}

		// Enter in steer mode while busy sends SteerChatPromptCommand.
		m.input = "focus on tests"
		m.inputCursor = len(m.input)
		drainCmd(m.submitInput())
		if len(m.turnQueue) != 0 {
			t.Fatalf("turnQueue = %d, want 0 (should steer, not queue)", len(m.turnQueue))
		}
		if len(rt.sent) != 1 {
			t.Fatalf("sent = %d commands, want 1 SteerChatPromptCommand", len(rt.sent))
		}
		if steer, ok := rt.sent[0].(tauchat.SteerChatPromptCommand); !ok || steer.Prompt != "focus on tests" {
			t.Fatalf("sent[0] = %#v, want SteerChatPromptCommand{Prompt: focus on tests}", rt.sent[0])
		}

		// Ctrl+S in steer mode while busy queues behind the running turn instead.
		rt.sent = nil
		m.input = "follow up next turn"
		m.inputCursor = len(m.input)
		drainCmd(m.handleSteer())
		if len(rt.sent) != 0 {
			t.Fatalf("Ctrl+S in steer mode sent %d immediate commands, want 0 (queued)", len(rt.sent))
		}
		if len(m.turnQueue) != 1 || m.turnQueue[0].text != "follow up next turn" {
			t.Fatalf("turnQueue = %+v, want queued follow-up", m.turnQueue)
		}
		if !strings.Contains(m.notification, "queued") {
			t.Fatalf("notification = %q, want queued notice", m.notification)
		}

		// Empty Ctrl+S in steer mode while busy is a no-op.
		m.input = ""
		if cmd := m.handleSteer(); cmd != nil {
			t.Fatal("expected nil cmd for empty Ctrl+S in steer mode")
		}
	})

	t.Run("queue mode default Enter queues and Ctrl+S steers", func(t *testing.T) {
		rt := &fakeRuntime{}
		m := newTestModel(rt, nil)
		m.agentState = agentStreaming
		m.input = "next turn task"
		m.inputCursor = len(m.input)

		if got := m.inputModeTitle(); got != "chat" {
			t.Fatalf("queue mode inputModeTitle = %q, want chat", got)
		}
		drainCmd(m.submitInput())
		if len(m.turnQueue) != 1 || len(rt.sent) != 0 {
			t.Fatalf("queue mode Enter: queue=%d sent=%d, want 1, 0", len(m.turnQueue), len(rt.sent))
		}

		m.input = "steer right now"
		m.inputCursor = len(m.input)
		drainCmd(m.handleSteer())
		if len(rt.sent) != 1 {
			t.Fatalf("queue mode Ctrl+S: sent=%d, want 1", len(rt.sent))
		}
		if _, ok := rt.sent[0].(tauchat.SteerChatPromptCommand); !ok {
			t.Fatalf("sent[0] = %T, want SteerChatPromptCommand", rt.sent[0])
		}
	})
}
