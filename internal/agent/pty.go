package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aymanbagabas/go-pty"

	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
	"github.com/JakeNLelis/head_and_shoulder/internal/watch/generic"
)

const (
	defaultPTYWidth  = 80
	defaultPTYHeight = 24
	maxOutputBytes   = 256 * 1024
)

var ptySeq atomic.Uint64

// PTYOptions configures how StartPTY launches an agent process.
type PTYOptions struct {
	Dir      string
	Env      []string
	Width    int
	Height   int
	OnOutput func([]byte)
}

// PTYAgent controls a CLI coding agent running inside a cross-platform
// pseudo-terminal (Unix PTY on Linux/macOS, ConPTY on Windows via go-pty).
// All protocol behavior (paste framing, submit, interrupt, approve keys) is
// driven entirely by its Profile.
type PTYAgent struct {
	key       string
	profile   Profile
	dir       string
	startedAt time.Time
	tracker   *generic.Tracker

	ptmx pty.Pty
	cmd  *pty.Cmd

	mu       sync.RWMutex
	id       string
	closed   bool
	running  bool
	exitErr  error
	outBuf   []byte
	onOutput func([]byte)

	writeMu   sync.Mutex
	closeOnce sync.Once
	done      chan struct{}
}

// StartPTY spawns profile.Command inside a new pseudo-terminal.
func StartPTY(ctx context.Context, profile Profile, opts PTYOptions) (*PTYAgent, error) {
	if profile.Command == "" {
		return nil, fmt.Errorf("agent profile %q: command is empty", profile.Name)
	}
	if err := profile.Validate(); err != nil {
		return nil, err
	}

	cmdName, cmdArgs, err := prepareCommand(profile.Command, profile.Args)
	if err != nil {
		return nil, fmt.Errorf("start %s: %w", profile.Name, err)
	}

	ptmx, err := pty.New()
	if err != nil {
		return nil, fmt.Errorf("create pty for %s: %w", profile.Name, err)
	}

	w, h := opts.Width, opts.Height
	if w <= 0 {
		w = defaultPTYWidth
	}
	if h <= 0 {
		h = defaultPTYHeight
	}
	_ = ptmx.Resize(w, h)

	dir := opts.Dir
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}

	cmd := ptmx.CommandContext(ctx, cmdName, cmdArgs...)
	cmd.Dir = dir
	if len(opts.Env) > 0 {
		cmd.Env = opts.Env
	}

	startedAt := time.Now()
	if err := cmd.Start(); err != nil {
		_ = ptmx.Close()
		return nil, fmt.Errorf("start %s: %w", profile.Name, err)
	}

	seq := ptySeq.Add(1)
	key := fmt.Sprintf("pty:%s:%d", profile.Name, seq)
	a := &PTYAgent{
		key:       key,
		profile:   profile,
		dir:       dir,
		startedAt: startedAt,
		tracker:   generic.NewTracker(key, profile.Name, dir, startedAt),
		ptmx:      ptmx,
		cmd:       cmd,
		running:   true,
		onOutput:  opts.OnOutput,
		done:      make(chan struct{}),
	}

	go a.readLoop()
	go a.waitLoop()

	return a, nil
}

func (a *PTYAgent) readLoop() {
	buf := make([]byte, 4096)
	for {
		n, err := a.ptmx.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			a.mu.Lock()
			a.outBuf = append(a.outBuf, chunk...)
			if len(a.outBuf) > maxOutputBytes {
				a.outBuf = a.outBuf[len(a.outBuf)-maxOutputBytes:]
			}
			cb := a.onOutput
			a.mu.Unlock()
			a.tracker.WriteOutput(chunk, time.Now())
			if cb != nil {
				cb(chunk)
			}
		}
		if err != nil {
			return
		}
	}
}

func (a *PTYAgent) waitLoop() {
	err := a.cmd.Wait()
	// Allow a brief window for final PTY output bytes to drain before closing.
	time.Sleep(50 * time.Millisecond)
	a.mu.Lock()
	a.running = false
	a.exitErr = err
	a.closed = true
	a.mu.Unlock()
	a.tracker.SetRunning(false, time.Now())
	a.closeOnce.Do(func() {
		_ = a.ptmx.Close()
	})
	close(a.done)
}

// Key returns the unique internal key of this PTY-managed agent.
func (a *PTYAgent) Key() string { return a.key }

// ID returns the assigned tag (e.g. "A1").
func (a *PTYAgent) ID() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.id
}

// SetID updates the assigned tag (e.g. "A1").
func (a *PTYAgent) SetID(id string) {
	a.mu.Lock()
	a.id = id
	a.mu.Unlock()
}

