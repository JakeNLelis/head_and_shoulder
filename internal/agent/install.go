package agent

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// ErrInstallDeclined is returned when an agent CLI is missing and the user
// declines the interactive installation prompt.
var ErrInstallDeclined = errors.New("installation declined by user")

// InstallRunner executes an OS-specific shell install command after explicit
// user confirmation. Passing nil uses the platform's standard shell.
type InstallRunner func(ctx context.Context, goos, command string, out io.Writer) error

// IsInstalled reports whether command can be resolved on PATH (or exists as an
// explicit path).
func IsInstalled(command string) bool {
	if strings.TrimSpace(command) == "" {
		return false
	}
	if strings.ContainsAny(command, `/\`) {
		st, err := os.Stat(command)
		return err == nil && !st.IsDir()
	}
	_, err := exec.LookPath(command)
	return err == nil
}

// InstallCommandForOS returns the configured install command for goos
// ("linux", "darwin", "windows"), or "" if none is configured.
func InstallCommandForOS(p Profile, goos string) string {
	switch goos {
	case "windows":
		return strings.TrimSpace(p.InstallWindows)
	case "darwin":
		return strings.TrimSpace(p.InstallDarwin)
	case "linux":
		return strings.TrimSpace(p.InstallLinux)
	default:
		return strings.TrimSpace(p.InstallLinux)
	}
}

// EnsureInstalled checks whether profile.Command is available on the device.
// If missing and an official install command is configured for the current OS,
// it shows the exact command and asks the user for explicit consent ([y/N]).
// Only when the user agrees ("y" or "yes") does it execute the installer.
func EnsureInstalled(ctx context.Context, p Profile, in io.Reader, out io.Writer, runner InstallRunner) error {
	return ensureInstalledForOS(ctx, p, runtime.GOOS, IsInstalled, in, out, runner)
}

func ensureInstalledForOS(
	ctx context.Context,
	p Profile,
	goos string,
	check func(string) bool,
	in io.Reader,
	out io.Writer,
	runner InstallRunner,
) error {
	if check(p.Command) {
		return nil
	}
	installCmd := InstallCommandForOS(p, goos)
	if installCmd == "" {
		return fmt.Errorf("%q (%s) is not installed on this device and no automatic installer is configured for %s; install it manually or set install_%s under [agents.%s] in config.toml",
			p.Name, p.Command, goos, goos, p.Name)
	}
	if out == nil {
		out = os.Stderr
	}
	if in == nil {
		return fmt.Errorf("%q (%s) is not installed; run:\n  %s", p.Name, p.Command, installCmd)
	}

	fmt.Fprintf(out, "\n%q (%s) was not found on this device.\n", p.Name, p.Command)
	fmt.Fprintf(out, "Official install command (%s):\n  %s\n", goos, installCmd)
	fmt.Fprintf(out, "Download and install %s now? [y/N]: ", p.Name)

	reader := bufio.NewReader(in)
	line, err := reader.ReadString('\n')
	if err != nil && len(line) == 0 {
		return ErrInstallDeclined
	}
	ans := strings.ToLower(strings.TrimSpace(line))
	if ans != "y" && ans != "yes" {
		return ErrInstallDeclined
	}

	if runner == nil {
		runner = defaultInstallRunner
	}
	fmt.Fprintf(out, "Installing %s...\n", p.Name)
	if err := runner(ctx, goos, installCmd, out); err != nil {
		return fmt.Errorf("install %s failed: %w", p.Name, err)
	}
	return nil
}

func defaultInstallRunner(ctx context.Context, goos, command string, out io.Writer) error {
	var cmd *exec.Cmd
	if goos == "windows" {
		shell := "powershell"
		if pwsh, err := exec.LookPath("pwsh"); err == nil {
			shell = pwsh
		}
		cmd = exec.CommandContext(ctx, shell, "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", command)
	} else {
		cmd = exec.CommandContext(ctx, "bash", "-c", command)
	}
	cmd.Stdout = out
	cmd.Stderr = out
	cmd.Stdin = os.Stdin
	return cmd.Run()
}
