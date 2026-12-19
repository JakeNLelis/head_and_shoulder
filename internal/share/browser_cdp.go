package share

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// CDPBrowser drives any Chromium-based browser (Chrome, Edge, Brave, Chromium,
// or custom CDP browsers) over the Chrome DevTools Protocol.
//
// It supports both:
//  1. Browser-level WebSocket attachment (DevToolsActivePort / Chrome 136+
//     chrome://inspect/#remote-debugging, or ws://... URLs), using CDP Target
//     domains with flattened sessions — never kills the user's running browser.
//  2. Classic HTTP + per-tab WebSocket (http://127.0.0.1:<port>, standalone
//     sandbox launches, or --remote-debugging-port=9222).
//
// TabScope ("current", "new", "all") enforces strict tab-level isolation:
// in "current" or "new" mode, the agent can only view and act on shared tabs,
// and CloseTab refuses to close tabs that the user already had open.
type CDPBrowser struct {
	label       string
	baseURL     string // http://127.0.0.1:<port> (classic HTTP mode)
	browserWS   string // ws://127.0.0.1:<port>/devtools/browser/... (browser-WS mode)
	cmd         *exec.Cmd
	attached    bool // true when attached to user's already-running browser
	scope       TabScope
	client      *http.Client

	wsMu   sync.Mutex
	wsConn *websocket.Conn

	mu          sync.Mutex
	closed      bool
	allowedTabs map[string]bool // non-nil when scope != TabScopeAll
	agentOpened map[string]bool // tabs opened by the agent (safe to close)
	seq         atomic.Int64
}

// CDPOptions configures StartCDPBrowser.
type CDPOptions struct {
	Kind       TargetKind
	Label      string
	Executable string
	ExtraArgs  []string
	CDPURL     string               // explicit http:// or ws:// CDP endpoint
	Running    RunningBrowserStatus // auto-detected live browser status
	Profile    *BrowserProfileOption
	Standalone bool     // true = persistent standalone profile under UserCacheDir
	TabScope   TabScope // "current" (default), "new", or "all"
}

// StartCDPBrowser attaches to a running Chromium-family browser (via
// DevToolsActivePort or port 9222) or launches a standalone persistent profile.
func StartCDPBrowser(ctx context.Context, opts CDPOptions) (*CDPBrowser, error) {
	label := opts.Label
	if label == "" {
		label = "Chrome"
	}
	scope := opts.TabScope
	if scope == "" {
		scope = TabScopeCurrent
	}
	hc := &http.Client{Timeout: 10 * time.Second}

	// 1. Explicit --cdp-url override (supports both ws:// and http://).
	if raw := strings.TrimSpace(opts.CDPURL); raw != "" {
		b, err := connectExistingCDP(ctx, label, raw, "", scope, hc)
		if err != nil {
			return nil, err
		}
		return b, nil
	}

	// 2. Non-standalone mode: prefer attaching to the user's running browser!
	if !opts.Standalone {
		// Re-probe right before connecting in case the user just enabled
		// chrome://inspect/#remote-debugging without pressing [R].
		run := opts.Running
		if !run.Debuggable && opts.Kind != "" {
			run = DetectRunningBrowser(opts.Kind, snapshotRunningProcesses())
		}
		if run.Debuggable {
			b, err := connectExistingCDP(ctx, label, run.DebugHTTPURL, run.DebugWSURL, scope, hc)
			if err != nil {
				return nil, fmt.Errorf("attach to running %s (click Allow if %s showed a permission prompt): %w", label, label, err)
			}
			return b, nil
		}
		inspectURL := InspectURLFor(opts.Kind)
		if run.Running {
			return nil, fmt.Errorf("%s is running, but remote debugging is OFF. Open %s in %s and turn on remote debugging (once), then press Enter — or press [o] for standalone mode", label, inspectURL, label)
		}
		// Browser is not running yet: if we have an existing profile, try launching
		// it; if Chrome 136+ refuses --remote-debugging-port on the default dir,
		// surface clear guidance to enable chrome://inspect/#remote-debugging or [o].
		if opts.Executable == "" {
			return nil, fmt.Errorf("%s executable not found on this device", label)
		}
		if opts.Profile != nil && opts.Profile.UserDataDir != "" {
			b, err := launchCDPProcess(ctx, label, opts.Executable, opts.Profile.UserDataDir, opts.Profile.ProfileDir, opts.ExtraArgs, scope, hc)
			if err != nil {
				return nil, fmt.Errorf("%s did not expose remote debugging on the default profile directory (Chrome 136+ blocks --remote-debugging-port on default profiles). Open %s, enable %s, and press Enter — or press [o] for standalone mode (%v)", label, label, inspectURL, err)
			}
			return b, nil
		}
		return nil, fmt.Errorf("%s is not running. Start %s (with %s enabled) and press Enter, or press [o] for standalone mode", label, label, inspectURL)
	}

	// 3. Standalone mode: persistent dedicated profile under UserCacheDir
	// (no remote-debugging toggle or Allow dialog required; keeps logins across shares).
	if opts.Executable == "" {
		return nil, fmt.Errorf("%s executable not found on this device", label)
	}
	profileDir, err := isolatedBrowserDir(strings.ToLower(label))
	if err != nil {
		return nil, err
	}
	return launchCDPProcess(ctx, label, opts.Executable, profileDir, "", opts.ExtraArgs, scope, hc)
}

