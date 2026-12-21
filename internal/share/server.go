package share

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const maxAuditEvents = 200

// Server exposes a single isolated terminal or browser target over a bound
// ListenerInfo with live read-only enforcement and real-time audit logging.
type Server struct {
	info     *ListenerInfo
	terminal TerminalTarget
	browser  BrowserTarget
	readOnly atomic.Bool

	httpSrv *http.Server

	mu         sync.RWMutex
	events     []Event
	onEvent    func(Event)
	closed     bool
	nextSeq    int64
	queue      []Instruction
	history    []Instruction
	notify     chan struct{}
	lastReply  string
	waiters    atomic.Int32
}

// NewServer creates an isolated sharing HTTP server bound to info for either
// a TerminalTarget or a BrowserTarget (exactly one must be non-nil).
func NewServer(info *ListenerInfo, term TerminalTarget, browser BrowserTarget, readOnly bool, onEvent func(Event)) (*Server, error) {
	if info == nil || info.Listener == nil {
		return nil, fmt.Errorf("listener info is required")
	}
	if (term == nil) == (browser == nil) {
		return nil, fmt.Errorf("provide exactly one share target (terminal or browser)")
	}
	s := &Server{
		info:     info,
		terminal: term,
		browser:  browser,
		onEvent:  onEvent,
		notify:   make(chan struct{}),
	}
	s.readOnly.Store(readOnly)

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleRoot)
	mux.HandleFunc("/status", s.handleStatus)
	mux.HandleFunc("/next", s.handleNext)
	mux.HandleFunc("/instructions", s.handleInstructions)
	mux.HandleFunc("/reply", s.handleReply)
	if term != nil {
		mux.HandleFunc("/screen", s.handleScreen)
		mux.HandleFunc("/send", s.handleSend)
		mux.HandleFunc("/interrupt", s.handleInterrupt)
	} else {
		mux.HandleFunc("/tabs", s.handleTabs)
		mux.HandleFunc("/snapshot", s.handleSnapshot)
		mux.HandleFunc("/text", s.handleText)
		mux.HandleFunc("/screenshot", s.handleScreenshot)
		mux.HandleFunc("/open", s.handleOpen)
		mux.HandleFunc("/navigate", s.handleNavigate)
		mux.HandleFunc("/click", s.handleClick)
		mux.HandleFunc("/type", s.handleType)
		mux.HandleFunc("/press", s.handlePress)
		mux.HandleFunc("/scroll", s.handleScroll)
		mux.HandleFunc("/select", s.handleSelect)
		mux.HandleFunc("/eval", s.handleEval)
		mux.HandleFunc("/close", s.handleCloseTab)
	}

	s.httpSrv = &http.Server{
		Handler:           s.authMiddleware(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = s.httpSrv.Serve(info.Listener)
	}()
	return s, nil
}

func (s *Server) Info() *ListenerInfo { return s.info }
func (s *Server) ReadOnly() bool      { return s.readOnly.Load() }
func (s *Server) SetReadOnly(ro bool) { s.readOnly.Store(ro) }

func (s *Server) TargetLabel() string {
	if s.terminal != nil {
		return s.terminal.Label()
	}
	return s.browser.Label()
}

func (s *Server) Events() []Event {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Event, len(s.events))
	copy(out, s.events)
	return out
}

// RemoteListening reports whether at least one remote agent is currently
// long-polling GET /next for voice or typed instructions.
func (s *Server) RemoteListening() bool { return s.waiters.Load() > 0 }

// PendingInstructions returns the number of queued voice/text instructions
// waiting to be fetched via GET /next.
func (s *Server) PendingInstructions() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.queue)
}

// LastReply returns the most recent status reply posted by the agent to POST /reply.
func (s *Server) LastReply() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.lastReply
}

// EnqueueInstruction queues a voice or typed user command for any connected
// remote agent polling GET /next, waking waiters immediately.
func (s *Server) EnqueueInstruction(text string, fromVoice bool) Instruction {
	src := "text"
	if fromVoice {
		src = "voice"
	}
	s.mu.Lock()
	s.nextSeq++
	inst := Instruction{
		ID:     s.nextSeq,
		Source: src,
		Text:   text,
		Time:   time.Now(),
	}
	s.queue = append(s.queue, inst)
	s.history = append(s.history, inst)
	if len(s.history) > 100 {
		s.history = append([]Instruction(nil), s.history[len(s.history)-100:]...)
	}
	ch := s.notify
	s.notify = make(chan struct{})
	s.mu.Unlock()
	close(ch)

	preview := strings.ReplaceAll(strings.TrimSpace(text), "\n", " ")
	if len(preview) > 64 {
		preview = preview[:64] + "…"
	}
	s.record("USER", "/next", http.StatusOK, fmt.Sprintf("[%s #%d] %s", src, inst.ID, preview), false)
	return inst
}

