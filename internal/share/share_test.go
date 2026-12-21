package share

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/JakeNLelis/head_and_shoulder/internal/config"
)

type fakeTerm struct {
	screen      string
	sent        []string
	interrupted int
	closed      bool
}

func (f *fakeTerm) Label() string                  { return "terminal (sh)" }
func (f *fakeTerm) Screen(int, bool) string        { return f.screen }
func (f *fakeTerm) Send(text string) error         { f.sent = append(f.sent, text); return nil }
func (f *fakeTerm) Interrupt() error               { f.interrupted++; return nil }
func (f *fakeTerm) Resize(int, int) error          { return nil }
func (f *fakeTerm) Running() bool                  { return !f.closed }
func (f *fakeTerm) Close() error                   { f.closed = true; return nil }

func TestUnixSocketShareAndSSHForwardHint(t *testing.T) {
	info, err := Listen(ViaUnix, "test-unix-01", 0)
	if err != nil {
		t.Fatalf("Listen(ViaUnix): %v", err)
	}
	if runtime.GOOS != "windows" && !strings.Contains(info.SSHForward, "ssh -N -R") {
		t.Fatalf("expected ssh -N -R hint on Unix, got %q", info.SSHForward)
	}
	if runtime.GOOS == "windows" && info.SSHForward != "" {
		t.Fatalf("Windows unix socket should not emit broken drive-letter ssh -N -R, got %q", info.SSHForward)
	}

	ft := &fakeTerm{screen: "hello from shared terminal\n"}
	srv, err := NewServer(info, ft, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	client := &http.Client{
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", info.SocketPath)
			},
		},
	}

	// GET / returns agent API guide.
	resp, err := client.Get("http://hs/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "/screen") {
		t.Fatalf("GET / = %d %q", resp.StatusCode, string(body))
	}

	// GET /screen returns sanitized screen text.
	resp, err = client.Get("http://hs/screen")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "hello from shared terminal\n" {
		t.Fatalf("screen = %q", string(body))
	}

	// POST /send writes to shared terminal.
	resp, err = client.Post("http://hs/send", "application/json", strings.NewReader(`{"text":"echo hi\r"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || len(ft.sent) != 1 || ft.sent[0] != "echo hi\r" {
		t.Fatalf("POST /send status=%d sent=%#v", resp.StatusCode, ft.sent)
	}

	// Live toggle to read-only immediately blocks mutating endpoints with 403.
	srv.SetReadOnly(true)
	resp, err = client.Post("http://hs/send", "application/json", strings.NewReader(`{"text":"rm -rf /\r"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("read-only POST /send status = %d, want 403", resp.StatusCode)
	}
	if len(ft.sent) != 1 {
		t.Fatalf("read-only mode allowed write: sent=%#v", ft.sent)
	}
}

func TestLocalhostBearerAuthAndAuditEvents(t *testing.T) {
	info, err := Listen(ViaLocalhost, "test-local-01", 0)
	if err != nil {
		t.Fatal(err)
	}
	if info.Token == "" {
		t.Fatal("expected bearer token on localhost transport")
	}

	var events []Event
	ft := &fakeTerm{screen: "ok"}
	srv, err := NewServer(info, ft, nil, false, func(e Event) {
		events = append(events, e)
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// Without token -> 401.
	resp, err := http.Get(info.DisplayURL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", resp.StatusCode)
	}

	// With valid Bearer token -> 200.
	req, _ := http.NewRequest(http.MethodGet, info.DisplayURL+"/status", nil)
	req.Header.Set("Authorization", "Bearer "+info.Token)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated status = %d, want 200", resp.StatusCode)
	}
	if len(events) < 2 || !events[0].Blocked || events[1].Blocked {
		t.Fatalf("unexpected audit events: %+v", events)
	}
}

func TestCDPBrowserAgainstMockServer(t *testing.T) {
	fakePNG := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/list":
			wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/devtools/page/T1"
			_ = json.NewEncoder(w).Encode([]cdpTarget{
				{ID: "T1", Type: "page", Title: "Demo Page", URL: "https://example.com", WebSocketDebuggerURL: wsURL},
			})
		case "/devtools/page/T1":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "")
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(raw, &req)
			var result any
			switch req.Method {
			case "Runtime.evaluate":
				result = map[string]any{"result": map[string]any{"type": "string", "value": "OK"}}
			case "Page.captureScreenshot":
				result = map[string]any{"data": base64.StdEncoding.EncodeToString(fakePNG)}
			case "Page.navigate":
				result = map[string]any{"frameId": "F1"}
			}
			out, _ := json.Marshal(map[string]any{"id": req.ID, "result": result})
			_ = conn.Write(r.Context(), websocket.MessageText, out)
		}
	}))
	defer ts.Close()

	b, err := StartCDPBrowser(context.Background(), CDPOptions{Label: "Chrome", CDPURL: ts.URL})
	if err != nil {
		t.Fatalf("StartCDPBrowser: %v", err)
	}
	defer b.Close()

	tabs, err := b.Tabs(context.Background())
	if err != nil || len(tabs) != 1 || tabs[0].Title != "Demo Page" {
		t.Fatalf("Tabs = %+v, err=%v", tabs, err)
	}
	if err := b.Click(context.Background(), "T1", "#submit"); err != nil {
		t.Fatalf("Click: %v", err)
	}
	if err := b.Type(context.Background(), "T1", "#email", "user@example.com"); err != nil {
		t.Fatalf("Type: %v", err)
	}
	png, err := b.Screenshot(context.Background(), "T1")
	if err != nil || !bytes.Equal(png, fakePNG) {
		t.Fatalf("Screenshot = %x, err=%v", png, err)
	}
}

