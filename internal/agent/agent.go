// Package agent defines the agent-agnostic control interface, data-driven
// agent profiles, and process control adapters (PTY, and later tmux/resume).
package agent

import (
	"errors"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
)

var (
	// ErrUnsupported is returned when an agent or profile does not support an
	// operation (for example Approve when no approve_yes/approve_no key is
	// configured).
	ErrUnsupported = errors.New("agent does not support this operation")

	// ErrClosed is returned when sending input to an agent whose process or
	// terminal has already closed.
	ErrClosed = errors.New("agent is closed")
)

// Agent is the core control interface for talking to any coding agent.
type Agent interface {
	ID() string             // tag assigned by the UI/manager, e.g. "A1"
	Name() string           // profile name, e.g. "codex", "aider"
	Tier() int              // 1 (parser + control), 2 (generic + control), or 3 (watch-only)
	Send(text string) error // send an instruction
	Interrupt() error       // interrupt the current turn
	Approve(yes bool) error // approve or deny a pending prompt; may return ErrUnsupported
}

// Controlled extends Agent with lifecycle and metadata hooks for processes
// managed directly by head_and_shoulder (such as PTYAgent).
type Controlled interface {
	Agent
	Key() string
	SetID(id string)
	Dir() string
	StartedAt() time.Time
	LogParser() string
	Resize(width, height int) error
	Running() bool
	Done() <-chan struct{}
	OutputSnapshot() string
	LastOutputTime() time.Time
	RecordFileChange(path string, at time.Time, estimate bool)
	WatchSnapshot(now time.Time) watch.Agent
	Close() error
}
