// Package voice provides cross-platform toggle-to-talk audio capture using an
// ffmpeg subprocess (zero cgo) and transcription against an OpenAI-compatible
// /v1/audio/transcriptions endpoint (local whisper.cpp by default).
//
// Privacy: audio bytes and transcripts are never logged.
package voice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	// maxAudioBytes caps one recording in memory (~10 minutes of 16 kHz mono
	// 16-bit PCM WAV is ~19.2 MiB).
	maxAudioBytes = 24 << 20
	stopGrace     = 3 * time.Second
)

// Recorder captures microphone audio on demand (toggle start/stop).
type Recorder interface {
	Start(ctx context.Context) error
	Stop() ([]byte, error)
	Cancel()
	Recording() bool
}

// FFmpegRecorder captures 16 kHz mono WAV audio from the microphone via an
// ffmpeg subprocess. Stopping writes "q" to ffmpeg's stdin so the WAV header
// finalizes cleanly across Linux, macOS, and Windows.
type FFmpegRecorder struct {
	Device string
	Binary string // defaults to "ffmpeg"

	mu        sync.Mutex
	recording bool
	cmd       *exec.Cmd
	stdin     io.WriteCloser
	wavBuf    bytes.Buffer
	errBuf    bytes.Buffer
	readDone  chan struct{}
	waitDone  chan error
}

// NewFFmpegRecorder creates a recorder configured for device.
func NewFFmpegRecorder(device string) *FFmpegRecorder {
	return &FFmpegRecorder{
		Device: device,
		Binary: "ffmpeg",
	}
}

// BuildArgs returns the full ffmpeg argument slice for capturing 16 kHz mono
// WAV audio to stdout on the current OS.
func BuildArgs(device string) ([]string, error) {
	in, err := inputArgs(device)
	if err != nil {
		return nil, err
	}
	args := []string{"-hide_banner", "-loglevel", "error"}
	args = append(args, in...)
	args = append(args, "-ac", "1", "-ar", "16000", "-f", "wav", "pipe:1")
	return args, nil
}

// Recording reports whether audio capture is currently active.
func (r *FFmpegRecorder) Recording() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.recording
}

// Start launches ffmpeg to begin recording audio to an in-memory WAV buffer.
func (r *FFmpegRecorder) Start(ctx context.Context) error {
	r.mu.Lock()
	if r.recording {
		r.mu.Unlock()
		return errors.New("already recording")
	}
	r.mu.Unlock()

	bin := r.Binary
	if bin == "" {
		bin = "ffmpeg"
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		return errors.New(installFFmpegHint())
	}

	args, err := BuildArgs(r.Device)
	if err != nil {
		return err
	}

	cmd := exec.CommandContext(ctx, path, args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("open ffmpeg stdin: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Errorf("open ffmpeg stdout: %w", err)
	}

	r.mu.Lock()
	r.wavBuf.Reset()
	r.errBuf.Reset()
	cmd.Stderr = &r.errBuf
	if err := cmd.Start(); err != nil {
		r.mu.Unlock()
		_ = stdin.Close()
		return fmt.Errorf("could not start ffmpeg: %v", err)
	}

	readDone := make(chan struct{})
	waitDone := make(chan error, 1)
	r.cmd = cmd
	r.stdin = stdin
	r.readDone = readDone
	r.waitDone = waitDone
	r.recording = true
	r.mu.Unlock()

	go func() {
		defer close(readDone)
		_, _ = io.Copy(&r.wavBuf, io.LimitReader(stdout, maxAudioBytes))
	}()
	go func() {
		waitDone <- cmd.Wait()
	}()
	return nil
}

// Stop finalizes recording by sending "q" to ffmpeg's stdin and returns the
// captured WAV bytes.
func (r *FFmpegRecorder) Stop() ([]byte, error) {
	r.mu.Lock()
	if !r.recording {
		r.mu.Unlock()
		return nil, errors.New("not recording")
	}
	cmd := r.cmd
	stdin := r.stdin
	readDone := r.readDone
	waitDone := r.waitDone
	r.recording = false
	r.cmd = nil
	r.stdin = nil
	r.mu.Unlock()

	// Ask ffmpeg to flush and finalize the WAV header cleanly.
	if stdin != nil {
		_, _ = io.WriteString(stdin, "q\n")
		_ = stdin.Close()
	}

	var waitErr error
	select {
	case waitErr = <-waitDone:
	case <-time.After(stopGrace):
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		waitErr = <-waitDone
	}
	<-readDone

	r.mu.Lock()
	data := append([]byte(nil), r.wavBuf.Bytes()...)
	stderr := strings.TrimSpace(r.errBuf.String())
	r.wavBuf.Reset()
	r.errBuf.Reset()
	r.mu.Unlock()

	if len(data) == 0 {
		if stderr != "" {
			return nil, fmt.Errorf("ffmpeg recorded no audio: %s", firstErrLine(stderr))
		}
		if waitErr != nil {
			return nil, fmt.Errorf("ffmpeg stopped with an error: %v", waitErr)
		}
		return nil, errors.New("no audio was captured; check your microphone device with 'head_and_shoulder devices'")
	}
	return data, nil
}

// Cancel aborts an in-progress recording and discards captured audio.
func (r *FFmpegRecorder) Cancel() {
	r.mu.Lock()
	if !r.recording {
		r.mu.Unlock()
		return
	}
	cmd := r.cmd
	stdin := r.stdin
	readDone := r.readDone
	waitDone := r.waitDone
	r.recording = false
	r.cmd = nil
	r.stdin = nil
	r.mu.Unlock()

	if stdin != nil {
		_, _ = io.WriteString(stdin, "q\n")
		_ = stdin.Close()
	}
	select {
	case <-waitDone:
	case <-time.After(500 * time.Millisecond):
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-waitDone
	}
	<-readDone

	r.mu.Lock()
	r.wavBuf.Reset()
	r.errBuf.Reset()
	r.mu.Unlock()
}

func firstErrLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l != "" {
			return l
		}
	}
	return s
}

// ListDevices runs the OS-appropriate ffmpeg device-listing command and returns
// its output. If ffmpeg is not installed, it returns a plain-language fix.
func ListDevices(ctx context.Context, binary string) (string, error) {
	if binary == "" {
		binary = "ffmpeg"
	}
	path, err := exec.LookPath(binary)
	if err != nil {
		return "", errors.New(installFFmpegHint())
	}
	args, err := listDeviceArgs()
	if err != nil {
		return "", err
	}
	cmd := exec.CommandContext(ctx, path, args...)
	out, _ := cmd.CombinedOutput() // ffmpeg exits non-zero for -i dummy / -i "" even on success
	text := strings.TrimSpace(string(out))
	if text == "" {
		return "", errors.New("ffmpeg returned no audio device list")
	}
	return text, nil
}

var _ = errDeviceHint