// SignalEmergencyStop locks the shared session to READ-ONLY, discards any
// queued commands, and wakes any polling remote agent with a Stop instruction.
func (s *Server) SignalEmergencyStop() {
	s.SetReadOnly(true)
	s.mu.Lock()
	s.nextSeq++
	stopInst := Instruction{
		ID:     s.nextSeq,
		Source: "stop",
		Text:   "EMERGENCY STOP: halt your current action immediately.",
		Stop:   true,
		Time:   time.Now(),
	}
	s.queue = []Instruction{stopInst}
	s.history = append(s.history, stopInst)
	ch := s.notify
	s.notify = make(chan struct{})
	s.mu.Unlock()
	close(ch)
	s.record("STOP", "/next", http.StatusOK, "EMERGENCY STOP sent + session locked READ-ONLY", true)
}

func (s *Server) record(method, path string, status int, detail string, blocked bool) {
	ev := Event{
		Time:    time.Now(),
		Method:  method,
		Path:    path,
		Status:  status,
		Detail:  detail,
		Blocked: blocked,
	}
	s.mu.Lock()
	s.events = append(s.events, ev)
	if len(s.events) > maxAuditEvents {
		s.events = append([]Event(nil), s.events[len(s.events)-maxAuditEvents:]...)
	}
	cb := s.onEvent
	s.mu.Unlock()
	if cb != nil {
		cb(ev)
	}
}

// AgentPrompt returns the concise connection instruction to paste into any
// coding agent (local or remote). It intentionally omits host-side `ssh -N -R
// ... REMOTE` commands (which are shown in the TUI for the human) so agents
// never get tricked into trying to run SSH with a placeholder host.
func (s *Server) AgentPrompt() string {
	mode := "read-write"
	if s.ReadOnly() {
		mode = "read-only"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "You are connected to an isolated Head & Shoulder (%s) session: %s (%s).\n", s.TargetLabel(), s.info.Session, mode)
	if s.info.Via == ViaTailcat {
		fmt.Fprintf(&b, "Operate ONLY through this endpoint over Tailcat (WireGuard P2P, no account needed). Read the API guide first:\n%s\n", s.info.CurlCmd)
		if s.info.SSHForward != "" {
			fmt.Fprintf(&b, "\nOr forward a local port first:\n%s\nThen run:\n%s\n", s.info.SSHForward, s.info.RemoteCurl)
		}
		b.WriteString("\nTo receive live voice or typed instructions from the user, long-poll GET /next?wait=30, execute each command inside this shared session, and post brief updates to POST /reply.\n")
		return b.String()
	}
	fmt.Fprintf(&b, "Operate ONLY through this endpoint. Read the API guide first:\n%s\n", s.info.CurlCmd)
	b.WriteString("\nTo receive live voice or typed instructions from the user, long-poll GET /next?wait=30, execute each command inside this shared session, and post brief updates to POST /reply.\n")
	if s.info.Via == ViaUnix || s.info.Via == ViaLocalhost {
		b.WriteString("Note: if you are running in a different OS/container/remote machine and cannot reach this local endpoint, ask the user to restart hs with [h] localhost (for WSL/SSH), [t] tailscale, or [k] tailcat.\n")
	}
	return b.String()
}