func connectExistingCDP(ctx context.Context, label, httpURL, wsURL string, scope TabScope, hc *http.Client) (*CDPBrowser, error) {
	b := &CDPBrowser{
		label:       label,
		attached:    true,
		scope:       scope,
		client:      hc,
		agentOpened: map[string]bool{},
	}

	// If caller passed a ws:// URL directly in httpURL, treat it as browserWS.
	if strings.HasPrefix(strings.ToLower(httpURL), "ws://") || strings.HasPrefix(strings.ToLower(httpURL), "wss://") {
		wsURL = httpURL
		httpURL = ""
	}
	b.baseURL = strings.TrimRight(httpURL, "/")
	b.browserWS = strings.TrimSpace(wsURL)

	// Prefer HTTP /json/list if baseURL works (faster & works on classic mock servers);
	// otherwise use browser-level WebSocket (required for Chrome 136+/144+
	// chrome://inspect/#remote-debugging where HTTP /json/list is disabled).
	if b.baseURL != "" {
		if _, err := b.listTargetsHTTP(ctx); err != nil {
			// Fall back to /json/version -> browserWS if available.
			if b.browserWS == "" {
				if vws, verr := b.fetchBrowserWS(ctx); verr == nil && vws != "" {
					b.browserWS = vws
				}
			}
			b.baseURL = ""
		}
	}
	if b.baseURL == "" && b.browserWS == "" {
		return nil, fmt.Errorf("connect to %s CDP: no reachable HTTP or WebSocket endpoint", label)
	}
	if b.baseURL == "" {
		if err := b.ensureBrowserWS(ctx); err != nil {
			return nil, fmt.Errorf("dial %s browser WebSocket %s: %w", label, b.browserWS, err)
		}
	}
	if err := b.initTabScope(ctx); err != nil {
		_ = b.Close()
		return nil, err
	}
	return b, nil
}

