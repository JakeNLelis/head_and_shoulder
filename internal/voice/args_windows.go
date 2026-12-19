//go:build windows

package voice

import (
	"errors"
	"strings"
)

func inputArgs(device string) ([]string, error) {
	device = strings.TrimSpace(device)
	if device == "" {
		return nil, errDeviceHint
	}
	if !strings.HasPrefix(strings.ToLower(device), "audio=") {
		device = "audio=" + device
	}
	return []string{"-f", "dshow", "-i", device}, nil
}

func listDeviceArgs() ([]string, error) {
	return []string{"-hide_banner", "-list_devices", "true", "-f", "dshow", "-i", "dummy"}, nil
}

func installFFmpegHint() string {
	return "ffmpeg is not installed or not on PATH. Install it (for example: winget install Gyan.FFmpeg) and restart your terminal."
}

var errDeviceHint = errors.New(`Windows requires an explicit microphone name. Run "head_and_shoulder devices" and set device = "<name>" under [voice] in config.toml.`)
