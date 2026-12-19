package generic

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

var skipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	".venv":        true,
	"__pycache__":  true,
	"target":       true,
	".next":        true,
	".cache":       true,
}

// FSWatcher recursively watches a project directory with fsnotify and invokes
// onChange whenever a non-ignored file is created, written, renamed, or
// removed.
type FSWatcher struct {
	root     string
	w        *fsnotify.Watcher
	onChange func(path string, at time.Time)

	mu        sync.Mutex
	closed    bool
	lastEvent map[string]time.Time
	done      chan struct{}
}

// StartFSWatcher begins watching root recursively. Newly created subdirectories
// are automatically added to the watch set.
func StartFSWatcher(root string, onChange func(path string, at time.Time)) (*FSWatcher, error) {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	root = filepath.Clean(root)
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	fw := &FSWatcher{
		root:      root,
		w:         w,
		onChange:  onChange,
		lastEvent: map[string]time.Time{},
		done:      make(chan struct{}),
	}
	fw.addTree(root)
	go fw.loop()
	return fw, nil
}

func (fw *FSWatcher) addTree(dir string) {
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if path != dir && shouldSkipDir(d.Name()) {
			return filepath.SkipDir
		}
		_ = fw.w.Add(path)
		return nil
	})
}

func shouldSkipDir(name string) bool {
	if skipDirs[name] {
		return true
	}
	return strings.HasPrefix(name, ".") && name != "." && name != ".."
}

func (fw *FSWatcher) loop() {
	defer close(fw.done)
	for {
		select {
		case ev, ok := <-fw.w.Events:
			if !ok {
				return
			}
			if ev.Op&(fsnotify.Create|fsnotify.Write|fsnotify.Rename|fsnotify.Remove) == 0 {
				continue
			}
			p := filepath.Clean(ev.Name)
			if fw.isIgnoredPath(p) {
				continue
			}
			// If a new directory was created, add it to the watch tree.
			if ev.Op&fsnotify.Create != 0 {
				if st, err := os.Stat(p); err == nil && st.IsDir() {
					if !shouldSkipDir(filepath.Base(p)) {
						fw.addTree(p)
					}
					continue
				}
			}
			// Skip directory modification events.
			if st, err := os.Stat(p); err == nil && st.IsDir() {
				continue
			}
			now := time.Now()
			fw.mu.Lock()
			prev := fw.lastEvent[p]
			if now.Sub(prev) < 150*time.Millisecond {
				fw.mu.Unlock()
				continue
			}
			fw.lastEvent[p] = now
			fw.mu.Unlock()
			if fw.onChange != nil {
				fw.onChange(p, now)
			}
		case _, ok := <-fw.w.Errors:
			if !ok {
				return
			}
		}
	}
}

func (fw *FSWatcher) isIgnoredPath(p string) bool {
	rel, err := filepath.Rel(fw.root, p)
	if err != nil {
		return false
	}
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if skipDirs[seg] || (strings.HasPrefix(seg, ".") && seg != "." && seg != "..") {
			return true
		}
	}
	return false
}

// Close stops the filesystem watcher and waits for its goroutine to exit.
func (fw *FSWatcher) Close() error {
	fw.mu.Lock()
	if fw.closed {
		fw.mu.Unlock()
		return nil
	}
	fw.closed = true
	fw.mu.Unlock()
	err := fw.w.Close()
	<-fw.done
	return err
}
