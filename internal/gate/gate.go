// Package gate inspects instructions before they are sent to any agent and
// flags potentially destructive, irreversible, or sensitive intent so the user
// must explicitly confirm within a countdown (no answer means cancel).
package gate

import (
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

// DefaultCountdown is how long a confirmation prompt waits before
// automatically cancelling.
const DefaultCountdown = 5 * time.Second

// DefaultKeywords lists the built-in phrases and words that trigger the safety
// gate. Users can override this list via [gate] in config.toml.
func DefaultKeywords() []string {
	return []string{
		"delete",
		"remove",
		"rm",
		"force push",
		"push -f",
		"push --force",
		"reset --hard",
		"drop",
		"deploy",
		"publish",
		"pay",
		"purchase",
		"checkout",
		"submit",
		"send",
		"password",
		"credit card",
		"2fa",
		"token",
		"credentials",
		"credential",
		"secrets",
		"secret",
	}
}

type rule struct {
	keyword string
	re      *regexp.Regexp
}

// Gate checks instructions against configured safety rules.
type Gate struct {
	countdown time.Duration
	keywords  []string
	rules     []rule
}

// New creates a Gate with the given keywords and countdown duration.
// Passing nil keywords uses DefaultKeywords(); passing an empty non-nil slice
// disables keyword matching; passing countdown <= 0 uses DefaultCountdown.
func New(keywords []string, countdown time.Duration) *Gate {
	if keywords == nil {
		keywords = DefaultKeywords()
	}
	if countdown <= 0 {
		countdown = DefaultCountdown
	}
	g := &Gate{
		countdown: countdown,
		keywords:  slices.Clone(keywords),
	}
	for _, kw := range keywords {
		trimmed := strings.TrimSpace(kw)
		if trimmed == "" {
			continue
		}
		g.rules = append(g.rules, rule{
			keyword: trimmed,
			re:      compileKeyword(trimmed),
		})
	}
	return g
}

// Countdown returns the configured confirmation timeout.
func (g *Gate) Countdown() time.Duration {
	if g == nil || g.countdown <= 0 {
		return DefaultCountdown
	}
	return g.countdown
}

// Keywords returns a copy of the configured keyword list.
func (g *Gate) Keywords() []string {
	if g == nil {
		return DefaultKeywords()
	}
	return slices.Clone(g.keywords)
}

// Match describes the result of checking an instruction against the gate.
type Match struct {
	Triggered bool
	Keywords  []string
}

// Check inspects text and reports whether it matches any gate rule, along with
// all matched keywords in configuration order.
func (g *Gate) Check(text string) Match {
	if g == nil || strings.TrimSpace(text) == "" {
		return Match{}
	}
	var hits []string
	for _, r := range g.rules {
		if r.re.MatchString(text) {
			hits = append(hits, r.keyword)
		}
	}
	return Match{
		Triggered: len(hits) > 0,
		Keywords:  hits,
	}
}

// compileKeyword builds a case-insensitive regex for kw with word boundaries
// at alphanumeric edges and flexible whitespace between words, so "rm" matches
// "rm -rf /tmp" but not "format", and "reset --hard" matches "reset  --hard".
func compileKeyword(kw string) *regexp.Regexp {
	parts := strings.Fields(kw)
	var b strings.Builder
	b.WriteString("(?i)")
	first := []rune(parts[0])[0]
	if isWordRune(first) {
		b.WriteString(`\b`)
	} else {
		b.WriteString(`(?:^|[\s"'(\[{])`)
	}
	for i, p := range parts {
		if i > 0 {
			b.WriteString(`\s+`)
		}
		b.WriteString(regexp.QuoteMeta(p))
	}
	lastPart := []rune(parts[len(parts)-1])
	last := lastPart[len(lastPart)-1]
	if isWordRune(last) {
		b.WriteString(`\b`)
	} else {
		b.WriteString(`(?:$|[\s"'),.;:!?\]}])`)
	}
	return regexp.MustCompile(b.String())
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}
