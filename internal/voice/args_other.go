//go:build !linux && !darwin && !windows

package voice

import "errors"

func inputArgs(device string) ([]string, error) {
	return nil, errors.New("voice capture is not supported on this operating system")
}

func listDeviceArgs() ([]string, error) {
	return nil, errors.New("listing audio devices is not supported on this operating system")
}

func installFFmpegHint() string {
	return "ffmpeg is not installed or not on PATH."
}

var errDeviceHint = errors.New("voice capture is not supported on this operating system")