func launchCDPProcess(ctx context.Context, label, executable, userDataDir, profileDir string, extraArgs []string, scope TabScope, hc *http.Client) (*CDPBrowser, error) {
	port, err := pickFreePort()
	if err != nil {
		return nil, fmt.Errorf("pick debug port: %w", err)
	}
	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--user-data-dir=" + userDataDir,
		"--no-first-run",
		"--no-default-browser-check",
	}
	if profileDir != "" {
		args = append(args, "--profile-directory="+profileDir)
	}
	args = append(args, extraArgs...)
	args = append(args, "about:blank")

	cmd := exec.Command(executable, args...)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("launch %s: %w", label, err)
	}

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	b := &CDPBrowser{
		label:       label,
		baseURL:     baseURL,
		cmd:         cmd,
		scope:       scope,
		client:      hc,
		agentOpened: map[string]bool{},
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := b.listTargetsHTTP(ctx); err == nil {
			if err := b.initTabScope(ctx); err != nil {
				_ = b.Close()
				return nil, err
			}
			return b, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = b.Close()
	return nil, fmt.Errorf("timed out waiting for %s remote debugging on %s", label, baseURL)
}

func (b *CDPBrowser) initTabScope(ctx context.Context) error {
	switch b.scope {
	case TabScopeAll:
		b.allowedTabs = nil
		return nil
	case TabScopeNew:
		b.allowedTabs = map[string]bool{}
		tab, err := b.openTabRaw(ctx, "about:blank")
		if err != nil {
			return fmt.Errorf("open fresh agent tab: %w", err)
		}
		b.mu.Lock()
		b.allowedTabs[tab.ID] = true
		b.agentOpened[tab.ID] = true
		b.mu.Unlock()
		return nil
	default: // TabScopeCurrent
		pages, err := b.listAllPages(ctx)
		if err != nil {
			return err
		}
		b.mu.Lock()
		b.allowedTabs = map[string]bool{}
		if len(pages) > 0 {
			b.allowedTabs[pages[0].ID] = true
		}
		b.mu.Unlock()
		return nil
	}
}

func (b *CDPBrowser) Label() string { return b.label }

type cdpTarget struct {
	ID                   string `json:"id"`
	TargetID             string `json:"targetId"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func (b *CDPBrowser) fetchBrowserWS(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.baseURL+"/json/version", nil)
	if err != nil {
		return "", err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var info struct {
		WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", err
	}
	return info.WebSocketDebuggerURL, nil
}

func (b *CDPBrowser) ensureBrowserWS(ctx context.Context) error {
	b.wsMu.Lock()
	defer b.wsMu.Unlock()
	if b.wsConn != nil {
		return nil
	}
	// Give Chrome up to 30s so the user has time to click "Allow" on Chrome's
	// native remote-debugging permission dialog.
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(cctx, b.browserWS, nil)
	if err != nil {
		return err
	}
	conn.SetReadLimit(16 << 20)
	b.wsConn = conn
	return nil
}

// browserCall sends a CDP command over the persistent browser-level WebSocket,
// optionally scoped to a flattened sessionId.
func (b *CDPBrowser) browserCall(ctx context.Context, sessionID, method string, params map[string]any) (json.RawMessage, error) {
	if err := b.ensureBrowserWS(ctx); err != nil {
		return nil, err
	}
	b.wsMu.Lock()
	defer b.wsMu.Unlock()
	if b.wsConn == nil {
		return nil, fmt.Errorf("%s browser WebSocket is closed", b.label)
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	id := b.seq.Add(1)
	req := map[string]any{
		"id":     id,
		"method": method,
	}
	if params != nil {
		req["params"] = params
	}
	if sessionID != "" {
		req["sessionId"] = sessionID
	}
	payload, _ := json.Marshal(req)
	if err := b.wsConn.Write(cctx, websocket.MessageText, payload); err != nil {
		_ = b.wsConn.Close(websocket.StatusNormalClosure, "")
		b.wsConn = nil
		return nil, err
	}
	for {
		_, data, err := b.wsConn.Read(cctx)
		if err != nil {
			_ = b.wsConn.Close(websocket.StatusNormalClosure, "")
			b.wsConn = nil
			return nil, err
		}
		var msg struct {
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID != id {
			continue
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("CDP %s: %s", method, msg.Error.Message)
		}
		return msg.Result, nil
	}
}

func (b *CDPBrowser) listTargetsHTTP(ctx context.Context) ([]cdpTarget, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.baseURL+"/json/list", nil)
	if err != nil {
		return nil, err
	}
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("CDP /json/list returned HTTP %d", resp.StatusCode)
	}
	var raw []cdpTarget
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}
	var pages []cdpTarget
	for _, t := range raw {
		if t.Type == "page" {
			if t.ID == "" {
				t.ID = t.TargetID
			}
			pages = append(pages, t)
		}
	}
	return pages, nil
}

func (b *CDPBrowser) listAllPages(ctx context.Context) ([]cdpTarget, error) {
	if b.baseURL != "" {
		return b.listTargetsHTTP(ctx)
	}
	raw, err := b.browserCall(ctx, "", "Target.getTargets", nil)
	if err != nil {
		return nil, err
	}
	var res struct {
		TargetInfos []cdpTarget `json:"targetInfos"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	var pages []cdpTarget
	for _, t := range res.TargetInfos {
		if t.Type == "page" {
			if t.ID == "" {
				t.ID = t.TargetID
			}
			pages = append(pages, t)
		}
	}
	return pages, nil
}

func (b *CDPBrowser) listAllowedPages(ctx context.Context) ([]cdpTarget, error) {
	pages, err := b.listAllPages(ctx)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	allowed := b.allowedTabs
	b.mu.Unlock()
	if allowed == nil {
		return pages, nil
	}
	var filtered []cdpTarget
	for _, p := range pages {
		if allowed[p.ID] {
			filtered = append(filtered, p)
		}
	}
	return filtered, nil
}

func (b *CDPBrowser) resolveTarget(ctx context.Context, tabID string) (cdpTarget, error) {
	pages, err := b.listAllowedPages(ctx)
	if err != nil {
		return cdpTarget{}, err
	}
	if len(pages) == 0 {
		return cdpTarget{}, fmt.Errorf("no shared tabs in %s", b.label)
	}
	if tabID == "" {
		return pages[0], nil
	}
	for _, p := range pages {
		if p.ID == tabID {
			return p, nil
		}
	}
	return cdpTarget{}, fmt.Errorf("tab %q is not shared in this session", tabID)
}

func (b *CDPBrowser) targetCall(ctx context.Context, t cdpTarget, method string, params map[string]any) (json.RawMessage, error) {
	if b.baseURL != "" && t.WebSocketDebuggerURL != "" {
		return b.cdpCallPerTab(ctx, t.WebSocketDebuggerURL, method, params)
	}
	// Browser-level WebSocket mode: attach flattened session -> call -> detach.
	attRaw, err := b.browserCall(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": t.ID,
		"flatten":  true,
	})
	if err != nil {
		return nil, err
	}
	var att struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(attRaw, &att); err != nil || att.SessionID == "" {
		return nil, fmt.Errorf("attachToTarget returned empty sessionId")
	}
	defer func() {
		_, _ = b.browserCall(context.Background(), "", "Target.detachFromTarget", map[string]any{
			"sessionId": att.SessionID,
		})
	}()
	return b.browserCall(ctx, att.SessionID, method, params)
}

