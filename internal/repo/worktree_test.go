package repo

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestCreateListAndRemoveWorktree(t *testing.T) {
	dir := t.TempDir()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test")
	runGit("config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", "main.go")
	runGit("commit", "-m", "init")

	r := Open(dir)
	if !r.Git {
		t.Fatal("expected git repo")
	}

	wtBase := t.TempDir()
	wt1, err := CreateWorktree(r.Root, "alpha", wtBase)
	if err != nil {
		t.Fatalf("CreateWorktree 1: %v", err)
	}
	defer RemoveWorktree(r.Root, wt1.Path)

	wt2, err := CreateWorktree(r.Root, "alpha", wtBase)
	if err != nil {
		t.Fatalf("CreateWorktree 2: %v", err)
	}
	defer RemoveWorktree(r.Root, wt2.Path)

	if wt1.Branch != "hs/alpha-1" || wt2.Branch != "hs/alpha-2" {
		t.Fatalf("branches = %q, %q; want hs/alpha-1, hs/alpha-2", wt1.Branch, wt2.Branch)
	}
	if wt1.Path == wt2.Path {
		t.Fatalf("expected distinct paths, both %q", wt1.Path)
	}

	wts, err := ListWorktrees(r.Root)
	if err != nil {
		t.Fatalf("ListWorktrees: %v", err)
	}
	if len(wts) != 3 {
		t.Fatalf("len(worktrees) = %d, want 3 (%+v)", len(wts), wts)
	}

	st := r.Refresh()
	r.Apply(st)
	if got := r.BranchFor(wt1.Path); got != "hs/alpha-1" {
		t.Fatalf("BranchFor(wt1) = %q, want hs/alpha-1", got)
	}
	if got := r.BranchFor(filepath.Join(wt2.Path, "sub")); got != "hs/alpha-2" {
		t.Fatalf("BranchFor(wt2/sub) = %q, want hs/alpha-2", got)
	}
	if got := BranchOf(wt1.Path); got != "hs/alpha-1" {
		t.Fatalf("BranchOf(wt1) = %q, want hs/alpha-1", got)
	}
}
