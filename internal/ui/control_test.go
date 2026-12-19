package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/JakeNLelis/head_and_shoulder/internal/agent"
	"github.com/JakeNLelis/head_and_shoulder/internal/repo"
	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
)

type fakeControlled struct {
	key         string
	id          string
	name        string
	parser      string
	dir         string
	started     time.Time
	running     bool
	sent        []string
	interrupted int
	approveErr  error
	approved    []bool
	resized     [][2]int
}

func (f *fakeControlled) ID() string              { return f.id }
func (f *fakeControlled) SetID(id string)         { f.id = id }
func (f *fakeControlled) Name() string            { return f.name }
func (f *fakeControlled) Tier() int               { if f.parser != "" && f.parser != "none" { return 1 }; return 2 }
func (f *fakeControlled) Send(text string) error  { f.sent = append(f.sent, text); return nil }
func (f *fakeControlled) Interrupt() error        { f.interrupted++; return nil }
func (f *fakeControlled) Approve(yes bool) error  { if f.approveErr != nil { return f.approveErr }; f.approved = append(f.approved, yes); return nil }
func (f *fakeControlled) Key() string             { return f.key }
func (f *fakeControlled) Dir() string             { return f.dir }
func (f *fakeControlled) StartedAt() time.Time    { return f.started }
func (f *fakeControlled) LogParser() string       { return f.parser }
func (f *fakeControlled) Resize(w, h int) error   { f.resized = append(f.resized, [2]int{w, h}); return nil }
func (f *fakeControlled) Running() bool           { return f.running }
func (f *fakeControlled) Done() <-chan struct{}   { ch := make(chan struct{}); return ch }
func (f *fakeControlled) OutputSnapshot() string  { return "" }
func (f *fakeControlled) Close() error            { f.running = false; return nil }

func pressText(m *Model, s string) {
	for _, r := range s {
		if r == ' ' {
			m.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
		} else {
			m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
		}
	}
}

