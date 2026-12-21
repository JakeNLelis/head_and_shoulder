package share

import (
	"context"
	"net"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// These tests exercise every transport end-to-end with the system curl
// binary, exactly the way a local or remote coding agent connects. They run
// on Linux, macOS, and Windows CI (all ship a curl with UnixSockets support)
// and skip only when curl is genuinely unavailable.

func requireCurl(t *testing.T) string {
	t.Helper()
	name := "curl"
	if runtime.GOOS == "windows" {
		name = "curl.exe"
	}
	p, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("%s not found in PATH", name)
	}
	return p
}

func runCurl(t *testing.T, curl string, args ...string) (string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	full := append([]string{"-s", "--max-time", "10", "-w", "\n%{http_code}"}, args...)
	out, err := exec.CommandContext(ctx, curl, full...).CombinedOutput()
	if err != nil {
		t.Fatalf("curl %v failed: %v\n%s", args, err, out)
	}
	s := strings.TrimRight(string(out), "\r\n")
	idx := strings.LastIndex(s, "\n")
	if idx < 0 {
		t.Fatalf("unexpected curl output: %q", s)
	}
	code := 0
	for _, c := range strings.TrimSpace(s[idx+1:]) {
		code = code*10 + int(c-'0')
	}
	return s[:idx], code
}

// splitCurlCmd turns one of our generated `curl ...` snippets into argv,
// honoring double quotes, so tests prove the exact text we print works.
func splitCurlCmd(t *testing.T, cmd string) []string {
	t.Helper()
	var args []string
	var cur strings.Builder
	inQ := false
	has := false
	for _, r := range cmd {
		switch {
		case r == '"':
			inQ = !inQ
			has = true
		case (r == ' ' || r == '\t') && !inQ:
			if has {
				args = append(args, cur.String())
				cur.Reset()
				has = false
			}
		default:
			cur.WriteRune(r)
			has = true
		}
	}
	if has {
		args = append(args, cur.String())
	}
	if len(args) == 0 || (args[0] != "curl" && args[0] != "curl.exe") {
		t.Fatalf("generated command does not start with curl/curl.exe: %q", cmd)
	}
	return args[1:]
}

