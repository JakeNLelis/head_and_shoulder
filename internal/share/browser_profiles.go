package share

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// BrowserProfileOption represents one discovered real profile in a browser.
type BrowserProfileOption struct {
	Label       string // display label, e.g. "Personal (Default)"
	UserDataDir string // Chromium User Data dir
	ProfileDir  string // Chromium --profile-directory (e.g. "Default", "Profile 1") or full Firefox profile dir
	LastUsed    bool   // true if this matches Chromium Local State profile.last_used
}

// TabScope controls which tabs of a shared browser the agent may see and act on.
type TabScope string

const (
	TabScopeCurrent TabScope = "current" // only the active tab + tabs opened by the agent
	TabScopeNew     TabScope = "new"     // a brand-new tab just for the agent
	TabScopeAll     TabScope = "all"     // all tabs in the shared browser
)

// InspectURLFor returns the browser's built-in remote debugging settings URL.
func InspectURLFor(kind TargetKind) string {
	switch kind {
	case TargetEdge:
		return "edge://inspect/#remote-debugging"
	case TargetBrave:
		return "brave://inspect/#remote-debugging"
	default:
		return "chrome://inspect/#remote-debugging"
	}
}

// RunningBrowserStatus describes whether a browser is currently running and
// whether a live remote-debugging endpoint (DevToolsActivePort or port 9222)
// is already reachable.
type RunningBrowserStatus struct {
	Running      bool   // browser process detected running on this machine
	Debuggable   bool   // live CDP / DevToolsActivePort endpoint is reachable right now
	DebugWSURL   string // ws://127.0.0.1:<port>/devtools/browser/<id> (works with Chrome 136+ chrome://inspect/#remote-debugging)
	DebugHTTPURL string // http://127.0.0.1:<port> (classic --remote-debugging-port)
}

// DefaultBrowserUserDataDir returns the OS-standard User Data directory for
// Chromium-family browsers, or the profiles.ini directory for Firefox.
// Honors HS_CHROME_DIR (for Chrome) when set.
func DefaultBrowserUserDataDir(kind TargetKind) string {
	if kind == TargetChrome {
		if dir := strings.TrimSpace(os.Getenv("HS_CHROME_DIR")); dir != "" {
			return dir
		}
	}
	home, _ := os.UserHomeDir()
	switch kind {
	case TargetChrome:
		switch runtime.GOOS {
		case "windows":
			if local := os.Getenv("LocalAppData"); local != "" {
				return filepath.Join(local, "Google", "Chrome", "User Data")
			}
		case "darwin":
			if home != "" {
				return filepath.Join(home, "Library", "Application Support", "Google", "Chrome")
			}
		default:
			if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
				return filepath.Join(cfg, "google-chrome")
			}
		}
	case TargetEdge:
		switch runtime.GOOS {
		case "windows":
			if local := os.Getenv("LocalAppData"); local != "" {
				return filepath.Join(local, "Microsoft", "Edge", "User Data")
			}
		case "darwin":
			if home != "" {
				return filepath.Join(home, "Library", "Application Support", "Microsoft Edge")
			}
		default:
			if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
				return filepath.Join(cfg, "microsoft-edge")
			}
		}
	case TargetBrave:
		switch runtime.GOOS {
		case "windows":
			if local := os.Getenv("LocalAppData"); local != "" {
				return filepath.Join(local, "BraveSoftware", "Brave-Browser", "User Data")
			}
		case "darwin":
			if home != "" {
				return filepath.Join(home, "Library", "Application Support", "BraveSoftware", "Brave-Browser")
			}
		default:
			if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
				return filepath.Join(cfg, "BraveSoftware", "Brave-Browser")
			}
		}
	case TargetChromium:
		switch runtime.GOOS {
		case "windows":
			if local := os.Getenv("LocalAppData"); local != "" {
				return filepath.Join(local, "Chromium", "User Data")
			}
		case "darwin":
			if home != "" {
				return filepath.Join(home, "Library", "Application Support", "Chromium")
			}
		default:
			if cfg, err := os.UserConfigDir(); err == nil && cfg != "" {
				return filepath.Join(cfg, "chromium")
			}
		}
	case TargetFirefox:
		switch runtime.GOOS {
		case "windows":
			if appdata := os.Getenv("AppData"); appdata != "" {
				return filepath.Join(appdata, "Mozilla", "Firefox")
			}
		case "darwin":
			if home != "" {
				return filepath.Join(home, "Library", "Application Support", "Firefox")
			}
		default:
			if home != "" {
				return filepath.Join(home, ".mozilla", "firefox")
			}
		}
	}
	return ""
}

