package agent

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/term"

	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
)

// TestPTYHelperProcess is not a standalone test; it is invoked as a child
// process inside a real OS PTY (Unix PTY or Windows ConPTY) by the PTY tests
// below. It puts stdin in raw mode, announces READY, and records every received
// byte to the file path in HS_PTY_CAPTURE so tests can verify exact wire bytes
// across Linux, macOS, and Windows.
func TestPTYHelperProcess(t *testing.T) {
	if os.Getenv("HS_PTY_HELPER") != "1" {
		return
	}
	capPath := os.Getenv("HS_PTY_CAPTURE")
	if capPath == "" {
		os.Exit(2)
	}
	if state, err := term.MakeRaw(os.Stdin.Fd()); err == nil {
		defer term.Restore(os.Stdin.Fd(), state)
	}
	f, err := os.OpenFile(capPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		os.Exit(3)
	}
	defer f.Close()

	// Announce readiness over the PTY output stream.
	_, _ = os.Stdout.WriteString("PTY_HELPER_READY\r\n")

	buf := make([]byte, 256)
	for {
		n, err := os.Stdin.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			_, _ = f.WriteString(hex.EncodeToString(chunk))
			_ = f.Sync()
			// Stop cleanly if the parent sent our sentinel quit byte (0x04 / EOT).
			if bytes.IndexByte(chunk, 0x04) >= 0 {
				os.Exit(0)
			}
		}
		if err != nil {
			os.Exit(0)
		}
	}
}

