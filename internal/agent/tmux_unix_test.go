//go:build !windows

package agent

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
)

func TestTmuxAgentSendInterruptApproveAndClose(t *testing.T) {
	var calls [][]string
	runner := func(_ context.Context, args ...string) ([]byte, error) {
		calls = append(calls, append([]string(nil), args...))
		return nil, nil
	}

	prof := Profile{
		Name:       "alpha",
		Command:    "alpha",
		LogParser:  "codex",
		Paste:      PasteBracketed,
		Submit:     "\r",
		Interrupt:  "\x1b",
		ApproveYes: "y",
		ApproveNo:  "n",
	}
	a, err := NewTmuxAgent("%7", prof, TmuxOptions{Dir: "/work/repo", Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	if a.Tier() != 1 || a.Target() != "%7" || !a.Running() {
		t.Fatalf("unexpected tmux agent: tier=%d target=%q running=%v", a.Tier(), a.Target(), a.Running())
	}

	if err := a.Send("add unit tests"); err != nil {
		t.Fatal(err)
	}
	wantCalls := [][]string{
		{"send-keys", "-t", "%7", "-H", "1b", "5b", "32", "30", "30", "7e"},
		{"send-keys", "-t", "%7", "-l", "--", "add unit tests"},
		{"send-keys", "-t", "%7", "-H", "1b", "5b", "32", "30", "31", "7e"},
		{"send-keys", "-t", "%7", "-H", "0d"},
	}
	if len(calls) != len(wantCalls) {
		t.Fatalf("calls = %#v, want %#v", calls, wantCalls)
	}
	for i := range wantCalls {
		if !slices.Equal(calls[i], wantCalls[i]) {
			t.Errorf("call[%d] = %#v, want %#v", i, calls[i], wantCalls[i])
		}
	}

	calls = nil
	if err := a.Interrupt(); err != nil {
		t.Fatal(err)
	}
	if err := a.Approve(true); err != nil {
		t.Fatal(err)
	}
	if err := a.Approve(false); err != nil {
		t.Fatal(err)
	}
	wantCtrl := [][]string{
		{"send-keys", "-t", "%7", "-H", "1b"},
		{"send-keys", "-t", "%7", "-H", "79"},
		{"send-keys", "-t", "%7", "-H", "6e"},
	}
	if len(calls) != len(wantCtrl) {
		t.Fatalf("ctrl calls = %#v, want %#v", calls, wantCtrl)
	}
	for i := range wantCtrl {
		if !slices.Equal(calls[i], wantCtrl[i]) {
			t.Errorf("ctrl[%d] = %#v, want %#v", i, calls[i], wantCtrl[i])
		}
	}

	// Raw paste profile without approve keys.
	rawProf := GenericProfile("beta", nil)
	calls = nil
	b, err := NewTmuxAgent("%8", rawProf, TmuxOptions{Dir: "/work/repo", Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Send("hello"); err != nil {
		t.Fatal(err)
	}
	wantRaw := [][]string{
		{"send-keys", "-t", "%8", "-l", "--", "hello"},
		{"send-keys", "-t", "%8", "-H", "0d"},
	}
	if len(calls) != len(wantRaw) || !slices.Equal(calls[0], wantRaw[0]) || !slices.Equal(calls[1], wantRaw[1]) {
		t.Fatalf("raw calls = %#v, want %#v", calls, wantRaw)
	}
	if err := b.Approve(true); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Approve without keys = %v, want ErrUnsupported", err)
	}

	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.Send("closed"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Send after Close = %v, want ErrClosed", err)
	}
}

func TestDiscoverAndAttachTmuxUpgradesWatchedSession(t *testing.T) {
	root := t.TempDir()
	other := t.TempDir()

	runner := func(_ context.Context, args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "list-panes" {
			return []byte("%1\tdev:0.0\t" + root + "\tcodex\tcodex\n" +
				"%2\tdev:0.1\t" + other + "\tclaude\tclaude\n" +
				"%3\tdev:0.2\t" + root + "\tbash\tbash\n"), nil
		}
		return nil, nil
	}

	attached, err := attachTmuxWithRunner(context.Background(), root, nil, DefaultProfiles(), "", "", runner)
	if err != nil {
		t.Fatal(err)
	}
	if len(attached) != 1 {
		t.Fatalf("attached = %d, want 1", len(attached))
	}
	if attached[0].Name() != "codex" || attached[0].Tier() != 1 {
		t.Fatalf("attached[0] = %q tier=%d", attached[0].Name(), attached[0].Tier())
	}

	// Verify Manager.MatchWatched attaches this TmuxAgent even to an older
	// watched session that started 10 minutes before head_and_shoulder ran.
	mgr := NewManager()
	mgr.Add(attached[0])
	oldStart := time.Now().Add(-10 * time.Minute)
	watched := []watch.Agent{{
		Key:     "codex:old-session",
		Source:  "codex",
		Name:    "Codex",
		Cwd:     root,
		Started: oldStart,
		Updated: oldStart.Add(time.Minute),
	}}
	matched, unmatched := mgr.MatchWatched(watched)
	if len(unmatched) != 0 {
		t.Fatalf("expected tmux agent to match watched session, unmatched=%d", len(unmatched))
	}
	if matched["codex:old-session"] != attached[0] {
		t.Fatalf("matched = %#v, want codex:old-session -> tmux agent", matched)
	}
}
