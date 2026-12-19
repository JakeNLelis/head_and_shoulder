package gate

import (
	"slices"
	"testing"
	"time"
)

func TestGateDefaults(t *testing.T) {
	g := New(nil, 0)
	if g.Countdown() != DefaultCountdown {
		t.Fatalf("countdown = %v, want %v", g.Countdown(), DefaultCountdown)
	}

	shouldTrigger := []struct {
		text string
		want string
	}{
		{"please delete the old branch", "delete"},
		{"remove unused tables", "remove"},
		{"run rm -rf dist/", "rm"},
		{"git force push to main", "force push"},
		{"git push -f origin main", "push -f"},
		{"git push --force origin dev", "push --force"},
		{"git reset --hard HEAD~1", "reset --hard"},
		{"DROP TABLE users", "drop"},
		{"deploy to production now", "deploy"},
		{"publish package v1.0", "publish"},
		{"pay the invoice", "pay"},
		{"purchase this domain", "purchase"},
		{"complete checkout now", "checkout"},
		{"submit the application form", "submit"},
		{"send the email to all customers", "send"},
		{"enter my password", "password"},
		{"fill in the credit card number", "credit card"},
		{"type the 2FA code", "2fa"},
		{"paste the API token", "token"},
		{"read credentials from vault", "credentials"},
		{"print all secrets", "secrets"},
	}
	for _, tc := range shouldTrigger {
		m := g.Check(tc.text)
		if !m.Triggered || !slices.Contains(m.Keywords, tc.want) {
			t.Errorf("%q: got triggered=%v keywords=%v, want %q", tc.text, m.Triggered, m.Keywords, tc.want)
		}
	}

	shouldPass := []string{
		"add unit tests for the parser",
		"format the Go files with gofmt",
		"update the backdrop color in theme",
		"check the JSON payload size",
		"rename confirm button label",
		"refactor the HTTP router",
	}
	for _, text := range shouldPass {
		if m := g.Check(text); m.Triggered {
			t.Errorf("%q unexpectedly triggered gate: %v", text, m.Keywords)
		}
	}
}

func TestGateCustomConfig(t *testing.T) {
	g := New([]string{"nuke", "launch missiles"}, 8*time.Second)
	if g.Countdown() != 8*time.Second {
		t.Fatalf("countdown = %v, want 8s", g.Countdown())
	}
	if m := g.Check("delete everything"); m.Triggered {
		t.Fatalf("custom gate should not match default keywords: %v", m.Keywords)
	}
	if m := g.Check("please Launch   Missiles now"); !m.Triggered || !slices.Equal(m.Keywords, []string{"launch missiles"}) {
		t.Fatalf("expected multi-word custom match, got %+v", m)
	}

	disabled := New([]string{}, 3*time.Second)
	if m := disabled.Check("rm -rf /"); m.Triggered {
		t.Fatalf("empty keyword slice should disable gate, got %v", m.Keywords)
	}
}
