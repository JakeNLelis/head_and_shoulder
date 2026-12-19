// Package agent defines the agent-agnostic control interface, data-driven
// agent profiles, consent-gated CLI auto-installation, and process control
// adapters (PTY, Unix tmux, and non-interactive resume).
package agent

import (
	"errors"
	"time"
)

var (
	// ErrUnsupported is returned when an agent or profile does not support an
	// operation (for example Approve when no approve_yes/approve_no key is
	// configured, or Interrupt on ResumeAgent).
	ErrUnsupported = errors.New("agent does not support this operation")

	// ErrClosed is returned when sending input to an agent whose process or
	// terminal has already closed.
	ErrClosed = errors.New("agent is closed")
)

// Agent is the core control interface for talking to any coding agent.
type Agent interface {
	ID() string             // tag assigned by the UI/manager, e.g. "A1"
	Name() string           // profile name, e.g. "codex", "antigravity", "aider"
	Tier() int              // 1 (built-in profile) or 2 (generic CLI)
	Send(text string) error // send an instruction
	Interrupt() error       // interrupt the current turn
	Approve(yes bool) error // approve or deny a pending prompt; may return ErrUnsupported
}

// Controlled extends Agent with lifecycle and output hooks for processes
// managed by hs.
type Controlled interface {
	Agent
	Key() string
	SetID(id string)
	Dir() string
	StartedAt() time.Time
	Resize(width, height int) error
	Running() bool
	Done() <-chan struct{}
	OutputSnapshot() string
	LastOutputTime() time.Time
	Close() error
}
