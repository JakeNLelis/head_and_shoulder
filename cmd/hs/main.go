// hs (Head & Shoulder) shares an isolated terminal or browser session over a
// Unix socket (with SSH reverse forwarding), localhost, LAN, Tailscale, or
// Tailcat, and lets you instruct any coding agent by text or local Whisper
// voice strictly inside that shared session.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/JakeNLelis/head_and_shoulder/internal/config"
	"github.com/JakeNLelis/head_and_shoulder/internal/gate"
	"github.com/JakeNLelis/head_and_shoulder/internal/share"
	"github.com/JakeNLelis/head_and_shoulder/internal/ui"
	"github.com/JakeNLelis/head_and_shoulder/internal/update"
)

// version is set at build time with -ldflags "-X main.version=v0.1.2".
var version = "dev"

func main() {
	update.CleanupOldBinary()

	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "run":
			runCmd(os.Args[2:])
			return
		case "devices":
			devicesCmd()
			return
		case "update":
			updateCmd(os.Args[2:])
			return
		}
	}

	shareFlag := flag.String("share", "", "target to share: terminal, chrome, firefox, edge, brave, chromium, safari, or custom browser")
	viaFlag := flag.String("via", "", "transport: unix, localhost, all, tailscale, or tailcat")
	portFlag := flag.Int("port", 0, "TCP port for localhost/all/tailscale/tailcat (0 = ephemeral)")
	readOnly := flag.Bool("read-only", false, "start shared session in read-only mode (blocks all AI write endpoints)")
	cdpURL := flag.String("cdp-url", "", "attach to an already-running Chromium CDP URL (http:// or ws://)")
	browserProfile := flag.String("browser-profile", "", "existing browser profile name/dir (e.g. Default, Work)")
	standalone := flag.Bool("standalone", false, "launch a standalone sandbox browser instead of attaching to your running browser")
	tabsFlag := flag.String("tabs", "current", "shared browser tab scope: current, new, or all")
	startNow := flag.Bool("start", false, "skip the setup picker and start sharing immediately")
	showVersion := flag.Bool("version", false, "print the version and exit")

	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: hs [flags]")
		fmt.Fprintln(os.Stderr, "       hs run [--profile NAME] [flags] -- <command...>")
		fmt.Fprintln(os.Stderr, "       hs run --list")
		fmt.Fprintln(os.Stderr, "       hs devices")
		fmt.Fprintln(os.Stderr, "       hs update [--check] [--force] [--tag vX.Y.Z]")
		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, "Share an isolated terminal or browser session (Unix socket + SSH forward,")
		fmt.Fprintln(os.Stderr, "localhost, LAN, Tailscale, or Tailcat) and instruct any coding agent by text or voice.")
		fmt.Fprintln(os.Stderr)
		flag.PrintDefaults()
		p, _ := config.Path()
		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, "Config file: "+p+" (override with HS_CONFIG or HEAD_AND_SHOULDER_CONFIG)")
	}
	flag.Parse()

	if *showVersion {
		fmt.Println("hs", resolvedVersion())
		return
	}

	cfg := loadConfig()
	set := flagsSet(flag.CommandLine)
	targetKind, viaKind, port, ro, cdp := resolveShareDefaults(cfg, set, *shareFlag, *viaFlag, *portFlag, *readOnly, *cdpURL)

	targets := share.AvailableTargets(cfg.Share.Browsers)
	defaultIdx := findTargetIndex(targets, targetKind)

	rec, stt, err := buildVoice(cfg, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hs: %s: %v\n", cfg.Path, err)
		os.Exit(2)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tabScope := parseTabScope(*tabsFlag)
	var srv *share.Server
	if *startNow {
		var selProf *share.BrowserProfileOption
		selProf = matchBrowserProfile(targets[defaultIdx].Profiles, *browserProfile)
		srv, err = share.StartSession(ctx, share.LaunchOptions{
			Target:     targets[defaultIdx],
			Via:        viaKind,
			Port:       port,
			ReadOnly:   ro,
			CDPURL:     cdp,
			Profile:    selProf,
			Standalone: *standalone,
			TabScope:   tabScope,
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "hs:", err)
			os.Exit(1)
		}
		defer srv.Close()
	}

	m := ui.New(ctx, ui.Options{
		Targets: targets,
		RefreshTargets: func() []share.TargetOption {
			return share.AvailableTargets(cfg.Share.Browsers)
		},
		DefaultIdx:     defaultIdx,
		Via:            viaKind,
		Port:           port,
		ReadOnly:       ro,
		CDPURL:         cdp,
		BrowserProfile: *browserProfile,
		Standalone:     *standalone,
		TabScope:       tabScope,
		Server:         srv,
		Gate:           buildGate(cfg),
		Recorder:       rec,
		STT:            stt,
	})
	p := tea.NewProgram(m)
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "hs:", err)
		os.Exit(1)
	}
	if active := m.Server(); active != nil {
		_ = active.Close()
	}
}

func resolveShareDefaults(cfg config.Config, set map[string]bool, target, via string, port int, ro bool, cdp string) (share.TargetKind, share.ViaKind, int, bool, string) {
	if !set["share"] && cfg.Share.Target != nil {
		target = *cfg.Share.Target
	}
	if target == "" {
		target = string(share.TargetTerminal)
	}
	if !set["via"] && cfg.Share.Via != nil {
		via = *cfg.Share.Via
	}
	if via == "" {
		via = string(share.DefaultVia())
	}
	if !set["port"] && cfg.Share.Port != nil {
		port = *cfg.Share.Port
	}
	if !set["read-only"] && cfg.Share.ReadOnly != nil {
		ro = *cfg.Share.ReadOnly
	}
	if !set["cdp-url"] && cfg.Share.CDPURL != nil {
		cdp = *cfg.Share.CDPURL
	}
	return share.TargetKind(strings.ToLower(strings.TrimSpace(target))),
		share.ViaKind(strings.ToLower(strings.TrimSpace(via))),
		port, ro, strings.TrimSpace(cdp)
}

func findTargetIndex(targets []share.TargetOption, kind share.TargetKind) int {
	for i, t := range targets {
		if strings.EqualFold(string(t.Kind), string(kind)) || strings.EqualFold(t.Label, string(kind)) {
			return i
		}
	}
	return 0
}

func parseTabScope(raw string) share.TabScope {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "new":
		return share.TabScopeNew
	case "all":
		return share.TabScopeAll
	default:
		return share.TabScopeCurrent
	}
}

func matchBrowserProfile(profiles []share.BrowserProfileOption, want string) *share.BrowserProfileOption {
	if len(profiles) == 0 {
		return nil
	}
	want = strings.TrimSpace(want)
	if want == "" {
		cp := profiles[0]
		return &cp
	}
	for _, p := range profiles {
		if strings.EqualFold(p.Label, want) || strings.EqualFold(p.ProfileDir, want) || strings.Contains(strings.ToLower(p.Label), strings.ToLower(want)) {
			cp := p
			return &cp
		}
	}
	cp := profiles[0]
	return &cp
}

func buildGate(cfg config.Config) *gate.Gate {
	var kws []string
	if cfg.Gate.Keywords != nil {
		kws = *cfg.Gate.Keywords
	}
	var countdown time.Duration
	if cfg.Gate.Countdown != nil {
		countdown = *cfg.Gate.Countdown
	}
	return gate.New(kws, countdown)
}

func loadConfig() config.Config {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "hs:", err)
		os.Exit(2)
	}
	return cfg
}

func flagsSet(fs *flag.FlagSet) map[string]bool {
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	return set
}
