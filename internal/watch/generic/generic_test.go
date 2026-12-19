package generic

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
)

func TestStripANSI(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"\x1b[32mOK\x1b[0m build", "OK build"},
		{"link \x1b]8;;https://example.com\x07click\x1b]8;;\x1b\\ here", "link click here"},
		{"\u009b31mred\u009b0m text", "red text"},
		{"\x1bPignored DCS\x1b\\kept", "kept"},
		{"spinner...\rDone!\r\nnext\r\n", "Done!\nnext\n"},
		{"a\x00b\x07c\x7fd", "abcd"},
		// Truncated / malformed escape sequences must never panic or hang.
		{"\x1b", ""},
		{"\x1b[", ""},
		{"\x1b[38;2;255", ""},
		{"\x1b]0;unterminated", ""},
		{"\x1bPunterminated", ""},
		{"ok\x1b[1;2\x1b[31mhi", "okhi"},
		{"bad utf8 \xff\xfe ok", "bad utf8  ok"},
	}
	for _, tc := range cases {
		if got := StripANSI(tc.in); got != tc.want {
			t.Errorf("StripANSI(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	// Randomized malformed input fuzz check: never panics or loops.
	rng := rand.New(rand.NewSource(42))
	alphabet := []byte{0x1b, '[', ']', 'P', '\\', 0x07, 0xc2, 0x9b, 0x9d, 0x9c, '\r', '\n', '\t', 0x00, 0x7f, 0xff, 'a', '1', ';', 'm'}
	for range 2000 {
		buf := make([]byte, rng.Intn(48))
		for j := range buf {
			buf[j] = alphabet[rng.Intn(len(alphabet))]
		}
		_ = StripANSI(string(buf))
	}
}

func TestTrackerOutputFileChangesAndIdleState(t *testing.T) {
	start := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	tr := NewTracker("pty:demo:1", "demo", "/proj", start)
	tr.SetIdleThreshold(5 * time.Second)

	// Freshly started, no output yet -> working (est.).
	st, act, detail := tr.State(start.Add(time.Second))
	if st != watch.Active || act != "working (est.)" || !strings.Contains(detail, "output + file changes") {
		t.Fatalf("initial state: %v %q %q", st, act, detail)
	}

	// Sanitized PTY output updates activity and stays working within threshold.
	tr.WriteOutput([]byte("\x1b[36mAnalyzing repo...\x1b[0m\r\nEditing "), start.Add(2*time.Second))
	tr.WriteOutput([]byte("main.go\r\n"), start.Add(3*time.Second))

	st, act, _ = tr.State(start.Add(5 * time.Second))
	if st != watch.Active || act != "working (est.)" {
		t.Fatalf("active state: %v %q", st, act)
	}

	// After idle threshold -> waiting (est.).
	st, act, detail = tr.State(start.Add(10 * time.Second))
	if st != watch.Waiting || act != "waiting (est.)" || !strings.Contains(detail, "quiet") {
		t.Fatalf("idle state: %v %q %q", st, act, detail)
	}

	// File change attributed as estimate.
	tr.RecordFileChange("/proj/main.go", start.Add(4*time.Second), true)
	// Duplicate within 250ms is deduplicated.
	tr.RecordFileChange("/proj/main.go", start.Add(4*time.Second+50*time.Millisecond), true)

	// Process exits -> done (est.).
	tr.SetRunning(false, start.Add(12*time.Second))
	wa := tr.Agent(start.Add(13 * time.Second))
	if !wa.Generic || !wa.TurnEnded || wa.Title != "output + file changes" {
		t.Fatalf("agent metadata: %+v", wa)
	}
	gotAct := wa.Activity(start.Add(13 * time.Second))
	if gotAct.Status != watch.Done || gotAct.Act != "done (est.)" {
		t.Fatalf("activity after exit: %+v", gotAct)
	}
	var says, edits int
	for _, e := range wa.Events {
		switch e.Kind {
		case watch.KindSay:
			says++
		case watch.KindEdit:
			edits++
			if !strings.Contains(e.Text, "est.") {
				t.Errorf("edit event should be marked estimate: %+v", e)
			}
		default:
			t.Errorf("generic watcher must not emit fake structured event kind %q", e.Kind)
		}
	}
	if says != 2 || edits != 1 {
		t.Fatalf("events: says=%d edits=%d all=%+v", says, edits, wa.Events)
	}
}

func TestFSWatcherDetectsFileChanges(t *testing.T) {
	dir := t.TempDir()
	// Create an ignored .git dir.
	gitDir := filepath.Join(dir, ".git")
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var seen []string
	fw, err := StartFSWatcher(dir, func(path string, at time.Time) {
		mu.Lock()
		seen = append(seen, filepath.Base(path))
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("StartFSWatcher: %v", err)
	}
	defer fw.Close()

	// Write inside .git (must be ignored) and write a real project file.
	_ = os.WriteFile(filepath.Join(gitDir, "HEAD"), []byte("ref: refs/heads/dev\n"), 0o644)
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package app\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		foundApp := false
		foundHead := false
		for _, name := range seen {
			if name == "app.go" {
				foundApp = true
			}
			if name == "HEAD" {
				foundHead = true
			}
		}
		mu.Unlock()
		if foundHead {
			t.Fatal("FSWatcher reported ignored .git/HEAD change")
		}
		if foundApp {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for app.go change; seen=%v", seen)
}
