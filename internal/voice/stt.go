package voice

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	// DefaultSTTBaseURL points to a local whisper.cpp server so audio never
	// leaves the machine by default.
	DefaultSTTBaseURL = "http://127.0.0.1:8178/v1"
	DefaultSTTModel   = "whisper-1"
)

// Transcriber turns WAV bytes into transcribed text.
type Transcriber interface {
	Transcribe(ctx context.Context, wav []byte) (string, error)
	IsRemote() bool
	RemoteHost() string
}

// STTConfig configures the OpenAI-compatible speech-to-text client.
type STTConfig struct {
	BaseURL     string
	Model       string
	Language    string
	AllowRemote bool
	APIKeyEnv   string
	Timeout     time.Duration
}

// STTClient posts recorded WAV audio to an OpenAI-compatible
// /v1/audio/transcriptions endpoint.
type STTClient struct {
	endpoint    string
	host        string
	remote      bool
	allowRemote bool
	model       string
	language    string
	apiKeyEnv   string
	httpClient  *http.Client
}

// NewSTTClient builds a validated STT client from cfg.
// Non-loopback endpoints are refused unless cfg.AllowRemote is true.
// Loopback endpoints ignore HTTP proxy environment variables and refuse
// redirects so local audio cannot be redirected off-machine.
func NewSTTClient(cfg STTConfig) (*STTClient, error) {
	base := strings.TrimSpace(cfg.BaseURL)
	if base == "" {
		base = DefaultSTTBaseURL
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid STT URL %q: expected http:// or https:// URL", base)
	}

	remote := !isLoopbackHost(u.Hostname())
	if remote && !cfg.AllowRemote {
		return nil, fmt.Errorf(
			"refusing to send audio to remote host %q without explicit opt-in; set allow_remote = true under [voice] in config.toml (or use local %s)",
			u.Host, DefaultSTTBaseURL,
		)
	}

	endpoint := buildTranscriptionEndpoint(u)
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = DefaultSTTModel
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	client := &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}
	if !remote {
		// Never proxy or redirect local loopback audio.
		transport.Proxy = nil
		client.CheckRedirect = func(*http.Request, []*http.Request) error {
			return errors.New("refusing redirect from local STT server")
		}
	}

	return &STTClient{
		endpoint:    endpoint,
		host:        u.Host,
		remote:      remote,
		allowRemote: cfg.AllowRemote,
		model:       model,
		language:    strings.TrimSpace(cfg.Language),
		apiKeyEnv:   strings.TrimSpace(cfg.APIKeyEnv),
		httpClient:  client,
	}, nil
}

// Endpoint returns the resolved POST URL.
func (c *STTClient) Endpoint() string { return c.endpoint }

// IsRemote reports whether this client sends audio off the local machine.
func (c *STTClient) IsRemote() bool { return c.remote }

// RemoteHost returns the host[:port] of the configured STT endpoint.
func (c *STTClient) RemoteHost() string { return c.host }

// Transcribe sends wav bytes to /v1/audio/transcriptions and returns the
// trimmed transcript text. Audio bytes and transcripts are never logged.
func (c *STTClient) Transcribe(ctx context.Context, wav []byte) (string, error) {
	if len(wav) == 0 {
		return "", errors.New("cannot transcribe empty audio")
	}
	if c.remote && !c.allowRemote {
		return "", fmt.Errorf("remote STT endpoint %q is not permitted", c.host)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	fw, err := mw.CreateFormFile("file", "audio.wav")
	if err != nil {
		return "", fmt.Errorf("prepare audio upload: %w", err)
	}
	if _, err := fw.Write(wav); err != nil {
		return "", fmt.Errorf("write audio payload: %w", err)
	}
	if c.model != "" {
		_ = mw.WriteField("model", c.model)
	}
	if c.language != "" {
		_ = mw.WriteField("language", c.language)
	}
	_ = mw.WriteField("response_format", "json")
	if err := mw.Close(); err != nil {
		return "", fmt.Errorf("finalize audio upload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, &body)
	if err != nil {
		return "", fmt.Errorf("build STT request: %w", err)
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	if c.remote && c.apiKeyEnv != "" {
		if key := strings.TrimSpace(os.Getenv(c.apiKeyEnv)); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", unreachableError(c.endpoint, c.remote)
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read STT response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("STT server returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(firstErrLine(string(respBody))))
	}

	text := parseTranscriptionBody(respBody)
	return strings.TrimSpace(text), nil
}

func parseTranscriptionBody(body []byte) string {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return ""
	}
	var payload struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(trimmed, &payload) == nil && payload.Text != "" {
		return payload.Text
	}
	if trimmed[0] == '{' {
		// Valid JSON with empty "text" means silence.
		var probe map[string]any
		if json.Unmarshal(trimmed, &probe) == nil {
			if s, ok := probe["text"].(string); ok {
				return s
			}
		}
	}
	return string(trimmed)
}

func buildTranscriptionEndpoint(base *url.URL) string {
	u := *base
	p := strings.TrimRight(u.Path, "/")
	switch {
	case strings.HasSuffix(p, "/audio/transcriptions"):
		u.Path = p
	case strings.HasSuffix(p, "/v1"):
		u.Path = p + "/audio/transcriptions"
	default:
		u.Path = p + "/v1/audio/transcriptions"
	}
	return u.String()
}

func isLoopbackHost(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func unreachableError(endpoint string, remote bool) error {
	if !remote {
		return fmt.Errorf(
			"cannot reach local STT server at %s — start whisper-server with: whisper-server --host 127.0.0.1 --port 8178 --inference-path /v1/audio/transcriptions -m <model.bin>",
			endpoint,
		)
	}
	return fmt.Errorf("cannot reach STT server at %s — check network connectivity and [voice].stt_url in config.toml", endpoint)
}