// ReadDevToolsActivePort parses a Chromium DevToolsActivePort file (port on
// line 1, WebSocket path on line 2) and returns the port and ws:// URL.
func ReadDevToolsActivePort(userDataDir string) (port string, wsURL string, ok bool) {
	if userDataDir == "" {
		return "", "", false
	}
	raw, err := os.ReadFile(filepath.Join(userDataDir, "DevToolsActivePort"))
	if err != nil {
		return "", "", false
	}
	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(lines) < 2 {
		return "", "", false
	}
	port = strings.TrimSpace(lines[0])
	wsPath := strings.TrimSpace(lines[1])
	if port == "" || !strings.HasPrefix(wsPath, "/") {
		return "", "", false
	}
	return port, fmt.Sprintf("ws://127.0.0.1:%s%s", port, wsPath), true
}

func probeTCPPort(port string) bool {
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, 200*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// probeCDPVersion queries http://127.0.0.1:<port>/json/version to see if a
// classic CDP server is listening and returns its Browser banner + ws URL.
func probeCDPVersion(port string) (browserBanner, wsURL string, ok bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+port+"/json/version", nil)
	if err != nil {
		return "", "", false
	}
	resp, err := (&http.Client{Timeout: 250 * time.Millisecond}).Do(req)
	if err != nil {
		return "", "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", false
	}
	var info struct {
		Browser              string `json:"Browser"`
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", "", false
	}
	return info.Browser, info.WebSocketDebuggerURL, info.Browser != "" || info.WebSocketDebuggerURL != ""
}

func cdpBannerMatchesKind(banner string, kind TargetKind) bool {
	low := strings.ToLower(banner)
	switch kind {
	case TargetEdge:
		return strings.Contains(low, "edg/") || strings.Contains(low, "edge")
	case TargetBrave:
		return strings.Contains(low, "brave")
	case TargetChrome:
		return strings.Contains(low, "chrome/") && !strings.Contains(low, "edg/") && !strings.Contains(low, "brave")
	case TargetChromium:
		return strings.Contains(low, "chromium") || strings.Contains(low, "chrome/")
	default:
		return true
	}
}

// snapshotRunningProcesses returns a lowercased set of running process names
// on the local machine in a single fast call.
func snapshotRunningProcesses() map[string]bool {
	out := map[string]bool{}
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("tasklist", "/FO", "CSV", "/NH")
	} else {
		cmd = exec.Command("ps", "-eo", "comm")
	}
	raw, err := cmd.Output()
	if err != nil {
		return out
	}
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if runtime.GOOS == "windows" {
			// CSV: "chrome.exe","1234","Console",...
			if comma := strings.IndexByte(line, ','); comma > 0 {
				name := strings.Trim(line[:comma], `"`)
				out[strings.ToLower(name)] = true
			}
		} else {
			out[strings.ToLower(filepath.Base(line))] = true
		}
	}
	return out
}

func isKindInProcessList(kind TargetKind, procs map[string]bool) bool {
	var names []string
	switch kind {
	case TargetChrome:
		names = []string{"chrome.exe", "google chrome", "chrome", "google-chrome"}
	case TargetEdge:
		names = []string{"msedge.exe", "microsoft edge", "msedge", "microsoft-edge"}
	case TargetBrave:
		names = []string{"brave.exe", "brave browser", "brave", "brave-browser"}
	case TargetChromium:
		names = []string{"chromium.exe", "chromium", "chromium-browser"}
	case TargetFirefox:
		names = []string{"firefox.exe", "firefox", "firefox-esr"}
	case TargetSafari:
		names = []string{"safari"}
	}
	for _, n := range names {
		if procs[n] {
			return true
		}
	}
	return false
}

// DetectRunningBrowser checks if the given browser is currently running and
// whether a live CDP endpoint is already active via DevToolsActivePort (e.g.
// Chrome 136+ chrome://inspect/#remote-debugging) or port 9222.
func DetectRunningBrowser(kind TargetKind, procs map[string]bool) RunningBrowserStatus {
	var st RunningBrowserStatus
	if procs != nil {
		st.Running = isKindInProcessList(kind, procs)
	}
	if kind == TargetTerminal || kind == TargetSafari || kind == TargetFirefox {
		return st
	}
	userDataDir := DefaultBrowserUserDataDir(kind)
	if port, wsURL, ok := ReadDevToolsActivePort(userDataDir); ok && probeTCPPort(port) {
		st.Running = true
		st.Debuggable = true
		st.DebugWSURL = wsURL
		// Also check if HTTP /json/version is served on that port.
		if _, _, httpOK := probeCDPVersion(port); httpOK {
			st.DebugHTTPURL = "http://127.0.0.1:" + port
		}
		return st
	}
	// Fallback: check standard CDP port 9222.
	if banner, wsURL, ok := probeCDPVersion("9222"); ok && cdpBannerMatchesKind(banner, kind) {
		st.Running = true
		st.Debuggable = true
		st.DebugHTTPURL = "http://127.0.0.1:9222"
		st.DebugWSURL = wsURL
		return st
	}
	return st
}

