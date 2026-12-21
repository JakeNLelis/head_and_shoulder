package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseByteOrderMark(t *testing.T) {
	for _, in := range []string{"\ufeff# hs\n[share]\nread_only = true\n", "\ufeff[share]\r\nread_only = true\r\n"} {
		c, err := Parse([]byte(in))
		if err != nil || c.Share.ReadOnly == nil || !*c.Share.ReadOnly {
			t.Errorf("%q: got %+v %v", in, c, err)
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"target = \"chrome\"":                 "line 1: setting \"target\" must appear under a table",
		"[colors]":                            "line 1: unknown table [colors]",
		"[[share]]":                           "line 1: write a table header",
		"[share]\nread_only = yes":            "line 2: read_only: write true or false",
		"[share]\ntarget = chrome":            "line 2: target: put the value in quotes",
		"[share]\ntarget = \"chrome":          "line 2: target: the string has no closing quote",
		"[share]\ntarget = \"chrome\" extra":  "line 2: target: there is text after the value",
		"[share]\ntarget = \"a\"\ntarget = \"b\"": "line 3: target is already set on line 2",
		"[share]\nbad key = \"x\"":            "line 2: write a setting",
		"[share]\ntarget =":                   "line 2: target: the value is missing",
		"[share]\ntarget = \"\\q\"":           "line 2: target: the string has an escape",
	}
	for in, want := range cases {
		_, err := Parse([]byte(in))
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: got %v, want %q", in, err, want)
		}
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HS_CONFIG", "")
	t.Setenv("HEAD_AND_SHOULDER_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", dir)
	c, err := Load()
	if err != nil || c.Path != filepath.Join(dir, "head_and_shoulder", "config.toml") {
		t.Fatalf("missing default file: %+v %v", c, err)
	}

	p := filepath.Join(dir, "mine.toml")
	t.Setenv("HS_CONFIG", p)
	if _, err := Load(); err == nil {
		t.Fatal("a missing HS_CONFIG file gives no error")
	}
	if err := os.WriteFile(p, []byte("[share]\ntarget = 'chrome'\nbad\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil || !strings.HasPrefix(err.Error(), p+": line 3:") {
		t.Fatalf("got %v", err)
	}
}

func TestParseAgentProfiles(t *testing.T) {
	c, err := Parse([]byte(`
[agents.alpha]
command = "alpha-cli"
args = ["--interactive", "--fast"]
paste = "bracketed"
submit = "\r"
interrupt = "\u001b"
approve_yes = "y"
approve_no = "n"
verified = true
verified_version = "1.2.3"
verified_os = "linux"

[agents.beta]
command = "beta-cli"
paste = "raw"
interrupt = "\u0003"
`))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Agents) != 2 {
		t.Fatalf("got %d agents, want 2", len(c.Agents))
	}
	a := c.Agents["alpha"]
	if a.Command == nil || *a.Command != "alpha-cli" {
		t.Fatalf("alpha command: %v", a.Command)
	}
	if a.Args == nil || !reflect.DeepEqual(*a.Args, []string{"--interactive", "--fast"}) {
		t.Fatalf("alpha args: %v", a.Args)
	}
	if a.Submit == nil || *a.Submit != "\r" || a.Interrupt == nil || *a.Interrupt != "\x1b" {
		t.Fatalf("alpha control bytes: %+v", a)
	}
	if a.Verified == nil || !*a.Verified || a.VerifiedVersion == nil || *a.VerifiedVersion != "1.2.3" {
		t.Fatalf("alpha verified: %+v", a)
	}
	b := c.Agents["beta"]
	if b.Command == nil || *b.Command != "beta-cli" || b.Interrupt == nil || *b.Interrupt != "\x03" {
		t.Fatalf("beta: %+v", b)
	}
	if b.ApproveYes != nil {
		t.Fatalf("unset beta fields should be nil: %+v", b)
	}
}

func TestParseAgentProfileErrors(t *testing.T) {
	cases := map[string]string{
		"[agents.bad name]\ncommand = \"x\"":            "line 1: invalid agent profile name",
		"[agents.a]\nunknown = \"x\"":                   "line 2: unknown agent profile setting",
		"[agents.a]\nargs = \"--flag\"":                 "line 2: args: write an array of strings",
		"[agents.a]\nverified = \"yes\"":                "line 2: verified: write true or false",
		"[agents.a]\ncommand = \"x\"\ncommand = \"y\"": "line 3: command is already set on line 2",
	}
	for in, want := range cases {
		_, err := Parse([]byte(in))
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: got %v, want prefix %q", in, err, want)
		}
	}
}

