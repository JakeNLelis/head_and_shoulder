//go:build !windows

package agent

import (
	"os/exec"
	"strings"
)

func prepareCommand(command string, args []string) (string, []string, error) {
	if !strings.ContainsRune(command, '/') {
		resolved, err := exec.LookPath(command)
		if err != nil {
			return "", nil, err
		}
		command = resolved
	}
	return command, args, nil
}
