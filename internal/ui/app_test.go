package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/JakeNLelis/head_and_shoulder/internal/agent"
	"github.com/JakeNLelis/head_and_shoulder/internal/share"
)

type fakeControlled struct {
	key         string
	id          string
	name        string
	running     bool
	sent        []string
	interrupted int
	approved    []bool
}

func (f *fakeControlled) ID() string              { return f.id }
func (f *fakeControlled) SetID(id string)         { f.id = id }
func (f *fakeControlled) Name() string            { return f.name }
func (f *fakeControlled) Tier() int               { return 1 }
func (f *fakeControlled) Send(text string) error  { f.sent = append(f.sent, text); return nil }
func (f *fakeControlled) Interrupt() error        { f.interrupted++; return nil }
func (f *fakeControlled) Approve(yes bool) error  { f.approved = append(f.approved, yes); return nil }
func (f *fakeControlled) Key() string             { return f.key }
func (f *fakeControlled) Dir() string             { return "." }
func (f *fakeControlled) StartedAt() time.Time    { return time.Now() }
func (f *fakeControlled) Resize(int, int) error   { return nil }
func (f *fakeControlled) Running() bool           { return f.running }
func (f *fakeControlled) Done() <-chan struct{}   { ch := make(chan struct{}); return ch }
func (f *fakeControlled) OutputSnapshot() string  { return "" }
func (f *fakeControlled) LastOutputTime() time.Time { return time.Time{} }
func (f *fakeControlled) Close() error            { f.running = false; return nil }

type stubTerm struct{}

func (stubTerm) Label() string            { return "terminal (sh)" }
func (stubTerm) Screen(int, bool) string  { return "ready\n" }
func (stubTerm) Send(string) error        { return nil }
func (stubTerm) Interrupt() error         { return nil }
func (stubTerm) Resize(int, int) error    { return nil }
func (stubTerm) Running() bool            { return true }
func (stubTerm) Close() error             { return nil }

func TestSetupPickerTogglesTargetsViaAndAccess(t *testing.T) {
	targets := []share.TargetOption{
		{Key: "1", Kind: share.TargetTerminal, Label: "terminal", Protocol: "pty", Available: true},
		{Key: "2", Kind: share.TargetChrome, Label: "Chrome", Protocol: "cdp", Available: true},
		{Key: "3", Kind: share.TargetFirefox, Label: "Firefox", Protocol: "bidi", Available: true},
	}
	m := New(context.Background(), Options{Targets: targets})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	m.Update(tea.KeyPressMsg{Text: "3"})
	if m.targets[m.targetIdx].Kind != share.TargetFirefox {
		t.Fatalf("expected Firefox selected, got %v", m.targets[m.targetIdx].Kind)
	}
	m.Update(tea.KeyPressMsg{Text: "t"})
	if m.via != share.ViaTailscale {
		t.Fatalf("expected tailscale via, got %v", m.via)
	}
	m.Update(tea.KeyPressMsg{Text: "k"})
	if m.via != share.ViaTailcat {
		t.Fatalf("expected tailcat via, got %v", m.via)
	}
	m.Update(tea.KeyPressMsg{Text: "r"})
	if !m.readOnly {
		t.Fatal("expected read-only toggled on")
	}
	view := m.View().Content
	if !strings.Contains(view, "Firefox") || !strings.Contains(view, "tailcat") {
		t.Fatalf("setup view missing Firefox/tailcat:\n%s", view)
	}

	// Test browser profile cycling [p], standalone toggle [o], and tab scope cycling [m].
	m2 := New(context.Background(), Options{
		Targets: []share.TargetOption{
			{
				Key: "1", Kind: share.TargetChrome, Label: "Chrome", Protocol: "cdp", Available: true,
				Running: share.RunningBrowserStatus{Running: true, Debuggable: true},
				Profiles: []share.BrowserProfileOption{
					{Label: "Work (Profile 1)", ProfileDir: "Profile 1", LastUsed: true},
					{Label: "Personal (Default)", ProfileDir: "Default"},
				},
			},
		},
	})
	m2.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if !strings.Contains(m2.View().Content, "Work (Profile 1)") || !strings.Contains(m2.View().Content, "●live") {
		t.Fatalf("expected live Chrome + profile in view:\n%s", m2.View().Content)
	}
	m2.Update(tea.KeyPressMsg{Text: "p"})
	if m2.profileIdx[share.TargetChrome] != 1 {
		t.Fatalf("expected profile cycled to 1, got %d", m2.profileIdx[share.TargetChrome])
	}
	m2.Update(tea.KeyPressMsg{Text: "o"})
	if !m2.standalone {
		t.Fatal("expected standalone toggled on")
	}
	m2.Update(tea.KeyPressMsg{Text: "m"})
	if m2.tabScope != share.TabScopeNew {
		t.Fatalf("expected tabScope=new, got %v", m2.tabScope)
	}
	m2.Update(tea.KeyPressMsg{Text: "m"})
	if m2.tabScope != share.TabScopeAll {
		t.Fatalf("expected tabScope=all, got %v", m2.tabScope)
	}
}

