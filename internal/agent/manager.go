package agent

import (
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
)

const matchClockSkew = 5 * time.Second

// Manager tracks agents controlled directly by head_and_shoulder and maps
// tier-1 PTY-started agents to their watched session logs.
type Manager struct {
	mu     sync.RWMutex
	agents []Controlled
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

// CloseAll closes every registered controlled agent.
func (m *Manager) CloseAll() {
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
