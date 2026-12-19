package agent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
	"github.com/JakeNLelis/head_and_shoulder/internal/watch/generic"
)

var resumeSeq atomic.Uint64

// ErrBusy is returned by ResumeAgent.Send when a non-interactive resume turn
// is already running.
var ErrBusy = errors.New("agent is already running a turn")

// ResumeRunner executes a single non-interactive resume command, writing its
// combined output to out. Passing nil in ResumeOptions uses exec.CommandContext.
type ResumeRunner func(ctx context.Context, dir, name string, args []string, out io.Writer) error

// ResumeOptions configures StartResume.
type ResumeOptions struct {
	Dir    string
	Runner ResumeRunner
	Clock  func() time.Time
}

// ResumeAgent is an optional fallback adapter driven by a profile's
// resume_command template containing a {text} placeholder. Each Send runs one
// non-interactive turn continuing the agent's session. It cannot interrupt a
// running turn or answer interactive approval prompts.
type ResumeAgent struct {
	key     string
	profile Profile
	dir     string
	started time.Time
	runner  ResumeRunner
	tracker *generic.Tracker

	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	id      string
	busy    bool
	closed  bool
	outBuf  []byte
	done    chan struct{}
}

// ParseResumeTemplate splits a profile's resume_command template into an
// executable name and argument list without invoking a shell, substituting
// {text} safely so user instructions cannot inject shell syntax.
func ParseResumeTemplate(tmpl, text string) (string, []string, error) {
	tokens, err := splitTemplate(tmpl)
	if err != nil {
		return "", nil, err
	}
	if len(tokens) == 0 {
		return "", nil, errors.New("resume_command is empty")
	}
	found := false
	for i, tok := range tokens {
		if strings.Contains(tok, "{text}") {
			found = true
			tokens[i] = strings.ReplaceAll(tok, "{text}", text)
		}
	}
	if !found {
		return "", nil, errors.New("resume_command must contain {text} placeholder")
	}
	if tokens[0] == "" {
		return "", nil, errors.New("resume_command executable is empty")
	}
	return tokens[0], tokens[1:], nil
}

