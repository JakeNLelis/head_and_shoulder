package agent

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/JakeNLelis/head_and_shoulder/internal/config"
)

const (
	PasteBracketed = "bracketed"
	PasteRaw       = "raw"

	bracketedPasteStart = "\x1b[200~"
	bracketedPasteEnd   = "\x1b[201~"
)

// knownParsers lists the built-in session log parser IDs in internal/watch.
var knownParsers = map[string]bool{
	"":         true,
	"none":     true,
	"claude":   true,
	"codex":    true,
	"gemini":   true,
	"opencode": true,
	"omp":      true,
}

// Profile describes how head_and_shoulder launches, watches, and talks to a
// CLI coding agent. All per-agent control differences live here as data.
type Profile struct {
	Name            string
	Command         string
	Args            []string
	LogParser       string // built-in parser id, or "none" for tier 2
	Paste           string // "bracketed" | "raw"
	Submit          string // bytes sent after the instruction text
	Interrupt       string // bytes sent to interrupt a running turn
	ApproveYes      string // bytes sent to approve a prompt (empty = unsupported)
	ApproveNo       string // bytes sent to deny a prompt (empty = unsupported)
	ResumeCommand   string // optional template with {text} placeholder
	Verified        bool   // true only after confirmed in a real run
	VerifiedVersion string // agent CLI version tested
	VerifiedOS      string // OS tested on
}

// Tier returns 1 when the profile has a built-in session log parser, or 2 for
// generic PTY + filesystem watching.
func (p Profile) Tier() int {
	if p.LogParser != "" && p.LogParser != "none" {
		return 1
	}
	return 2
}

// Validate checks that the profile's fields are well-formed.
func (p Profile) Validate() error {
	if p.Paste != PasteBracketed && p.Paste != PasteRaw {
		return fmt.Errorf("agent profile %q: paste must be %q or %q, got %q", p.Name, PasteBracketed, PasteRaw, p.Paste)
	}
	if !knownParsers[p.LogParser] {
		return fmt.Errorf("agent profile %q: unknown log_parser %q", p.Name, p.LogParser)
	}
	if p.Submit == "" {
		return fmt.Errorf("agent profile %q: submit sequence must not be empty", p.Name)
	}
	if p.Interrupt == "" {
		return fmt.Errorf("agent profile %q: interrupt sequence must not be empty", p.Name)
	}
	if strings.TrimSpace(p.ResumeCommand) != "" {
		if _, _, err := ParseResumeTemplate(p.ResumeCommand, "probe"); err != nil {
			return fmt.Errorf("agent profile %q: invalid resume_command: %w", p.Name, err)
		}
	}
	return nil
}

// PayloadBytes returns the wire bytes for the instruction text (without the
// trailing submit sequence), using the profile's paste mode.
func (p Profile) PayloadBytes(text string) []byte {
	if p.Paste == PasteBracketed {
		return []byte(bracketedPasteStart + text + bracketedPasteEnd)
	}
	return []byte(text)
}

// SubmitBytes returns the wire bytes for submitting an instruction.
func (p Profile) SubmitBytes() []byte {
	return []byte(p.Submit)
}

// GenericProfile returns a tier-2 generic profile for running any CLI agent
// without a named profile.
func GenericProfile(command string, args []string) Profile {
	name := commandName(command)
	if name == "" {
		name = "agent"
	}
	return Profile{
		Name:       name,
		Command:    command,
		Args:       slices.Clone(args),
		LogParser:  "none",
		Paste:      PasteRaw,
		Submit:     "\r",
		Interrupt:  "\x03", // Ctrl+C
		ApproveYes: "",
		ApproveNo:  "",
		Verified:   false,
	}
}

