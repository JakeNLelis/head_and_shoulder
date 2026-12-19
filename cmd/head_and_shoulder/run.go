package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/JakeNLelis/head_and_shoulder/internal/agent"
	"github.com/JakeNLelis/head_and_shoulder/internal/repo"
	"github.com/JakeNLelis/head_and_shoulder/internal/ui"
	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
)

// stringList collects repeatable string flags (e.g. --profile a --profile b).
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// splitDashDash separates arguments before and after the first "--" token.
func splitDashDash(args []string) (before, after []string, hasSep bool) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:], true
		}
	}
	return args, nil, false
}

// resolveRunProfile selects and configures the agent Profile for "run".
// If profileName is empty, it constructs a tier-2 generic profile from cmdArgs.
// If profileName is set, it looks up the merged profile and optionally
// overrides its command/args when cmdArgs is non-empty.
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

// resolveRunProfiles resolves one or more agent profiles for "run".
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
	dirFlag := fs.String("dir", ".", "working directory for the agent and watcher")
	listProfiles := fs.Bool("list", false, "list configured agent profiles and exit")
	worktrees := fs.Bool("worktrees", false, "start each launched agent in its own git worktree and branch")
	useResume := fs.Bool("resume", false, "use the profile's resume_command fallback instead of a PTY")
	since := fs.Duration("since", time.Hour, "show sessions with activity in this period")
	splits := fs.Bool("splits", false, "start with one split per agent")
	signs := fs.Bool("signs", false, "show changes as signs instead of inline deleted lines")
	all := fs.Bool("all", false, "watch the agents of all projects, not only of dir")
	hideDone := fs.Bool("hide-done", false, "hide the agents that are done")
	readOnly := fs.Bool("read-only", false, "disable all agent control and microphone")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: head_and_shoulder run [--profile NAME] [flags] -- <command...>")
		fmt.Fprintln(os.Stderr, "       head_and_shoulder run --profile NAME [--profile NAME2] [--worktrees] [flags]")
		fmt.Fprintln(os.Stderr, "       head_and_shoulder run --list")
		fmt.Fprintln(os.Stderr)
		fmt.Fprintln(os.Stderr, "Launch one or more coding agents inside PTYs (or via --resume) and open the TUI.")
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
		fmt.Fprintf(os.Stderr, "head_and_shoulder: %s: %v\n", cfg.Path, err)
		os.Exit(2)
	}

	if *listProfiles {
		printProfiles(profiles)
		return
	}

	if *readOnly {
		fmt.Fprintln(os.Stderr, "head_and_shoulder run: --read-only disables all agent control; run 'head_and_shoulder --read-only' to watch without launching an agent")
		os.Exit(2)
	}

	launchProfiles, err := resolveRunProfiles(profiles, profileNames, cmdArgs)
	if err != nil {
		fmt.Fprintln(os.Stderr, "head_and_shoulder run:", err)
		os.Exit(2)
	}

	dir := dirArg([]string{*dirFlag})
	set := flagsSet(fs)
	defaults(set, cfg, since, all)
	if cfg.Splits != nil && !set["splits"] {
		*splits = *cfg.Splits
	}
	if cfg.Signs != nil && !set["signs"] {
		*signs = *cfg.Signs
	}
	if cfg.HideDone != nil && !set["hide-done"] {
		*hideDone = *cfg.HideDone
	}

	keys, err := ui.NewKeymap(cfg.Keys)
	if err != nil {
		fmt.Fprintf(os.Stderr, "head_and_shoulder: %s: %v\n", cfg.Path, err)
		os.Exit(2)
	}

	rec, stt, err := buildVoice(cfg, false)
	if err != nil {
		fmt.Fprintf(os.Stderr, "head_and_shoulder: %s: %v\n", cfg.Path, err)
		os.Exit(2)
	}

	r := repo.Open(dir)
	if *worktrees && !r.Git {
		fmt.Fprintln(os.Stderr, "head_and_shoulder run: --worktrees requires a git repository")
		os.Exit(2)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mgr := agent.NewManager()
	defer mgr.CloseAll()

	var createdWTs []repo.Worktree
	for _, prof := range launchProfiles {
		agentDir := r.Root
		if *worktrees {
			wt, err := repo.CreateWorktree(r.Root, prof.Name, "")
			if err != nil {
				fmt.Fprintln(os.Stderr, "head_and_shoulder run:", err)
				os.Exit(1)
			}
			createdWTs = append(createdWTs, wt)
			agentDir = wt.Path
		}
		var ctrl agent.Controlled
		if *useResume {
			ctrl, err = agent.StartResume(ctx, prof, agent.ResumeOptions{Dir: agentDir})
		} else {
			ctrl, err = agent.StartPTY(ctx, prof, agent.PTYOptions{Dir: agentDir})
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "head_and_shoulder run:", err)
			os.Exit(1)
		}
		mgr.Add(ctrl)
	}

	extraRoots := worktreeRoots(r)
	_ = mgr.StartFileWatch(r.Root)
	for _, er := range extraRoots {
		_ = mgr.AddFileWatch(er)
	}

	w := watch.New(watch.Options{Root: r.Root, ExtraRoots: extraRoots, All: *all, Since: *since})
	m := ui.New(r, w, ui.Options{
		Splits: *splits, Signs: *signs, All: *all, HideDone: *hideDone, Since: *since,
		Keys: keys, Editor: editor(cfg), Controller: mgr, Gate: buildGate(cfg),
		Recorder: rec, STT: stt,
	})
	p := tea.NewProgram(m)

	go w.Run(ctx, func(s watch.Snapshot) { p.Send(ui.Snapshot(s)) })
	_, err = p.Run()
	cancel()
	if len(createdWTs) > 0 {
		fmt.Fprintln(os.Stderr, "head_and_shoulder: created git worktrees (kept so uncommitted work is not lost):")
		for _, wt := range createdWTs {
			fmt.Fprintf(os.Stderr, "  branch %-20s  %s\n", wt.Branch, wt.Path)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "head_and_shoulder:", err)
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
		status := "unverified"
		if p.Verified {
			status = "verified"
			if p.VerifiedVersion != "" || p.VerifiedOS != "" {
				status += " (" + strings.TrimSpace(p.VerifiedVersion+" "+p.VerifiedOS) + ")"
			}
		}
		fmt.Printf("%-12s tier=%d parser=%-10s paste=%-9s status=%s command=%s\n",
			p.Name, p.Tier(), p.LogParser, p.Paste, status, p.Command)
	}
}
