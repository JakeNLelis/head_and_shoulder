// Package router parses typed or spoken instructions into targeted actions and
// local instant commands without invoking any model. It is strictly
// agent-agnostic: name routing matches dynamically against the running agents.
package router

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Action is the intent parsed from a typed or spoken utterance.
type Action string

const (
	ActionNone    Action = ""
	ActionSend    Action = "send"
	ActionStop    Action = "stop"
	ActionStopAll Action = "stop_all"
	ActionApprove Action = "approve"
	ActionDeny    Action = "deny"
	ActionFocus   Action = "focus"
	ActionStatus  Action = "status"
)

// Target describes one visible agent available for routing.
type Target struct {
	ID   string // e.g. "A1"
	Name string // profile name, e.g. "alpha"
}

// Command is the parsed result of one user input.
type Command struct {
	Action    Action
	TargetID  string   // resolved tag (e.g. "A2"), or "" when global/unfocused
	Text      string   // instruction text for ActionSend
	Ambiguous []string // tags sharing AmbigName when name routing is ambiguous
	AmbigName string   // leading profile name that matched multiple agents
	Missing   string   // explicit tag or name that was not found
}

// AmbiguousMessage returns a clear prompt asking the user to pick a tag.
func (c Command) AmbiguousMessage() string {
	if len(c.Ambiguous) == 0 {
		return ""
	}
	return fmt.Sprintf("multiple agents named %s (%s) — specify a tag, e.g. %s, ...",
		c.AmbigName, strings.Join(c.Ambiguous, ", "), c.Ambiguous[0])
}

var (
	leadingTagRe = regexp.MustCompile(`^(?i)(a[1-9]\d*)(?:\s*[,:]\s*|\s+)(.+)$`)
	tagOnlyRe    = regexp.MustCompile(`^(?i)a([1-9]\d*)$`)
	digitsOnlyRe = regexp.MustCompile(`^[1-9]\d*$`)
)

// Parse parses raw typed or transcribed input into a Command using the active
// targets list and currently focused tag ID.
func Parse(input string, targets []Target, focusedID string) Command {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return Command{}
	}

	// 1. Global instant commands (matched before target prefixes).
	norm := normInstant(raw)
	switch {
	case norm == "stop all":
		return Command{Action: ActionStopAll}
	case norm == "status":
		return Command{Action: ActionStatus}
	case strings.HasPrefix(norm, "focus "):
		return parseFocus(strings.TrimSpace(norm[len("focus "):]), targets)
	}

	// 2. Leading tag prefix, e.g. "A2, add tests" or "A2 stop".
	targetID := ""
	rest := raw
	explicitMissing := ""

	if m := leadingTagRe.FindStringSubmatch(raw); m != nil {
		tag := strings.ToUpper(m[1])
		rest = strings.TrimSpace(m[2])
		if len(targets) == 0 || hasTag(targets, tag) {
			targetID = tag
		} else {
			explicitMissing = tag
		}
	} else if name, tail, matchedIDs, ok := matchLeadingName(raw, targets); ok {
		if len(matchedIDs) > 1 {
			return Command{
				Action:    ActionNone,
				Ambiguous: matchedIDs,
				AmbigName: name,
				Text:      tail,
			}
		}
		targetID = matchedIDs[0]
		rest = tail
	}

	// 3. Instant commands (with optional leading target, e.g. "A2 stop" or "approve").
	normRest := normInstant(rest)
	switch normRest {
	case "stop":
		if targetID == "" && explicitMissing == "" {
			targetID = focusedID
		}
		return Command{Action: ActionStop, TargetID: targetID, Missing: explicitMissing}
	case "stop all":
		return Command{Action: ActionStopAll}
	case "approve":
		if targetID == "" && explicitMissing == "" {
			targetID = focusedID
		}
		return Command{Action: ActionApprove, TargetID: targetID, Missing: explicitMissing}
	case "deny":
		if targetID == "" && explicitMissing == "" {
			targetID = focusedID
		}
		return Command{Action: ActionDeny, TargetID: targetID, Missing: explicitMissing}
	case "status":
		return Command{Action: ActionStatus}
	}

	if targetID == "" && explicitMissing == "" {
		targetID = focusedID
	}
	return Command{
		Action:   ActionSend,
		TargetID: targetID,
		Text:     rest,
		Missing:  explicitMissing,
	}
}

