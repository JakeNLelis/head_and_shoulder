package router

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/agent"
	"github.com/JakeNLelis/head_and_shoulder/internal/gate"
)

type fakeAgent struct {
	id         string
	name       string
	tier       int
	approveOK  bool
	sent       []string
	interrups  int
	approvals  []bool
}

func (f *fakeAgent) ID() string            { return f.id }
func (f *fakeAgent) Name() string          { return f.name }
func (f *fakeAgent) Tier() int             { return f.tier }
func (f *fakeAgent) SupportsApprove() bool { return f.approveOK }
func (f *fakeAgent) Send(text string) error {
	f.sent = append(f.sent, text)
	return nil
}
func (f *fakeAgent) Interrupt() error {
	f.interrups++
	return nil
}
func (f *fakeAgent) Approve(yes bool) error {
	if !f.approveOK {
		return agent.ErrUnsupported
	}
	f.approvals = append(f.approvals, yes)
	return nil
}

func TestParseTagAndNameRouting(t *testing.T) {
	targets := []Target{
		{ID: "A1", Name: "alpha"},
		{ID: "A2", Name: "beta"},
		{ID: "A3", Name: "alpha"},
	}

	// Leading tag targets that agent.
	cmd := Parse("A2, add tests for the parser", targets, "A1")
	if cmd.Action != ActionSend || cmd.TargetID != "A2" || cmd.Text != "add tests for the parser" {
		t.Fatalf("tag send: %+v", cmd)
	}

	// Leading unique profile name targets that agent.
	cmd = Parse("beta, refactor the helper", targets, "A1")
	if cmd.Action != ActionSend || cmd.TargetID != "A2" || cmd.Text != "refactor the helper" {
		t.Fatalf("unique name send: %+v", cmd)
	}

	// Leading ambiguous profile name asks which tag.
	cmd = Parse("alpha, fix the build", targets, "A1")
	if len(cmd.Ambiguous) != 2 || !slices.Equal(cmd.Ambiguous, []string{"A1", "A3"}) || cmd.AmbigName != "alpha" {
		t.Fatalf("ambiguous name: %+v", cmd)
	}
	if msg := cmd.AmbiguousMessage(); !strings.Contains(msg, "A1, A3") {
		t.Fatalf("ambiguous message = %q", msg)
	}

	// Unaddressed text targets focused agent.
	cmd = Parse("add logging to startup", targets, "A2")
	if cmd.Action != ActionSend || cmd.TargetID != "A2" || cmd.Text != "add logging to startup" {
		t.Fatalf("default focused: %+v", cmd)
	}

	// Missing tag reported cleanly.
	cmd = Parse("A9, hello", targets, "A1")
	if cmd.Missing != "A9" {
		t.Fatalf("missing tag: %+v", cmd)
	}
}

func TestParseInstantCommands(t *testing.T) {
	targets := []Target{
		{ID: "A1", Name: "alpha"},
		{ID: "A2", Name: "beta"},
		{ID: "A3", Name: "gamma"},
	}

	cases := []struct {
		in       string
		action   Action
		targetID string
	}{
		{"stop", ActionStop, "A1"},
		{"Stop.", ActionStop, "A1"},
		{"A2 stop", ActionStop, "A2"},
		{"beta stop", ActionStop, "A2"},
		{"stop all", ActionStopAll, ""},
		{"STOP ALL!", ActionStopAll, ""},
		{"approve", ActionApprove, "A1"},
		{"A2, Approve.", ActionApprove, "A2"},
		{"deny", ActionDeny, "A1"},
		{"beta deny", ActionDeny, "A2"},
		{"focus A3", ActionFocus, "A3"},
		{"focus 3", ActionFocus, "A3"},
		{"Focus beta.", ActionFocus, "A2"},
		{"status", ActionStatus, ""},
		{"STATUS?", ActionStatus, ""},
	}
	for _, tc := range cases {
		got := Parse(tc.in, targets, "A1")
		if got.Action != tc.action || got.TargetID != tc.targetID || got.Missing != "" || len(got.Ambiguous) > 0 {
			t.Errorf("%q: got %+v, want action=%s target=%s", tc.in, got, tc.action, tc.targetID)
		}
	}
}

