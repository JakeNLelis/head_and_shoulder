package share

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/aymanbagabas/go-pty"

	"github.com/JakeNLelis/head_and_shoulder/internal/agent"
)

const maxSharedTermBytes = 512 * 1024

// SharedTerminal runs an interactive shell (or custom command) inside a
// cross-platform PTY and exposes its sanitized screen buffer and input stream
// strictly through the share.Server API.
type SharedTerminal struct {
	label string
	ptmx  pty.Pty
	cmd   *pty.Cmd

	mu        sync.RWMutex
	rawBuf    []byte
	cleanBuf  string
	running   bool
	closed    bool
	onOutput  func(string)
	writeMu   sync.Mutex
	closeOnce sync.Once
	done      chan struct{}
}

// TerminalOptions configures StartTerminal.
type TerminalOptions struct {
	Command  string
	Args     []string
	Dir      string
	Width    int
	Height   int
	OnOutput func(cleanChunk string)
}

// StartTerminal spawns an interactive shared terminal session inside a PTY.
func StartTerminal(ctx context.Context, opts TerminalOptions) (*SharedTerminal, error) {
	cmdName := opts.Command
	cmdArgs := opts.Args
	if cmdName == "" {
		cmdName, cmdArgs = DefaultShell()
	}
	ptmx, err := pty.New()
	if err != nil {
		return nil, fmt.Errorf("create shared terminal pty: %w", err)
	}
	w, h := opts.Width, opts.Height
	if w <= 0 {
		w = 100
	}
	if h <= 0 {
		h = 30
	}
	_ = ptmx.Resize(w, h)

	cmd := ptmx.CommandContext(ctx, cmdName, cmdArgs...)
	if opts.Dir != "" {
		cmd.Dir = opts.Dir
	} else if cwd, err := os.Getwd(); err == nil {
		cmd.Dir = cwd
	}
	if err := cmd.Start(); err != nil {
		_ = ptmx.Close()
		return nil, fmt.Errorf("start shared terminal (%s): %w", cmdName, err)
	}

	label := "terminal (" + filepath.Base(cmdName) + ")"
	st := &SharedTerminal{
		label:    label,
		ptmx:     ptmx,
		cmd:      cmd,
		running:  true,
		onOutput: opts.OnOutput,
		done:     make(chan struct{}),
	}
	go st.readLoop()
	go st.waitLoop()
	return st, nil
}

func (t *SharedTerminal) readLoop() {
	buf := make([]byte, 4096)
	for {
		n, err := t.ptmx.Read(buf)
		if n > 0 {
			chunk := make([]byte, n)
			copy(chunk, buf[:n])
			clean := strings.ReplaceAll(agent.StripANSI(string(chunk)), "\r\n", "\n")
			t.mu.Lock()
			t.rawBuf = append(t.rawBuf, chunk...)
			if len(t.rawBuf) > maxSharedTermBytes {
				t.rawBuf = append([]byte(nil), t.rawBuf[len(t.rawBuf)-maxSharedTermBytes:]...)
			}
			t.cleanBuf += clean
			if len(t.cleanBuf) > maxSharedTermBytes {
				t.cleanBuf = t.cleanBuf[len(t.cleanBuf)-maxSharedTermBytes:]
			}
			cb := t.onOutput
			t.mu.Unlock()
			if cb != nil && clean != "" {
				cb(clean)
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

func (t *SharedTerminal) waitLoop() {
	_ = t.cmd.Wait()
	t.closeOnce.Do(func() {
		t.mu.Lock()
		t.running = false
		t.closed = true
		t.mu.Unlock()
		_ = t.ptmx.Close()
		close(t.done)
	})
}

func (t *SharedTerminal) Label() string { return t.label }

func (t *SharedTerminal) Running() bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.running && !t.closed
}

func (t *SharedTerminal) Screen(lines int, raw bool) string {
	t.mu.RLock()
	defer t.mu.RUnlock()
	if raw {
		return string(t.rawBuf)
	}
	if lines <= 0 {
		return t.cleanBuf
	}
	all := strings.Split(t.cleanBuf, "\n")
	if len(all) <= lines {
		return t.cleanBuf
	}
	return strings.Join(all[len(all)-lines:], "\n")
}

func (t *SharedTerminal) Send(text string) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	t.mu.RLock()
	closed := t.closed
	t.mu.RUnlock()
	if closed {
		return fmt.Errorf("shared terminal is closed")
	}
	_, err := t.ptmx.Write([]byte(text))
	return err
}

func (t *SharedTerminal) Interrupt() error {
	return t.Send("\x03")
}

func (t *SharedTerminal) Resize(width, height int) error {
	if width <= 0 || height <= 0 {
		return nil
	}
	t.mu.RLock()
	closed := t.closed
	t.mu.RUnlock()
	if closed {
		return nil
	}
	return t.ptmx.Resize(width, height)
}

func (t *SharedTerminal) Close() error {
	var err error
	t.closeOnce.Do(func() {
		t.mu.Lock()
		t.running = false
		t.closed = true
		t.mu.Unlock()
		if t.cmd != nil && t.cmd.Process != nil {
			_ = t.cmd.Process.Kill()
		}
		err = t.ptmx.Close()
		close(t.done)
	})
	return err
}