func parseFocus(arg string, targets []Target) Command {
	arg = strings.TrimSpace(strings.TrimRight(arg, ".!?,;:"))
	if arg == "" {
		return Command{Action: ActionFocus, Missing: ""}
	}
	if digitsOnlyRe.MatchString(arg) {
		tag := "A" + arg
		if len(targets) > 0 && !hasTag(targets, tag) {
			return Command{Action: ActionFocus, Missing: tag}
		}
		return Command{Action: ActionFocus, TargetID: tag}
	}
	if m := tagOnlyRe.FindStringSubmatch(arg); m != nil {
		tag := "A" + m[1]
		if len(targets) > 0 && !hasTag(targets, tag) {
			return Command{Action: ActionFocus, Missing: tag}
		}
		return Command{Action: ActionFocus, TargetID: tag}
	}
	var ids []string
	for _, t := range targets {
		if strings.EqualFold(t.Name, arg) {
			ids = append(ids, t.ID)
		}
	}
	switch len(ids) {
	case 0:
		return Command{Action: ActionFocus, Missing: arg}
	case 1:
		return Command{Action: ActionFocus, TargetID: ids[0]}
	default:
		return Command{Action: ActionFocus, Ambiguous: ids, AmbigName: arg}
	}
}

func hasTag(targets []Target, tag string) bool {
	for _, t := range targets {
		if strings.EqualFold(t.ID, tag) {
			return true
		}
	}
	return false
}

// matchLeadingName checks if raw starts with the profile name of any running
// agent, followed by "," / ":" (for any instruction) or whitespace + an
// instant command (for example "<name> stop").
func matchLeadingName(raw string, targets []Target) (name, rest string, ids []string, ok bool) {
	if len(targets) == 0 {
		return "", "", nil, false
	}
	// Collect unique non-empty names sorted longest first to avoid prefix
	// shadowing (e.g. "alpha-v2" before "alpha").
	byLower := map[string][]string{}
	canonical := map[string]string{}
	for _, t := range targets {
		n := strings.TrimSpace(t.Name)
		if n == "" {
			continue
		}
		lo := strings.ToLower(n)
		byLower[lo] = append(byLower[lo], t.ID)
		if _, exists := canonical[lo]; !exists {
			canonical[lo] = n
		}
	}
	names := make([]string, 0, len(byLower))
	for lo := range byLower {
		names = append(names, lo)
	}
	sort.Slice(names, func(i, j int) bool {
		if len(names[i]) != len(names[j]) {
			return len(names[i]) > len(names[j])
		}
		return names[i] < names[j]
	})

	lowerRaw := strings.ToLower(raw)
	for _, lo := range names {
		if !strings.HasPrefix(lowerRaw, lo) {
			continue
		}
		after := raw[len(lo):]
		if after == "" {
			continue
		}
		trimmedAfter := strings.TrimLeft(after, " \t")
		// Punctuated addressing: "name, do X" or "name: do X".
		if strings.HasPrefix(trimmedAfter, ",") || strings.HasPrefix(trimmedAfter, ":") {
			tail := strings.TrimSpace(trimmedAfter[1:])
			if tail != "" {
				return canonical[lo], tail, byLower[lo], true
			}
			continue
		}
		// Space-separated instant command: "name stop", "name approve", "name deny".
		if after[0] == ' ' || after[0] == '\t' {
			tail := strings.TrimSpace(after)
			switch normInstant(tail) {
			case "stop", "approve", "deny":
				return canonical[lo], tail, byLower[lo], true
			}
		}
	}
	return "", "", nil, false
}

func normInstant(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	s = strings.TrimRight(s, ".!?,;:")
	return strings.Join(strings.Fields(s), " ")
}
