package router

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/agent"
	"github.com/JakeNLelis/head_and_shoulder/internal/gate"
)

// DispatchOptions provides runtime context for executing a routed command.
type DispatchOptions struct {
	FocusedID string
	Gate      *gate.Gate
	FromVoice bool
	// Targets lists all visible agents (including watch-only tier-3 agents).
	// When nil, it is derived from Agents.
	Targets []Target
	// ApprovalDetail returns a short description of what is being approved for
	// the given agent tag (e.g. "approve Bash: go test ./...").
	ApprovalDetail func(tagID string) string
	// StatusSummary returns a custom status string for the "status" instant
	// command. When nil, a default summary of Agents is generated.
	StatusSummary func() string
}

// Result describes the outcome of dispatching one command.
type Result struct {
	Command       Command
	NeedsConfirm  bool
	ConfirmKind   Action
	ConfirmTarget string
	ConfirmAgent  string
	ConfirmText   string
	MatchedRules  []string
	Countdown     time.Duration
	FocusTargetID string
	Message       string
	Err           error
}

// Dispatch parses input, applies the safety gate where required, and executes
// non-gated actions against agents. It is pure Go and works identically with
// fake agent.Agent implementations and real PTYAgents.
func Dispatch(input string, agents []agent.Agent, opts DispatchOptions) Result {
	targets := opts.Targets
	if targets == nil {
		targets = make([]Target, 0, len(agents))
		for _, a := range agents {
			targets = append(targets, Target{ID: a.ID(), Name: a.Name()})
		}
	}
	cmd := Parse(input, targets, opts.FocusedID)
	res := Result{Command: cmd}
	if cmd.Action == ActionNone && len(cmd.Ambiguous) == 0 {
		return res
	}
	if len(cmd.Ambiguous) > 0 {
		res.Message = cmd.AmbiguousMessage()
		return res
	}
	if cmd.Missing != "" {
		res.Message = fmt.Sprintf("no agent %s", cmd.Missing)
		return res
	}

	g := opts.Gate
	if g == nil {
		g = gate.New(nil, 0)
	}

	switch cmd.Action {
	case ActionFocus:
		if cmd.TargetID == "" {
			res.Message = "specify an agent to focus, e.g. focus A1"
			return res
		}
		res.FocusTargetID = cmd.TargetID
		res.Message = "focused " + cmd.TargetID
		return res

	case ActionStatus:
		if opts.StatusSummary != nil {
			res.Message = opts.StatusSummary()
			return res
		}
		res.Message = defaultStatus(agents)
		return res

	case ActionStopAll:
		n, err := InterruptAll(agents)
		res.Err = err
		if n == 0 {
			res.Message = "no controllable agents to stop"
		} else {
			res.Message = fmt.Sprintf("stopped %d %s", n, pluralAgent(n))
		}
		return res

	case ActionStop:
		a := findAgent(agents, cmd.TargetID)
		if a == nil {
			res.Message = watchOnlyMsg(cmd.TargetID)
			return res
		}
		if err := a.Interrupt(); err != nil {
			res.Err = err
			res.Message = fmt.Sprintf("stop %s failed: %v", a.ID(), err)
			return res
		}
		res.Message = fmt.Sprintf("stopped %s %s", a.ID(), a.Name())
		return res

	case ActionDeny:
		a := findAgent(agents, cmd.TargetID)
		if a == nil {
			res.Message = watchOnlyMsg(cmd.TargetID)
			return res
		}
		if err := a.Approve(false); err != nil {
			res.Err = err
			if errors.Is(err, agent.ErrUnsupported) {
				res.Message = "this agent has no approve key configured · type your response instead"
			} else {
				res.Message = fmt.Sprintf("deny %s failed: %v", a.ID(), err)
			}
			return res
		}
		res.Message = fmt.Sprintf("denied %s %s", a.ID(), a.Name())
		return res

	case ActionApprove:
		a := findAgent(agents, cmd.TargetID)
		if a == nil {
			res.Message = watchOnlyMsg(cmd.TargetID)
			return res
		}
		if capCheck, ok := a.(interface{ SupportsApprove() bool }); ok && !capCheck.SupportsApprove() {
			res.Err = agent.ErrUnsupported
			res.Message = "this agent has no approve key configured · type your response instead"
			return res
		}
		detail := "pending prompt"
		if opts.ApprovalDetail != nil {
			if d := strings.TrimSpace(opts.ApprovalDetail(a.ID())); d != "" {
				detail = d
			}
		}
		// Voice "approve" must always confirm and show what is being approved.
		if opts.FromVoice {
			res.NeedsConfirm = true
			res.ConfirmKind = ActionApprove
			res.ConfirmTarget = a.ID()
			res.ConfirmAgent = a.Name()
			res.ConfirmText = detail
			res.MatchedRules = []string{"voice approve"}
			res.Countdown = g.Countdown()
			return res
		}
		if err := a.Approve(true); err != nil {
			res.Err = err
			if errors.Is(err, agent.ErrUnsupported) {
				res.Message = "this agent has no approve key configured · type your response instead"
			} else {
				res.Message = fmt.Sprintf("approve %s failed: %v", a.ID(), err)
			}
			return res
		}
		res.Message = fmt.Sprintf("approved %s %s (%s)", a.ID(), a.Name(), detail)
		return res

	case ActionSend:
		a := findAgent(agents, cmd.TargetID)
		if a == nil {
			res.Message = watchOnlyMsg(cmd.TargetID)
			return res
		}
		if m := g.Check(cmd.Text); m.Triggered {
			res.NeedsConfirm = true
			res.ConfirmKind = ActionSend
			res.ConfirmTarget = a.ID()
			res.ConfirmAgent = a.Name()
			res.ConfirmText = cmd.Text
			res.MatchedRules = m.Keywords
			res.Countdown = g.Countdown()
			return res
		}
		if err := a.Send(cmd.Text); err != nil {
			res.Err = err
			res.Message = fmt.Sprintf("send to %s failed: %v", a.ID(), err)
			return res
		}
		res.Message = fmt.Sprintf("→ %s %s: %s", a.ID(), a.Name(), cmd.Text)
		return res
	}
	return res
}