// splitTemplate splits s into argv tokens respecting single quotes, double
// quotes, and backslash escapes outside single quotes.
func splitTemplate(s string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	quote := byte(0)

	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case quote == '"':
			if c == '"' {
				quote = 0
			} else if c == '\\' && i+1 < len(s) && (s[i+1] == '"' || s[i+1] == '\\') {
				i++
				cur.WriteByte(s[i])
			} else {
				cur.WriteByte(c)
			}
		default:
			switch c {
			case ' ', '\t', '\n', '\r':
				if inToken {
					tokens = append(tokens, cur.String())
					cur.Reset()
					inToken = false
				}
			case '\'', '"':
				quote = c
				inToken = true
			case '\\':
				inToken = true
				if i+1 < len(s) {
					i++
					cur.WriteByte(s[i])
				} else {
					cur.WriteByte(c)
				}
			default:
				inToken = true
				cur.WriteByte(c)
			}
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote in resume_command")
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

// StartResume creates a ResumeAgent from a profile that defines ResumeCommand.
func StartResume(ctx context.Context, profile Profile, opts ResumeOptions) (*ResumeAgent, error) {
	if err := profile.Validate(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(profile.ResumeCommand) == "" {
		return nil, fmt.Errorf("agent profile %q: resume_command is not configured", profile.Name)
	}
	if _, _, err := ParseResumeTemplate(profile.ResumeCommand, "probe"); err != nil {
		return nil, fmt.Errorf("agent profile %q: %w", profile.Name, err)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rctx, cancel := context.WithCancel(ctx)
	runner := opts.Runner
	if runner == nil {
		runner = defaultResumeRunner
	}
	now := time.Now()
	if opts.Clock != nil {
		now = opts.Clock()
	}
	key := fmt.Sprintf("resume:%s:%d", profile.Name, resumeSeq.Add(1))
	a := &ResumeAgent{
		key:     key,
		profile: profile,
		dir:     opts.Dir,
		started: now,
		runner:  runner,
		tracker: generic.NewTracker(key, profile.Name, opts.Dir, now),
		ctx:     rctx,
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	return a, nil
}

func defaultResumeRunner(ctx context.Context, dir, name string, args []string, out io.Writer) error {
	resolved, finalArgs, err := prepareCommand(name, args)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, resolved, finalArgs...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Stdout = out
	cmd.Stderr = out
	return cmd.Run()
}

type resumeWriter struct {
	a *ResumeAgent
}

func (w resumeWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.a.recordOutput(p)
	return len(p), nil
}

func (a *ResumeAgent) recordOutput(p []byte) {
	a.mu.Lock()
	a.outBuf = append(a.outBuf, p...)
	if len(a.outBuf) > maxOutputBytes {
		a.outBuf = append([]byte(nil), a.outBuf[len(a.outBuf)-maxOutputBytes:]...)
	}
	a.mu.Unlock()
	a.tracker.WriteOutput(p, time.Now())
}

func (a *ResumeAgent) ID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.id
}

func (a *ResumeAgent) SetID(id string) {
	a.mu.Lock()
	a.id = id
	a.mu.Unlock()
}

func (a *ResumeAgent) Key() string          { return a.key }
func (a *ResumeAgent) Name() string         { return a.profile.Name }
func (a *ResumeAgent) Tier() int            { return a.profile.Tier() }
func (a *ResumeAgent) Dir() string          { return a.dir }
func (a *ResumeAgent) StartedAt() time.Time { return a.started }
func (a *ResumeAgent) LogParser() string    { return a.profile.LogParser }
func (a *ResumeAgent) Resize(int, int) error {
	return nil
}

func (a *ResumeAgent) Running() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.closed
}

// Busy reports whether a non-interactive resume turn is currently executing.
func (a *ResumeAgent) Busy() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.busy
}

func (a *ResumeAgent) Done() <-chan struct{} { return a.done }

// Send starts a non-interactive resume turn in the background with text
// substituted into the profile's resume_command template.
func (a *ResumeAgent) Send(text string) error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return ErrClosed
	}
	if a.busy {
		a.mu.Unlock()
		return ErrBusy
	}
	a.busy = true
	a.mu.Unlock()

	cmdName, cmdArgs, err := ParseResumeTemplate(a.profile.ResumeCommand, text)
	if err != nil {
		a.mu.Lock()
		a.busy = false
		a.mu.Unlock()
		return err
	}

	a.recordOutput([]byte("$ " + cmdName + " ...\n"))
	go func() {
		defer func() {
			a.mu.Lock()
			a.busy = false
			a.mu.Unlock()
		}()
		if err := a.runner(a.ctx, a.dir, cmdName, cmdArgs, resumeWriter{a: a}); err != nil {
			a.recordOutput([]byte("resume error: " + err.Error() + "\n"))
		}
	}()
	return nil
}

// Interrupt always returns ErrUnsupported because ResumeAgent runs
// non-interactive turns and cannot interrupt a running turn.
func (a *ResumeAgent) Interrupt() error {
	return ErrUnsupported
}

// Approve always returns ErrUnsupported because ResumeAgent is non-interactive.
func (a *ResumeAgent) Approve(bool) error {
	return ErrUnsupported
}

func (a *ResumeAgent) OutputSnapshot() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return string(a.outBuf)
}

func (a *ResumeAgent) LastOutputTime() time.Time { return a.tracker.LastOutputTime() }
func (a *ResumeAgent) RecordFileChange(path string, at time.Time, estimate bool) {
	a.tracker.RecordFileChange(path, at, estimate)
}

func (a *ResumeAgent) WatchSnapshot(now time.Time) watch.Agent {
	return a.tracker.Agent(now)
}

func (a *ResumeAgent) Close() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	close(a.done)
	a.mu.Unlock()
	a.cancel()
	return nil
}