func TestAvailableTargetsIncludesTerminalBrowsersAndCustom(t *testing.T) {
	cmd := "vivaldi"
	proto := "cdp"
	opts := AvailableTargets(map[string]config.BrowserProfile{
		"vivaldi": {Name: "vivaldi", Command: &cmd, Protocol: &proto},
	})
	if len(opts) < 6 {
		t.Fatalf("expected terminal + browsers + custom, got %d (%+v)", len(opts), opts)
	}
	if opts[0].Kind != TargetTerminal {
		t.Fatalf("opts[0] = %+v, want terminal", opts[0])
	}
	foundFirefox, foundCustom := false, false
	for _, o := range opts {
		if o.Kind == TargetFirefox {
			foundFirefox = true
		}
		if o.Label == "vivaldi" {
			foundCustom = true
		}
	}
	if !foundFirefox || !foundCustom {
		t.Fatalf("expected Firefox and custom browser, got %+v", opts)
	}
}

func TestParseTailcatAddr(t *testing.T) {
	cases := []struct {
		line string
		want string
	}{
		{"# 🐈 Server listening with new address: tcomFwWCCcjS5nKNqAod034nWoJZW0LZqDhhC8U_dKdnDRYQ8uNGFpGQEu", "tcomFwWCCcjS5nKNqAod034nWoJZW0LZqDhhC8U_dKdnDRYQ8uNGFpGQEu"},
		{"# 🐈 Server listening with saved key \"default\": tcABCDEF1234567890_-XYZ", "tcABCDEF1234567890_-XYZ"},
		{"# Selected bootstrap relay region 302, San Francisco", ""},
		{"short: tc1234", ""},
	}
	for _, tc := range cases {
		if got := parseTailcatAddr(tc.line); got != tc.want {
			t.Errorf("parseTailcatAddr(%q) = %q, want %q", tc.line, got, tc.want)
		}
	}
}

