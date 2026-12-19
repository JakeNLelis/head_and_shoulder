//go:build darwin

package voice

import "errors"

func inputArgs(device string) ([]string, error) {
	if device == "" {
		device = ":0"
	}
	return []string{"-f", "avfoundation", "-i", device}, nil
}

func listDeviceArgs() ([]string, error) {
	return []string{"-hide_banner", "-list_devices", "true", "-f", "avfoundation", "-i", ""}, nil
}

func installFFmpegHint() string {
	return "ffmpeg is not installed or not on PATH. Install it with Homebrew (brew install ffmpeg) and try again."
}

var errDeviceHint = errors.New(`no microphone device configured; use ":0" or run "head_and_shoulder devices"`)
