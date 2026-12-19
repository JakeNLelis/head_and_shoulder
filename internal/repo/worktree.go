package repo

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Worktree describes a git worktree belonging to a repository.
type Worktree struct {
	Path   string
	Branch string
	Head   string
	Main   bool
}

// ListWorktrees returns all git worktrees registered for the repository
// containing dir. For non-git directories it returns nil, nil.
func ListWorktrees(dir string) ([]Worktree, error) {
	out, err := git(dir, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, nil
	}
	var wts []Worktree
	var cur *Worktree
	flush := func() {
		if cur == nil || cur.Path == "" {
			cur = nil
			return
		}
		cur.Path = canonicalPath(cur.Path)
		if cur.Branch == "" && len(cur.Head) >= 7 {
			cur.Branch = cur.Head[:7]
		}
		if len(wts) == 0 {
			cur.Main = true
		}
		wts = append(wts, *cur)
		cur = nil
	}
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur = &Worktree{Path: strings.TrimSpace(strings.TrimPrefix(line, "worktree "))}
		case cur == nil:
			continue
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimSpace(strings.TrimPrefix(line, "HEAD "))
		case strings.HasPrefix(line, "branch "):
			b := strings.TrimSpace(strings.TrimPrefix(line, "branch "))
			cur.Branch = strings.TrimPrefix(b, "refs/heads/")
		}
	}
	flush()
	return wts, nil
}

// BranchOf returns the checked-out branch name (or short HEAD hash) for dir,
// or "" if dir is not inside a git worktree.
func BranchOf(dir string) string {
	if dir == "" {
		return ""
	}
	if out, err := git(dir, "branch", "--show-current"); err == nil {
		if b := strings.TrimSpace(out); b != "" {
			return b
		}
	}
	if out, err := git(dir, "rev-parse", "--short", "HEAD"); err == nil {
		return strings.TrimSpace(out)
	}
	return ""
}

// CreateWorktree creates a new git worktree and branch from HEAD for an agent
// labeled with label. The worktree is placed outside the repository working
// tree (under the user's cache dir, or baseDir when non-empty) so git status
// in the main repository stays clean.
func CreateWorktree(repoRoot, label, baseDir string) (Worktree, error) {
	if repoRoot == "" {
		return Worktree{}, errors.New("repository root is empty")
	}
	repoRoot = canonicalPath(repoRoot)
	headOut, err := git(repoRoot, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return Worktree{}, fmt.Errorf("cannot create worktree in %s: repository is not git or has no commits yet", repoRoot)
	}
	head := strings.TrimSpace(headOut)

	slug := sanitizeWorktreeSlug(label)
	if baseDir == "" {
		rootDir, err := os.UserCacheDir()
		if err != nil || rootDir == "" {
			rootDir = os.TempDir()
		}
		sum := sha256.Sum256([]byte(repoRoot))
		repoTag := sanitizeWorktreeSlug(filepath.Base(repoRoot)) + "-" + hex.EncodeToString(sum[:4])
		baseDir = filepath.Join(rootDir, "head_and_shoulder", "worktrees", repoTag)
	}
	if err := os.MkdirAll(baseDir, 0o755); err != nil {
		return Worktree{}, fmt.Errorf("create worktree dir: %w", err)
	}

	var branch, wtPath string
	for n := 1; n < 10000; n++ {
		candBranch := fmt.Sprintf("hs/%s-%d", slug, n)
		candPath := filepath.Join(baseDir, fmt.Sprintf("%s-%d", slug, n))
		if _, err := os.Stat(candPath); err == nil {
			continue
		}
		if _, err := git(repoRoot, "show-ref", "--verify", "--quiet", "refs/heads/"+candBranch); err == nil {
			continue
		}
		branch = candBranch
		wtPath = candPath
		break
	}
	if branch == "" {
		return Worktree{}, errors.New("could not allocate a unique worktree branch name")
	}

	cmd := exec.Command("git", "-C", repoRoot, "worktree", "add", "-b", branch, wtPath, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		return Worktree{}, fmt.Errorf("git worktree add: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return Worktree{
		Path:   canonicalPath(wtPath),
		Branch: branch,
		Head:   head,
	}, nil
}

// RemoveWorktree removes a linked git worktree created by CreateWorktree.
func RemoveWorktree(repoRoot, wtPath string) error {
	cmd := exec.Command("git", "-C", repoRoot, "worktree", "remove", "--force", wtPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git worktree remove: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func sanitizeWorktreeSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "agent"
	}
	return out
}