// ExecuteConfirmed performs a previously gated ActionSend or ActionApprove
// after the user explicitly confirmed it.
func ExecuteConfirmed(agents []agent.Agent, targetID string, action Action, text string) (string, error) {
	a := findAgent(agents, targetID)
	if a == nil {
		return watchOnlyMsg(targetID), agent.ErrClosed
	}
	switch action {
	case ActionSend:
		if err := a.Send(text); err != nil {
			return fmt.Sprintf("send to %s failed: %v", a.ID(), err), err
		}
		return fmt.Sprintf("→ %s %s: %s", a.ID(), a.Name(), text), nil
	case ActionApprove:
		if err := a.Approve(true); err != nil {
			if errors.Is(err, agent.ErrUnsupported) {
				return "this agent has no approve key configured · type your response instead", err
			}
			return fmt.Sprintf("approve %s failed: %v", a.ID(), err), err
		}
		return fmt.Sprintf("approved %s %s (%s)", a.ID(), a.Name(), text), nil
	default:
		return "", fmt.Errorf("unexpected confirmed action %q", action)
	}
}

// InterruptAll sends Interrupt() to every agent in agents and returns how many
// agents were interrupted plus the first error encountered (if any).
func InterruptAll(agents []agent.Agent) (int, error) {
	var firstErr error
	count := 0
	for _, a := range agents {
		if a == nil {
			continue
		}
		count++
		if err := a.Interrupt(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return count, firstErr
}

func findAgent(agents []agent.Agent, id string) agent.Agent {
	if id == "" {
		return nil
	}
	for _, a := range agents {
		if a != nil && strings.EqualFold(a.ID(), id) {
			return a
		}
	}
	return nil
}

func watchOnlyMsg(id string) string {
	if id == "" {
		return "no controllable agent focused"
	}
	return id + " is watch-only (no control)"
}

func defaultStatus(agents []agent.Agent) string {
	if len(agents) == 0 {
		return "no controllable agents"
	}
	parts := make([]string, 0, len(agents))
	for _, a := range agents {
		parts = append(parts, fmt.Sprintf("%s %s (T%d)", a.ID(), a.Name(), a.Tier()))
	}
	return fmt.Sprintf("%d %s: %s", len(agents), pluralAgent(len(agents)), strings.Join(parts, " · "))
}

func pluralAgent(n int) string {
	if n == 1 {
		return "agent"
	}
	return "agents"
}
