package agent

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aymanbagabas/go-pty"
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

	ptmx pty.Pty
	cmd  *pty.Cmd

	mu         sync.RWMutex
	id         string
	closed     bool
	running    bool
	exitErr    error
	outBuf     []byte
	lastOutput time.Time
	onOutput   func([]byte)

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

	cmd := ptmx.CommandContext(ctx, cmdName, cmdArgs...)
	dir := opts.Dir
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if dir != "" {
		if abs, absErr := filepath.Abs(dir); absErr == nil {
			dir = abs
		}
		cmd.Dir = dir
	}
	if len(opts.Env) > 0 {
		cmd.Env = opts.Env
	}

	if err := cmd.Start(); err != nil {
		_ = ptmx.Close()
		return nil, fmt.Errorf("start %s (%s): %w", profile.Name, profile.Command, err)
	}

	now := time.Now()
	key := fmt.Sprintf("pty:%s:%d", profile.Name, ptySeq.Add(1))
	a := &PTYAgent{
		key:       key,
		profile:   profile,
		dir:       dir,
		startedAt: now,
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
			now := time.Now()
			a.mu.Lock()
			a.outBuf = append(a.outBuf, chunk...)
			if len(a.outBuf) > maxOutputBytes {
				a.outBuf = append([]byte(nil), a.outBuf[len(a.outBuf)-maxOutputBytes:]...)
			}
			a.lastOutput = now
			cb := a.onOutput
			a.mu.Unlock()
			if cb != nil {
				cb(chunk)
			}
		}
		if err != nil {
			if err == io.EOF {
				return
			}
			return
		}
	}
}

func (a *PTYAgent) waitLoop() {
	err := a.cmd.Wait()
	a.mu.Lock()
	a.running = false
	a.exitErr = err
	a.mu.Unlock()
	a.closeOnce.Do(func() {
		a.mu.Lock()
		a.closed = true
		a.mu.Unlock()
		_ = a.ptmx.Close()
		close(a.done)
	})
}

func (a *PTYAgent) Key() string { return a.key }

func (a *PTYAgent) ID() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.id
}

func (a *PTYAgent) SetID(id string) {
	a.mu.Lock()
	a.id = id
	a.mu.Unlock()
}

func (a *PTYAgent) Name() string         { return a.profile.Name }
func (a *PTYAgent) Profile() Profile     { return a.profile }
func (a *PTYAgent) Tier() int            { return a.profile.Tier() }
func (a *PTYAgent) Dir() string          { return a.dir }
func (a *PTYAgent) StartedAt() time.Time { return a.startedAt }

func (a *PTYAgent) Running() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.running && !a.closed
}

func (a *PTYAgent) Done() <-chan struct{} { return a.done }

func (a *PTYAgent) ExitErr() error {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.exitErr
}

func (a *PTYAgent) OutputSnapshot() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return string(a.outBuf)
}

func (a *PTYAgent) LastOutputTime() time.Time {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.lastOutput
}

// Send writes text into the PTY using the profile's paste mode, followed by
// the profile's submit sequence.
func (a *PTYAgent) Send(text string) error {
	if err := a.writeBytes(a.profile.PayloadBytes(text)); err != nil {
		return err
	}
	return a.writeBytes(a.profile.SubmitBytes())
}

// Interrupt writes the profile's interrupt bytes directly into the PTY.
// Signals are never used so behavior is consistent across Unix and Windows.
func (a *PTYAgent) Interrupt() error {
	return a.writeBytes([]byte(a.profile.Interrupt))
}

// Approve writes the profile's approve_yes or approve_no bytes into the PTY.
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

// Resize updates the PTY dimensions when the parent terminal resizes.
func (a *PTYAgent) Resize(width, height int) error {
	if width <= 0 || height <= 0 {
		return nil
	}
	a.mu.RLock()
	closed := a.closed
	a.mu.RUnlock()
	if closed {
		return nil
	}
	return a.ptmx.Resize(width, height)
}

// Close terminates the child process (if still running) and closes the PTY.
func (a *PTYAgent) Close() error {
	var err error
	a.closeOnce.Do(func() {
		a.mu.Lock()
		a.closed = true
		a.running = false
		a.mu.Unlock()
		if a.cmd != nil && a.cmd.Process != nil {
			_ = a.cmd.Process.Kill()
		}
		err = a.ptmx.Close()
		close(a.done)
	})
	return err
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
	return err
}
