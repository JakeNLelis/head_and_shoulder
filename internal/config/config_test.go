package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	c, err := Parse([]byte(`# shoulder
[keys]
hunk_next = "n"   # next change
hunk_prev = 'p'
top = ["gg", "home",]
quit = []
`))
	if err != nil {
		t.Fatal(err)
	}
	want := []Binding{
		{"hunk_next", []string{"n"}, 3},
		{"hunk_prev", []string{"p"}, 4},
		{"top", []string{"gg", "home"}, 5},
		{"quit", []string{}, 6},
	}
	if !reflect.DeepEqual(c.Keys, want) {
		t.Fatalf("got %+v", c.Keys)
	}
}

func TestParseSettings(t *testing.T) {
	c, err := Parse([]byte(`since = "6h"   # a long day
all = true
signs = false
hide_done = true
editor = "code -w"

[keys]
quit = "x"
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Since == nil || *c.Since != 6*time.Hour || c.All == nil || !*c.All || c.Signs == nil || *c.Signs ||
		c.Splits != nil || c.HideDone == nil || !*c.HideDone || c.Editor != "code -w" || len(c.Keys) != 1 {
		t.Fatalf("got %+v", c)
	}
}

func TestParseByteOrderMark(t *testing.T) {
	for _, in := range []string{"\ufeff# shoulder\nall = true\n", "\ufeffall = true\r\n"} {
		c, err := Parse([]byte(in))
		if err != nil || c.All == nil || !*c.All {
			t.Errorf("%q: got %+v %v", in, c, err)
		}
	}
}

func TestParseErrors(t *testing.T) {
	cases := map[string]string{
		"hunk_next = \"n\"":              "line 1: unknown setting \"hunk_next\". The settings are since",
		"all = yes":                      "line 1: all: write true or false",
		"since = \"soon\"":               "line 1: since: write a duration",
		"since = 30":                     "line 1: since: put the value in quotes",
		"editor =":                       "line 1: editor: the value is missing",
		"signs =":                        "line 1: signs: write true or false",
		"[colors]":                       "line 1: unknown table [colors]",
		"[keys]\nhunk_next = n":          "line 2: hunk_next: put the value in quotes",
		"[keys]\nhunk_next = \"n":        "line 2: hunk_next: the string has no closing quote",
		"[keys]\na = [\"n\" \"m\"]":      "line 2: a: put a comma",
		"[keys]\na = [\"n\"":             "line 2: a: the array has no closing ]",
		"[keys]\na = \"n\" b":            "line 2: a: there is text after the value",
		"[keys]\na = \"n\"\na = \"m\"":   "line 3: a is already set on line 2",
		"[keys]\nnext key = \"n\"":       "line 2: write a setting",
		"[keys]\na =":                    "line 2: a: the value is missing",
		"[[keys]]":                       "line 1: write a table header",
		"[keys]\na = \"\\q\"":            "line 2: a: the string has an escape",
		"[keys]\na = [\"n\", 'm', \"x\"": "line 2: a: the array has no closing ]",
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
	t.Setenv("HEAD_AND_SHOULDER_CONFIG", "")
	t.Setenv("SHOULDER_CONFIG", "")
	t.Setenv("XDG_CONFIG_HOME", dir)
	c, err := Load()
	if err != nil || len(c.Keys) != 0 || c.Path != filepath.Join(dir, "head_and_shoulder", "config.toml") {
		t.Fatalf("missing default file: %+v %v", c, err)
	}

	p := filepath.Join(dir, "mine.toml")
	t.Setenv("HEAD_AND_SHOULDER_CONFIG", p)
	if _, err := Load(); err == nil {
		t.Fatal("a missing HEAD_AND_SHOULDER_CONFIG file gives no error")
	}
	if err := os.WriteFile(p, []byte("[keys]\nquit = 'x'\nbad\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil || !strings.HasPrefix(err.Error(), p+": line 3:") {
		t.Fatalf("got %v", err)
	}
}

func TestSplitCommand(t *testing.T) {
	cases := map[string][]string{
		"nvim":                     {"nvim"},
		"  code   --wait ":         {"code", "--wait"},
		`"/a b/code" -w`:           {"/a b/code", "-w"},
		`'/a b/code' -w`:           {"/a b/code", "-w"},
		`/a\ b/vim -p`:             {"/a b/vim", "-p"},
		`emacsclient -a ""`:        {"emacsclient", "-a", ""},
		`vim "-c" "set \"x\""`:     {"vim", "-c", `set "x"`},
		`"C:\Program Files\x.exe"`: {`C:\Program Files\x.exe`},
		"":                         nil,
	}
	for in, want := range cases {
		if got := SplitCommand(in); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestParseAgentProfiles(t *testing.T) {
	c, err := Parse([]byte(`
[agents.alpha]
command = "alpha-cli"
args = ["--interactive", "--fast"]
log_parser = "none"
paste = "bracketed"
submit = "\r"
interrupt = "\u001b"
approve_yes = "y"
approve_no = "n"
resume_command = "alpha-cli resume {text}"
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
	if a.Submit == nil || *a.Submit != "\r" {
		t.Fatalf("alpha submit: %q", *a.Submit)
	}
	if a.Interrupt == nil || *a.Interrupt != "\x1b" {
		t.Fatalf("alpha interrupt: %q", *a.Interrupt)
	}
	if a.Verified == nil || !*a.Verified || a.VerifiedVersion == nil || *a.VerifiedVersion != "1.2.3" {
		t.Fatalf("alpha verified: %+v", a)
	}
	b := c.Agents["beta"]
	if b.Command == nil || *b.Command != "beta-cli" || b.Interrupt == nil || *b.Interrupt != "\x03" {
		t.Fatalf("beta: %+v", b)
	}
	if b.ApproveYes != nil || b.LogParser != nil {
		t.Fatalf("unset beta fields should be nil: %+v", b)
	}
}

func TestParseAgentProfileErrors(t *testing.T) {
	cases := map[string]string{
		"[agents.bad name]\ncommand = \"x\"": "line 1: invalid agent profile name",
		"[agents.a]\nunknown = \"x\"":        "line 2: unknown agent profile setting",
		"[agents.a]\nargs = \"--flag\"":      "line 2: args: write an array of strings",
		"[agents.a]\nverified = \"yes\"":     "line 2: verified: write true or false",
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
