package ui

import (
	"path/filepath"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
)

// FileConflict records a file edited or modified by two or more agents in the
// same working tree.
type FileConflict struct {
	Path   string   // normalized path
	Rel    string   // display path relative to repo root
	Agents []string // sorted agent tags, e.g. ["A1", "A2"]
}

func normConflictPath(p string) string {
	if p == "" {
		return ""
	}
	clean := filepath.Clean(filepath.FromSlash(p))
	if r, err := filepath.EvalSymlinks(clean); err == nil {
		return r
	}
	return clean
}

// detectConflicts inspects every agent's edit events (across tier 1, tier 2,
// and tier 3) plus shell-attributed file changes and returns every file
// touched by two or more distinct agents.
func detectConflicts(
	agents []watch.Agent,
	tags []string,
	shell map[string]shellEdit,
	rel func(string) string,
) []FileConflict {
	byPath := map[string]map[string]bool{}
	rawPath := map[string]string{}

	add := func(file, tag string) {
		if file == "" || tag == "" {
			return
		}
		key := normConflictPath(file)
		if key == "" {
			return
		}
		if byPath[key] == nil {
			byPath[key] = map[string]bool{}
			rawPath[key] = file
		}
		byPath[key][tag] = true
	}

	for i := range agents {
		if i >= len(tags) {
			break
		}
		tag := tags[i]
		a := &agents[i]
		for j := range a.Events {
			e := &a.Events[j]
			if e.Kind == watch.KindEdit && e.File != "" {
				add(e.File, tag)
			}
		}
		if se, ok := shell[a.Key]; ok && se.file != "" {
			add(se.file, tag)
		}
	}

	var out []FileConflict
	for key, set := range byPath {
		if len(set) < 2 {
			continue
		}
		who := make([]string, 0, len(set))
		for t := range set {
			who = append(who, t)
		}
		sort.Strings(who)
		disp := rawPath[key]
		if rel != nil {
			disp = rel(disp)
		}
		out = append(out, FileConflict{
			Path:   key,
			Rel:    disp,
			Agents: who,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Rel != out[j].Rel {
			return out[i].Rel < out[j].Rel
		}
		return out[i].Path < out[j].Path
	})
	return out
}

// Conflicts returns the current list of detected file conflicts.
func (m *Model) Conflicts() []FileConflict {
	out := make([]FileConflict, len(m.conflicts))
	copy(out, m.conflicts)
	return out
}

// fileConflict returns the sorted tags of agents colliding on path, or nil.
func (m *Model) fileConflict(path string) []string {
	if path == "" || len(m.conflictByPath) == 0 {
		return nil
	}
	if tags, ok := m.conflictByPath[path]; ok {
		return tags
	}
	return m.conflictByPath[normConflictPath(path)]
}

// refreshConflicts recomputes file conflicts across all visible agents and
// flashes a warning when a new conflict appears after initial load.
func (m *Model) refreshConflicts(first bool) tea.Cmd {
	tags := make([]string, len(m.snap.Agents))
	for i := range m.snap.Agents {
		tags[i] = m.tag(i)
	}
	conflicts := detectConflicts(m.snap.Agents, tags, m.shell, m.rel)
	m.conflicts = conflicts
	m.conflictByPath = make(map[string][]string, len(conflicts))
	var newest *FileConflict
	active := make(map[string]bool, len(conflicts))
	for i := range conflicts {
		fc := &conflicts[i]
		m.conflictByPath[fc.Path] = fc.Agents
		active[fc.Path] = true
		sig := strings.Join(fc.Agents, ",")
		if m.alertedConflicts[fc.Path] != sig {
			m.alertedConflicts[fc.Path] = sig
			if !first {
				newest = fc
			}
		}
	}
	for k := range m.alertedConflicts {
		if !active[k] {
			delete(m.alertedConflicts, k)
		}
	}
	if newest != nil {
		return m.flashNote("⚠ conflict: "+newest.Rel+" touched by "+strings.Join(newest.Agents, ", "), m.theme.Del())
	}
	return nil
}

// agentBranch returns the git worktree branch for visible agent i when
// multiple worktrees are present or the agent is on a different branch than
// the primary repository.
func (m *Model) agentBranch(i int) string {
	if i < 0 || i >= len(m.snap.Agents) {
		return ""
	}
	dir := m.snap.Agents[i].Cwd
	if dir == "" {
		if c := m.ctrlFor(i); c != nil {
			dir = c.Dir()
		}
	}
	if dir == "" {
		return ""
	}
	br := m.repo.BranchFor(dir)
	if br == "" {
		return ""
	}
	if len(m.repo.State.Worktrees) > 1 || (m.repo.State.Branch != "" && br != m.repo.State.Branch) {
		return br
	}
	return ""
}
