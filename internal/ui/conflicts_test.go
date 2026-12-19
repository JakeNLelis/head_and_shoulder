package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/JakeNLelis/head_and_shoulder/internal/agent"
	"github.com/JakeNLelis/head_and_shoulder/internal/repo"
	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
)

func TestFileConflictDetectionAndUIWarning(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "main.go")
	if err := os.WriteFile(shared, []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "util.go")
	if err := os.WriteFile(other, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := repo.Open(dir)
	m := New(r, nil, Options{})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 32})

	now := time.Now()
	// Initial snapshot: only A1 touches main.go -> no conflict.
	m.Update(Snapshot(watch.Snapshot{
		Agents: []watch.Agent{
			{
				Key: "s1", Name: "alpha", Source: "alpha", Cwd: dir,
				Started: now.Add(-2 * time.Minute), Updated: now,
				Events: []watch.Event{
					{Time: now, Kind: watch.KindEdit, File: shared, Add: 1},
				},
			},
			{
				Key: "s2", Name: "beta", Source: "beta", Cwd: dir,
				Started: now.Add(-time.Minute), Updated: now,
				Events: []watch.Event{
					{Time: now, Kind: watch.KindEdit, File: other, Add: 1},
				},
			},
		},
	}))
	if got := m.Conflicts(); len(got) != 0 {
		t.Fatalf("expected 0 conflicts initially, got %+v", got)
	}

	// Second snapshot: A2 also edits main.go -> conflict warning appears.
	m.Update(Snapshot(watch.Snapshot{
		Agents: []watch.Agent{
			{
				Key: "s1", Name: "alpha", Source: "alpha", Cwd: dir,
				Started: now.Add(-2 * time.Minute), Updated: now,
				Events: []watch.Event{
					{Time: now, Kind: watch.KindEdit, File: shared, Add: 1},
				},
			},
			{
				Key: "s2", Name: "beta", Source: "beta", Cwd: dir,
				Started: now.Add(-time.Minute), Updated: now.Add(time.Second),
				Events: []watch.Event{
					{Time: now, Kind: watch.KindEdit, File: other, Add: 1},
					{Time: now.Add(time.Second), Kind: watch.KindEdit, File: shared, Add: 2},
				},
			},
		},
	}))
	conflicts := m.Conflicts()
	if len(conflicts) != 1 {
		t.Fatalf("expected 1 conflict, got %+v", conflicts)
	}
	if conflicts[0].Rel != "main.go" || strings.Join(conflicts[0].Agents, ",") != "A1,A2" {
		t.Fatalf("unexpected conflict: %+v", conflicts[0])
	}
	if m.flash == nil || !strings.Contains(m.flash.text, "conflict") || !strings.Contains(m.flash.text, "main.go") {
		t.Fatalf("expected conflict flash warning, got %+v", m.flash)
	}

	view := stripEsc(m.View().Content)
	if !strings.Contains(view, "1 conflict") {
		t.Fatalf("expected status bar conflict badge in view:\n%s", view)
	}
	if !strings.Contains(view, "⚠ A1,A2") {
		t.Fatalf("expected winbar conflict badge '⚠ A1,A2' in view:\n%s", view)
	}
}

func TestConflictBetweenTier1AndTier2Agent(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "app.go")
	if err := os.WriteFile(shared, []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	t2 := &fakeControlled{
		id:      "A2",
		key:     "pty:beta:1",
		name:    "beta",
		parser:  "none",
		dir:     dir,
		started: now,
		running: true,
		events: []watch.Event{
			{Time: now, Kind: watch.KindEdit, File: shared, Text: "app.go (estimate)"},
		},
	}
	mgr := agent.NewManager()
	mgr.Add(t2)

	r := repo.Open(dir)
	m := New(r, nil, Options{Controller: mgr})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m.Update(Snapshot(watch.Snapshot{
		Agents: []watch.Agent{
			{
				Key: "s1", Name: "alpha", Source: "alpha", Cwd: dir,
				Started: now.Add(-time.Minute), Updated: now,
				Events: []watch.Event{
					{Time: now, Kind: watch.KindEdit, File: shared, Add: 1},
				},
			},
		},
	}))

	conflicts := m.Conflicts()
	if len(conflicts) != 1 || strings.Join(conflicts[0].Agents, ",") != "A1,A2" {
		t.Fatalf("expected tier-1 + tier-2 conflict on app.go, got %+v", conflicts)
	}
}

func TestWorktreesAvoidFalseConflictAndShowBranchInSidebar(t *testing.T) {
	mainDir := t.TempDir()
	wtDir := t.TempDir()
	fMain := filepath.Join(mainDir, "main.go")
	fWT := filepath.Join(wtDir, "main.go")
	if err := os.WriteFile(fMain, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fWT, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := repo.Open(mainDir)
	canonMain := normConflictPath(mainDir)
	canonWT := normConflictPath(wtDir)
	r.Apply(repo.State{
		Branch:  "main",
		Changes: map[string]repo.Change{},
		Worktrees: map[string]string{
			canonMain: "main",
			canonWT:   "hs/beta-1",
		},
	})

	now := time.Now()
	m := New(r, nil, Options{All: true})
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 30})
	m.Update(Snapshot(watch.Snapshot{
		Agents: []watch.Agent{
			{
				Key: "s1", Name: "alpha", Source: "alpha", Cwd: mainDir,
				Started: now.Add(-time.Minute), Updated: now,
				Events: []watch.Event{{Time: now, Kind: watch.KindEdit, File: fMain, Add: 1}},
			},
			{
				Key: "s2", Name: "beta", Source: "beta", Cwd: wtDir,
				Started: now, Updated: now,
				Events: []watch.Event{{Time: now, Kind: watch.KindEdit, File: fWT, Add: 1}},
			},
		},
	}))

	// Separate worktrees touching separate copies of main.go must NOT collide.
	if got := m.Conflicts(); len(got) != 0 {
		t.Fatalf("expected 0 conflicts across separate worktrees, got %+v", got)
	}

	view := stripEsc(m.View().Content)
	if !strings.Contains(view, "[hs/beta-1]") {
		t.Fatalf("expected worktree branch '[hs/beta-1]' in sidebar view:\n%s", view)
	}
}
