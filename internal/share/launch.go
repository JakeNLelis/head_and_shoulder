package share

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// LaunchOptions configures StartSession.
type LaunchOptions struct {
	Target     TargetOption
	Via        ViaKind
	Session    string
	Port       int
	ReadOnly   bool
	Dir        string
	CDPURL     string
	Profile    *BrowserProfileOption
	Standalone bool
	TabScope   TabScope
	OnOutput   func(string)
	OnEvent    func(Event)
}

// StartSession binds the requested transport, starts or attaches to the
// terminal or browser target, and starts serving the isolated HTTP API.
func StartSession(ctx context.Context, opts LaunchOptions) (*Server, error) {
	info, err := Listen(opts.Via, opts.Session, opts.Port)
	if err != nil {
		return nil, err
	}

	var term TerminalTarget
	var browser BrowserTarget
	switch strings.ToLower(opts.Target.Protocol) {
	case "", "pty":
		term, err = StartTerminal(ctx, TerminalOptions{
			Command:  opts.Target.Command,
			Args:     opts.Target.Args,
			Dir:      opts.Dir,
			OnOutput: opts.OnOutput,
		})
	case "cdp":
		browser, err = StartCDPBrowser(ctx, CDPOptions{
			Kind:       opts.Target.Kind,
			Label:      opts.Target.Label,
			Executable: opts.Target.Command,
			ExtraArgs:  opts.Target.Args,
			CDPURL:     opts.CDPURL,
			Running:    opts.Target.Running,
			Profile:    opts.Profile,
			Standalone: opts.Standalone,
			TabScope:   opts.TabScope,
		})
	case "bidi":
		var profDir string
		if opts.Profile != nil {
			profDir = opts.Profile.ProfileDir
		}
		browser, err = StartFirefoxBrowser(ctx, FirefoxOptions{
			Label:      opts.Target.Label,
			Executable: opts.Target.Command,
			ExtraArgs:  opts.Target.Args,
			ProfileDir: profDir,
			Standalone: opts.Standalone,
		})
	case "applescript":
		browser, err = StartSafariBrowser()
	default:
		err = fmt.Errorf("unsupported target protocol %q", opts.Target.Protocol)
	}
	if err != nil {
		_ = info.Close()
		return nil, err
	}

	srv, err := NewServer(info, term, browser, opts.ReadOnly, opts.OnEvent)
	if err != nil {
		_ = info.Close()
		if term != nil {
			_ = term.Close()
		}
		if browser != nil {
			_ = browser.Close()
		}
		return nil, err
	}
	if err := verifyServerReachable(ctx, info); err != nil {
		_ = srv.Close()
		return nil, fmt.Errorf("shared session listener self-check failed: %w", err)
	}
	return srv, nil
}

// verifyServerReachable confirms the newly started HTTP server is genuinely
// accepting connections on its Unix socket or local TCP address before
// presenting the connection prompt to the user.
func verifyServerReachable(ctx context.Context, info *ListenerInfo) error {
	cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var client *http.Client
	var targetURL string
	if info.Via == ViaUnix {
		client = &http.Client{
			Timeout: 2 * time.Second,
			Transport: &http.Transport{
				DialContext: func(dctx context.Context, _, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(dctx, "unix", info.SocketPath)
				},
			},
		}
		targetURL = "http://hs/status"
	} else {
		client = &http.Client{Timeout: 2 * time.Second}
		addr := info.Addr
		// If bound to 0.0.0.0:<port>, probe 127.0.0.1:<port> locally.
		if host, port, err := net.SplitHostPort(addr); err == nil && (host == "" || host == "0.0.0.0" || host == "::") {
			addr = "127.0.0.1:" + port
		}
		targetURL = "http://" + addr + "/status"
	}

	var lastErr error
	for i := 0; i < 10; i++ {
		req, err := http.NewRequestWithContext(cctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return err
		}
		if info.Token != "" {
			req.Header.Set("Authorization", "Bearer "+info.Token)
		}
		resp, err := client.Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return lastErr
}
