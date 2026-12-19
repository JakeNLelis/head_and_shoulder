package share

import (
	"context"
	"fmt"
	"strings"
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
	return srv, nil
}