// Close shuts down the HTTP server, listener, and underlying target.
func (s *Server) Close() error {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		close(s.notify)
	}
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.httpSrv.Shutdown(ctx)
	_ = s.info.Close()
	if s.terminal != nil {
		return s.terminal.Close()
	}
	if s.browser != nil {
		return s.browser.Close()
	}
	return nil
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.info.Token != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.info.Token)) != 1 {
				s.record(r.Method, r.URL.Path, http.StatusUnauthorized, "missing or invalid bearer token", true)
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized: pass Authorization: Bearer <token>"})
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requireWrite(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "use POST"})
		return false
	}
	if s.ReadOnly() {
		s.record(r.Method, r.URL.Path, http.StatusForbidden, "blocked (read-only mode)", true)
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "session is currently read-only"})
		return false
	}
	return true
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	access := "read-write"
	if s.ReadOnly() {
		access = "read-only"
	}
	prefix := s.curlPrefix()
	var b strings.Builder
	fmt.Fprintf(&b, "# Head & Shoulder Shared Session: %s\n", s.info.Session)
	fmt.Fprintf(&b, "Target: %s\nAccess: %s\nIsolation: You may ONLY inspect or act inside this shared %s.\n\n", s.TargetLabel(), access, s.TargetLabel())
	if s.terminal != nil {
		b.WriteString("## Terminal Endpoints\n")
		fmt.Fprintf(&b, "- Read screen:  %s/screen?lines=120\n", prefix)
		fmt.Fprintf(&b, "- Status JSON:  %s/status\n", prefix)
		if !s.ReadOnly() {
			fmt.Fprintf(&b, "- Send input:   %s/send -X POST -H 'Content-Type: application/json' -d '{\"text\":\"ls -la\\r\"}'\n", prefix)
			fmt.Fprintf(&b, "- Interrupt:    %s/interrupt -X POST\n", prefix)
		} else {
			b.WriteString("- Write endpoints (/send, /interrupt) are disabled in read-only mode.\n")
		}
	} else {
		b.WriteString("## Browser Endpoints (recommended loop: GET /snapshot -> act on @eN refs -> GET /snapshot)\n")
		fmt.Fprintf(&b, "- List tabs:    %s/tabs\n", prefix)
		fmt.Fprintf(&b, "- Snapshot:     %s/snapshot?tab=<id>   (interactive tree with [ref=@e1], [ref=@e2], ...)\n", prefix)
		fmt.Fprintf(&b, "- Screenshot:   %s/screenshot?tab=<id> -o page.png\n", prefix)
		if !s.ReadOnly() {
			fmt.Fprintf(&b, "- Open tab:     %s/open -X POST -d '{\"url\":\"https://example.com\"}'\n", prefix)
			fmt.Fprintf(&b, "- Navigate:     %s/navigate -X POST -d '{\"tab\":\"<id>\",\"url\":\"https://example.com\"}'\n", prefix)
			fmt.Fprintf(&b, "- Click ref:    %s/click -X POST -d '{\"tab\":\"<id>\",\"ref\":\"@e1\"}'   (also accepts \"selector\")\n", prefix)
			fmt.Fprintf(&b, "- Type text:    %s/type -X POST -d '{\"tab\":\"<id>\",\"ref\":\"@e2\",\"text\":\"hello\"}'\n", prefix)
			fmt.Fprintf(&b, "- Press key:    %s/press -X POST -d '{\"tab\":\"<id>\",\"key\":\"Enter\"}'\n", prefix)
			fmt.Fprintf(&b, "- Scroll:       %s/scroll -X POST -d '{\"tab\":\"<id>\",\"direction\":\"down\",\"amount\":600}'\n", prefix)
			fmt.Fprintf(&b, "- Select opt:   %s/select -X POST -d '{\"tab\":\"<id>\",\"ref\":\"@e5\",\"value\":\"Option A\"}'\n", prefix)
			fmt.Fprintf(&b, "- Eval JS:      %s/eval -X POST -d '{\"tab\":\"<id>\",\"script\":\"document.title\"}'\n", prefix)
			fmt.Fprintf(&b, "- Close tab:    %s/close -X POST -d '{\"tab\":\"<id>\"}'\n", prefix)
		} else {
			b.WriteString("- Write endpoints (/open, /navigate, /click, /type, /press, /scroll, /select, /eval, /close) are disabled in read-only mode.\n")
		}
	}
	b.WriteString("\n## Voice & Text Instructions (from the user's hs TUI)\n")
	fmt.Fprintf(&b, "- Wait for next command:  %s/next?wait=30   (long-poll; returns JSON {id,source,text,stop} or 204 on timeout)\n", prefix)
	fmt.Fprintf(&b, "- List queued/recent:     %s/instructions\n", prefix)
	fmt.Fprintf(&b, "- Report status to user:  %s/reply -X POST -H 'Content-Type: application/json' -d '{\"text\":\"Done\"}'\n", prefix)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, b.String())
	s.record(r.Method, "/", http.StatusOK, "read API guide", false)
}