func TestSessionReadOnlyToggleSafetyGateAndEmergencyEsc(t *testing.T) {
	info, err := share.Listen(share.ViaLocalhost, "ui-test-01", 0)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := share.NewServer(info, stubTerm{}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	fc := &fakeControlled{key: "pty:alpha:1", name: "alpha", running: true}
	mgr := agent.NewManager()
	mgr.Add(fc)

	now := time.Now()
	m := New(context.Background(), Options{
		Server:     srv,
		Controller: mgr,
		Clock:      func() time.Time { return now },
	})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	// Safe instruction routes directly.
	m.SubmitInput("check the shared page", false)
	if len(fc.sent) != 1 || fc.sent[0] != "check the shared page" {
		t.Fatalf("sent = %#v", fc.sent)
	}

	// Destructive instruction opens Safety Gate and does NOT send until confirmed.
	m.SubmitInput("delete all records and submit", false)
	if m.pendingGate == nil || len(fc.sent) != 1 {
		t.Fatalf("expected safety gate modal, pendingGate=%v sent=%#v", m.pendingGate, fc.sent)
	}
	// Timeout cancels without sending.
	now = now.Add(6 * time.Second)
	m.Update(gateTickMsg(m.pendingGate.id))
	if m.pendingGate != nil || len(fc.sent) != 1 {
		t.Fatalf("expected gate timeout cancellation, pendingGate=%v sent=%#v", m.pendingGate, fc.sent)
	}

	// Double-Esc within 1s interrupts agent AND switches shared session to READ-ONLY.
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	now = now.Add(300 * time.Millisecond)
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if fc.interrupted != 1 {
		t.Fatalf("expected 1 interrupt on double-Esc, got %d", fc.interrupted)
	}
	if !srv.ReadOnly() {
		t.Fatal("expected double-Esc emergency stop to lock shared session READ-ONLY")
	}

	// Pressing r flips read-only back off.
	m.Update(tea.KeyPressMsg{Text: "r"})
	if srv.ReadOnly() {
		t.Fatal("expected r to toggle read-only off")
	}
}

func TestRemoteAgentVoiceAndTextInputWithSafetyGate(t *testing.T) {
	info, err := share.Listen(share.ViaLocalhost, "ui-remote-voice", 0)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := share.NewServer(info, stubTerm{}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// No local controller (remote agent only!).
	now := time.Now()
	m := New(context.Background(), Options{
		Server: srv,
		Clock:  func() time.Time { return now },
	})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	// Safe voice command queues directly into srv for GET /next.
	m.SubmitInput("open github and show open PRs", true)
	if srv.PendingInstructions() != 1 {
		t.Fatalf("expected 1 queued remote instruction, got %d", srv.PendingInstructions())
	}

	// Destructive voice command opens Safety Gate and does NOT queue until confirmed.
	m.SubmitInput("click submit and pay now", true)
	if m.pendingGate == nil || srv.PendingInstructions() != 1 {
		t.Fatalf("expected safety gate for remote command, pending=%v queued=%d", m.pendingGate, srv.PendingInstructions())
	}
	// Confirming with 'y' delivers it to the remote queue.
	m.Update(tea.KeyPressMsg{Text: "y"})
	if m.pendingGate != nil || srv.PendingInstructions() != 2 {
		t.Fatalf("expected remote command queued after confirm, pending=%v queued=%d", m.pendingGate, srv.PendingInstructions())
	}
}
