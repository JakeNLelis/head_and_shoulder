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
	"strings"
	"testing"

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
	if !strings.Contains(info.SSHForward, "ssh -N -R") {
		t.Fatalf("expected ssh -N -R hint, got %q", info.SSHForward)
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
