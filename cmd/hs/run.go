package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/JakeNLelis/head_and_shoulder/internal/agent"
	"github.com/JakeNLelis/head_and_shoulder/internal/share"
	"github.com/JakeNLelis/head_and_shoulder/internal/ui"
)

type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

func splitDashDash(args []string) (before, after []string, hasSep bool) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:], true
		}
	}
	return args, nil, false
}

func resolveRunProfile(profiles map[string]agent.Profile, profileName string, cmdArgs []string) (agent.Profile, error) {
	if profileName == "" {
		if len(cmdArgs) == 0 {
			return agent.Profile{}, fmt.Errorf("give --profile NAME or -- <command...>")
		}
		return agent.GenericProfile(cmdArgs[0], cmdArgs[1:]), nil
	}
	prof, ok := profiles[profileName]
	if !ok {
		names := make([]string, 0, len(profiles))
		for k := range profiles {
			names = append(names, k)
		}
		sort.Strings(names)
		return agent.Profile{}, fmt.Errorf("unknown profile %q (available: %s)", profileName, strings.Join(names, ", "))
	}
	if len(cmdArgs) > 0 {
		prof.Command = cmdArgs[0]
		prof.Args = append([]string(nil), cmdArgs[1:]...)
	}
	if prof.Command == "" {
		return agent.Profile{}, fmt.Errorf("profile %q has no command configured; pass -- <command...>", profileName)
	}
	return prof, nil
}