func (b *CDPBrowser) cdpCallPerTab(ctx context.Context, wsURL, method string, params map[string]any) (json.RawMessage, error) {
	if wsURL == "" {
		return nil, fmt.Errorf("tab has no WebSocket debugger URL")
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	conn, _, err := websocket.Dial(cctx, wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("dial CDP websocket: %w", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	conn.SetReadLimit(16 << 20)

	id := b.seq.Add(1)
	payload, _ := json.Marshal(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	})
	if err := conn.Write(cctx, websocket.MessageText, payload); err != nil {
		return nil, err
	}
	for {
		_, data, err := conn.Read(cctx)
		if err != nil {
			return nil, err
		}
		var msg struct {
			ID     int64           `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID != id {
			continue
		}
		if msg.Error != nil {
			return nil, fmt.Errorf("CDP %s: %s", method, msg.Error.Message)
		}
		return msg.Result, nil
	}
}

func (b *CDPBrowser) Tabs(ctx context.Context) ([]TabInfo, error) {
	pages, err := b.listAllowedPages(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TabInfo, 0, len(pages))
	for _, p := range pages {
		out = append(out, TabInfo{ID: p.ID, Title: p.Title, URL: p.URL})
	}
	return out, nil
}

func (b *CDPBrowser) PageText(ctx context.Context, tabID string) (string, error) {
	return b.Eval(ctx, tabID, pageExtractJS)
}

func (b *CDPBrowser) Screenshot(ctx context.Context, tabID string) ([]byte, error) {
	t, err := b.resolveTarget(ctx, tabID)
	if err != nil {
		return nil, err
	}
	raw, err := b.targetCall(ctx, t, "Page.captureScreenshot", map[string]any{"format": "png"})
	if err != nil {
		return nil, err
	}
	var res struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(res.Data)
}

func (b *CDPBrowser) openTabRaw(ctx context.Context, targetURL string) (TabInfo, error) {
	if targetURL == "" {
		targetURL = "about:blank"
	}
	if b.baseURL != "" {
		ep := b.baseURL + "/json/new?" + url.QueryEscape(targetURL)
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, ep, nil)
		if err != nil {
			return TabInfo{}, err
		}
		resp, err := b.client.Do(req)
		if err != nil {
			return TabInfo{}, err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			req2, _ := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
			resp2, err2 := b.client.Do(req2)
			if err2 != nil {
				return TabInfo{}, err2
			}
			defer resp2.Body.Close()
			resp = resp2
		}
		var t cdpTarget
		if err := json.NewDecoder(resp.Body).Decode(&t); err != nil {
			return TabInfo{}, err
		}
		if t.ID == "" {
			t.ID = t.TargetID
		}
		return TabInfo{ID: t.ID, Title: t.Title, URL: t.URL}, nil
	}
	raw, err := b.browserCall(ctx, "", "Target.createTarget", map[string]any{"url": targetURL})
	if err != nil {
		return TabInfo{}, err
	}
	var res struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return TabInfo{}, err
	}
	return TabInfo{ID: res.TargetID, URL: targetURL}, nil
}

func (b *CDPBrowser) OpenTab(ctx context.Context, targetURL string) (TabInfo, error) {
	tab, err := b.openTabRaw(ctx, targetURL)
	if err != nil {
		return TabInfo{}, err
	}
	b.mu.Lock()
	if b.allowedTabs != nil {
		b.allowedTabs[tab.ID] = true
	}
	b.agentOpened[tab.ID] = true
	b.mu.Unlock()
	return tab, nil
}

func (b *CDPBrowser) Navigate(ctx context.Context, tabID, targetURL string) error {
	t, err := b.resolveTarget(ctx, tabID)
	if err != nil {
		return err
	}
	_, err = b.targetCall(ctx, t, "Page.navigate", map[string]any{"url": targetURL})
	return err
}

func (b *CDPBrowser) Click(ctx context.Context, tabID, selector string) error {
	selJSON, _ := json.Marshal(selector)
	script := fmt.Sprintf(clickJS, string(selJSON))
	res, err := b.Eval(ctx, tabID, script)
	if err != nil {
		return err
	}
	if strings.HasPrefix(res, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(res, "ERR:"))
	}
	return nil
}

func (b *CDPBrowser) Type(ctx context.Context, tabID, selector, text string) error {
	selJSON, _ := json.Marshal(selector)
	txtJSON, _ := json.Marshal(text)
	script := fmt.Sprintf(typeJS, string(selJSON), string(txtJSON))
	res, err := b.Eval(ctx, tabID, script)
	if err != nil {
		return err
	}
	if strings.HasPrefix(res, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(res, "ERR:"))
	}
	return nil
}

func (b *CDPBrowser) Eval(ctx context.Context, tabID, script string) (string, error) {
	t, err := b.resolveTarget(ctx, tabID)
	if err != nil {
		return "", err
	}
	raw, err := b.targetCall(ctx, t, "Runtime.evaluate", map[string]any{
		"expression":    script,
		"returnByValue": true,
		"awaitPromise":  true,
	})
	if err != nil {
		return "", err
	}
	var res struct {
		Result struct {
			Type        string `json:"type"`
			Value       any    `json:"value"`
			Description string `json:"description"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text string `json:"text"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	if res.ExceptionDetails != nil {
		return "", fmt.Errorf("js exception: %s", res.ExceptionDetails.Text)
	}
	if res.Result.Value == nil {
		return res.Result.Description, nil
	}
	if s, ok := res.Result.Value.(string); ok {
		return s, nil
	}
	jb, _ := json.Marshal(res.Result.Value)
	return string(jb), nil
}

func (b *CDPBrowser) CloseTab(ctx context.Context, tabID string) error {
	b.mu.Lock()
	attached := b.attached
	openedByAgent := b.agentOpened[tabID]
	b.mu.Unlock()
	if attached && !openedByAgent {
		return fmt.Errorf("cannot close tab %q: only tabs opened by the agent may be closed", tabID)
	}
	if b.baseURL != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.baseURL+"/json/close/"+url.PathEscape(tabID), nil)
		if err != nil {
			return err
		}
		resp, err := b.client.Do(req)
		if err != nil {
			return err
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	} else {
		if _, err := b.browserCall(ctx, "", "Target.closeTarget", map[string]any{"targetId": tabID}); err != nil {
			return err
		}
	}
	b.mu.Lock()
	delete(b.allowedTabs, tabID)
	delete(b.agentOpened, tabID)
	b.mu.Unlock()
	return nil
}

func (b *CDPBrowser) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	cmd := b.cmd
	b.mu.Unlock()

	b.wsMu.Lock()
	if b.wsConn != nil {
		_ = b.wsConn.Close(websocket.StatusNormalClosure, "")
		b.wsConn = nil
	}
	b.wsMu.Unlock()

	// Only stop a browser process we spawned ourselves; never kill an attached browser!
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	return nil
}

func pickFreePort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port, nil
}

func isolatedBrowserDir(name string) (string, error) {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "head_and_shoulder", "browsers", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create browser profile dir: %w", err)
	}
	return dir, nil
}

// Shared DOM helper snippets used by CDP, Firefox BiDi, and Safari drivers.
const pageExtractJS = `(() => {
  const title = document.title || '';
  const url = location.href || '';
  const text = (document.body && document.body.innerText ? document.body.innerText : '').slice(0, 16000);
  const items = [];
  document.querySelectorAll('a,button,input,textarea,select,[role=button]').forEach((el, idx) => {
    if (items.length >= 60) return;
    const tag = el.tagName.toLowerCase();
    const id = el.id ? '#' + el.id : '';
    const name = el.getAttribute('name') ? '[name="' + el.getAttribute('name') + '"]' : '';
    const sel = id || (name ? tag + name : tag);
    const label = (el.innerText || el.value || el.getAttribute('aria-label') || el.getAttribute('placeholder') || '').trim().slice(0, 60);
    items.push((idx + 1) + '. ' + sel + (label ? ' — ' + label : ''));
  });
  return 'Title: ' + title + '\nURL: ' + url + '\n\n--- Interactive Elements ---\n' + items.join('\n') + '\n\n--- Page Text ---\n' + text;
})()`

const clickJS = `((sel) => {
  const el = document.querySelector(sel);
  if (!el) return 'ERR:element not found: ' + sel;
  el.scrollIntoView({block: 'center'});
  el.click();
  return 'OK';
})(%s)`

const typeJS = `((sel, txt) => {
  const el = sel ? document.querySelector(sel) : document.activeElement;
  if (!el) return 'ERR:element not found: ' + sel;
  el.focus();
  if ('value' in el) {
    el.value = txt;
    el.dispatchEvent(new Event('input', {bubbles: true}));
    el.dispatchEvent(new Event('change', {bubbles: true}));
  } else if (el.isContentEditable) {
    el.textContent = txt;
    el.dispatchEvent(new Event('input', {bubbles: true}));
  }
  return 'OK';
})(%s, %s)`
