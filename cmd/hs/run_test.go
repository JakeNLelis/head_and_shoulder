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
			Paste:     agent.PasteBracketed,
			Submit:    "\r",
			Interrupt: "\x1b",
			BuiltIn:   true,
		},
	}

	p, err := resolveRunProfile(profs, "", []string{"mytool", "--model", "local"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Tier() != 2 || p.Command != "mytool" || p.Paste != agent.PasteRaw || p.Interrupt != "\x03" {
		t.Fatalf("generic: %+v", p)
	}

	p, err = resolveRunProfile(profs, "alpha", nil)
	if err != nil {
		t.Fatal(err)
	}
	if p.Command != "alpha-bin" || !reflect.DeepEqual(p.Args, []string{"--default"}) || p.Paste != agent.PasteBracketed {
		t.Fatalf("profile only: %+v", p)
	}

	p, err = resolveRunProfile(profs, "alpha", []string{"custom-bin", "--extra"})
	if err != nil {
		t.Fatal(err)
	}
	if p.Command != "custom-bin" || !reflect.DeepEqual(p.Args, []string{"--extra"}) || p.Paste != agent.PasteBracketed || p.Interrupt != "\x1b" {
		t.Fatalf("profile + override: %+v", p)
	}

	if _, err := resolveRunProfile(profs, "missing", nil); err == nil || !strings.Contains(err.Error(), "unknown profile") {
		t.Fatalf("unknown profile err = %v", err)
	}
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
