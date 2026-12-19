package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/JakeNLelis/head_and_shoulder/internal/agent"
)

func TestSplitDashDash(t *testing.T) {
	b, a, ok := splitDashDash([]string{"--profile", "alpha", "--", "cmd", "--flag"})
	if !ok || !reflect.DeepEqual(b, []string{"--profile", "alpha"}) || !reflect.DeepEqual(a, []string{"cmd", "--flag"}) {
		t.Fatalf("got before=%v after=%v ok=%v", b, a, ok)
	}
	b, a, ok = splitDashDash([]string{"--profile", "alpha"})
	if ok || !reflect.DeepEqual(b, []string{"--profile", "alpha"}) || len(a) != 0 {
		t.Fatalf("no separator: before=%v after=%v ok=%v", b, a, ok)
	}
}

func TestResolveRunProfile(t *testing.T) {
	profs := map[string]agent.Profile{
		"alpha": {
			Name:      "alpha",
			Command:   "alpha-bin",
			Args:      []string{"--default"},
			LogParser: "none",
			Paste:     agent.PasteBracketed,
			Submit:    "\r",
			Interrupt: "\x1b",
		},
	}

	// Without --profile: generic tier-2 profile from command args.
	p, err := resolveRunProfile(profs, "", []string{"mytool", "--model", "local"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Tier() != 2 || p.Command != "mytool" || p.Paste != agent.PasteRaw || p.Interrupt != "\x03" {
		t.Fatalf("generic: %+v", p)
	}

	// With --profile only: uses profile's default command and args.
	p, err = resolveRunProfile(profs, "alpha", nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Command != "alpha-bin" || !reflect.DeepEqual(p.Args, []string{"--default"}) || p.Paste != agent.PasteBracketed {
		t.Fatalf("profile only: %+v", p)
	}

	// With --profile AND -- <cmd>: keeps profile sequences, overrides command/args.
	p, err = resolveRunProfile(profs, "alpha", []string{"custom-bin", "--extra"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Command != "custom-bin" || !reflect.DeepEqual(p.Args, []string{"--extra"}) || p.Paste != agent.PasteBracketed || p.Interrupt != "\x1b" {
		t.Fatalf("profile + override: %+v", p)
	}

	// Unknown profile gives a clear error.
	if _, err := resolveRunProfile(profs, "missing", nil); err == nil || !strings.Contains(err.Error(), "unknown profile") {
		t.Fatalf("unknown profile err = %v", err)
	}

	// Neither --profile nor command gives a clear error.
	if _, err := resolveRunProfile(profs, "", nil); err == nil {
		t.Fatal("expected error with no profile and no command")
	}
}

func TestResolveRunProfilesMulti(t *testing.T) {
	profs := map[string]agent.Profile{
		"alpha": agent.GenericProfile("alpha-bin", nil),
		"beta":  agent.GenericProfile("beta-bin", nil),
	}
	got, err := resolveRunProfiles(profs, []string{"alpha", "beta"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Command != "alpha-bin" || got[1].Command != "beta-bin" {
		t.Fatalf("got = %+v", got)
	}
	if _, err := resolveRunProfiles(profs, []string{"alpha", "beta"}, []string{"override"}); err == nil {
		t.Fatal("expected error combining multiple --profile with -- <command>")
	}
}
