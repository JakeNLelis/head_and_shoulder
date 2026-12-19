package generic

import (
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
)

const (
	// DefaultIdleThreshold is how long a running tier-2 agent must be quiet on
	// its PTY output stream before its estimated state switches from
	// "working (est.)" to "waiting (est.)".
	DefaultIdleThreshold = 5 * time.Second

	maxOutputLines  = 200
	maxFileChanges  = 100
	fileDedupeDelay = 250 * time.Millisecond
)

// OutputLine is one sanitized line captured from a tier-2 agent's PTY stream.
type OutputLine struct {
	Time time.Time
	Text string
}

// FileChange is one project file change attributed (as an estimate) to a
// tier-2 agent.
type FileChange struct {
	Time     time.Time
	Path     string
	Estimate bool
}

// Tracker aggregates raw PTY output and detected file changes for a single
// tier-2 agent (one without a structured log parser) and turns them into
// honest, estimate-marked watch.Agent snapshots.
type Tracker struct {
	mu            sync.RWMutex
	key           string
	name          string
	dir           string
	startedAt     time.Time
	idleThreshold time.Duration

	running    bool
	lastOutput time.Time
	updated    time.Time
	partial    string
	lines      []OutputLine
	changes    []FileChange
	lastFileAt map[string]time.Time
}

// NewTracker creates a generic tier-2 watcher tracker for one agent.
func NewTracker(key, name, dir string, startedAt time.Time) *Tracker {
	if startedAt.IsZero() {
		startedAt = time.Now()
	}
	return &Tracker{
		key:           key,
		name:          name,
		dir:           filepath.Clean(dir),
		startedAt:     startedAt,
		idleThreshold: DefaultIdleThreshold,
		running:       true,
		updated:       startedAt,
		lastFileAt:    map[string]time.Time{},
	}
}

// SetIdleThreshold configures the idle time threshold for heuristic state
// detection (primarily for tests or config).
func (t *Tracker) SetIdleThreshold(d time.Duration) {
	if d <= 0 {
		return
	}
	t.mu.Lock()
	t.idleThreshold = d
	t.mu.Unlock()
}

// WriteOutput ingests a raw byte chunk from the agent's PTY, strips ANSI and
// control sequences safely, and appends clean terminal lines.
func (t *Tracker) WriteOutput(chunk []byte, at time.Time) {
	if len(chunk) == 0 {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	clean := StripANSI(string(chunk))

	t.mu.Lock()
	defer t.mu.Unlock()

	t.lastOutput = at
	if at.After(t.updated) {
		t.updated = at
	}

	combined := t.partial + clean
	parts := strings.Split(combined, "\n")
	// Keep the last element as partial unless the chunk ended with '\n'.
	t.partial = parts[len(parts)-1]
	complete := parts[:len(parts)-1]

	for _, raw := range complete {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		t.lines = append(t.lines, OutputLine{Time: at, Text: line})
	}
	if len(t.lines) > maxOutputLines {
		t.lines = append([]OutputLine(nil), t.lines[len(t.lines)-maxOutputLines:]...)
	}
}

// FlushPartial commits any trailing partial output line (for example when the
// process exits without a trailing newline).
func (t *Tracker) FlushPartial(at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if line := strings.TrimSpace(t.partial); line != "" {
		if at.IsZero() {
			at = time.Now()
		}
		t.lines = append(t.lines, OutputLine{Time: at, Text: line})
		if len(t.lines) > maxOutputLines {
			t.lines = append([]OutputLine(nil), t.lines[len(t.lines)-maxOutputLines:]...)
		}
	}
	t.partial = ""
}

// RecordFileChange attributes a file change on disk to this tier-2 agent.
// Changes are always marked as estimates because there is no structured tool
// log.
func (t *Tracker) RecordFileChange(path string, at time.Time, estimate bool) {
	if path == "" {
		return
	}
	if at.IsZero() {
		at = time.Now()
	}
	path = filepath.Clean(path)

	t.mu.Lock()
	defer t.mu.Unlock()

	if prev, ok := t.lastFileAt[path]; ok && at.Sub(prev) < fileDedupeDelay {
		return
	}
	t.lastFileAt[path] = at
	if at.After(t.updated) {
		t.updated = at
	}
	t.changes = append(t.changes, FileChange{Time: at, Path: path, Estimate: estimate})
	if len(t.changes) > maxFileChanges {
		t.changes = append([]FileChange(nil), t.changes[len(t.changes)-maxFileChanges:]...)
	}
}

// SetRunning updates whether the underlying PTY process is still alive.
func (t *Tracker) SetRunning(running bool, at time.Time) {
	t.mu.Lock()
	t.running = running
	if !running && !at.IsZero() && at.After(t.updated) {
		t.updated = at
	}
	t.mu.Unlock()
	if !running {
		t.FlushPartial(at)
	}
}

// State computes heuristic coarse state from output idle time only and always
// labels it as an estimate ("(est.)").
func (t *Tracker) State(now time.Time) (watch.Status, string, string) {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.stateLocked(now)
}

func (t *Tracker) stateLocked(now time.Time) (watch.Status, string, string) {
	if !t.running {
		return watch.Done, "done (est.)", "output + file changes · exited"
	}
	if t.lastOutput.IsZero() {
		return watch.Active, "working (est.)", "output + file changes"
	}
	idle := now.Sub(t.lastOutput)
	if idle >= t.idleThreshold {
		return watch.Waiting, "waiting (est.)", "output + file changes · quiet " + watch.Ago(idle)
	}
	return watch.Active, "working (est.)", "output + file changes"
}

// LastOutputTime returns the timestamp of the last PTY output byte, or zero.
func (t *Tracker) LastOutputTime() time.Time {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.lastOutput
}

// Agent builds an honest watch.Agent snapshot for this tier-2 agent. It never
// fabricates structured tool calls: raw PTY output is represented as terminal
// text lines and detected disk changes as estimated file edits.
func (t *Tracker) Agent(now time.Time) watch.Agent {
	t.mu.RLock()
	defer t.mu.RUnlock()

	status, act, detail := t.stateLocked(now)
	events := make([]watch.Event, 0, len(t.lines)+len(t.changes)+1)

	for _, l := range t.lines {
		events = append(events, watch.Event{
			Time:    l.Time,
			Kind:    watch.KindSay,
			Text:    l.Text,
			Line:    -1,
			EndLine: -1,
		})
	}
	if line := strings.TrimSpace(t.partial); line != "" {
		at := t.lastOutput
		if at.IsZero() {
			at = now
		}
		events = append(events, watch.Event{
			Time:    at,
			Kind:    watch.KindSay,
			Text:    line,
			Line:    -1,
			EndLine: -1,
		})
	}
	for _, ch := range t.changes {
		label := "file changed (est.)"
		if !ch.Estimate {
			label = "file changed"
		}
		events = append(events, watch.Event{
			Time:    ch.Time,
			Kind:    watch.KindEdit,
			File:    ch.Path,
			Text:    label,
			Line:    0,
			EndLine: -1,
			Result:  watch.OK,
		})
	}
	sort.SliceStable(events, func(i, j int) bool {
		return events[i].Time.Before(events[j].Time)
	})

	return watch.Agent{
		Key:       t.key,
		Source:    "generic",
		Name:      t.name,
		Title:     "output + file changes",
		Cwd:       t.dir,
		Started:   t.startedAt,
		Updated:   t.updated,
		Wrote:     t.lastOutput,
		Events:    events,
		TurnEnded: !t.running,
		Generic:   true,
		EstStatus: status,
		EstAct:    act,
		EstDetail: detail,
	}
}
