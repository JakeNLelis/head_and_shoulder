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
// or custom CDP browsers) over the Chrome DevTools Protocol. By default it
// launches an isolated profile under UserCacheDir so the agent never has
// access to the user's personal browser profile unless explicitly attached via
// CDPURL.
type CDPBrowser struct {
	label   string
	baseURL string
	cmd     *exec.Cmd
	client  *http.Client

	mu     sync.Mutex
	closed bool
	seq    atomic.Int64
}

// CDPOptions configures StartCDPBrowser.
type CDPOptions struct {
	Label      string
	Executable string
	ExtraArgs  []string
	CDPURL     string // if non-empty, attach to an already-running CDP endpoint
}

// StartCDPBrowser launches an isolated Chromium-family browser (or attaches to
// an existing CDP endpoint when opts.CDPURL is set).
func StartCDPBrowser(ctx context.Context, opts CDPOptions) (*CDPBrowser, error) {
	label := opts.Label
	if label == "" {
		label = "Chrome"
	}
	hc := &http.Client{Timeout: 10 * time.Second}

	if opts.CDPURL != "" {
		base := strings.TrimRight(opts.CDPURL, "/")
		b := &CDPBrowser{label: label, baseURL: base, client: hc}
		if _, err := b.Tabs(ctx); err != nil {
			return nil, fmt.Errorf("connect to %s CDP at %s: %w", label, base, err)
		}
		return b, nil
	}

	if opts.Executable == "" {
		return nil, fmt.Errorf("%s executable not found on this device", label)
	}
	port, err := pickFreePort()
	if err != nil {
		return nil, fmt.Errorf("pick debug port: %w", err)
	}
	profileDir, err := isolatedBrowserDir(strings.ToLower(label))
	if err != nil {
		return nil, err
	}

	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
	}
	args = append(args, opts.ExtraArgs...)
	args = append(args, "about:blank")

	cmd := exec.Command(opts.Executable, args...)
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("launch %s: %w", label, err)
	}

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	b := &CDPBrowser{label: label, baseURL: baseURL, cmd: cmd, client: hc}

	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := b.listTargets(ctx); err == nil {
			return b, nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	_ = b.Close()
	return nil, fmt.Errorf("timed out waiting for %s remote debugging on %s", label, baseURL)
}

func (b *CDPBrowser) Label() string { return b.label }

type cdpTarget struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func (b *CDPBrowser) listTargets(ctx context.Context) ([]cdpTarget, error) {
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
			pages = append(pages, t)
		}
	}
	return pages, nil
}

func (b *CDPBrowser) resolveTarget(ctx context.Context, tabID string) (cdpTarget, error) {
	pages, err := b.listTargets(ctx)
	if err != nil {
		return cdpTarget{}, err
	}
	if len(pages) == 0 {
		return cdpTarget{}, fmt.Errorf("no open tabs in %s", b.label)
	}
	if tabID == "" {
		return pages[0], nil
	}
	for _, p := range pages {
		if p.ID == tabID {
			return p, nil
		}
	}
	return cdpTarget{}, fmt.Errorf("tab %q not found", tabID)
}

func (b *CDPBrowser) cdpCall(ctx context.Context, wsURL, method string, params map[string]any) (json.RawMessage, error) {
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
	pages, err := b.listTargets(ctx)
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
	raw, err := b.cdpCall(ctx, t.WebSocketDebuggerURL, "Page.captureScreenshot", map[string]any{"format": "png"})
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

func (b *CDPBrowser) OpenTab(ctx context.Context, targetURL string) (TabInfo, error) {
	if targetURL == "" {
		targetURL = "about:blank"
	}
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
		// Older Chromium accepts GET /json/new?...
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
	return TabInfo{ID: t.ID, Title: t.Title, URL: t.URL}, nil
}

func (b *CDPBrowser) Navigate(ctx context.Context, tabID, targetURL string) error {
	t, err := b.resolveTarget(ctx, tabID)
	if err != nil {
		return err
	}
	_, err = b.cdpCall(ctx, t.WebSocketDebuggerURL, "Page.navigate", map[string]any{"url": targetURL})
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
	raw, err := b.cdpCall(ctx, t.WebSocketDebuggerURL, "Runtime.evaluate", map[string]any{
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
	return nil
}

func (b *CDPBrowser) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil
	}
	b.closed = true
	if b.cmd != nil && b.cmd.Process != nil {
		_ = b.cmd.Process.Kill()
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
