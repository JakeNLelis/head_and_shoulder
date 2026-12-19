package agent

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
)

// Manager tracks agents controlled directly by hs.
type Manager struct {
	mu     sync.RWMutex
	agents []Controlled
}

// NewManager creates an empty controller manager.
func NewManager() *Manager {
	return &Manager{}
}

// Add registers a controlled agent and assigns a stable tag ("A1".."A9") if
// not already assigned.
func (m *Manager) Add(a Controlled) {
	if a == nil {
		return
	}
	m.mu.Lock()
	if a.ID() == "" {
		a.SetID(fmt.Sprintf("A%d", len(m.agents)+1))
	}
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

// Agents returns all registered controlled agents as the core Agent interface.
func (m *Manager) Agents() []Agent {
	all := m.All()
	out := make([]Agent, len(all))
	for i, c := range all {
		out[i] = c
	}
	return out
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
