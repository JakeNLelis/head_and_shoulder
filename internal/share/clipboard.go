package share

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// CopyToClipboard copies text to the OS clipboard using native CLI utilities
// with zero cgo dependencies.
func CopyToClipboard(text string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbcopy")
	case "windows":
		cmd = exec.Command("clip.exe")
	default:
		switch {
		case hasCmd("wl-copy"):
			cmd = exec.Command("wl-copy")
		case hasCmd("xclip"):
			cmd = exec.Command("xclip", "-selection", "clipboard")
		case hasCmd("xsel"):
			cmd = exec.Command("xsel", "--clipboard", "--input")
		default:
			return fmt.Errorf("no clipboard tool found (install wl-copy, xclip, or xsel)")
		}
	}
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}

func hasCmd(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
