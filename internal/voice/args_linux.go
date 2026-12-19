//go:build linux

package voice

import "errors"

func inputArgs(device string) ([]string, error) {
	if device == "" {
		device = "default"
	}
	return []string{"-f", "pulse", "-i", device}, nil
}

func listDeviceArgs() ([]string, error) {
	return []string{"-hide_banner", "-sources", "pulse"}, nil
}

func installFFmpegHint() string {
	return "ffmpeg is not installed or not on PATH. Install it (for example: sudo apt install ffmpeg) and try again."
}

var errDeviceHint = errors.New(`no microphone device configured; leave device = "default" or run "head_and_shoulder devices"`)
