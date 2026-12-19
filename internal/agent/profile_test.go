package agent

import (
	"slices"
	"strings"
	"testing"

	"github.com/JakeNLelis/head_and_shoulder/internal/config"
)

func TestDefaultProfilesAreValidAndUnverified(t *testing.T) {
	defs := DefaultProfiles()
	if _, hasGemini := defs["gemini"]; hasGemini {
		t.Fatal("gemini should not be in DefaultProfiles")
	}
	for _, name := range []string{"claude", "codex", "antigravity", "opencode", "omp"} {
		p, ok := defs[name]
		if !ok {
			t.Fatalf("missing built-in profile %q", name)
		}
		if err := p.Validate(); err != nil {
			t.Errorf("default profile %q invalid: %v", name, err)
		}
		if p.Tier() != 1 {
			t.Errorf("default profile %q tier = %d, want 1", name, p.Tier())
		}
		if p.Verified {
			t.Errorf("default profile %q must start unverified until tested against real CLI", name)
		}
	}
	if agy := defs["antigravity"]; agy.Command != "agy" {
		t.Fatalf("antigravity command = %q, want agy", agy.Command)
	}
}

func TestGenericProfile(t *testing.T) {
	p := GenericProfile(`C:\tools\aider.exe`, []string{"--model", "local"})
	if p.Name != "aider" {
		t.Fatalf("name = %q, want aider", p.Name)
	}
	if pUnix := GenericProfile("/usr/local/bin/goose", nil); pUnix.Name != "goose" {
		t.Fatalf("unix name = %q, want goose", pUnix.Name)
	}
	if p.Tier() != 2 {
		t.Fatalf("tier = %d, want 2", p.Tier())
	}
	if p.Paste != PasteRaw || p.Submit != "\r" || p.Interrupt != "\x03" {
		t.Fatalf("unexpected generic settings: %+v", p)
	}
	if p.ApproveYes != "" || p.ApproveNo != "" {
		t.Fatalf("generic profile must not guess approve keys: %+v", p)
	}
	if !slices.Equal(p.Args, []string{"--model", "local"}) {
		t.Fatalf("args = %v", p.Args)
	}
	if err := p.Validate(); err != nil {
		t.Fatalf("generic profile invalid: %v", err)
	}
}

func TestMergeProfilesOverrideAndAddCustom(t *testing.T) {
	cfg, err := config.Parse([]byte(`
[agents.codex]
paste = "raw"
approve_yes = "Y"
verified = true
verified_version = "0.1.0"
verified_os = "linux"

[agents.aider]
command = "aider"
args = ["--no-auto-commits"]
paste = "raw"
submit = "\r"
interrupt = "\u0003"
install_linux = "pipx install aider-chat"
`))
	if err != nil {
		t.Fatal(err)
	}
	merged, err := MergeProfiles(DefaultProfiles(), cfg.Agents)
	if err != nil {
		t.Fatal(err)
	}
	codex := merged["codex"]
	if codex.Command != "codex" || codex.Submit != "\r" || codex.Interrupt != "\x1b" {
		t.Fatalf("codex defaults lost: %+v", codex)
	}
	if codex.Paste != PasteRaw || codex.ApproveYes != "Y" || !codex.Verified || codex.VerifiedVersion != "0.1.0" {
		t.Fatalf("codex overrides not applied: %+v", codex)
	}
	aider, ok := merged["aider"]
	if !ok {
		t.Fatal("aider profile missing after merge")
	}
	if aider.Tier() != 2 || aider.Command != "aider" || aider.InstallLinux != "pipx install aider-chat" || !slices.Equal(aider.Args, []string{"--no-auto-commits"}) {
		t.Fatalf("aider profile: %+v", aider)
	}
}

func TestMergeProfilesValidationErrors(t *testing.T) {
	cases := []struct {
		toml string
		want string
	}{
		{"[agents.x]\npaste = \"magic\"\n", "paste must be"},
		{"[agents.x]\nsubmit = \"\"\n", "submit sequence must not be empty"},
		{"[agents.x]\ninterrupt = \"\"\n", "interrupt sequence must not be empty"},
		{"[agents.x]\nresume_command = \"x --last\"\n", "invalid resume_command"},
	}
	for _, tc := range cases {
		cfg, err := config.Parse([]byte(tc.toml))
		if err != nil {
			t.Fatalf("parse %q: %v", tc.toml, err)
		}
		_, err = MergeProfiles(DefaultProfiles(), cfg.Agents)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q: got err %v, want substring %q", tc.toml, err, tc.want)
		}
	}
}

func TestPayloadAndSubmitBytes(t *testing.T) {
	p1 := Profile{Paste: PasteBracketed, Submit: "\r"}
	if got := string(p1.PayloadBytes("hi")); got != "\x1b[200~hi\x1b[201~" {
		t.Fatalf("bracketed payload = %q", got)
	}
	if got := string(p1.SubmitBytes()); got != "\r" {
		t.Fatalf("submit = %q", got)
	}
	p2 := Profile{Paste: PasteRaw, Submit: "\n"}
	if got := string(p2.PayloadBytes("hi")); got != "hi" {
		t.Fatalf("raw payload = %q", got)
	}
}