func (s *Server) curlPrefix() string {
	curlBin := localCurlBin()
	switch s.info.Via {
	case ViaUnix:
		return fmt.Sprintf("%s -s --unix-socket \"%s\" http://hs", curlBin, s.info.SocketPath)
	case ViaTailcat:
		return fmt.Sprintf("tailcat socks %s curl -s -H \"Authorization: Bearer %s\" %s", s.info.TailcatAddr, s.info.Token, s.info.DisplayURL)
	default:
		return fmt.Sprintf("%s -s -H \"Authorization: Bearer %s\" %s", curlBin, s.info.Token, s.info.DisplayURL)
	}
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	access := "read-write"
	if s.ReadOnly() {
		access = "read-only"
	}
	resp := map[string]any{
		"session": s.info.Session,
		"target":  s.TargetLabel(),
		"via":     string(s.info.Via),
		"access":  access,
	}
	if s.terminal != nil {
		resp["running"] = s.terminal.Running()
	}
	writeJSON(w, http.StatusOK, resp)
	s.record(r.Method, "/status", http.StatusOK, access, false)
}

func (s *Server) handleNext(w http.ResponseWriter, r *http.Request) {
	waitSec := 25
	if q := r.URL.Query().Get("wait"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n >= 0 {
			if n > 60 {
				n = 60
			}
			waitSec = n
		}
	}

	s.waiters.Add(1)
	defer s.waiters.Add(-1)

	deadline := time.NewTimer(time.Duration(waitSec) * time.Second)
	defer deadline.Stop()

	for {
		s.mu.Lock()
		if len(s.queue) > 0 {
			inst := s.queue[0]
			s.queue = s.queue[1:]
			s.mu.Unlock()
			writeJSON(w, http.StatusOK, inst)
			s.record(r.Method, "/next", http.StatusOK, fmt.Sprintf("delivered #%d (%s)", inst.ID, inst.Source), false)
			return
		}
		if s.closed {
			s.mu.Unlock()
			w.WriteHeader(http.StatusGone)
			return
		}
		ch := s.notify
		s.mu.Unlock()

		if waitSec == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		select {
		case <-ch:
		case <-deadline.C:
			w.WriteHeader(http.StatusNoContent)
			return
		case <-r.Context().Done():
			return
		}
	}
}

func (s *Server) handleInstructions(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	pending := make([]Instruction, len(s.queue))
	copy(pending, s.queue)
	recent := make([]Instruction, len(s.history))
	copy(recent, s.history)
	s.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"pending": pending,
		"recent":  recent,
	})
	s.record(r.Method, "/instructions", http.StatusOK, fmt.Sprintf("%d pending", len(pending)), false)
}

func (s *Server) handleReply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "use POST"})
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<18))
	var req struct {
		Text string `json:"text"`
	}
	text := strings.TrimSpace(string(body))
	if strings.HasPrefix(text, "{") {
		if err := json.Unmarshal(body, &req); err == nil {
			text = strings.TrimSpace(req.Text)
		}
	}
	if text == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "empty reply text"})
		return
	}
	s.mu.Lock()
	s.lastReply = text
	s.mu.Unlock()
	preview := strings.ReplaceAll(text, "\n", " ")
	if len(preview) > 72 {
		preview = preview[:72] + "…"
	}
	s.record("AGENT", "/reply", http.StatusOK, preview, false)
	writeJSON(w, http.StatusOK, map[string]string{"status": "received"})
}

func (s *Server) handleScreen(w http.ResponseWriter, r *http.Request) {
	lines := 200
	if q := r.URL.Query().Get("lines"); q != "" {
		if n, err := strconv.Atoi(q); err == nil && n > 0 {
			lines = n
		}
	}
	raw := r.URL.Query().Get("raw") == "1"
	out := s.terminal.Screen(lines, raw)
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, out)
	s.record(r.Method, "/screen", http.StatusOK, fmt.Sprintf("%d bytes", len(out)), false)
}

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	if !s.requireWrite(w, r) {
		return
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var req struct {
		Text string `json:"text"`
	}
	text := string(body)
	if strings.HasPrefix(strings.TrimSpace(text), "{") {
		if err := json.Unmarshal(body, &req); err == nil {
			text = req.Text
		}
	}
	if text == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "empty text"})
		return
	}
	if err := s.terminal.Send(text); err != nil {
		s.record(r.Method, "/send", http.StatusInternalServerError, err.Error(), false)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	preview := strings.ReplaceAll(strings.TrimSpace(text), "\n", " ")
	if len(preview) > 60 {
		preview = preview[:60] + "…"
	}
	s.record(r.Method, "/send", http.StatusOK, preview, false)
	writeJSON(w, http.StatusOK, map[string]string{"status": "sent"})
}