// Name returns the agent's profile name.
func (a *PTYAgent) Name() string { return a.profile.Name }

// Tier returns 1 when backed by a built-in log parser, or 2 otherwise.
func (a *PTYAgent) Tier() int { return a.profile.Tier() }

// Profile returns a copy of the profile controlling this agent.
func (a *PTYAgent) Profile() Profile { return a.profile }

// Dir returns the agent's working directory.
func (a *PTYAgent) Dir() string { return a.dir }

// StartedAt returns the time the process was launched.
func (a *PTYAgent) StartedAt() time.Time { return a.startedAt }

// LogParser returns the configured log parser id (or "none").
func (a *PTYAgent) LogParser() string { return a.profile.LogParser }

// Running reports whether the underlying process is still alive.
func (a *PTYAgent) Running() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.running
}

// ExitErr returns the process exit error once Done() has closed.
func (a *PTYAgent) ExitErr() error {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.exitErr
}

// Done returns a channel that is closed after the process exits.
func (a *PTYAgent) Done() <-chan struct{} { return a.done }

// OutputSnapshot returns the captured PTY output tail.
func (a *PTYAgent) OutputSnapshot() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return string(a.outBuf)
}

// LastOutputTime returns the timestamp of the last captured PTY output byte.
func (a *PTYAgent) LastOutputTime() time.Time {
	return a.tracker.LastOutputTime()
}

// RecordFileChange attributes a detected project file change to this agent's
// generic watcher tracker.
func (a *PTYAgent) RecordFileChange(path string, at time.Time, estimate bool) {
	a.tracker.RecordFileChange(path, at, estimate)
}

// WatchSnapshot returns an honest tier-2 watch.Agent snapshot built from raw
// sanitized PTY output, detected file changes, and idle-time state estimation.
func (a *PTYAgent) WatchSnapshot(now time.Time) watch.Agent {
	return a.tracker.Agent(now)
}

// Send writes text to the PTY using the profile's paste mode and submit bytes.
func (a *PTYAgent) Send(text string) error {
	if err := a.writeBytes(a.profile.PayloadBytes(text)); err != nil {
		return err
	}
	return a.writeBytes(a.profile.SubmitBytes())
}

// Interrupt writes the profile's interrupt bytes directly into the PTY.
// Signals are never used because SIGINT is not portable to Windows ConPTY.
func (a *PTYAgent) Interrupt() error {
	return a.writeBytes([]byte(a.profile.Interrupt))
}

// SupportsApprove reports whether the profile configures approve/deny keys.
func (a *PTYAgent) SupportsApprove() bool {
	return a.profile.ApproveYes != "" || a.profile.ApproveNo != ""
}

// Approve writes the profile's approve_yes or approve_no bytes into the PTY.
// If the profile defines no key for the requested choice, it returns
// ErrUnsupported.
func (a *PTYAgent) Approve(yes bool) error {
	seq := a.profile.ApproveNo
	if yes {
		seq = a.profile.ApproveYes
	}
	if seq == "" {
		return ErrUnsupported
	}
	return a.writeBytes([]byte(seq))
}

// Resize updates the PTY dimensions when the host terminal resizes.
func (a *PTYAgent) Resize(width, height int) error {
	if width <= 0 || height <= 0 {
		return nil
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	a.mu.RLock()
	closed := a.closed
	a.mu.RUnlock()
	if closed {
		return ErrClosed
	}
	return a.ptmx.Resize(width, height)
}

// Close terminates the PTY and child process if still running.
func (a *PTYAgent) Close() error {
	a.mu.Lock()
	a.closed = true
	stillRunning := a.running
	a.mu.Unlock()

	var closeErr error
	a.closeOnce.Do(func() {
		closeErr = a.ptmx.Close()
	})
	if stillRunning && a.cmd != nil && a.cmd.Process != nil {
		_ = a.cmd.Process.Kill()
	}
	select {
	case <-a.done:
	case <-time.After(2 * time.Second):
	}
	if errors.Is(closeErr, os.ErrClosed) || errors.Is(closeErr, io.EOF) {
		return nil
	}
	return closeErr
}

func (a *PTYAgent) writeBytes(b []byte) error {
	if len(b) == 0 {
		return nil
	}
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	a.mu.RLock()
	closed := a.closed
	a.mu.RUnlock()
	if closed {
		return ErrClosed
	}
	_, err := a.ptmx.Write(b)
	if err != nil {
		if errors.Is(err, os.ErrClosed) {
			return ErrClosed
		}
		return err
	}
	return nil
}
