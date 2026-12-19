package share

import (
	"context"
	"fmt"
	"strings"
)

// LaunchOptions configures StartSession.
type LaunchOptions struct {
	Target   TargetOption
	Via      ViaKind
	Session  string
	Port     int
	ReadOnly bool
	Dir      string
	CDPURL   string
	OnOutput func(string)
	OnEvent  func(Event)
}

// StartSession binds the requested transport, starts the isolated terminal or
// browser target, and starts serving the isolated HTTP API.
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
			Label:      opts.Target.Label,
			Executable: opts.Target.Command,
			ExtraArgs:  opts.Target.Args,
			CDPURL:     opts.CDPURL,
		})
	case "bidi":
		browser, err = StartFirefoxBrowser(ctx, FirefoxOptions{
			Label:      opts.Target.Label,
			Executable: opts.Target.Command,
			ExtraArgs:  opts.Target.Args,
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
	return srv, nil
}