func waitForCapture(t *testing.T, path string, want []byte, timeout time.Duration) []byte {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var got []byte
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil && len(raw) > 0 {
			if decoded, err := hex.DecodeString(strings.TrimSpace(string(raw))); err == nil {
				got = decoded
				if bytes.Contains(got, want) {
					return got
				}
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for bytes %q (hex %x); captured %q (hex %x)", string(want), want, string(got), got)
	return nil
}

func waitForOutput(t *testing.T, a *PTYAgent, substr string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(a.OutputSnapshot(), substr) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for PTY output %q; got %q", substr, a.OutputSnapshot())
}

// TestPTYControlTwoProfiles proves on all OSes (Linux, macOS, Windows ConPTY)
// that the exact same PTYAgent code delivers distinct paste framing, submit,
// interrupt, and approve sequences to TWO different agents using ONLY Profile
// data differences.
func TestPTYControlTwoProfiles(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	profiles := DefaultProfiles()

	// Agent 1: based on the "codex" profile (bracketed paste, \r submit, ESC interrupt, y/n approve).
	profA := profiles["codex"]
	profA.Command = exe
	profA.Args = []string{"-test.run=^TestPTYHelperProcess$"}

	// Agent 2: based on the "claude" profile customized via data-only profile
	// differences (raw paste, \r submit, Ctrl+C interrupt, no approve keys).
	profB := profiles["claude"]
	profB.Command = exe
	profB.Args = []string{"-test.run=^TestPTYHelperProcess$"}
	profB.Paste = PasteRaw
	profB.Interrupt = "\x03"
	profB.ApproveYes = ""
	profB.ApproveNo = ""

	t.Run("profile_A_bracketed_esc_approve", func(t *testing.T) {
		dir := t.TempDir()
		capPath := filepath.Join(dir, "capA.hex")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		env := append(os.Environ(), "HS_PTY_HELPER=1", "HS_PTY_CAPTURE="+capPath)
		a, err := StartPTY(ctx, profA, PTYOptions{Dir: dir, Env: env, Width: 100, Height: 30})
		if err != nil {
			t.Fatalf("StartPTY(profA): %v", err)
		}
		defer a.Close()

		waitForOutput(t, a, "PTY_HELPER_READY", 5*time.Second)

		if err := a.Resize(120, 40); err != nil {
			t.Fatalf("Resize: %v", err)
		}
		if err := a.Send("hello first agent"); err != nil {
			t.Fatalf("Send: %v", err)
		}
		// Expect bracketed paste framing + \r (Note: ConPTY and Unix PTY both
		// preserve printable text and bracketed escape bytes in raw VT mode).
		waitForCapture(t, capPath, []byte("\x1b[200~hello first agent\x1b[201~\r"), 5*time.Second)

		if err := a.Interrupt(); err != nil {
			t.Fatalf("Interrupt: %v", err)
		}
		waitForCapture(t, capPath, []byte("\x1b[201~\r\x1b"), 5*time.Second)

		if err := a.Approve(true); err != nil {
			t.Fatalf("Approve(true): %v", err)
		}
		if err := a.Approve(false); err != nil {
			t.Fatalf("Approve(false): %v", err)
		}
		waitForCapture(t, capPath, []byte("yn"), 5*time.Second)
	})

	t.Run("profile_B_raw_ctrlc_no_approve", func(t *testing.T) {
		dir := t.TempDir()
		capPath := filepath.Join(dir, "capB.hex")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		env := append(os.Environ(), "HS_PTY_HELPER=1", "HS_PTY_CAPTURE="+capPath)
		b, err := StartPTY(ctx, profB, PTYOptions{Dir: dir, Env: env, Width: 80, Height: 24})
		if err != nil {
			t.Fatalf("StartPTY(profB): %v", err)
		}
		defer b.Close()

		waitForOutput(t, b, "PTY_HELPER_READY", 5*time.Second)

		if err := b.Send("hello second agent"); err != nil {
			t.Fatalf("Send: %v", err)
		}
		got := waitForCapture(t, capPath, []byte("hello second agent\r"), 5*time.Second)
		if bytes.Contains(got, []byte("\x1b[200~")) {
			t.Fatalf("raw profile unexpectedly sent bracketed paste: %q", got)
		}

		if err := b.Interrupt(); err != nil {
			t.Fatalf("Interrupt: %v", err)
		}
		waitForCapture(t, capPath, []byte("hello second agent\r\x03"), 5*time.Second)

		if err := b.Approve(true); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("Approve(true) on profile without approve key: got %v, want ErrUnsupported", err)
		}
	})
}

func TestManagerMatchWatched(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()

	fakeA := &stubControlled{key: "pty:codex:1", name: "codex", parser: "codex", dir: dir, started: now, running: true}
	fakeB := &stubControlled{key: "pty:aider:2", name: "aider", parser: "none", dir: dir, started: now, running: true}

	mgr := NewManager()
	mgr.Add(fakeA)
	mgr.Add(fakeB)

	watched := []watch.Agent{
		{Key: "codex:old", Source: "codex", Name: "codex", Cwd: dir, Started: now.Add(-time.Hour), Updated: now.Add(-time.Hour)},
		{Key: "codex:live", Source: "codex", Name: "codex", Cwd: dir, Started: now.Add(time.Second), Updated: now.Add(2 * time.Second)},
		{Key: "claude:ext", Source: "claude", Name: "claude", Cwd: dir, Started: now, Updated: now},
	}

	matched, unmatched := mgr.MatchWatched(watched)
	if matched["codex:live"] != fakeA {
		t.Fatalf("expected codex:live to match fakeA, got %v", matched)
	}
	if _, ok := matched["codex:old"]; ok {
		t.Fatal("old session must not match newly started PTY agent")
	}
	if len(unmatched) != 1 || unmatched[0] != fakeB {
		t.Fatalf("expected fakeB unmatched (tier 2), got %v", unmatched)
	}
}

type stubControlled struct {
	key     string
	id      string
	name    string
	parser  string
	dir     string
	started time.Time
	running bool
}

func (s *stubControlled) ID() string              { return s.id }
func (s *stubControlled) SetID(id string)         { s.id = id }
func (s *stubControlled) Name() string            { return s.name }
func (s *stubControlled) Tier() int               { if s.parser != "" && s.parser != "none" { return 1 }; return 2 }
func (s *stubControlled) Send(string) error       { return nil }
func (s *stubControlled) Interrupt() error        { return nil }
func (s *stubControlled) Approve(bool) error      { return ErrUnsupported }
func (s *stubControlled) Key() string             { return s.key }
func (s *stubControlled) Dir() string             { return s.dir }
func (s *stubControlled) StartedAt() time.Time    { return s.started }
func (s *stubControlled) LogParser() string       { return s.parser }
func (s *stubControlled) Resize(int, int) error   { return nil }
func (s *stubControlled) Running() bool           { return s.running }
func (s *stubControlled) Done() <-chan struct{}   { ch := make(chan struct{}); close(ch); return ch }
func (s *stubControlled) OutputSnapshot() string                            { return "" }
func (s *stubControlled) LastOutputTime() time.Time                         { return time.Time{} }
func (s *stubControlled) RecordFileChange(string, time.Time, bool)          {}
func (s *stubControlled) WatchSnapshot(now time.Time) watch.Agent           { return watch.Agent{Key: s.key, Name: s.name, Cwd: s.dir, Started: s.started, Updated: s.started} }
func (s *stubControlled) Close() error                                      { return nil }
