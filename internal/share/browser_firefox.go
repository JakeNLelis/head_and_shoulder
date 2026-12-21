package share

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// FirefoxBrowser drives Firefox (or custom WebDriver BiDi browsers) via
// Firefox's built-in W3C WebDriver BiDi WebSocket endpoint
// (`firefox --remote-debugging-port=<port> -profile <isolated-dir>`).
type FirefoxBrowser struct {
	label string
	wsURL string
	cmd   *exec.Cmd

	mu     sync.Mutex
	conn   *websocket.Conn
	closed bool
	seq    atomic.Int64
}

// FirefoxOptions configures StartFirefoxBrowser.
type FirefoxOptions struct {
	Label      string
	Executable string
	ExtraArgs  []string
	ProfileDir string // optional existing Firefox profile dir; empty or Standalone uses isolated dir
	Standalone bool
}

// StartFirefoxBrowser launches Firefox with WebDriver BiDi remote debugging
// enabled on a local ephemeral port, using either the chosen existing profile
// or an isolated persistent profile under UserCacheDir.
func StartFirefoxBrowser(ctx context.Context, opts FirefoxOptions) (*FirefoxBrowser, error) {
	label := opts.Label
	if label == "" {
		label = "Firefox"
	}
	if opts.Executable == "" {
		return nil, fmt.Errorf("%s executable not found on this device", label)
	}
	port, err := pickFreePort()
	if err != nil {
		return nil, err
	}
	profileDir := opts.ProfileDir
	if opts.Standalone || profileDir == "" {
		profileDir, err = isolatedBrowserDir(strings.ToLower(label))
		if err != nil {
			return nil, err
		}
	}

	args := []string{
		"--remote-debugging-port", fmt.Sprintf("%d", port),
		"--no-remote",
		"-profile", profileDir,
	}
	args = append(args, opts.ExtraArgs...)
	args = append(args, "about:blank")

	cmd := exec.Command(opts.Executable, args...)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("launch %s: %w", label, err)
	}

	wsURL := fmt.Sprintf("ws://127.0.0.1:%d/session", port)
	fb := &FirefoxBrowser{label: label, wsURL: wsURL, cmd: cmd}

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		conn, _, err := websocket.Dial(ctx, wsURL, nil)
		if err == nil {
			conn.SetReadLimit(16 << 20)
			fb.conn = conn
			if _, err := fb.bidiCall(ctx, "session.new", map[string]any{"capabilities": map[string]any{}}); err == nil {
				return fb, nil
			}
			_ = conn.Close(websocket.StatusNormalClosure, "")
			fb.conn = nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	_ = fb.Close()
	return nil, fmt.Errorf("timed out waiting for %s WebDriver BiDi on %s", label, wsURL)
}

func (f *FirefoxBrowser) Label() string { return f.label }

