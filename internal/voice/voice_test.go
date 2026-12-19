package voice

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestBuildArgsPerOS(t *testing.T) {
	switch runtime.GOOS {
	case "windows":
		if _, err := BuildArgs(""); err == nil || !strings.Contains(err.Error(), "devices") {
			t.Fatalf("expected missing Windows device hint, got %v", err)
		}
		args, err := BuildArgs("Microphone (USB)")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(args, "dshow") || !slices.Contains(args, "audio=Microphone (USB)") || !slices.Contains(args, "pipe:1") {
			t.Fatalf("windows args = %v", args)
		}
	case "darwin":
		args, err := BuildArgs("")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(args, "avfoundation") || !slices.Contains(args, ":0") || !slices.Contains(args, "16000") {
			t.Fatalf("darwin args = %v", args)
		}
	case "linux":
		args, err := BuildArgs("")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(args, "pulse") || !slices.Contains(args, "default") || !slices.Contains(args, "16000") {
			t.Fatalf("linux args = %v", args)
		}
	}
}

func TestMissingFFmpegPlainLanguageError(t *testing.T) {
	rec := NewFFmpegRecorder("test-mic")
	rec.Binary = "definitely-nonexistent-ffmpeg-binary-xyz"
	err := rec.Start(context.Background())
	if err == nil || !strings.Contains(err.Error(), "ffmpeg is not installed") {
		t.Fatalf("expected plain-language missing ffmpeg error, got %v", err)
	}
	if _, err := ListDevices(context.Background(), "definitely-nonexistent-ffmpeg-binary-xyz"); err == nil || !strings.Contains(err.Error(), "ffmpeg is not installed") {
		t.Fatalf("expected plain-language ListDevices error, got %v", err)
	}
}

func TestSTTClientAgainstFakeServer(t *testing.T) {
	var gotPath, gotModel, gotLang, gotFileName string
	var gotAudio []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotModel = r.FormValue("model")
		gotLang = r.FormValue("language")
		f, hdr, err := r.FormFile("file")
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		defer f.Close()
		gotFileName = hdr.Filename
		gotAudio, _ = io.ReadAll(f)

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"text": "  A2, add tests for the parser  "}`))
	}))
	defer srv.Close()

	client, err := NewSTTClient(STTConfig{
		BaseURL:  srv.URL + "/v1",
		Model:    "whisper-1",
		Language: "en",
	})
	if err != nil {
		t.Fatal(err)
	}
	if client.IsRemote() {
		t.Fatal("httptest loopback server should not be treated as remote")
	}

	wav := []byte("RIFF\x24\x00\x00\x00WAVEfmt ")
	text, err := client.Transcribe(context.Background(), wav)
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if text != "A2, add tests for the parser" {
		t.Fatalf("text = %q", text)
	}
	if gotPath != "/v1/audio/transcriptions" {
		t.Fatalf("path = %q, want /v1/audio/transcriptions", gotPath)
	}
	if gotModel != "whisper-1" || gotLang != "en" || gotFileName != "audio.wav" {
		t.Fatalf("fields: model=%q lang=%q file=%q", gotModel, gotLang, gotFileName)
	}
	if !bytes.Equal(gotAudio, wav) {
		t.Fatalf("audio bytes mismatch")
	}
}

func TestSTTClientRemoteOptInAndLocalRedirectRefusal(t *testing.T) {
	// Remote endpoint refused without AllowRemote.
	if _, err := NewSTTClient(STTConfig{BaseURL: "https://api.example.com/v1"}); err == nil || !strings.Contains(err.Error(), "allow_remote") {
		t.Fatalf("expected remote opt-in refusal, got %v", err)
	}

	// Remote endpoint allowed with explicit opt-in.
	c, err := NewSTTClient(STTConfig{BaseURL: "https://api.example.com/v1", AllowRemote: true})
	if err != nil {
		t.Fatal(err)
	}
	if !c.IsRemote() || c.RemoteHost() != "api.example.com" {
		t.Fatalf("remote=%v host=%q", c.IsRemote(), c.RemoteHost())
	}

	// Local loopback server refuses redirects so audio cannot be exfiltrated.
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://evil.example.com/steal", http.StatusFound)
	}))
	defer redir.Close()

	localClient, err := NewSTTClient(STTConfig{BaseURL: redir.URL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := localClient.Transcribe(context.Background(), []byte("RIFFWAVE")); err == nil {
		t.Fatal("expected redirect refusal for local loopback STT client")
	}

	// Unreachable local server gives plain-language whisper-server start command.
	dead := httptest.NewServer(http.NotFoundHandler())
	deadURL := dead.URL
	dead.Close()

	deadClient, err := NewSTTClient(STTConfig{BaseURL: deadURL + "/v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := deadClient.Transcribe(context.Background(), []byte("RIFFWAVE")); err == nil || !strings.Contains(err.Error(), "whisper-server") {
		t.Fatalf("expected plain-language whisper-server hint, got %v", err)
	}
}
