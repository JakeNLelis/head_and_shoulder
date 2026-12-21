// Package share implements isolated terminal and multi-browser sharing over
// Unix sockets (with SSH reverse forwarding), localhost, LAN, Tailscale, or
// Tailcat so any AI agent can operate strictly inside the shared target.
package share

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/config"
)

// TargetKind identifies what resource is shared with the connected agent.
type TargetKind string

const (
	TargetTerminal TargetKind = "terminal"
	TargetChrome   TargetKind = "chrome"
	TargetFirefox  TargetKind = "firefox"
	TargetEdge     TargetKind = "edge"
	TargetBrave    TargetKind = "brave"
	TargetChromium TargetKind = "chromium"
	TargetSafari   TargetKind = "safari"
)

// ViaKind identifies the transport exposed to the agent.
type ViaKind string

const (
	ViaUnix      ViaKind = "unix"
	ViaLocalhost ViaKind = "localhost"
	ViaAll       ViaKind = "all"
	ViaTailscale ViaKind = "tailscale"
	ViaTailcat   ViaKind = "tailcat"
)

// Event records one API request made by a connected agent against the shared
// session, shown live in the TUI audit feed.
type Event struct {
	Time    time.Time
	Method  string
	Path    string
	Status  int
	Detail  string
	Blocked bool
}

// Instruction is one voice or text command sent by the user from hs to a
// connected remote (or local) agent over GET /next.
type Instruction struct {
	ID     int64     `json:"id"`
	Source string    `json:"source"` // "voice", "text", or "stop"
	Text   string    `json:"text"`
	Stop   bool      `json:"stop,omitempty"`
	Time   time.Time `json:"time"`
}

// TabInfo describes one open tab in a shared browser.
type TabInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
}

// TerminalTarget is a shared interactive terminal session.
type TerminalTarget interface {
	Label() string
	Screen(lines int, raw bool) string
	Send(text string) error
	Interrupt() error
	Resize(width, height int) error
	Running() bool
	Close() error
}

// BrowserTarget is a shared isolated browser session.
type BrowserTarget interface {
	Label() string
	Tabs(ctx context.Context) ([]TabInfo, error)
	Snapshot(ctx context.Context, tabID string) (string, error)
	PageText(ctx context.Context, tabID string) (string, error)
	Screenshot(ctx context.Context, tabID string) ([]byte, error)
	OpenTab(ctx context.Context, url string) (TabInfo, error)
	Navigate(ctx context.Context, tabID, url string) error
	Click(ctx context.Context, tabID, selector string) error
	Type(ctx context.Context, tabID, selector, text string) error
	Press(ctx context.Context, tabID, key string) error
	Scroll(ctx context.Context, tabID, direction string, amount int, selector string) error
	Select(ctx context.Context, tabID, selector, value string) error
	Eval(ctx context.Context, tabID, script string) (string, error)
	CloseTab(ctx context.Context, tabID string) error
	Close() error
}

// TargetOption describes a selectable share target in the TUI picker.
type TargetOption struct {
	Key       string                 // "1".."9"
	Kind      TargetKind             // canonical kind or custom browser name
	Label     string                 // display name, e.g. "terminal", "Chrome", "Firefox"
	Protocol  string                 // "pty", "cdp", "bidi", "applescript"
	Command   string                 // resolved executable path if found
	Args      []string               // optional extra launch args
	Available bool                   // true when executable/OS support is present
	Running   RunningBrowserStatus   // live process / remote-debugging status
	Profiles  []BrowserProfileOption // discovered real browser profiles
}

// DefaultShell returns the user's default interactive shell command and args.
func DefaultShell() (string, []string) {
	if runtime.GOOS == "windows" {
		if p, err := exec.LookPath("pwsh.exe"); err == nil {
			return p, []string{"-NoLogo"}
		}
		if p, err := exec.LookPath("powershell.exe"); err == nil {
			return p, []string{"-NoLogo"}
		}
		if comspec := os.Getenv("COMSPEC"); comspec != "" {
			return comspec, nil
		}
		return "cmd.exe", nil
	}
	if sh := os.Getenv("SHELL"); sh != "" {
		return sh, nil
	}
	if p, err := exec.LookPath("bash"); err == nil {
		return p, nil
	}
	return "/bin/sh", nil
}

