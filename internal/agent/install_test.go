package agent

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestEnsureInstalledAlreadyPresent(t *testing.T) {
	prof := DefaultProfiles()["codex"]
	ran := false
	err := ensureInstalledForOS(
		context.Background(), prof, "linux",
		func(string) bool { return true },
		strings.NewReader("n\n"), &bytes.Buffer{},
		func(context.Context, string, string, io.Writer) error { ran = true; return nil },
	)
	if err != nil || ran {
		t.Fatalf("err=%v ran=%v, want nil/false", err, ran)
	}
}

func TestEnsureInstalledDeclinedByDefaultAndNo(t *testing.T) {
	prof := DefaultProfiles()["codex"]
	for _, input := range []string{"\n", "n\n", "no\n", ""} {
		ran := false
		var out bytes.Buffer
		err := ensureInstalledForOS(
			context.Background(), prof, "windows",
			func(string) bool { return false },
			strings.NewReader(input), &out,
			func(context.Context, string, string, io.Writer) error { ran = true; return nil },
		)
		if !errors.Is(err, ErrInstallDeclined) || ran {
			t.Errorf("input=%q: err=%v ran=%v, want ErrInstallDeclined and ran=false", input, err, ran)
		}
		if !strings.Contains(out.String(), prof.InstallWindows) {
			t.Errorf("prompt did not show exact official command: %s", out.String())
		}
	}
}

func TestEnsureInstalledRunsOnlyWhenUserAgrees(t *testing.T) {
	prof := DefaultProfiles()["antigravity"]
	var gotOS, gotCmd string
	var out bytes.Buffer
	err := ensureInstalledForOS(
		context.Background(), prof, "darwin",
		func(string) bool { return false },
		strings.NewReader("y\n"), &out,
		func(_ context.Context, goos, cmd string, w io.Writer) error {
			gotOS, gotCmd = goos, cmd
			_, _ = io.WriteString(w, "installed ok\n")
			return nil
		},
	)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if gotOS != "darwin" || gotCmd != prof.InstallDarwin {
		t.Fatalf("runner got (%q, %q), want (darwin, %q)", gotOS, gotCmd, prof.InstallDarwin)
	}
}

func TestEnsureInstalledNoInstallerConfigured(t *testing.T) {
	prof := GenericProfile("custom-tool", nil)
	err := ensureInstalledForOS(
		context.Background(), prof, "linux",
		func(string) bool { return false },
		strings.NewReader("y\n"), &bytes.Buffer{},
		nil,
	)
	if err == nil || !strings.Contains(err.Error(), "no automatic installer") {
		t.Fatalf("err = %v, want plain-language no-installer error", err)
	}
}
