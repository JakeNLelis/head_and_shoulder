//go:build windows

package agent

import (
	"context"
	"errors"
)

// AttachTmux is unsupported on Windows, where attaching to agents started
// outside head_and_shoulder is watch-only.
func AttachTmux(_ context.Context, _ string, _ []string, _ map[string]Profile, explicitPane, _ string) ([]Controlled, error) {
	if explicitPane != "" {
		return nil, errors.New("tmux control is only supported on Linux and macOS; on Windows external agents are watch-only")
	}
	return nil, nil
}