func (s *Server) handleInterrupt(w http.ResponseWriter, r *http.Request) {
	if !s.requireWrite(w, r) {
		return
	}
	if err := s.terminal.Interrupt(); err != nil {
		s.record(r.Method, "/interrupt", http.StatusInternalServerError, err.Error(), false)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	s.record(r.Method, "/interrupt", http.StatusOK, "sent interrupt", false)
	writeJSON(w, http.StatusOK, map[string]string{"status": "interrupted"})
}

func (s *Server) handleTabs(w http.ResponseWriter, r *http.Request) {
	tabs, err := s.browser.Tabs(r.Context())
	if err != nil {
		s.record(r.Method, "/tabs", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.record(r.Method, "/tabs", http.StatusOK, fmt.Sprintf("%d tabs", len(tabs)), false)
	writeJSON(w, http.StatusOK, map[string]any{"tabs": tabs})
}

func (s *Server) handleSnapshot(w http.ResponseWriter, r *http.Request) {
	tab := r.URL.Query().Get("tab")
	txt, err := s.browser.Snapshot(r.Context(), tab)
	if err != nil {
		s.record(r.Method, "/snapshot", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, txt)
	s.record(r.Method, "/snapshot", http.StatusOK, fmt.Sprintf("tab=%s (%d bytes)", tab, len(txt)), false)
}

func (s *Server) handleText(w http.ResponseWriter, r *http.Request) {
	tab := r.URL.Query().Get("tab")
	txt, err := s.browser.PageText(r.Context(), tab)
	if err != nil {
		s.record(r.Method, "/text", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, txt)
	s.record(r.Method, "/text", http.StatusOK, fmt.Sprintf("tab=%s (%d bytes)", tab, len(txt)), false)
}

func (s *Server) handleScreenshot(w http.ResponseWriter, r *http.Request) {
	tab := r.URL.Query().Get("tab")
	png, err := s.browser.Screenshot(r.Context(), tab)
	if err != nil {
		s.record(r.Method, "/screenshot", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(png)
	s.record(r.Method, "/screenshot", http.StatusOK, fmt.Sprintf("tab=%s (%d bytes)", tab, len(png)), false)
}

func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	if !s.requireWrite(w, r) {
		return
	}
	var req struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	tab, err := s.browser.OpenTab(r.Context(), req.URL)
	if err != nil {
		s.record(r.Method, "/open", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.record(r.Method, "/open", http.StatusOK, req.URL, false)
	writeJSON(w, http.StatusOK, tab)
}

func (s *Server) handleNavigate(w http.ResponseWriter, r *http.Request) {
	if !s.requireWrite(w, r) {
		return
	}
	var req struct {
		Tab string `json:"tab"`
		URL string `json:"url"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || req.URL == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `provide JSON {"tab":"...","url":"..."}`})
		return
	}
	if err := s.browser.Navigate(r.Context(), req.Tab, req.URL); err != nil {
		s.record(r.Method, "/navigate", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.record(r.Method, "/navigate", http.StatusOK, req.URL, false)
	writeJSON(w, http.StatusOK, map[string]string{"status": "navigated", "url": req.URL})
}

func (s *Server) handleClick(w http.ResponseWriter, r *http.Request) {
	if !s.requireWrite(w, r) {
		return
	}
	var req struct {
		Tab      string `json:"tab"`
		Ref      string `json:"ref"`
		Selector string `json:"selector"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `provide JSON {"tab":"...","ref":"@e1"}`})
		return
	}
	target := strings.TrimSpace(req.Ref)
	if target == "" {
		target = strings.TrimSpace(req.Selector)
	}
	if target == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `provide JSON {"tab":"...","ref":"@e1"} or {"selector":"..."}`})
		return
	}
	if err := s.browser.Click(r.Context(), req.Tab, target); err != nil {
		s.record(r.Method, "/click", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.record(r.Method, "/click", http.StatusOK, target, false)
	writeJSON(w, http.StatusOK, map[string]string{"status": "clicked", "target": target})
}

func (s *Server) handleType(w http.ResponseWriter, r *http.Request) {
	if !s.requireWrite(w, r) {
		return
	}
	var req struct {
		Tab      string `json:"tab"`
		Ref      string `json:"ref"`
		Selector string `json:"selector"`
		Text     string `json:"text"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `provide JSON {"tab":"...","ref":"@e2","text":"..."}`})
		return
	}
	target := strings.TrimSpace(req.Ref)
	if target == "" {
		target = strings.TrimSpace(req.Selector)
	}
	if err := s.browser.Type(r.Context(), req.Tab, target, req.Text); err != nil {
		s.record(r.Method, "/type", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.record(r.Method, "/type", http.StatusOK, target, false)
	writeJSON(w, http.StatusOK, map[string]string{"status": "typed"})
}

func (s *Server) handlePress(w http.ResponseWriter, r *http.Request) {
	if !s.requireWrite(w, r) {
		return
	}
	var req struct {
		Tab string `json:"tab"`
		Key string `json:"key"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || strings.TrimSpace(req.Key) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `provide JSON {"tab":"...","key":"Enter"}`})
		return
	}
	if err := s.browser.Press(r.Context(), req.Tab, req.Key); err != nil {
		s.record(r.Method, "/press", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.record(r.Method, "/press", http.StatusOK, req.Key, false)
	writeJSON(w, http.StatusOK, map[string]string{"status": "pressed", "key": req.Key})
}

func (s *Server) handleScroll(w http.ResponseWriter, r *http.Request) {
	if !s.requireWrite(w, r) {
		return
	}
	var req struct {
		Tab       string `json:"tab"`
		Direction string `json:"direction"`
		Amount    int    `json:"amount"`
		Ref       string `json:"ref"`
		Selector  string `json:"selector"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `provide JSON {"direction":"down","amount":600}`})
		return
	}
	target := strings.TrimSpace(req.Ref)
	if target == "" {
		target = strings.TrimSpace(req.Selector)
	}
	if err := s.browser.Scroll(r.Context(), req.Tab, req.Direction, req.Amount, target); err != nil {
		s.record(r.Method, "/scroll", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	detail := req.Direction
	if target != "" {
		detail = target
	}
	s.record(r.Method, "/scroll", http.StatusOK, detail, false)
	writeJSON(w, http.StatusOK, map[string]string{"status": "scrolled"})
}

func (s *Server) handleSelect(w http.ResponseWriter, r *http.Request) {
	if !s.requireWrite(w, r) {
		return
	}
	var req struct {
		Tab      string `json:"tab"`
		Ref      string `json:"ref"`
		Selector string `json:"selector"`
		Value    string `json:"value"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `provide JSON {"tab":"...","ref":"@e5","value":"..."}`})
		return
	}
	target := strings.TrimSpace(req.Ref)
	if target == "" {
		target = strings.TrimSpace(req.Selector)
	}
	if target == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `provide JSON {"ref":"@e5","value":"..."}`})
		return
	}
	if err := s.browser.Select(r.Context(), req.Tab, target, req.Value); err != nil {
		s.record(r.Method, "/select", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.record(r.Method, "/select", http.StatusOK, target+"="+req.Value, false)
	writeJSON(w, http.StatusOK, map[string]string{"status": "selected", "value": req.Value})
}

func (s *Server) handleEval(w http.ResponseWriter, r *http.Request) {
	if !s.requireWrite(w, r) {
		return
	}
	var req struct {
		Tab    string `json:"tab"`
		Script string `json:"script"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || req.Script == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `provide JSON {"tab":"...","script":"..."}`})
		return
	}
	res, err := s.browser.Eval(r.Context(), req.Tab, req.Script)
	if err != nil {
		s.record(r.Method, "/eval", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.record(r.Method, "/eval", http.StatusOK, "js eval", false)
	writeJSON(w, http.StatusOK, map[string]string{"result": res})
}

func (s *Server) handleCloseTab(w http.ResponseWriter, r *http.Request) {
	if !s.requireWrite(w, r) {
		return
	}
	var req struct {
		Tab string `json:"tab"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || req.Tab == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": `provide JSON {"tab":"..."}`})
		return
	}
	if err := s.browser.CloseTab(r.Context(), req.Tab); err != nil {
		s.record(r.Method, "/close", http.StatusBadGateway, err.Error(), false)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	s.record(r.Method, "/close", http.StatusOK, req.Tab, false)
	writeJSON(w, http.StatusOK, map[string]string{"status": "closed"})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