func TestDispatchWithFakeAgentsAndGate(t *testing.T) {
	a1 := &fakeAgent{id: "A1", name: "alpha", tier: 1, approveOK: true}
	a2 := &fakeAgent{id: "A2", name: "beta", tier: 2, approveOK: false}
	agents := []agent.Agent{a1, a2}
	g := gate.New(nil, 4*time.Second)

	// Safe instruction routes and sends immediately.
	res := Dispatch("beta, write unit tests", agents, DispatchOptions{FocusedID: "A1", Gate: g})
	if res.NeedsConfirm || res.Err != nil {
		t.Fatalf("safe send: %+v", res)
	}
	if !slices.Equal(a2.sent, []string{"write unit tests"}) || len(a1.sent) != 0 {
		t.Fatalf("a1.sent=%v a2.sent=%v", a1.sent, a2.sent)
	}

	// Destructive instruction triggers gate and does NOT send until confirmed.
	res = Dispatch("A1, delete all temporary files", agents, DispatchOptions{FocusedID: "A2", Gate: g})
	if !res.NeedsConfirm || res.ConfirmKind != ActionSend || res.ConfirmTarget != "A1" || res.Countdown != 4*time.Second {
		t.Fatalf("gated send: %+v", res)
	}
	if len(a1.sent) != 0 {
		t.Fatal("gated command was sent before confirmation")
	}

	// Explicit confirmation executes the send.
	msg, err := ExecuteConfirmed(agents, res.ConfirmTarget, res.ConfirmKind, res.ConfirmText)
	if err != nil || !strings.Contains(msg, "A1 alpha") {
		t.Fatalf("ExecuteConfirmed: msg=%q err=%v", msg, err)
	}
	if !slices.Equal(a1.sent, []string{"delete all temporary files"}) {
		t.Fatalf("a1.sent after confirm = %v", a1.sent)
	}

	// Voice approve on tier-1 agent requires confirmation showing detail.
	res = Dispatch("approve", agents, DispatchOptions{
		FocusedID: "A1",
		Gate:      g,
		FromVoice: true,
		ApprovalDetail: func(id string) string {
			return "run shell: go test ./..."
		},
	})
	if !res.NeedsConfirm || res.ConfirmKind != ActionApprove || res.ConfirmText != "run shell: go test ./..." {
		t.Fatalf("voice approve: %+v", res)
	}
	if len(a1.approvals) != 0 {
		t.Fatal("voice approve executed before confirmation")
	}
	if _, err := ExecuteConfirmed(agents, res.ConfirmTarget, res.ConfirmKind, res.ConfirmText); err != nil {
		t.Fatalf("confirm voice approve: %v", err)
	}
	if !slices.Equal(a1.approvals, []bool{true}) {
		t.Fatalf("a1.approvals = %v", a1.approvals)
	}

	// Voice approve on tier-2 agent with no approve key reports ErrUnsupported immediately.
	res = Dispatch("A2 approve", agents, DispatchOptions{FocusedID: "A1", Gate: g, FromVoice: true})
	if res.NeedsConfirm || !errors.Is(res.Err, agent.ErrUnsupported) || !strings.Contains(res.Message, "no approve key configured") {
		t.Fatalf("tier-2 approve: %+v", res)
	}

	// Stop all interrupts every agent.
	res = Dispatch("stop all", agents, DispatchOptions{FocusedID: "A1", Gate: g})
	if res.Err != nil || a1.interrups != 1 || a2.interrups != 1 {
		t.Fatalf("stop all: res=%+v a1=%d a2=%d", res, a1.interrups, a2.interrups)
	}

	// Status reports active agents.
	res = Dispatch("status", agents, DispatchOptions{FocusedID: "A1", Gate: g})
	if !strings.Contains(res.Message, "A1 alpha") || !strings.Contains(res.Message, "A2 beta") {
		t.Fatalf("status = %q", res.Message)
	}
}
