package agent

import (
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
	"github.com/JakeNLelis/head_and_shoulder/internal/watch/generic"
)

const matchClockSkew = 5 * time.Second

// Manager tracks agents controlled directly by head_and_shoulder and maps
// tier-1 PTY-started agents to their watched session logs. It can also watch
// project files on disk to attribute changes to running tier-2 agents.
type Manager struct {
	mu        sync.RWMutex
	agents    []Controlled
	fsWatch   *generic.FSWatcher
	extraFS   []*generic.FSWatcher
}

// NewManager creates an empty controller manager.
func NewManager() *Manager {
	return &Manager{}
}

// Add registers a controlled agent.
func (m *Manager) Add(a Controlled) {
	if a == nil {
		return
	}
	m.mu.Lock()
	m.agents = append(m.agents, a)
	m.mu.Unlock()
}

// All returns a snapshot slice of all registered controlled agents.
func (m *Manager) All() []Controlled {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Controlled, len(m.agents))
	copy(out, m.agents)
	return out
}

// MatchWatched maps watched session keys (watch.Agent.Key) to controlled
// tier-1 agents by log parser id, working directory, and start time. It also
// returns controlled agents that do not yet match any watched session (such as
// tier-2 generic agents or newly spawned tier-1 agents before their first log
// entry).
func (m *Manager) MatchWatched(watched []watch.Agent) (matched map[string]Controlled, unmatched []Controlled) {
	all := m.All()
	matched = make(map[string]Controlled)
	usedWatched := make(map[string]bool)

	for _, c := range all {
		parser := c.LogParser()
		if parser == "" || parser == "none" {
			unmatched = append(unmatched, c)
			continue
		}
		bestKey := ""
		bestDelta := time.Duration(1<<63 - 1)
		var bestUpdated time.Time
		hasStart := !c.StartedAt().IsZero()
		cutoff := c.StartedAt().Add(-matchClockSkew)
		cDir := normDir(c.Dir())

		for i := range watched {
			wa := &watched[i]
			if usedWatched[wa.Key] || wa.Source != parser {
				continue
			}
			if !sameOrChildDir(normDir(wa.Cwd), cDir) {
				continue
			}
			if !hasStart {
				if bestKey == "" || wa.Updated.After(bestUpdated) {
					bestKey = wa.Key
					bestUpdated = wa.Updated
				}
				continue
			}
			refTime := wa.Started
			if refTime.IsZero() {
				refTime = wa.Updated
			}
			if refTime.Before(cutoff) && wa.Updated.Before(cutoff) {
				continue
			}
			delta := wa.Started.Sub(c.StartedAt())
			if delta < 0 {
				delta = -delta
			}
			if bestKey == "" || delta < bestDelta {
				bestKey = wa.Key
				bestDelta = delta
			}
		}
		if bestKey != "" {
			matched[bestKey] = c
			usedWatched[bestKey] = true
		} else {
			unmatched = append(unmatched, c)
		}
	}
	return matched, unmatched
}

// ResizeAll resizes every registered controlled agent's PTY.
func (m *Manager) ResizeAll(width, height int) {
	for _, c := range m.All() {
		_ = c.Resize(width, height)
	}
}

// InterruptAll sends Interrupt() to every running controlled agent.
func (m *Manager) InterruptAll() (int, error) {
	var firstErr error
	n := 0
	for _, c := range m.All() {
		if !c.Running() {
			continue
		}
		n++
		if err := c.Interrupt(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return n, firstErr
}

// StartFileWatch starts a recursive filesystem watcher on root and attributes
// detected file changes to running tier-2 agents as estimates.
func (m *Manager) StartFileWatch(root string) error {
	fw, err := generic.StartFSWatcher(root, func(path string, at time.Time) {
		m.AttributeFileChange(path, at)
	})
	if err != nil {
		return err
	}
	m.mu.Lock()
	old := m.fsWatch
	m.fsWatch = fw
	m.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return nil
}

// AttributeFileChange attributes a file change on disk to the most recently
// active running tier-2 agent working in that directory, marking it as an
// estimate.
func (m *Manager) AttributeFileChange(path string, at time.Time) {
	if path == "" {
		return
	}
	normPath := normDir(path)
	var best Controlled
	var bestTime time.Time

	for _, c := range m.All() {
		if c.Tier() != 2 || !c.Running() {
			continue
		}
		if !sameOrChildDir(normPath, normDir(c.Dir())) {
			continue
		}
		t := c.LastOutputTime()
		if t.IsZero() {
			t = c.StartedAt()
		}
		if best == nil || t.After(bestTime) {
			best = c
			bestTime = t
		}
	}
	if best != nil {
		best.RecordFileChange(path, at, true)
	}
}

// AddFileWatch adds an additional recursive filesystem watcher (for example on
// a linked git worktree) without replacing the primary watcher.
func (m *Manager) AddFileWatch(root string) error {
	fw, err := generic.StartFSWatcher(root, func(path string, at time.Time) {
		m.AttributeFileChange(path, at)
	})
	if err != nil {
		return err
	}
	m.mu.Lock()
	m.extraFS = append(m.extraFS, fw)
	m.mu.Unlock()
	return nil
}

// CloseAll closes every registered controlled agent and stops file watching.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	fw := m.fsWatch
	m.fsWatch = nil
	extras := m.extraFS
	m.extraFS = nil
	m.mu.Unlock()
	if fw != nil {
		_ = fw.Close()
	}
	for _, e := range extras {
		if e != nil {
			_ = e.Close()
		}
	}
	for _, c := range m.All() {
		_ = c.Close()
	}
}

func normDir(p string) string {
	if p == "" {
		return ""
	}
	p = filepath.Clean(filepath.FromSlash(p))
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func sameOrChildDir(child, base string) bool {
	if child == "" || base == "" {
		return false
	}
	if child == base {
		return true
	}
	return strings.HasPrefix(child, base+string(filepath.Separator))
}