func TestInputBarSendAndInterrupt(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	fc := &fakeControlled{
		key: "pty:alpha:1", name: "alpha", parser: "none", dir: dir,
		started: now, running: true, approveErr: agent.ErrUnsupported,
	}
	mgr := agent.NewManager()
	mgr.Add(fc)

	m := New(repo.Open(dir), nil, Options{Since: time.Hour, Controller: mgr})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(Snapshot(watch.Snapshot{}))

	if len(fc.resized) == 0 || fc.resized[0] != [2]int{120, 30} {
		t.Fatalf("WindowSizeMsg did not resize PTY: %v", fc.resized)
	}
	if fc.ID() != "A1" {
		t.Fatalf("assigned tag = %q, want A1", fc.ID())
	}

	// Press 'i' to open input bar, type, edit with backspace, and submit.
	m.Update(tea.KeyPressMsg{Code: 'i', Text: "i"})
	if !m.inputMode {
		t.Fatal("i did not enter input mode")
	}
	pressText(m, "add testz")
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	pressText(m, "s")

	out := sgrRe.ReplaceAllString(checkFrame(t, m, 120, 30, "input-bar"), "")
	if !strings.Contains(out, "INPUT") || !strings.Contains(out, "add tests") {
		t.Fatalf("input bar frame missing expected text:\n%s", out)
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.inputMode {
		t.Fatal("enter did not leave input mode")
	}
	if len(fc.sent) != 1 || fc.sent[0] != "add tests" {
		t.Fatalf("sent = %v, want [add tests]", fc.sent)
	}

	// Cancel input with esc does not send.
	m.Update(tea.KeyPressMsg{Code: 'i', Text: "i"})
	pressText(m, "do not send")
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.inputMode || len(fc.sent) != 1 {
		t.Fatalf("esc did not cancel cleanly: inputMode=%v sent=%v", m.inputMode, fc.sent)
	}

	// Interrupt with 'I'.
	m.Update(tea.KeyPressMsg{Code: 'I', Text: "I"})
	if fc.interrupted != 1 {
		t.Fatalf("interrupted = %d, want 1", fc.interrupted)
	}

	// Approve on agent without approve key shows the clear hint.
	m.approveFocused(true)
	if m.flash == nil || !strings.Contains(m.flash.text, "this agent has no approve key configured") {
		t.Fatalf("approve unsupported flash = %+v", m.flash)
	}
}

func TestRouterGateCountdownAndDoubleEsc(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	curTime := now

	a1 := &fakeControlled{key: "pty:alpha:1", name: "alpha", parser: "none", dir: dir, started: now, running: true}
	a2 := &fakeControlled{key: "pty:beta:2", name: "beta", parser: "none", dir: dir, started: now.Add(time.Second), running: true}
	mgr := agent.NewManager()
	mgr.Add(a1)
	mgr.Add(a2)

	m := New(repo.Open(dir), nil, Options{Since: time.Hour, Controller: mgr})
	m.clock = func() time.Time { return curTime }
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	m.Update(Snapshot(watch.Snapshot{}))

	// Tag routing sends to A2 even while A1 is focused.
	m.pin(0)
	m.SubmitInput("A2, add parser tests", false)
	if len(a2.sent) != 1 || a2.sent[0] != "add parser tests" || len(a1.sent) != 0 {
		t.Fatalf("tag route failed: a1=%v a2=%v", a1.sent, a2.sent)
	}

	// Instant command "focus 2" switches focus to A2.
	m.SubmitInput("focus 2", false)
	if m.tag(m.focusIndex()) != "A2" {
		t.Fatalf("focus 2 focused %s, want A2", m.tag(m.focusIndex()))
	}

	// Destructive instruction opens safety gate modal and does NOT send yet.
	m.SubmitInput("A1, delete production database", false)
	if m.pendingGate == nil || len(a1.sent) != 0 {
		t.Fatalf("expected pendingGate, got %+v sent=%v", m.pendingGate, a1.sent)
	}
	frame := sgrRe.ReplaceAllString(checkFrame(t, m, 120, 30, "gate-modal"), "")
	if !strings.Contains(frame, "SAFETY GATE") || !strings.Contains(frame, "delete production database") {
		t.Fatalf("gate modal missing expected content:\n%s", frame)
	}

	// Countdown expiry cancels automatically (no answer = cancel).
	id := m.pendingGate.id
	curTime = curTime.Add(6 * time.Second)
	m.Update(gateTickMsg(id))
	if m.pendingGate != nil || len(a1.sent) != 0 {
		t.Fatalf("timeout did not cancel gate: pending=%+v sent=%v", m.pendingGate, a1.sent)
	}

	// Explicit confirmation ('y') sends the gated instruction.
	m.SubmitInput("A1, deploy to staging", false)
	if m.pendingGate == nil {
		t.Fatal("expected pendingGate for deploy")
	}
	m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if m.pendingGate != nil || len(a1.sent) != 1 || a1.sent[0] != "deploy to staging" {
		t.Fatalf("confirm failed: pending=%+v sent=%v", m.pendingGate, a1.sent)
	}

	// Two Esc presses more than 1s apart do NOT trigger emergency stop.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	curTime = curTime.Add(1500 * time.Millisecond)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if a1.interrupted != 0 || a2.interrupted != 0 {
		t.Fatalf("slow double-esc triggered emergency stop: a1=%d a2=%d", a1.interrupted, a2.interrupted)
	}

	// Two Esc presses within 1s trigger emergency stop on ALL controllable agents.
	curTime = curTime.Add(400 * time.Millisecond)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if a1.interrupted != 1 || a2.interrupted != 1 {
		t.Fatalf("double-esc within 1s did not stop all agents: a1=%d a2=%d", a1.interrupted, a2.interrupted)
	}
	if m.flash == nil || !strings.Contains(m.flash.text, "EMERGENCY STOP") {
		t.Fatalf("emergency stop flash = %+v", m.flash)
	}
}

func TestWatchOnlyRejectsControlCleanly(t *testing.T) {
	m, _ := fixture(t) // Controller is nil (watch-only)
	m.key("i")
	if m.inputMode {
		t.Fatal("watch-only mode should not open input mode")
	}
	if m.flash == nil || !strings.Contains(m.flash.text, "watch-only") {
		t.Fatalf("flash = %+v", m.flash)
	}
	m.key("I")
	if m.flash == nil || !strings.Contains(m.flash.text, "watch-only") {
		t.Fatalf("interrupt watch-only flash = %+v", m.flash)
	}
}
