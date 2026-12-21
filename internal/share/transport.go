package share

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

var adjectives = []string{
	"amber", "brisk", "cedar", "cobalt", "crisp", "ember", "fern", "flint",
	"harbor", "ivory", "jade", "linden", "maple", "misty", "moss", "nordic",
	"ochre", "pine", "quartz", "river", "sage", "silver", "slate", "solar",
}

var nouns = []string{
	"badger", "crane", "falcon", "finch", "fox", "heron", "ibis", "jay",
	"kestrel", "lark", "lynx", "marten", "osprey", "otter", "owl", "plover",
	"puma", "raven", "robin", "seal", "swift", "tern", "wren", "zebra",
}

// GenerateSessionName produces a memorable, URL-safe session identifier.
func GenerateSessionName() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	adj := adjectives[int(b[0])%len(adjectives)]
	noun := nouns[int(b[1])%len(nouns)]
	return fmt.Sprintf("%s-%s-%02x", adj, noun, b[2])
}

// GenerateToken produces a random 192-bit hex bearer token for TCP transports.
func GenerateToken() string {
	var b [24]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// ListenerInfo describes an active bound transport for a shared session.
type ListenerInfo struct {
	Via         ViaKind
	Session     string
	Listener    net.Listener
	SocketPath  string // non-empty for ViaUnix
	Addr        string // bound host:port for TCP transports
	TailcatAddr string // ephemeral tc... address for ViaTailcat
	DisplayURL  string // base URL for curl
	Token       string // required Bearer token on TCP/Tailcat transports (empty on Unix socket)
	CurlCmd     string // ready-to-paste curl command to read GET /
	SSHForward  string // ready-to-paste remote forward command (ssh -N -R or tailcat forward)
	RemoteCurl  string // curl command to run on the remote machine after forwarding
	closeExtra  func() error
}

// Close closes the listener, stops any helper tunnel process (such as tailcat),
// and removes any Unix socket file it created.
func (l *ListenerInfo) Close() error {
	var err error
	if l.closeExtra != nil {
		if cerr := l.closeExtra(); cerr != nil {
			err = cerr
		}
	}
	if l.Listener != nil {
		if lerr := l.Listener.Close(); lerr != nil && err == nil {
			err = lerr
		}
	}
	if l.SocketPath != "" {
		_ = os.Remove(l.SocketPath)
		_ = os.Remove(filepath.Dir(l.SocketPath))
	}
	return err
}

// SocketPathFor returns the local Unix domain socket path for session.
func SocketPathFor(session string) string {
	base, err := os.UserCacheDir()
	if err != nil || base == "" {
		base = os.TempDir()
	}
	return filepath.Join(base, "head_and_shoulder", "sessions", session, "sock")
}

// DefaultVia returns the most reliable default transport for the current OS:
// localhost on Windows (works across native PowerShell/CMD, WSL 2, Docker, and
// SSH -R without drive-letter colon issues) and unix socket on Linux/macOS.
func DefaultVia() ViaKind {
	if runtime.GOOS == "windows" {
		return ViaLocalhost
	}
	return ViaUnix
}

func localCurlBin() string {
	if runtime.GOOS == "windows" {
		return "curl.exe"
	}
	return "curl"
}

// Listen binds the requested transport and computes the exact curl & SSH
// reverse-forwarding commands for local and remote agents.
func Listen(via ViaKind, session string, port int) (*ListenerInfo, error) {
	if session == "" {
		session = GenerateSessionName()
	}
	if via == "" {
		via = DefaultVia()
	}
	curlBin := localCurlBin()
	switch via {
	case ViaUnix:
		sockPath := SocketPathFor(session)
		if err := os.MkdirAll(filepath.Dir(sockPath), 0o700); err != nil {
			return nil, fmt.Errorf("create socket directory: %w", err)
		}
		_ = os.Remove(sockPath)
		ln, err := net.Listen("unix", sockPath)
		if err != nil {
			return nil, fmt.Errorf("listen unix socket %s: %w", sockPath, err)
		}
		_ = os.Chmod(sockPath, 0o600)
		remoteSock := "/tmp/hs-" + session + ".sock"
		sshFwd := fmt.Sprintf("ssh -N -R %s:%s REMOTE", remoteSock, sockPath)
		if runtime.GOOS == "windows" {
			// OpenSSH -R cannot parse Windows drive-letter colons (C:\...) in
			// local socket paths; guide users to localhost for SSH forwarding.
			sshFwd = ""
		}
		return &ListenerInfo{
			Via:        ViaUnix,
			Session:    session,
			Listener:   ln,
			SocketPath: sockPath,
			DisplayURL: "http://hs",
			CurlCmd:    fmt.Sprintf("%s -s --unix-socket \"%s\" http://hs/", curlBin, sockPath),
			SSHForward: sshFwd,
			RemoteCurl: fmt.Sprintf("curl -s --unix-socket %s http://hs/", remoteSock),
		}, nil

	case ViaLocalhost:
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, fmt.Errorf("listen localhost %s: %w", addr, err)
		}
		bound := ln.Addr().String()
		_, p, _ := net.SplitHostPort(bound)
		tok := GenerateToken()
		baseURL := "http://" + bound
		return &ListenerInfo{
			Via:        ViaLocalhost,
			Session:    session,
			Listener:   ln,
			Addr:       bound,
			DisplayURL: baseURL,
			Token:      tok,
			CurlCmd:    fmt.Sprintf("%s -s -H \"Authorization: Bearer %s\" %s/", curlBin, tok, baseURL),
			SSHForward: fmt.Sprintf("ssh -N -R %s:127.0.0.1:%s REMOTE", p, p),
			RemoteCurl: fmt.Sprintf("curl -s -H \"Authorization: Bearer %s\" http://127.0.0.1:%s/", tok, p),
		}, nil

	case ViaAll:
		addr := fmt.Sprintf("0.0.0.0:%d", port)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, fmt.Errorf("listen all interfaces %s: %w", addr, err)
		}
		_, p, _ := net.SplitHostPort(ln.Addr().String())
		lanIP := detectLANIP()
		if lanIP == "" {
			lanIP = "127.0.0.1"
		}
		tok := GenerateToken()
		baseURL := fmt.Sprintf("http://%s:%s", lanIP, p)
		return &ListenerInfo{
			Via:        ViaAll,
			Session:    session,
			Listener:   ln,
			Addr:       ln.Addr().String(),
			DisplayURL: baseURL,
			Token:      tok,
			CurlCmd:    fmt.Sprintf("%s -s -H \"Authorization: Bearer %s\" %s/", curlBin, tok, baseURL),
			SSHForward: "",
			RemoteCurl: fmt.Sprintf("curl -s -H \"Authorization: Bearer %s\" %s/", tok, baseURL),
		}, nil

	case ViaTailscale:
		tsIP, err := detectTailscaleIP()
		if err != nil {
			return nil, err
		}
		addr := fmt.Sprintf("%s:%d", tsIP, port)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, fmt.Errorf("listen tailscale %s: %w", addr, err)
		}
		bound := ln.Addr().String()
		tok := GenerateToken()
		baseURL := "http://" + bound
		return &ListenerInfo{
			Via:        ViaTailscale,
			Session:    session,
			Listener:   ln,
			Addr:       bound,
			DisplayURL: baseURL,
			Token:      tok,
			CurlCmd:    fmt.Sprintf("%s -s -H \"Authorization: Bearer %s\" %s/", curlBin, tok, baseURL),
			SSHForward: "",
			RemoteCurl: fmt.Sprintf("curl -s -H \"Authorization: Bearer %s\" %s/", tok, baseURL),
		}, nil

	case ViaTailcat:
		addr := fmt.Sprintf("127.0.0.1:%d", port)
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, fmt.Errorf("listen local port for tailcat %s: %w", addr, err)
		}
		bound := ln.Addr().String()
		_, p, _ := net.SplitHostPort(bound)
		tcAddr, cleanup, err := tailcatStart(p)
		if err != nil {
			_ = ln.Close()
			return nil, err
		}
		tok := GenerateToken()
		baseURL := fmt.Sprintf("http://server.tailcat:%s", p)
		return &ListenerInfo{
			Via:         ViaTailcat,
			Session:     session,
			Listener:    ln,
			Addr:        bound,
			TailcatAddr: tcAddr,
			DisplayURL:  baseURL,
			Token:       tok,
			CurlCmd:     fmt.Sprintf("tailcat socks %s curl -s -H \"Authorization: Bearer %s\" %s/", tcAddr, tok, baseURL),
			SSHForward:  fmt.Sprintf("tailcat forward %s %s", tcAddr, p),
			RemoteCurl:  fmt.Sprintf("curl -s -H \"Authorization: Bearer %s\" http://127.0.0.1:%s/", tok, p),
			closeExtra:  cleanup,
		}, nil

	default:
		return nil, fmt.Errorf("unknown transport %q (choose unix, localhost, all, tailscale, or tailcat)", via)
	}
}