func commandName(cmd string) string {
	s := strings.TrimRight(strings.TrimSpace(cmd), `/\`)
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	if s == "." || s == "" {
		return ""
	}
	ext := filepath.Ext(s)
	if strings.EqualFold(ext, ".exe") || strings.EqualFold(ext, ".cmd") || strings.EqualFold(ext, ".bat") {
		s = strings.TrimSuffix(s, ext)
	}
	return s
}

// DefaultProfiles returns the built-in default profiles for the agents whose
// session logs shoulder already parses.
//
// IMPORTANT: Every default key sequence below is UNVERIFIED until confirmed in
// a real run against the installed agent CLI on each OS, so Verified is false.
func DefaultProfiles() map[string]Profile {
	return map[string]Profile{
		"claude": {
			Name:       "claude",
			Command:    "claude",
			Args:       nil,
			LogParser:  "claude",
			Paste:      PasteBracketed,
			Submit:     "\r",
			Interrupt:  "\x1b", // Esc (UNVERIFIED)
			ApproveYes: "y",    // UNVERIFIED
			ApproveNo:  "n",    // UNVERIFIED
			Verified:   false,
		},
		"codex": {
			Name:       "codex",
			Command:    "codex",
			Args:       nil,
			LogParser:  "codex",
			Paste:      PasteBracketed,
			Submit:     "\r",
			Interrupt:  "\x1b", // Esc (UNVERIFIED)
			ApproveYes: "y",    // UNVERIFIED
			ApproveNo:  "n",    // UNVERIFIED
			Verified:   false,
		},
		"gemini": {
			Name:       "gemini",
			Command:    "gemini",
			Args:       nil,
			LogParser:  "gemini",
			Paste:      PasteBracketed,
			Submit:     "\r",
			Interrupt:  "\x1b", // Esc (UNVERIFIED)
			ApproveYes: "y",    // UNVERIFIED
			ApproveNo:  "n",    // UNVERIFIED
			Verified:   false,
		},
		"opencode": {
			Name:       "opencode",
			Command:    "opencode",
			Args:       nil,
			LogParser:  "opencode",
			Paste:      PasteBracketed,
			Submit:     "\r",
			Interrupt:  "\x1b", // Esc (UNVERIFIED)
			ApproveYes: "",     // UNVERIFIED
			ApproveNo:  "",     // UNVERIFIED
			Verified:   false,
		},
		"omp": {
			Name:       "omp",
			Command:    "omp",
			Args:       nil,
			LogParser:  "omp",
			Paste:      PasteBracketed,
			Submit:     "\r",
			Interrupt:  "\x1b", // Esc (UNVERIFIED)
			ApproveYes: "",     // UNVERIFIED
			ApproveNo:  "",     // UNVERIFIED
			Verified:   false,
		},
	}
}

// MergeProfiles merges user [agents.<name>] config tables over base defaults.
// Existing profiles have only their explicitly configured fields overridden;
// new profile names start from generic defaults (tier 2, raw paste, \r submit,
// Ctrl+C interrupt) so adding any open-source agent requires only a config
// entry and no recompilation.
func MergeProfiles(base map[string]Profile, overrides map[string]config.AgentProfile) (map[string]Profile, error) {
	out := make(map[string]Profile, len(base)+len(overrides))
	for k, v := range base {
		v.Args = slices.Clone(v.Args)
		out[k] = v
	}
	for name, ov := range overrides {
		p, exists := out[name]
		if !exists {
			p = Profile{
				Name:      name,
				Command:   name,
				LogParser: "none",
				Paste:     PasteRaw,
				Submit:    "\r",
				Interrupt: "\x03",
				Verified:  false,
			}
		}
		if ov.Command != nil {
			p.Command = *ov.Command
		}
		if ov.Args != nil {
			p.Args = slices.Clone(*ov.Args)
		}
		if ov.LogParser != nil {
			p.LogParser = *ov.LogParser
		}
		if ov.Paste != nil {
			p.Paste = *ov.Paste
		}
		if ov.Submit != nil {
			p.Submit = *ov.Submit
		}
		if ov.Interrupt != nil {
			p.Interrupt = *ov.Interrupt
		}
		if ov.ApproveYes != nil {
			p.ApproveYes = *ov.ApproveYes
		}
		if ov.ApproveNo != nil {
			p.ApproveNo = *ov.ApproveNo
		}
		if ov.ResumeCommand != nil {
			p.ResumeCommand = *ov.ResumeCommand
		}
		if ov.Verified != nil {
			p.Verified = *ov.Verified
		}
		if ov.VerifiedVersion != nil {
			p.VerifiedVersion = *ov.VerifiedVersion
		}
		if ov.VerifiedOS != nil {
			p.VerifiedOS = *ov.VerifiedOS
		}
		if err := p.Validate(); err != nil {
			if ov.Line > 0 {
				return nil, fmt.Errorf("line %d: %w", ov.Line, err)
			}
			return nil, err
		}
		out[name] = p
	}
	return out, nil
}