func TestTailcatTransportAndCleanup(t *testing.T) {
	orig := tailcatStart
	defer func() { tailcatStart = orig }()

	cleaned := false
	gotPort := ""
	fakeAddr := "tcomFwWCCcjS5nKNqAod034nWoJZW0LZqDhhC8U_dKdnDRYQ8uNGFpGQEu"
	tailcatStart = func(port string) (string, func() error, error) {
		gotPort = port
		return fakeAddr, func() error {
			cleaned = true
			return nil
		}, nil
	}

	info, err := Listen(ViaTailcat, "test-tc-01", 0)
	if err != nil {
		t.Fatalf("Listen(ViaTailcat): %v", err)
	}
	if gotPort == "" {
		t.Fatal("expected ephemeral local port passed to tailcat")
	}
	if info.TailcatAddr != fakeAddr {
		t.Fatalf("TailcatAddr = %q, want %q", info.TailcatAddr, fakeAddr)
	}
	if info.Token == "" {
		t.Fatal("expected bearer token for ViaTailcat")
	}
	if !strings.Contains(info.CurlCmd, "tailcat socks "+fakeAddr) {
		t.Fatalf("CurlCmd = %q, want tailcat socks", info.CurlCmd)
	}
	if !strings.Contains(info.SSHForward, "tailcat forward "+fakeAddr) {
		t.Fatalf("SSHForward = %q, want tailcat forward", info.SSHForward)
	}

	srv, err := NewServer(info, &fakeTerm{screen: "tailcat ok"}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	prompt := srv.AgentPrompt()
	if !strings.Contains(prompt, "Tailcat") || !strings.Contains(prompt, "tailcat forward") {
		t.Fatalf("AgentPrompt missing tailcat guidance: %q", prompt)
	}

	// Verify local backing listener enforces Bearer auth and serves API guide with tailcat socks prefix.
	req, _ := http.NewRequest(http.MethodGet, "http://"+info.Addr+"/", nil)
	req.Header.Set("Authorization", "Bearer "+info.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "tailcat socks "+fakeAddr) {
		t.Fatalf("GET / = %d %q", resp.StatusCode, string(body))
	}

	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !cleaned {
		t.Fatal("expected tailcat cleanup callback on Close")
	}
}

func TestReadDevToolsActivePortAndProfiles(t *testing.T) {
	dir := t.TempDir()
	// DevToolsActivePort (Chrome 136+/144+ format)
	if err := os.WriteFile(filepath.Join(dir, "DevToolsActivePort"), []byte("9222\r\n/devtools/browser/abc-123\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	port, wsURL, ok := ReadDevToolsActivePort(dir)
	if !ok || port != "9222" || wsURL != "ws://127.0.0.1:9222/devtools/browser/abc-123" {
		t.Fatalf("ReadDevToolsActivePort = (%q, %q, %v)", port, wsURL, ok)
	}

	// Chromium Local State with last_used = Profile 1
	localState := `{"profile":{"last_used":"Profile 1","info_cache":{"Default":{"name":"Personal"},"Profile 1":{"name":"Work"}}}}`
	if err := os.WriteFile(filepath.Join(dir, "Local State"), []byte(localState), 0o600); err != nil {
		t.Fatal(err)
	}
	profs := parseChromiumProfiles(dir)
	if len(profs) != 2 || profs[0].ProfileDir != "Profile 1" || !profs[0].LastUsed || profs[1].ProfileDir != "Default" {
		t.Fatalf("parseChromiumProfiles = %+v", profs)
	}

	// Firefox profiles.ini
	ffDir := t.TempDir()
	ini := "[Profile0]\nName=default-release\nIsRelative=1\nPath=Profiles/abcd.default-release\nDefault=1\n\n[Profile1]\nName=work\nIsRelative=1\nPath=Profiles/efgh.work\n"
	if err := os.WriteFile(filepath.Join(ffDir, "profiles.ini"), []byte(ini), 0o600); err != nil {
		t.Fatal(err)
	}
	ffProfs := parseFirefoxProfiles(ffDir)
	if len(ffProfs) != 2 || ffProfs[0].Label != "default-release" || !ffProfs[0].LastUsed {
		t.Fatalf("parseFirefoxProfiles = %+v", ffProfs)
	}
}

func TestBrowserWebSocketCDPAndTabScopeIsolation(t *testing.T) {
	// Simulates Chrome 136+/144+ chrome://inspect/#remote-debugging where ONLY
	// the browser-level WebSocket exists (no HTTP /json/list).
	targets := []map[string]any{
		{"targetId": "USER_ACTIVE", "type": "page", "title": "Staging App", "url": "https://staging.example.com"},
		{"targetId": "USER_PRIVATE", "type": "page", "title": "Private Bank", "url": "https://bank.example.com"},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/devtools/browser/test-guid" {
			http.NotFound(w, r)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		for {
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID        int64          `json:"id"`
				SessionID string         `json:"sessionId"`
				Method    string         `json:"method"`
				Params    map[string]any `json:"params"`
			}
			_ = json.Unmarshal(raw, &req)
			var result any
			switch req.Method {
			case "Target.getTargets":
				result = map[string]any{"targetInfos": targets}
			case "Target.createTarget":
				u, _ := req.Params["url"].(string)
				targets = append(targets, map[string]any{"targetId": "AGENT_TAB_1", "type": "page", "title": "Agent Tab", "url": u})
				result = map[string]any{"targetId": "AGENT_TAB_1"}
			case "Target.closeTarget":
				result = map[string]any{"success": true}
			case "Target.attachToTarget":
				result = map[string]any{"sessionId": "SESS-1"}
			case "Target.detachFromTarget":
				result = map[string]any{}
			case "Runtime.evaluate":
				result = map[string]any{"result": map[string]any{"type": "string", "value": "OK-FROM-WS"}}
			}
			out, _ := json.Marshal(map[string]any{"id": req.ID, "result": result})
			_ = conn.Write(r.Context(), websocket.MessageText, out)
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/browser/test-guid"
	b, err := StartCDPBrowser(context.Background(), CDPOptions{
		Label:    "Chrome",
		CDPURL:   wsURL,
		TabScope: TabScopeCurrent,
	})
	if err != nil {
		t.Fatalf("StartCDPBrowser(browserWS): %v", err)
	}
	defer b.Close()

	// TabScopeCurrent hides USER_PRIVATE and exposes only USER_ACTIVE.
	tabs, err := b.Tabs(context.Background())
	if err != nil || len(tabs) != 1 || tabs[0].ID != "USER_ACTIVE" {
		t.Fatalf("Tabs = %+v, err=%v", tabs, err)
	}
	// Attempting to inspect private tab is rejected.
	if _, err := b.Eval(context.Background(), "USER_PRIVATE", "document.title"); err == nil {
		t.Fatal("expected error when accessing unshared private tab")
	}
	// Inspecting shared tab works over flattened browser WebSocket session.
	val, err := b.Eval(context.Background(), "USER_ACTIVE", "document.title")
	if err != nil || val != "OK-FROM-WS" {
		t.Fatalf("Eval = %q, err=%v", val, err)
	}
	// Closing user's own tab is refused.
	if err := b.CloseTab(context.Background(), "USER_ACTIVE"); err == nil {
		t.Fatal("expected refusal to close user's own tab")
	}
	// Agent opens its own tab, sees it in Tabs(), and CAN close it.
	opened, err := b.OpenTab(context.Background(), "https://docs.example.com")
	if err != nil || opened.ID != "AGENT_TAB_1" {
		t.Fatalf("OpenTab = %+v, err=%v", opened, err)
	}
	if err := b.CloseTab(context.Background(), "AGENT_TAB_1"); err != nil {
		t.Fatalf("CloseTab(AGENT_TAB_1): %v", err)
	}
}

func TestRemoteVoiceInstructionLongPollAndEmergencyStop(t *testing.T) {
	info, err := Listen(ViaLocalhost, "test-voice-queue", 0)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(info, &fakeTerm{screen: "ok"}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// Start a long-polling remote agent waiting on GET /next?wait=5.
	type nextResp struct {
		inst Instruction
		code int
		err  error
	}
	ch := make(chan nextResp, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodGet, info.DisplayURL+"/next?wait=5", nil)
		req.Header.Set("Authorization", "Bearer "+info.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			ch <- nextResp{err: err}
			return
		}
		defer resp.Body.Close()
		var inst Instruction
		_ = json.NewDecoder(resp.Body).Decode(&inst)
		ch <- nextResp{inst: inst, code: resp.StatusCode}
	}()

	// Wait briefly until RemoteListening() reports the waiter is attached.
	deadline := time.Now().Add(2 * time.Second)
	for !srv.RemoteListening() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !srv.RemoteListening() {
		t.Fatal("expected RemoteListening() == true while agent is long-polling /next")
	}

	// Enqueue a voice command -> wakes the long-poll immediately.
	srv.EnqueueInstruction("open github and check my PRs", true)
	got := <-ch
	if got.err != nil || got.code != 200 || got.inst.Source != "voice" || got.inst.Text != "open github and check my PRs" {
		t.Fatalf("GET /next = %+v", got)
	}

	// Remote agent posts a status reply via POST /reply.
	req, _ := http.NewRequest(http.MethodPost, info.DisplayURL+"/reply", strings.NewReader(`{"text":"Opened your PRs"}`))
	req.Header.Set("Authorization", "Bearer "+info.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("POST /reply err=%v resp=%v", err, resp)
	}
	resp.Body.Close()
	if srv.LastReply() != "Opened your PRs" {
		t.Fatalf("LastReply = %q", srv.LastReply())
	}

	// SignalEmergencyStop locks READ-ONLY and enqueues a Stop instruction.
	srv.SignalEmergencyStop()
	if !srv.ReadOnly() {
		t.Fatal("expected ReadOnly() == true after SignalEmergencyStop")
	}
	req2, _ := http.NewRequest(http.MethodGet, info.DisplayURL+"/next?wait=0", nil)
	req2.Header.Set("Authorization", "Bearer "+info.Token)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	var stopInst Instruction
	_ = json.NewDecoder(resp2.Body).Decode(&stopInst)
	resp2.Body.Close()
	if !stopInst.Stop || stopInst.Source != "stop" {
		t.Fatalf("expected stop instruction, got %+v", stopInst)
	}
}

func TestBrowserSnapshotRefPressScrollSelectEndpoints(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/list":
			wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/devtools/page/T1"
			_ = json.NewEncoder(w).Encode([]cdpTarget{
				{ID: "T1", Type: "page", Title: "Demo", URL: "https://example.com", WebSocketDebuggerURL: wsURL},
			})
		case "/devtools/page/T1":
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.Close(websocket.StatusNormalClosure, "")
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var req struct {
				ID     int64          `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			_ = json.Unmarshal(raw, &req)
			expr, _ := req.Params["expression"].(string)
			val := "OK"
			if strings.Contains(expr, "data-hs-ref") && strings.Contains(expr, "Interactive Elements") {
				val = "Title: Demo\n- button \"Sign in\" [ref=@e1]"
			}
			out, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{"result": map[string]any{"type": "string", "value": val}}})
			_ = conn.Write(r.Context(), websocket.MessageText, out)
		}
	}))
	defer ts.Close()

	b, err := StartCDPBrowser(context.Background(), CDPOptions{Label: "Chrome", CDPURL: ts.URL})
	if err != nil {
		t.Fatal(err)
	}
	info, err := Listen(ViaLocalhost, "test-browser-refs", 0)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(info, nil, b, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	do := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, info.DisplayURL+path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+info.Token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp.StatusCode, string(raw)
	}

	if code, body := do("GET", "/snapshot?tab=T1", ""); code != 200 || !strings.Contains(body, "[ref=@e1]") {
		t.Fatalf("GET /snapshot = %d %q", code, body)
	}
	if code, body := do("POST", "/click", `{"tab":"T1","ref":"@e1"}`); code != 200 {
		t.Fatalf("POST /click ref = %d %q", code, body)
	}
	if code, body := do("POST", "/type", `{"tab":"T1","ref":"@e2","text":"hello"}`); code != 200 {
		t.Fatalf("POST /type ref = %d %q", code, body)
	}
	if code, body := do("POST", "/press", `{"tab":"T1","key":"Enter"}`); code != 200 {
		t.Fatalf("POST /press = %d %q", code, body)
	}
	if code, body := do("POST", "/scroll", `{"tab":"T1","direction":"down","amount":500}`); code != 200 {
		t.Fatalf("POST /scroll = %d %q", code, body)
	}
	if code, body := do("POST", "/select", `{"tab":"T1","ref":"@e3","value":"US"}`); code != 200 {
		t.Fatalf("POST /select = %d %q", code, body)
	}
}
