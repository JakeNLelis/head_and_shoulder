package agent

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestParseResumeTemplate(t *testing.T) {
	cmd, args, err := ParseResumeTemplate(`myagent exec resume --last {text}`, `add tests; rm -rf / && $(whoami)`)
	if err != nil {
		t.Fatal(err)
	}
	if cmd != "myagent" {
		t.Fatalf("cmd = %q, want myagent", cmd)
	}
	want := []string{"exec", "resume", "--last", `add tests; rm -rf / && $(whoami)`}
	if !slices.Equal(args, want) {
		t.Fatalf("args = %#v, want %#v", args, want)
	}

	// Embedded placeholder and quoted template args.
	cmd, args, err = ParseResumeTemplate(`"path with spaces/cli" -p --msg="prefix:{text}"`, "hello world")
	if err != nil {
		t.Fatal(err)
	}
	if cmd != "path with spaces/cli" {
		t.Fatalf("cmd = %q", cmd)
	}
	want2 := []string{"-p", "--msg=prefix:hello world"}
	if !slices.Equal(args, want2) {
		t.Fatalf("args = %#v, want %#v", args, want2)
	}

	// Error cases.
	for _, bad := range []string{
		"",
		"   ",
		"myagent exec --last",
		`myagent "unterminated {text}`,
	} {
		if _, _, err := ParseResumeTemplate(bad, "hi"); err == nil {
			t.Errorf("ParseResumeTemplate(%q) unexpectedly succeeded", bad)
		}
	}
}

func TestResumeAgentLifecycleAndUnsupported(t *testing.T) {
	prof := GenericProfile("demo", nil)
	prof.ResumeCommand = `demo resume --last {text}`

	var mu sync.Mutex
	var gotDir, gotCmd string
	var gotArgs []string
	release := make(chan struct{})
	started := make(chan struct{})

	runner := func(ctx context.Context, dir, name string, args []string, out io.Writer) error {
		mu.Lock()
		gotDir, gotCmd, gotArgs = dir, name, append([]string(nil), args...)
		mu.Unlock()
		close(started)
		<-release
		_, _ = io.WriteString(out, "turn complete\n")
		return nil
	}

	dir := t.TempDir()
	a, err := StartResume(context.Background(), prof, ResumeOptions{Dir: dir, Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()

	if a.Tier() != 2 || a.Name() != "demo" || !a.Running() {
		t.Fatalf("unexpected state: tier=%d name=%q running=%v", a.Tier(), a.Name(), a.Running())
	}
	if err := a.Interrupt(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Interrupt err = %v, want ErrUnsupported", err)
	}
	if err := a.Approve(true); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("Approve err = %v, want ErrUnsupported", err)
	}

	if err := a.Send("fix parser bug"); err != nil {
		t.Fatalf("Send: %v", err)
	}
	<-started

	// Overlapping Send returns ErrBusy.
	if err := a.Send("second turn"); !errors.Is(err, ErrBusy) {
		t.Fatalf("overlapping Send err = %v, want ErrBusy", err)
	}
	close(release)

	deadline := time.Now().Add(2 * time.Second)
	for a.Busy() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if a.Busy() {
		t.Fatal("agent stayed busy after runner finished")
	}

	mu.Lock()
	if gotDir != dir || gotCmd != "demo" || !slices.Equal(gotArgs, []string{"resume", "--last", "fix parser bug"}) {
		t.Fatalf("runner got dir=%q cmd=%q args=%#v", gotDir, gotCmd, gotArgs)
	}
	mu.Unlock()

	if out := a.OutputSnapshot(); !strings.Contains(out, "turn complete") {
		t.Fatalf("OutputSnapshot = %q, want 'turn complete'", out)
	}

	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.Send("after close"); !errors.Is(err, ErrClosed) {
		t.Fatalf("Send after close = %v, want ErrClosed", err)
	}
}

func TestStartResumeRequiresTemplate(t *testing.T) {
	prof := GenericProfile("demo", nil)
	if _, err := StartResume(context.Background(), prof, ResumeOptions{}); err == nil {
		t.Fatal("expected error when resume_command is empty")
	}
}
