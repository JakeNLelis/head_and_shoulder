//go:build windows

package agent

import (
	"context"
	"strings"
	"testing"
)

func TestAttachTmuxWindows(t *testing.T) {
	// Auto-discovery on Windows is a no-op (watch-only for external agents).
	got, err := AttachTmux(context.Background(), t.TempDir(), nil, DefaultProfiles(), "", "")
	if err != nil || len(got) != 0 {
		t.Fatalf("auto AttachTmux on Windows = (%v, %v), want (nil, nil)", got, err)
	}
	// Explicit pane returns a plain-language unsupported error.
	_, err = AttachTmux(context.Background(), t.TempDir(), nil, DefaultProfiles(), "%1", "")
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "windows") {
		t.Fatalf("explicit AttachTmux on Windows err = %v, want Windows explanation", err)
	}
}