func resolveRunProfiles(profiles map[string]agent.Profile, profileNames []string, cmdArgs []string) ([]agent.Profile, error) {
	if len(profileNames) <= 1 {
		name := ""
		if len(profileNames) == 1 {
			name = profileNames[0]
		}
		p, err := resolveRunProfile(profiles, name, cmdArgs)
		if err != nil {
			return nil, err
		}
		return []agent.Profile{p}, nil
	}
	if len(cmdArgs) > 0 {
		return nil, fmt.Errorf("cannot combine multiple --profile flags with a single -- <command...>")
	}
	out := make([]agent.Profile, 0, len(profileNames))
	for _, name := range profileNames {
		p, err := resolveRunProfile(profiles, name, nil)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func runCmd(args []string) {
	flagArgs, cmdArgs, _ := splitDashDash(args)

	fs := flag.NewFlagSet("run", flag.ExitOnError)
	var profileNames stringList
	fs.Var(&profileNames, "profile", "agent profile name from defaults or config.toml (repeatable)")
	shareFlag := fs.String("share", "", "isolated target to share: terminal, chrome, firefox, edge, brave, chromium, safari")
	viaFlag := fs.String("via", "", "transport: unix, localhost, all, tailscale, or tailcat")
	portFlag := fs.Int("port", 0, "TCP port for localhost/all/tailscale/tailcat (0 = ephemeral)")
	cdpURL := fs.String("cdp-url", "", "attach to an already-running Chromium CDP URL (http:// or ws://)")
	browserProfile := fs.String("browser-profile", "", "existing browser profile name/dir (e.g. Default, Work)")
	standalone := fs.Bool("standalone", false, "launch a standalone sandbox browser instead of attaching to your running browser")
	tabsFlag := fs.String("tabs", "current", "shared browser tab scope: current, new, or all")
	readOnly := fs.Bool("read-only", false, "start the shared session in read-only mode (blocks AI writes)")
	useResume := fs.Bool("resume", false, "use the profile's resume_command fallback instead of a PTY")
	noPrompt := fs.Bool("no-prompt", false, "do not automatically send the isolated session connection prompt to the agent")
	listProfiles := fs.Bool("list", false, "list configured agent profiles and installation status")

	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: hs run [--profile NAME] [--share TARGET] [--via TRANSPORT] [flags] -- [command...]")
		fmt.Fprintln(os.Stderr, "       hs run --list")
		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, "Starts an isolated shared terminal or browser session, launches the agent")
		fmt.Fprintln(os.Stderr, "(offering [y/N] install if missing), and opens the voice/text control TUI.")
		fmt.Fprintln(os.Stderr)
		fs.PrintDefaults()
	}
	if err := fs.Parse(flagArgs); err != nil {
		os.Exit(2)
	}
	if extra := fs.Args(); len(extra) > 0 && len(cmdArgs) == 0 {
		cmdArgs = extra
	}

	cfg := loadConfig()
	profiles, err := agent.MergeProfiles(agent.DefaultProfiles(), cfg.Agents)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hs: %s: %v\n", cfg.Path, err)
		os.Exit(2)
	}

	if *listProfiles {
		printProfiles(profiles)
		return
	}

	launchProfiles, err := resolveRunProfiles(profiles, profileNames, cmdArgs)
	if err != nil {
		fmt.Fprintln(os.Stderr, "hs run:", err)
		os.Exit(2)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Check each requested agent binary; if missing, prompt [y/N] before downloading.
	for _, prof := range launchProfiles {
		if err := agent.EnsureInstalled(ctx, prof, os.Stdin, os.Stderr, nil); err != nil {
			if errors.Is(err, agent.ErrInstallDeclined) {
				fmt.Fprintln(os.Stderr, "hs run: cancelled (agent not installed)")
				os.Exit(1)
			}
			fmt.Fprintln(os.Stderr, "hs run:", err)
			os.Exit(1)
		}
	}

	set := flagsSet(fs)
	targetKind, viaKind, port, ro, cdp := resolveShareDefaults(cfg, set, *shareFlag, *viaFlag, *portFlag, *readOnly, *cdpURL)
	targets := share.AvailableTargets(cfg.Share.Browsers)
	idx := findTargetIndex(targets, targetKind)

	tabScope := parseTabScope(*tabsFlag)
	selProf := matchBrowserProfile(targets[idx].Profiles, *browserProfile)
	srv, err := share.StartSession(ctx, share.LaunchOptions{
		Target:     targets[idx],
		Via:        viaKind,
		Port:       port,
		ReadOnly:   ro,
		CDPURL:     cdp,
		Profile:    selProf,
		Standalone: *standalone,
		TabScope:   tabScope,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "hs run: start shared session:", err)
		os.Exit(1)
	}
	defer srv.Close()

	rec, stt, err := buildVoice(cfg, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "hs: %s: %v\n", cfg.Path, err)
		os.Exit(2)
	}

	mgr := agent.NewManager()
	defer mgr.CloseAll()

	for _, prof := range launchProfiles {
		var ctrl agent.Controlled
		if *useResume {
			ctrl, err = agent.StartResume(ctx, prof, agent.ResumeOptions{})
		} else {
			ctrl, err = agent.StartPTY(ctx, prof, agent.PTYOptions{})
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "hs run:", err)
			os.Exit(1)
		}
		mgr.Add(ctrl)
		if !*noPrompt {
			// Give the CLI a brief moment to initialize before sending the isolated session prompt.
			prompt := srv.AgentPrompt()
			go func(c agent.Controlled) {
				time.Sleep(1500 * time.Millisecond)
				if c.Running() {
					_ = c.Send(prompt)
				}
			}(ctrl)
		}
	}

	m := ui.New(ctx, ui.Options{
		Targets:    targets,
		DefaultIdx: idx,
		Via:        viaKind,
		Port:       port,
		ReadOnly:   ro,
		CDPURL:     cdp,
		Server:     srv,
		Controller: mgr,
		Gate:       buildGate(cfg),
		Recorder:   rec,
		STT:        stt,
	})
	p := tea.NewProgram(m)
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "hs:", err)
		os.Exit(1)
	}
}

func printProfiles(profiles map[string]agent.Profile) {
	names := make([]string, 0, len(profiles))
	for k := range profiles {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, name := range names {
		p := profiles[name]
		inst := "not installed"
		if agent.IsInstalled(p.Command) {
			inst = "installed"
		}
		status := "unverified"
		if p.Verified {
			status = "verified"
		}
		fmt.Printf("%-14s cmd=%-10s %-14s paste=%-9s profile=%s\n",
			p.Name, p.Command, inst, p.Paste, status)
	}
}