func (f *FirefoxBrowser) bidiCall(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed || f.conn == nil {
		return nil, fmt.Errorf("%s session is closed", f.label)
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	id := f.seq.Add(1)
	payload, _ := json.Marshal(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	})
	if err := f.conn.Write(cctx, websocket.MessageText, payload); err != nil {
		return nil, err
	}
	for {
		_, data, err := f.conn.Read(cctx)
		if err != nil {
			return nil, err
		}
		var resp struct {
			ID      int64           `json:"id"`
			Type    string          `json:"type"`
			Result  json.RawMessage `json:"result"`
			Error   string          `json:"error"`
			Message string          `json:"message"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			continue
		}
		if resp.ID != id {
			continue
		}
		if resp.Type == "error" || resp.Error != "" {
			return nil, fmt.Errorf("BiDi %s: %s (%s)", method, resp.Error, resp.Message)
		}
		return resp.Result, nil
	}
}

func (f *FirefoxBrowser) Tabs(ctx context.Context) ([]TabInfo, error) {
	raw, err := f.bidiCall(ctx, "browsingContext.getTree", map[string]any{"maxDepth": 0})
	if err != nil {
		return nil, err
	}
	var res struct {
		Contexts []struct {
			Context string `json:"context"`
			URL     string `json:"url"`
		} `json:"contexts"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	out := make([]TabInfo, 0, len(res.Contexts))
	for _, c := range res.Contexts {
		out = append(out, TabInfo{ID: c.Context, URL: c.URL})
	}
	return out, nil
}

func (f *FirefoxBrowser) resolveTab(ctx context.Context, tabID string) (string, error) {
	if tabID != "" {
		return tabID, nil
	}
	tabs, err := f.Tabs(ctx)
	if err != nil {
		return "", err
	}
	if len(tabs) == 0 {
		return "", fmt.Errorf("no open tabs in %s", f.label)
	}
	return tabs[0].ID, nil
}

func (f *FirefoxBrowser) Snapshot(ctx context.Context, tabID string) (string, error) {
	return f.Eval(ctx, tabID, snapshotJS)
}

func (f *FirefoxBrowser) PageText(ctx context.Context, tabID string) (string, error) {
	return f.Eval(ctx, tabID, pageExtractJS)
}

func (f *FirefoxBrowser) Screenshot(ctx context.Context, tabID string) ([]byte, error) {
	id, err := f.resolveTab(ctx, tabID)
	if err != nil {
		return nil, err
	}
	raw, err := f.bidiCall(ctx, "browsingContext.captureScreenshot", map[string]any{"context": id})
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

func (f *FirefoxBrowser) OpenTab(ctx context.Context, targetURL string) (TabInfo, error) {
	raw, err := f.bidiCall(ctx, "browsingContext.create", map[string]any{"type": "tab"})
	if err != nil {
		return TabInfo{}, err
	}
	var res struct {
		Context string `json:"context"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return TabInfo{}, err
	}
	if targetURL != "" && targetURL != "about:blank" {
		_ = f.Navigate(ctx, res.Context, targetURL)
	}
	return TabInfo{ID: res.Context, URL: targetURL}, nil
}

func (f *FirefoxBrowser) Navigate(ctx context.Context, tabID, targetURL string) error {
	id, err := f.resolveTab(ctx, tabID)
	if err != nil {
		return err
	}
	_, err = f.bidiCall(ctx, "browsingContext.navigate", map[string]any{
		"context": id,
		"url":     targetURL,
		"wait":    "complete",
	})
	return err
}

func (f *FirefoxBrowser) Click(ctx context.Context, tabID, selector string) error {
	selJSON, _ := json.Marshal(selector)
	res, err := f.Eval(ctx, tabID, fmt.Sprintf(clickJS, string(selJSON)))
	if err != nil {
		return err
	}
	if strings.HasPrefix(res, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(res, "ERR:"))
	}
	return nil
}

func (f *FirefoxBrowser) Type(ctx context.Context, tabID, selector, text string) error {
	selJSON, _ := json.Marshal(selector)
	txtJSON, _ := json.Marshal(text)
	res, err := f.Eval(ctx, tabID, fmt.Sprintf(typeJS, string(selJSON), string(txtJSON)))
	if err != nil {
		return err
	}
	if strings.HasPrefix(res, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(res, "ERR:"))
	}
	return nil
}

func (f *FirefoxBrowser) Press(ctx context.Context, tabID, key string) error {
	keyJSON, _ := json.Marshal(key)
	res, err := f.Eval(ctx, tabID, fmt.Sprintf(pressJS, string(keyJSON)))
	if err != nil {
		return err
	}
	if strings.HasPrefix(res, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(res, "ERR:"))
	}
	return nil
}

func (f *FirefoxBrowser) Scroll(ctx context.Context, tabID, direction string, amount int, selector string) error {
	dirJSON, _ := json.Marshal(direction)
	selJSON, _ := json.Marshal(selector)
	res, err := f.Eval(ctx, tabID, fmt.Sprintf(scrollJS, string(dirJSON), amount, string(selJSON)))
	if err != nil {
		return err
	}
	if strings.HasPrefix(res, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(res, "ERR:"))
	}
	return nil
}

func (f *FirefoxBrowser) Select(ctx context.Context, tabID, selector, value string) error {
	selJSON, _ := json.Marshal(selector)
	valJSON, _ := json.Marshal(value)
	res, err := f.Eval(ctx, tabID, fmt.Sprintf(selectJS, string(selJSON), string(valJSON)))
	if err != nil {
		return err
	}
	if strings.HasPrefix(res, "ERR:") {
		return fmt.Errorf("%s", strings.TrimPrefix(res, "ERR:"))
	}
	return nil
}

func (f *FirefoxBrowser) Eval(ctx context.Context, tabID, script string) (string, error) {
	id, err := f.resolveTab(ctx, tabID)
	if err != nil {
		return "", err
	}
	raw, err := f.bidiCall(ctx, "script.evaluate", map[string]any{
		"expression":   script,
		"target":       map[string]any{"context": id},
		"awaitPromise": true,
	})
	if err != nil {
		return "", err
	}
	var res struct {
		Type   string `json:"type"`
		Result struct {
			Type  string `json:"type"`
			Value any    `json:"value"`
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
	if s, ok := res.Result.Value.(string); ok {
		return s, nil
	}
	jb, _ := json.Marshal(res.Result.Value)
	return string(jb), nil
}

func (f *FirefoxBrowser) CloseTab(ctx context.Context, tabID string) error {
	id, err := f.resolveTab(ctx, tabID)
	if err != nil {
		return err
	}
	_, err = f.bidiCall(ctx, "browsingContext.close", map[string]any{"context": id})
	return err
}

func (f *FirefoxBrowser) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return nil
	}
	f.closed = true
	if f.conn != nil {
		_ = f.conn.Close(websocket.StatusNormalClosure, "")
		f.conn = nil
	}
	if f.cmd != nil && f.cmd.Process != nil {
		_ = f.cmd.Process.Kill()
	}
	return nil
}