// DiscoverBrowserProfiles discovers the user's real browser profiles (metadata
// only: profile names & directory paths from Local State or profiles.ini),
// placing the last-used profile first.
func DiscoverBrowserProfiles(kind TargetKind) []BrowserProfileOption {
	if kind == TargetTerminal || kind == TargetSafari {
		return nil
	}
	userDataDir := DefaultBrowserUserDataDir(kind)
	if kind == TargetFirefox {
		return parseFirefoxProfiles(userDataDir)
	}
	if userDataDir != "" {
		return parseChromiumProfiles(userDataDir)
	}
	return nil
}

// parseChromiumProfiles reads profile display names and last_used from
// Chromium's `Local State` JSON (never reads cookies, passwords, or history).
func parseChromiumProfiles(userDataDir string) []BrowserProfileOption {
	raw, err := os.ReadFile(filepath.Join(userDataDir, "Local State"))
	if err != nil {
		if st, err := os.Stat(filepath.Join(userDataDir, "Default")); err == nil && st.IsDir() {
			return []BrowserProfileOption{{
				Label:       "Default",
				UserDataDir: userDataDir,
				ProfileDir:  "Default",
				LastUsed:    true,
			}}
		}
		return nil
	}
	var ls struct {
		Profile struct {
			LastUsed  string `json:"last_used"`
			InfoCache map[string]struct {
				Name string `json:"name"`
			} `json:"info_cache"`
		} `json:"profile"`
	}
	if err := json.Unmarshal(raw, &ls); err != nil || len(ls.Profile.InfoCache) == 0 {
		return nil
	}
	lastUsed := strings.TrimSpace(ls.Profile.LastUsed)
	keys := make([]string, 0, len(ls.Profile.InfoCache))
	for k := range ls.Profile.InfoCache {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i] == lastUsed {
			return true
		}
		if keys[j] == lastUsed {
			return false
		}
		if keys[i] == "Default" {
			return true
		}
		if keys[j] == "Default" {
			return false
		}
		return keys[i] < keys[j]
	})
	out := make([]BrowserProfileOption, 0, len(keys))
	for _, dirName := range keys {
		disp := strings.TrimSpace(ls.Profile.InfoCache[dirName].Name)
		label := dirName
		if disp != "" && !strings.EqualFold(disp, dirName) {
			label = fmt.Sprintf("%s (%s)", disp, dirName)
		}
		out = append(out, BrowserProfileOption{
			Label:       label,
			UserDataDir: userDataDir,
			ProfileDir:  dirName,
			LastUsed:    dirName == lastUsed,
		})
	}
	return out
}

// parseFirefoxProfiles reads profile names and paths from Firefox's profiles.ini.
func parseFirefoxProfiles(firefoxDir string) []BrowserProfileOption {
	if firefoxDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(firefoxDir, "profiles.ini"))
	if err != nil {
		return nil
	}
	var out []BrowserProfileOption
	var curName, curPath string
	isRel := true
	isDef := false
	inProfile := false
	flush := func() {
		if !inProfile || curPath == "" {
			return
		}
		full := curPath
		if isRel {
			full = filepath.Join(firefoxDir, filepath.FromSlash(curPath))
		}
		label := curName
		if label == "" {
			label = filepath.Base(full)
		}
		out = append(out, BrowserProfileOption{
			Label:      label,
			ProfileDir: full,
			LastUsed:   isDef,
		})
	}

	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			flush()
			sec := line[1 : len(line)-1]
			inProfile = strings.HasPrefix(strings.ToLower(sec), "profile")
			curName, curPath, isRel, isDef = "", "", true, false
			continue
		}
		if !inProfile {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "name":
			curName = strings.TrimSpace(v)
		case "path":
			curPath = strings.TrimSpace(v)
		case "isrelative":
			isRel = strings.TrimSpace(v) != "0"
		case "default":
			isDef = strings.TrimSpace(v) == "1"
		}
	}
	flush()
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].LastUsed && !out[j].LastUsed
	})
	return out
}