// AvailableTargets returns the ordered list of shareable targets (terminal,
// Chrome, Firefox, Edge, Brave, Chromium, Safari on macOS, plus any custom
// [share.browsers.<name>] entries from config.toml).
func AvailableTargets(custom map[string]config.BrowserProfile) []TargetOption {
	shCmd, _ := DefaultShell()
	opts := []TargetOption{
		{
			Kind:      TargetTerminal,
			Label:     "terminal",
			Protocol:  "pty",
			Command:   shCmd,
			Available: true,
		},
	}

	builtins := []struct {
		kind     TargetKind
		label    string
		protocol string
		macOnly  bool
	}{
		{TargetChrome, "Chrome", "cdp", false},
		{TargetFirefox, "Firefox", "bidi", false},
		{TargetEdge, "Edge", "cdp", false},
		{TargetBrave, "Brave", "cdp", false},
		{TargetChromium, "Chromium", "cdp", false},
		{TargetSafari, "Safari", "applescript", true},
	}

	procs := snapshotRunningProcesses()

	for _, b := range builtins {
		if b.macOnly && runtime.GOOS != "darwin" {
			continue
		}
		cmd := FindBrowserExecutable(b.kind)
		avail := cmd != ""
		if b.kind == TargetSafari && runtime.GOOS == "darwin" {
			avail = true
			cmd = "Safari"
		}
		running := DetectRunningBrowser(b.kind, procs)
		if running.Debuggable || running.Running {
			avail = true
		}
		opts = append(opts, TargetOption{
			Kind:      b.kind,
			Label:     b.label,
			Protocol:  b.protocol,
			Command:   cmd,
			Available: avail,
			Running:   running,
			Profiles:  DiscoverBrowserProfiles(b.kind),
		})
	}

	if len(custom) > 0 {
		names := make([]string, 0, len(custom))
		for k := range custom {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, name := range names {
			bp := custom[name]
			proto := "cdp"
			if bp.Protocol != nil && *bp.Protocol != "" {
				proto = strings.ToLower(strings.TrimSpace(*bp.Protocol))
			}
			cmdStr := name
			if bp.Command != nil && *bp.Command != "" {
				cmdStr = *bp.Command
			}
			resolved := cmdStr
			avail := false
			if p, err := exec.LookPath(cmdStr); err == nil {
				resolved = p
				avail = true
			} else if st, err := os.Stat(cmdStr); err == nil && !st.IsDir() {
				avail = true
			}
			var args []string
			if bp.Args != nil {
				args = append([]string(nil), (*bp.Args)...)
			}
			opts = append(opts, TargetOption{
				Kind:      TargetKind(strings.ToLower(name)),
				Label:     name,
				Protocol:  proto,
				Command:   resolved,
				Args:      args,
				Available: avail,
			})
		}
	}

	for i := range opts {
		if i < 9 {
			opts[i].Key = string(rune('1' + i))
		}
	}
	return opts
}

// FindBrowserExecutable locates an installed browser binary across Linux,
// macOS, and Windows.
func FindBrowserExecutable(kind TargetKind) string {
	var candidates []string
	switch kind {
	case TargetChrome:
		switch runtime.GOOS {
		case "windows":
			candidates = []string{
				os.ExpandEnv(`${ProgramFiles}\Google\Chrome\Application\chrome.exe`),
				os.ExpandEnv(`${ProgramFiles(x86)}\Google\Chrome\Application\chrome.exe`),
				os.ExpandEnv(`${LocalAppData}\Google\Chrome\Application\chrome.exe`),
				"chrome.exe", "chrome",
			}
		case "darwin":
			candidates = []string{
				"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
				"google-chrome",
			}
		default:
			candidates = []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"}
		}
	case TargetFirefox:
		switch runtime.GOOS {
		case "windows":
			candidates = []string{
				os.ExpandEnv(`${ProgramFiles}\Mozilla Firefox\firefox.exe`),
				os.ExpandEnv(`${ProgramFiles(x86)}\Mozilla Firefox\firefox.exe`),
				os.ExpandEnv(`${LocalAppData}\Mozilla Firefox\firefox.exe`),
				"firefox.exe", "firefox",
			}
		case "darwin":
			candidates = []string{
				"/Applications/Firefox.app/Contents/MacOS/firefox",
				"firefox",
			}
		default:
			candidates = []string{"firefox", "firefox-esr"}
		}
	case TargetEdge:
		switch runtime.GOOS {
		case "windows":
			candidates = []string{
				os.ExpandEnv(`${ProgramFiles(x86)}\Microsoft\Edge\Application\msedge.exe`),
				os.ExpandEnv(`${ProgramFiles}\Microsoft\Edge\Application\msedge.exe`),
				"msedge.exe", "msedge",
			}
		case "darwin":
			candidates = []string{
				"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
				"microsoft-edge",
			}
		default:
			candidates = []string{"microsoft-edge", "microsoft-edge-stable"}
		}
	case TargetBrave:
		switch runtime.GOOS {
		case "windows":
			candidates = []string{
				os.ExpandEnv(`${ProgramFiles}\BraveSoftware\Brave-Browser\Application\brave.exe`),
				os.ExpandEnv(`${ProgramFiles(x86)}\BraveSoftware\Brave-Browser\Application\brave.exe`),
				os.ExpandEnv(`${LocalAppData}\BraveSoftware\Brave-Browser\Application\brave.exe`),
				"brave.exe", "brave",
			}
		case "darwin":
			candidates = []string{
				"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
				"brave-browser",
			}
		default:
			candidates = []string{"brave-browser", "brave"}
		}
	case TargetChromium:
		switch runtime.GOOS {
		case "windows":
			candidates = []string{"chromium.exe", "chromium"}
		case "darwin":
			candidates = []string{
				"/Applications/Chromium.app/Contents/MacOS/Chromium",
				"chromium",
			}
		default:
			candidates = []string{"chromium", "chromium-browser"}
		}
	}

	for _, c := range candidates {
		if c == "" {
			continue
		}
		if strings.ContainsAny(c, `/\`) {
			if st, err := os.Stat(c); err == nil && !st.IsDir() {
				return c
			}
			continue
		}
		if p, err := exec.LookPath(c); err == nil {
			return p
		}
	}
	return ""
}
