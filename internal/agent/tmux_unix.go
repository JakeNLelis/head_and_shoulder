//go:build !windows

package agent

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
	"github.com/JakeNLelis/head_and_shoulder/internal/watch/generic"
)

var tmuxSeq atomic.Uint64

// TmuxRunner executes a tmux subcommand and returns its combined output.
type TmuxRunner func(ctx context.Context, args ...string) ([]byte, error)

// TmuxPane describes a running tmux pane returned by tmux list-panes.
type TmuxPane struct {
	ID      string // e.g. "%3"
	Target  string // e.g. "work:0.1"
	Path    string // pane current working directory
	Command string // foreground command name
	Title   string // pane title
}

// TmuxOptions configures NewTmuxAgent.
type TmuxOptions struct {
	Dir    string
	Runner TmuxRunner
	Clock  func() time.Time
}

// TmuxAgent controls an already-running coding agent in a tmux pane on
// Linux/macOS using "tmux send-keys", upgrading a tier-3 watch-only agent to
// controllable.
type TmuxAgent struct {
	key     string
	target  string
	profile Profile
	dir     string
	started time.Time
	runner  TmuxRunner
	tracker *generic.Tracker

	mu     sync.Mutex
	id     string
	closed bool
	done   chan struct{}
}

func defaultTmuxRunner(ctx context.Context, args ...string) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	return exec.CommandContext(ctx, "tmux", args...).CombinedOutput()
}

// DiscoverTmuxPanes lists panes from the running tmux server. If tmux is not
// installed or no server is running, it returns nil, nil.
func DiscoverTmuxPanes(ctx context.Context, runner TmuxRunner) ([]TmuxPane, error) {
	if runner == nil {
		if _, err := exec.LookPath("tmux"); err != nil {
			return nil, nil
		}
		runner = defaultTmuxRunner
	}
	out, err := runner(ctx, "list-panes", "-a", "-F", "#{pane_id}\t#{session_name}:#{window_index}.#{pane_index}\t#{pane_current_path}\t#{pane_current_command}\t#{pane_title}")
	if err != nil {
		msg := strings.ToLower(string(out) + " " + err.Error())
		if strings.Contains(msg, "no server running") || strings.Contains(msg, "failed to connect") || strings.Contains(msg, "no such file") {
			return nil, nil
		}
		return nil, fmt.Errorf("tmux list-panes: %w", err)
	}
	var panes []TmuxPane
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\t", 5)
		if len(parts) < 4 {
			continue
		}
		p := TmuxPane{
			ID:      parts[0],
			Target:  parts[1],
			Path:    parts[2],
			Command: parts[3],
		}
		if len(parts) == 5 {
			p.Title = parts[4]
		}
		panes = append(panes, p)
	}
	return panes, nil
}

// NewTmuxAgent creates a TmuxAgent targeting an existing tmux pane.
func NewTmuxAgent(target string, profile Profile, opts TmuxOptions) (*TmuxAgent, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, errors.New("tmux target pane must not be empty")
	}
	if err := profile.Validate(); err != nil {
		return nil, err
	}
	runner := opts.Runner
	if runner == nil {
		runner = defaultTmuxRunner
	}
	now := time.Now()
	if opts.Clock != nil {
		now = opts.Clock()
	}
	key := fmt.Sprintf("tmux:%s:%d", target, tmuxSeq.Add(1))
	return &TmuxAgent{
		key:     key,
		target:  target,
		profile: profile,
		dir:     opts.Dir,
		// Zero StartedAt lets Manager.MatchWatched upgrade an already-running
		// watched session started before head_and_shoulder attached.
		started: time.Time{},
		runner:  runner,
		tracker: generic.NewTracker(key, profile.Name, opts.Dir, now),
		done:    make(chan struct{}),
	}, nil
}

// AttachTmux discovers tmux panes running in root (or any of extraRoots) whose
// foreground command matches a configured agent profile, and returns TmuxAgent
// controllers for them. When explicitPane is non-empty, it attaches directly
// to that pane using explicitProfile (or a generic profile if empty).
func AttachTmux(ctx context.Context, root string, extraRoots []string, profiles map[string]Profile, explicitPane, explicitProfile string) ([]Controlled, error) {
	return attachTmuxWithRunner(ctx, root, extraRoots, profiles, explicitPane, explicitProfile, nil)
}