func detectLANIP() string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return ""
	}
	for _, a := range addrs {
		ipNet, ok := a.(*net.IPNet)
		if !ok || ipNet.IP.IsLoopback() {
			continue
		}
		v4 := ipNet.IP.To4()
		if v4 == nil {
			continue
		}
		// Skip link-local 169.254.x.x and Tailscale CGNAT 100.64.0.0/10 for LAN display.
		if v4[0] == 169 && v4[1] == 254 {
			continue
		}
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			continue
		}
		return v4.String()
	}
	return ""
}

func detectTailscaleIP() (string, error) {
	if p, err := exec.LookPath("tailscale"); err == nil {
		if out, err := exec.Command(p, "ip", "-4").Output(); err == nil {
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				ip := strings.TrimSpace(line)
				if net.ParseIP(ip) != nil {
					return ip, nil
				}
			}
		}
	}
	// Fallback: inspect local interfaces for Tailscale CGNAT (100.64.0.0/10).
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			if v4 := ipNet.IP.To4(); v4 != nil && v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
				return v4.String(), nil
			}
		}
	}
	return "", fmt.Errorf("Tailscale IPv4 not detected; start Tailscale or choose unix / localhost / all / tailcat")
}

// tailcatStart is overridable in tests.
var tailcatStart = startTailcatTunnel

func tailcatInstallHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "brew install tailcat (or go install github.com/tailscale/tailcat/cmd/tailcat@latest)"
	case "windows":
		return "scoop install tailcat (or go install github.com/tailscale/tailcat/cmd/tailcat@latest)"
	default:
		return "go install github.com/tailscale/tailcat/cmd/tailcat@latest (or download from https://github.com/tailscale/tailcat/releases)"
	}
}

// startTailcatTunnel launches `tailcat serve --key=new <port>` so every shared
// session gets a fresh single-use ephemeral WireGuard keypair and pre-shared
// key with no Tailscale account required.
func startTailcatTunnel(port string) (string, func() error, error) {
	bin, err := exec.LookPath("tailcat")
	if err != nil {
		return "", nil, fmt.Errorf("tailcat not found in PATH; install with: %s", tailcatInstallHint())
	}
	cmd := exec.Command(bin, "serve", "--key=new", port)
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", nil, fmt.Errorf("tailcat stderr pipe: %w", err)
	}
	cmd.Stdout = io.Discard
	if err := cmd.Start(); err != nil {
		return "", nil, fmt.Errorf("start tailcat: %w", err)
	}

	cleanup := func() error {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
		return nil
	}

	type result struct {
		addr string
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		sc := bufio.NewScanner(stderr)
		var lines []string
		found := false
		for sc.Scan() {
			line := sc.Text()
			if !found {
				if addr := parseTailcatAddr(line); addr != "" {
					found = true
					ch <- result{addr: addr}
				} else {
					lines = append(lines, line)
				}
			}
		}
		if !found {
			detail := strings.TrimSpace(strings.Join(lines, " | "))
			if detail == "" {
				detail = "tailcat exited without printing a listening address"
			}
			ch <- result{err: fmt.Errorf("tailcat failed to start: %s", detail)}
		}
	}()

	select {
	case res := <-ch:
		if res.err != nil {
			_ = cleanup()
			return "", nil, res.err
		}
		return res.addr, cleanup, nil
	case <-time.After(15 * time.Second):
		_ = cleanup()
		return "", nil, fmt.Errorf("timed out waiting for tailcat listening address (check network connectivity to DERP relays)")
	}
}

// parseTailcatAddr extracts a `tc...` address from a tailcat stderr status line
// such as `# 🐈 Server listening with new address: tc...`.
func parseTailcatAddr(line string) string {
	idx := strings.Index(line, ":")
	if idx < 0 {
		return ""
	}
	for _, field := range strings.Fields(line[idx+1:]) {
		tok := strings.Trim(field, " \t\r\n\"'.,;")
		if strings.HasPrefix(tok, "tc") && len(tok) >= 16 && isTailcatAddrChars(tok) {
			return tok
		}
	}
	return ""
}

func isTailcatAddrChars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}