func TestLiveCurlUnixSocket(t *testing.T) {
	curl := requireCurl(t)
	info, err := Listen(ViaUnix, "live-unix", 0)
	if err != nil {
		t.Fatalf("Listen(ViaUnix): %v", err)
	}
	ft := &fakeTerm{screen: "live screen ok\n"}
	srv, err := NewServer(info, ft, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// 1. The exact command we print for agents must work verbatim.
	args := splitCurlCmd(t, info.CurlCmd)
	body, code := runCurl(t, curl, args[1:]...) // drop leading -s (runCurl adds its own)
	if code != 200 || !strings.Contains(body, "Head & Shoulder Shared Session") {
		t.Fatalf("printed CurlCmd failed: code=%d body=%q cmd=%q", code, body, info.CurlCmd)
	}

	// 2. Read + write endpoints over the socket.
	body, code = runCurl(t, curl, "--unix-socket", info.SocketPath, "http://hs/screen")
	if code != 200 || strings.TrimSpace(body) != "live screen ok" {
		t.Fatalf("GET /screen code=%d body=%q", code, body)
	}
	_, code = runCurl(t, curl, "--unix-socket", info.SocketPath,
		"-X", "POST", "-H", "Content-Type: application/json",
		"-d", `{"text":"echo hi"}`, "http://hs/send")
	if code != 200 || len(ft.sent) != 1 || ft.sent[0] != "echo hi" {
		t.Fatalf("POST /send code=%d sent=%#v", code, ft.sent)
	}

	// 3. Read-only kill-switch is enforced for real clients.
	srv.SetReadOnly(true)
	_, code = runCurl(t, curl, "--unix-socket", info.SocketPath, "-X", "POST", "-d", `{"text":"rm"}`, "http://hs/send")
	if code != http.StatusForbidden {
		t.Fatalf("read-only POST code=%d, want 403", code)
	}

	// 4. Internal self-health-check passes on live socket.
	if err := verifyServerReachable(context.Background(), info); err != nil {
		t.Fatalf("verifyServerReachable(unix): %v", err)
	}
	// 5. AgentPrompt must not include a placeholder REMOTE SSH command that confuses agents.
	if strings.Contains(srv.AgentPrompt(), "REMOTE") {
		t.Fatalf("AgentPrompt should not contain REMOTE placeholder: %q", srv.AgentPrompt())
	}
}

func TestDefaultViaForOS(t *testing.T) {
	got := DefaultVia()
	if runtime.GOOS == "windows" && got != ViaLocalhost {
		t.Fatalf("DefaultVia() on Windows = %q, want localhost", got)
	}
	if runtime.GOOS != "windows" && got != ViaUnix {
		t.Fatalf("DefaultVia() on %s = %q, want unix", runtime.GOOS, got)
	}
}

func TestLiveCurlLocalhostBearer(t *testing.T) {
	curl := requireCurl(t)
	info, err := Listen(ViaLocalhost, "live-local", 0)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(info, &fakeTerm{screen: "ok"}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	args := splitCurlCmd(t, info.CurlCmd)
	body, code := runCurl(t, curl, args[1:]...)
	if code != 200 || !strings.Contains(body, "Head & Shoulder Shared Session") {
		t.Fatalf("printed CurlCmd failed: code=%d body=%q cmd=%q", code, body, info.CurlCmd)
	}
	_, code = runCurl(t, curl, info.DisplayURL+"/status")
	if code != http.StatusUnauthorized {
		t.Fatalf("no-token code=%d, want 401", code)
	}
}

func TestLiveCurlAllInterfaces(t *testing.T) {
	curl := requireCurl(t)
	info, err := Listen(ViaAll, "live-all", 0)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(info, &fakeTerm{screen: "ok"}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// Printed LAN URL must be reachable.
	args := splitCurlCmd(t, info.CurlCmd)
	body, code := runCurl(t, curl, args[1:]...)
	if code != 200 || !strings.Contains(body, "Head & Shoulder Shared Session") {
		t.Fatalf("printed LAN CurlCmd failed: code=%d body=%q cmd=%q", code, body, info.CurlCmd)
	}
	// Loopback must also work when binding 0.0.0.0.
	_, port, _ := net.SplitHostPort(info.Addr)
	_, code = runCurl(t, curl, "-H", "Authorization: Bearer "+info.Token, "http://127.0.0.1:"+port+"/status")
	if code != 200 {
		t.Fatalf("loopback on all-interfaces code=%d", code)
	}
}

// TestLiveTailcat runs a real tailcat tunnel (DERP + WireGuard) when the
// tailcat CLI is installed and HS_LIVE_TAILCAT=1 (enabled in CI).
func TestLiveTailcat(t *testing.T) {
	if os.Getenv("HS_LIVE_TAILCAT") != "1" {
		t.Skip("set HS_LIVE_TAILCAT=1 to run the live tailcat tunnel test")
	}
	curl := requireCurl(t)
	tc, err := exec.LookPath("tailcat")
	if err != nil {
		t.Skip("tailcat not installed")
	}
	info, err := Listen(ViaTailcat, "live-tailcat", 0)
	if err != nil {
		t.Fatalf("Listen(ViaTailcat): %v", err)
	}
	srv, err := NewServer(info, &fakeTerm{screen: "tailcat live ok"}, nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	// Exactly what we print: tailcat socks <addr> curl -s -H "Authorization: Bearer <tok>" http://server.tailcat:<port>/
	var lastOut []byte
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		out, err := exec.CommandContext(ctx, tc, "socks", info.TailcatAddr, curl, "-s", "--max-time", "20",
			"-H", "Authorization: Bearer "+info.Token, info.DisplayURL+"/screen").CombinedOutput()
		cancel()
		lastOut = out
		if err == nil && strings.Contains(string(out), "tailcat live ok") {
			return
		}
		time.Sleep(2 * time.Second)
	}
	t.Fatalf("tailcat socks curl never reached the session: %s", lastOut)
}
