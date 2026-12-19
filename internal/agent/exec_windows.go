//go:build windows

package agent

import (
	"os/exec"
	"path/filepath"
	"strings"
)

func prepareCommand(command string, args []string) (string, []string, error) {
	if !strings.ContainsAny(command, `/\`) {
		resolved, err := exec.LookPath(command)
		if err != nil {
			return "", nil, err
		}
		command = resolved
	}
	ext := strings.ToLower(filepath.Ext(command))
	if ext == ".cmd" || ext == ".bat" {
		comspec, err := exec.LookPath("cmd.exe")
		if err != nil {
			comspec = "cmd.exe"
		}
		wrapped := make([]string, 0, len(args)+2)
		wrapped = append(wrapped, "/c", command)
		wrapped = append(wrapped, args...)
		return comspec, wrapped, nil
	}
	return command, args, nil
}