func attachTmuxWithRunner(ctx context.Context, root string, extraRoots []string, profiles map[string]Profile, explicitPane, explicitProfile string, runner TmuxRunner) ([]Controlled, error) {
	if explicitPane != "" {
		var prof Profile
		if explicitProfile != "" {
			p, ok := profiles[explicitProfile]
			if !ok {
				return nil, fmt.Errorf("unknown profile %q for tmux pane %s", explicitProfile, explicitPane)
			}
			prof = p
		} else {
			prof = GenericProfile("tmux", nil)
		}
		dir := root
		if panes, err := DiscoverTmuxPanes(ctx, runner); err == nil {
			for _, pane := range panes {
				if pane.ID == explicitPane || pane.Target == explicitPane {
					if pane.Path != "" {
						dir = pane.Path
					}
					if explicitProfile == "" {
						if matched, ok := matchProfileForPane(pane, profiles); ok {
							prof = matched
						}
					}
					break
				}
			}
		}
		a, err := NewTmuxAgent(explicitPane, prof, TmuxOptions{Dir: dir, Runner: runner})
		if err != nil {
			return nil, err
		}
		return []Controlled{a}, nil
	}

	panes, err := DiscoverTmuxPanes(ctx, runner)
	if err != nil || len(panes) == 0 {
		return nil, err
	}
	roots := make([]string, 0, 1+len(extraRoots))
	if root != "" {
		roots = append(roots, normDir(root))
	}
	for _, r := range extraRoots {
		if r != "" {
			roots = append(roots, normDir(r))
		}
	}

	var out []Controlled
	for _, pane := range panes {
		if !paneInAnyRoot(pane.Path, roots) {
			continue
		}
		prof, ok := matchProfileForPane(pane, profiles)
		if !ok {
			continue
		}
		a, err := NewTmuxAgent(pane.ID, prof, TmuxOptions{Dir: pane.Path, Runner: runner})
		if err != nil {
			continue
		}
		out = append(out, a)
	}
	return out, nil
}

func paneInAnyRoot(panePath string, roots []string) bool {
	if len(roots) == 0 {
		return true
	}
	p := normDir(panePath)
	for _, r := range roots {
		if sameOrChildDir(p, r) {
			return true
		}
	}
	return false
}

func matchProfileForPane(pane TmuxPane, profiles map[string]Profile) (Profile, bool) {
	cmd := strings.ToLower(commandName(pane.Command))
	if cmd == "" {
		return Profile{}, false
	}
	for _, p := range profiles {
		if strings.EqualFold(commandName(p.Command), cmd) || strings.EqualFold(p.Name, cmd) {
			return p, true
		}
	}
	return Profile{}, false
}

func (a *TmuxAgent) ID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.id
}

func (a *TmuxAgent) SetID(id string) {
	a.mu.Lock()
	a.id = id
	a.mu.Unlock()
}

func (a *TmuxAgent) Key() string          { return a.key }
func (a *TmuxAgent) Target() string       { return a.target }
func (a *TmuxAgent) Name() string         { return a.profile.Name }
func (a *TmuxAgent) Tier() int            { return a.profile.Tier() }
func (a *TmuxAgent) Dir() string          { return a.dir }
func (a *TmuxAgent) StartedAt() time.Time { return a.started }
func (a *TmuxAgent) LogParser() string    { return a.profile.LogParser }
func (a *TmuxAgent) Resize(int, int) error {
	return nil
}

func (a *TmuxAgent) Running() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return !a.closed
}

func (a *TmuxAgent) Done() <-chan struct{} { return a.done }

func (a *TmuxAgent) sendHex(raw []byte) error {
	if len(raw) == 0 {
		return nil
	}
	args := make([]string, 0, 4+len(raw))
	args = append(args, "send-keys", "-t", a.target, "-H")
	for _, b := range raw {
		args = append(args, hex.EncodeToString([]byte{b}))
	}
	if out, err := a.runner(context.Background(), args...); err != nil {
		return fmt.Errorf("tmux send-keys -H %s: %w (%s)", a.target, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (a *TmuxAgent) sendLiteral(text string) error {
	if text == "" {
		return nil
	}
	if out, err := a.runner(context.Background(), "send-keys", "-t", a.target, "-l", "--", text); err != nil {
		return fmt.Errorf("tmux send-keys -l %s: %w (%s)", a.target, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Send writes text into the tmux pane using the profile's paste mode and
// trailing submit sequence.
func (a *TmuxAgent) Send(text string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return ErrClosed
	}
	if a.profile.Paste == PasteBracketed {
		if err := a.sendHex([]byte(bracketedPasteStart)); err != nil {
			return err
		}
		if err := a.sendLiteral(text); err != nil {
			return err
		}
		if err := a.sendHex([]byte(bracketedPasteEnd)); err != nil {
			return err
		}
	} else {
		if err := a.sendLiteral(text); err != nil {
			return err
		}
	}
	return a.sendHex(a.profile.SubmitBytes())
}

// Interrupt sends the profile's interrupt bytes into the tmux pane.
func (a *TmuxAgent) Interrupt() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return ErrClosed
	}
	return a.sendHex([]byte(a.profile.Interrupt))
}

// Approve sends the profile's approve/deny key bytes into the tmux pane.
func (a *TmuxAgent) Approve(yes bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return ErrClosed
	}
	seq := a.profile.ApproveNo
	if yes {
		seq = a.profile.ApproveYes
	}
	if seq == "" {
		return ErrUnsupported
	}
	return a.sendHex([]byte(seq))
}

func (a *TmuxAgent) OutputSnapshot() string    { return "" }
func (a *TmuxAgent) LastOutputTime() time.Time { return a.tracker.LastOutputTime() }
func (a *TmuxAgent) RecordFileChange(path string, at time.Time, estimate bool) {
	a.tracker.RecordFileChange(path, at, estimate)
}

func (a *TmuxAgent) WatchSnapshot(now time.Time) watch.Agent {
	return a.tracker.Agent(now)
}

// Close detaches head_and_shoulder from the tmux pane without killing the
// user's external pane.
func (a *TmuxAgent) Close() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	close(a.done)
	a.mu.Unlock()
	return nil
}