func TestParseGateConfig(t *testing.T) {
	c, err := Parse([]byte(`
[gate]
countdown = "7s"
keywords = ["delete", "force push", "deploy"]
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Gate.Countdown == nil || *c.Gate.Countdown != 7*time.Second {
		t.Fatalf("countdown: %v", c.Gate.Countdown)
	}
	if c.Gate.Keywords == nil || !reflect.DeepEqual(*c.Gate.Keywords, []string{"delete", "force push", "deploy"}) {
		t.Fatalf("keywords: %v", c.Gate.Keywords)
	}

	bad := map[string]string{
		"[gate]\ncountdown = \"0s\"":    "line 2: countdown: write a positive duration",
		"[gate]\nkeywords = \"delete\"": "line 2: keywords: write an array of strings",
		"[gate]\nunknown = \"x\"":       "line 2: unknown gate setting",
	}
	for in, want := range bad {
		_, err := Parse([]byte(in))
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: got %v, want prefix %q", in, err, want)
		}
	}
}

func TestParseVoiceConfig(t *testing.T) {
	c, err := Parse([]byte(`
[voice]
stt_url = "http://127.0.0.1:8178/v1"
model = "whisper-1"
language = "en"
device = "Microphone (USB)"
allow_remote = true
api_key_env = "OPENAI_API_KEY"
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Voice.STTURL == nil || *c.Voice.STTURL != "http://127.0.0.1:8178/v1" ||
		c.Voice.Device == nil || *c.Voice.Device != "Microphone (USB)" ||
		c.Voice.AllowRemote == nil || !*c.Voice.AllowRemote ||
		c.Voice.APIKeyEnv == nil || *c.Voice.APIKeyEnv != "OPENAI_API_KEY" {
		t.Fatalf("voice config: %+v", c.Voice)
	}

	bad := map[string]string{
		"[voice]\nallow_remote = \"yes\"": "line 2: allow_remote: write true or false",
		"[voice]\nunknown = \"x\"":        "line 2: unknown voice setting",
	}
	for in, want := range bad {
		_, err := Parse([]byte(in))
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: got %v, want prefix %q", in, err, want)
		}
	}
}

func TestParseShareAndInstallConfig(t *testing.T) {
	c, err := Parse([]byte(`
[share]
target = "firefox"
via = "tailcat"
read_only = true
port = 9099
cdp_url = "http://127.0.0.1:9222"

[share.browsers.vivaldi]
command = "vivaldi"
args = ["--no-first-run"]
protocol = "cdp"

[agents.custom]
command = "custom-cli"
install_linux = "curl -fsSL https://example.com/install.sh | bash"
install_darwin = "brew install custom-cli"
install_windows = "scoop install custom-cli"
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Share.Target == nil || *c.Share.Target != "firefox" ||
		c.Share.Via == nil || *c.Share.Via != "tailcat" ||
		c.Share.ReadOnly == nil || !*c.Share.ReadOnly ||
		c.Share.Port == nil || *c.Share.Port != 9099 ||
		c.Share.CDPURL == nil || *c.Share.CDPURL != "http://127.0.0.1:9222" {
		t.Fatalf("share config: %+v", c.Share)
	}
	bp, ok := c.Share.Browsers["vivaldi"]
	if !ok || bp.Command == nil || *bp.Command != "vivaldi" || bp.Protocol == nil || *bp.Protocol != "cdp" ||
		bp.Args == nil || !reflect.DeepEqual(*bp.Args, []string{"--no-first-run"}) {
		t.Fatalf("custom browser: %+v", bp)
	}
	ag := c.Agents["custom"]
	if ag.InstallLinux == nil || ag.InstallDarwin == nil || ag.InstallWindows == nil {
		t.Fatalf("install commands missing: %+v", ag)
	}
}
