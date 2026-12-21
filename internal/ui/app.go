// Package ui implements the Bubble Tea TUI for Head & Shoulder (hs):
// an interactive isolated-session launcher (terminal or browser over Unix
// socket, localhost, LAN, Tailscale, or Tailcat) paired with live AI audit
// logging and text/voice instruction control with safety gate and double-Esc stop.
package ui

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/JakeNLelis/head_and_shoulder/internal/agent"
	"github.com/JakeNLelis/head_and_shoulder/internal/gate"
	"github.com/JakeNLelis/head_and_shoulder/internal/router"
	"github.com/JakeNLelis/head_and_shoulder/internal/share"
	"github.com/JakeNLelis/head_and_shoulder/internal/voice"
)

const escStopWindow = time.Second

// Options configures the TUI application.
type Options struct {
	Session        string
	Targets        []share.TargetOption
	RefreshTargets func() []share.TargetOption // optional live re-scan callback for [R]
	DefaultIdx     int
	Via            share.ViaKind
	Port           int
	ReadOnly       bool
	Dir            string
	CDPURL         string
	BrowserProfile string         // optional initial profile name/dir
	Standalone     bool           // start standalone sandbox browser instead of attaching
	TabScope       share.TabScope // "current" (default), "new", or "all"
	Server         *share.Server     // optional pre-started share server (skips setup screen)
	Controller     *agent.Manager    // optional local controlled agent manager
	Gate           *gate.Gate        // nil for default destructive-intent gate
	Recorder       voice.Recorder    // nil when voice capture is disabled
	STT            voice.Transcriber // nil when STT is disabled
	Clock          func() time.Time
}

type (
	tickMsg        struct{}
	gateTickMsg    int
	shareEventMsg  share.Event
	termOutMsg     string
	voiceResultMsg struct {
		text string
		err  error
	}
	startResultMsg struct {
		srv *share.Server
		err error
	}
)

type pendingGate struct {
	id        int
	kind      router.Action
	targetID  string
	agentName string
	text      string
	rules     []string
	deadline  time.Time
	remote    bool
	fromVoice bool
}

// Model is the Bubble Tea model for hs.
type Model struct {
	opt      Options
	ctx      context.Context
	cancel   context.CancelFunc
	clock    func() time.Time
	gate     *gate.Gate
	ctrl     *agent.Manager
	recorder voice.Recorder
	stt      voice.Transcriber

	w, h int

	// Setup picker state
	session     string
	targets     []share.TargetOption
	targetIdx   int
	profileIdx  map[share.TargetKind]int
	standalone  bool
	tabScope    share.TabScope
	via         share.ViaKind
	readOnly    bool
	starting    bool
	previewSock string

	// Active session state
	srv          *share.Server
	events       []share.Event
	termLines    []string
	focusedIdx   int
	inputMode    bool
	inputBuf     []rune
	inputCur     int
	pendingGate  *pendingGate
	gateID       int
	lastEsc      time.Time
	recording    bool
	transcribing bool
	remoteWarned bool
	notice       string
	noticeIsErr  bool
}

// New creates a new hs TUI model.
func New(ctx context.Context, opt Options) *Model {
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithCancel(ctx)
	g := opt.Gate
	if g == nil {
		g = gate.New(nil, 0)
	}
	targets := opt.Targets
	if len(targets) == 0 {
		targets = share.AvailableTargets(nil)
	}
	idx := opt.DefaultIdx
	if idx < 0 || idx >= len(targets) {
		idx = 0
	}
	via := opt.Via
	if via == "" {
		via = share.DefaultVia()
	}
	sess := opt.Session
	if sess == "" {
		if opt.Server != nil {
			sess = opt.Server.Info().Session
		} else {
			sess = share.GenerateSessionName()
		}
	}
	ro := opt.ReadOnly
	if opt.Server != nil {
		ro = opt.Server.ReadOnly()
	}
	scope := opt.TabScope
	if scope == "" {
		scope = share.TabScopeCurrent
	}
	profIdx := map[share.TargetKind]int{}
	if want := strings.TrimSpace(opt.BrowserProfile); want != "" {
		for _, t := range targets {
			for i, p := range t.Profiles {
				if strings.EqualFold(p.Label, want) || strings.EqualFold(p.ProfileDir, want) || strings.Contains(strings.ToLower(p.Label), strings.ToLower(want)) {
					profIdx[t.Kind] = i
					break
				}
			}
		}
	}
	return &Model{
		opt:         opt,
		ctx:         cctx,
		cancel:      cancel,
		clock:       opt.Clock,
		gate:        g,
		ctrl:        opt.Controller,
		recorder:    opt.Recorder,
		stt:         opt.STT,
		session:     sess,
		targets:     targets,
		targetIdx:   idx,
		profileIdx:  profIdx,
		standalone:  opt.Standalone,
		tabScope:    scope,
		via:         via,
		readOnly:    ro,
		previewSock: share.SocketPathFor(sess),
		srv:         opt.Server,
	}
}

func (m *Model) clockNow() time.Time {
	if m.clock != nil {
		return m.clock()
	}
	return time.Now()
}

// Server returns the active share server, or nil while on the setup screen.
func (m *Model) Server() *share.Server { return m.srv }

// EventMsg wraps a share.Event for p.Send from external callbacks.
func EventMsg(e share.Event) tea.Msg { return shareEventMsg(e) }

// TermOutputMsg wraps sanitized terminal output for p.Send.
func TermOutputMsg(s string) tea.Msg { return termOutMsg(s) }

func tick() tea.Cmd {
	return tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg { return tickMsg{} })
}

func gateTick(id int) tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg { return gateTickMsg(id) })
}

func (m *Model) Init() tea.Cmd {
	return tick()
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		if m.ctrl != nil {
			m.ctrl.ResizeAll(msg.Width, msg.Height)
		}
	case tickMsg:
		if m.srv != nil {
			m.events = m.srv.Events()
		}
		return m, tick()
	case shareEventMsg:
		m.events = append(m.events, share.Event(msg))
		if len(m.events) > 200 {
			m.events = m.events[len(m.events)-200:]
		}
	case termOutMsg:
		m.appendTerm(string(msg))
	case startResultMsg:
		m.starting = false
		if msg.err != nil {
			m.setNotice("start failed: "+msg.err.Error(), true)
			return m, nil
		}
		m.srv = msg.srv
		m.setNotice("session active · press c to copy agent prompt, r to toggle read-only", false)
	case gateTickMsg:
		return m, m.handleGateTick(int(msg))
	case voiceResultMsg:
		return m, m.handleVoiceResult(msg)
	case tea.KeyPressMsg:
		if m.pendingGate != nil {
			return m, m.handleGateKey(msg.String())
		}
		if m.inputMode {
			return m, m.handleInputKey(msg)
		}
		if m.srv == nil {
			return m, m.handleSetupKey(msg.String())
		}
		return m, m.handleSessionKey(msg.String())
	}
	return m, nil
}

func (m *Model) appendTerm(chunk string) {
	for _, line := range strings.Split(strings.ReplaceAll(chunk, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		m.termLines = append(m.termLines, line)
	}
	if len(m.termLines) > 120 {
		m.termLines = m.termLines[len(m.termLines)-120:]
	}
}

func (m *Model) setNotice(text string, isErr bool) {
	m.notice = text
	m.noticeIsErr = isErr
}

func (m *Model) handleSetupKey(k string) tea.Cmd {
	if m.starting {
		if k == "ctrl+c" || k == "q" {
			m.cancel()
			return tea.Quit
		}
		return nil
	}
	switch k {
	case "ctrl+c", "q":
		m.cancel()
		return tea.Quit
	case "u":
		m.via = share.ViaUnix
		m.setNotice("transport: unix socket (with ssh -N -R remote forward)", false)
	case "h":
		m.via = share.ViaLocalhost
		m.setNotice("transport: localhost (127.0.0.1 + bearer token)", false)
	case "*":
		m.via = share.ViaAll
		m.setNotice("transport: all interfaces (LAN + bearer token)", false)
	case "t":
		m.via = share.ViaTailscale
		m.setNotice("transport: Tailscale IPv4 + bearer token", false)
	case "k":
		m.via = share.ViaTailcat
		m.setNotice("transport: Tailcat ephemeral WireGuard tunnel (no account needed) + bearer token", false)
	case "r":
		m.readOnly = !m.readOnly
		if m.readOnly {
			m.setNotice("access: read-only (all writes blocked)", false)
		} else {
			m.setNotice("access: read-write", false)
		}
	case "p":
		t := m.targets[m.targetIdx]
		if len(t.Profiles) == 0 {
			m.setNotice("no existing browser profiles discovered for "+t.Label, false)
			return nil
		}
		m.standalone = false
		cur := m.profileIdx[t.Kind]
		next := (cur + 1) % len(t.Profiles)
		m.profileIdx[t.Kind] = next
		m.setNotice("browser profile: "+t.Profiles[next].Label, false)
	case "o":
		m.standalone = !m.standalone
		if m.standalone {
			m.setNotice("browser mode: standalone (persistent sandbox profile, no remote-debug setup needed)", false)
		} else {
			m.setNotice("browser mode: attach / existing profile", false)
		}
	case "m":
		switch m.tabScope {
		case share.TabScopeCurrent:
			m.tabScope = share.TabScopeNew
			m.setNotice("tabs: new (opens one fresh tab just for the agent)", false)
		case share.TabScopeNew:
			m.tabScope = share.TabScopeAll
			m.setNotice("tabs: all (shares all open tabs in the browser)", false)
		default:
			m.tabScope = share.TabScopeCurrent
			m.setNotice("tabs: current (only the active tab + tabs opened by the agent)", false)
		}
	case "R":
		if m.opt.RefreshTargets != nil {
			curKind := m.targets[m.targetIdx].Kind
			m.targets = m.opt.RefreshTargets()
			for i, t := range m.targets {
				if t.Kind == curKind {
					m.targetIdx = i
					break
				}
			}
			m.setNotice("refreshed running browser & profile detection", false)
		}
	case "c":
		txt := m.setupPreviewPrompt()
		if err := share.CopyToClipboard(txt); err != nil {
			m.setNotice("copy failed: "+err.Error(), true)
		} else {
			m.setNotice("copied connection snippet to clipboard", false)
		}
	case "enter":
		target := m.targets[m.targetIdx]
		if !target.Available && m.opt.CDPURL == "" {
			m.setNotice(target.Label+" was not found on this device", true)
			return nil
		}
		var selProf *share.BrowserProfileOption
		if len(target.Profiles) > 0 {
			pi := m.profileIdx[target.Kind]
			if pi >= 0 && pi < len(target.Profiles) {
				cp := target.Profiles[pi]
				selProf = &cp
			}
		}
		m.starting = true
		if target.Protocol == "cdp" && !m.standalone && target.Running.Debuggable {
			m.setNotice("attaching to running "+target.Label+"… (click Allow if your browser prompts)", false)
		} else {
			m.setNotice("starting "+target.Label+" session…", false)
		}
		opts := share.LaunchOptions{
			Target:     target,
			Via:        m.via,
			Session:    m.session,
			Port:       m.opt.Port,
			ReadOnly:   m.readOnly,
			Dir:        m.opt.Dir,
			CDPURL:     m.opt.CDPURL,
			Profile:    selProf,
			Standalone: m.standalone,
			TabScope:   m.tabScope,
		}
		ctx := m.ctx
		return func() tea.Msg {
			srv, err := share.StartSession(ctx, opts)
			return startResultMsg{srv: srv, err: err}
		}
	default:
		if len(k) == 1 && k[0] >= '1' && k[0] <= '9' {
			idx := int(k[0] - '1')
			if idx < len(m.targets) {
				m.targetIdx = idx
				m.setNotice("target: "+m.targets[idx].Label, false)
			}
		}
	}
	return nil
}

func (m *Model) handleSessionKey(k string) tea.Cmd {
	switch k {
	case "ctrl+c", "q":
		m.cancelRecording()
		if m.srv != nil {
			_ = m.srv.Close()
		}
		if m.ctrl != nil {
			m.ctrl.CloseAll()
		}
		m.cancel()
		return tea.Quit
	case "esc":
		if m.recording {
			m.cancelRecording()
			m.setNotice("recording cancelled", false)
			return nil
		}
		if cmd, stopped := m.checkEmergencyEsc(); stopped {
			return cmd
		}
		m.setNotice("press Esc again within 1s for EMERGENCY STOP (interrupts agents + switches to read-only)", false)
		return nil
	case "r":
		next := !m.srv.ReadOnly()
		m.srv.SetReadOnly(next)
		m.readOnly = next
		if next {
			m.setNotice("switched to READ-ONLY · all AI write endpoints blocked (403)", false)
		} else {
			m.setNotice("switched to READ-WRITE · AI can act inside the shared "+m.srv.TargetLabel(), false)
		}
	case "c":
		if err := share.CopyToClipboard(m.srv.AgentPrompt()); err != nil {
			m.setNotice("copy failed: "+err.Error(), true)
		} else {
			m.setNotice("copied isolated session prompt to clipboard", false)
		}
	case "i":
		m.inputMode = true
		m.inputCur = len(m.inputBuf)
	case "v":
		return m.toggleVoice()
	case "I":
		return m.interruptFocused()
	default:
		if len(k) == 1 && k[0] >= '1' && k[0] <= '9' && m.ctrl != nil {
			idx := int(k[0] - '1')
			if idx < len(m.ctrl.All()) {
				m.focusedIdx = idx
				a := m.ctrl.All()[idx]
				m.setNotice("focused "+a.ID()+" "+a.Name(), false)
			}
		}
	}
	return nil
}

func (m *Model) checkEmergencyEsc() (tea.Cmd, bool) {
	now := m.clockNow()
	if !m.lastEsc.IsZero() && now.Sub(m.lastEsc) <= escStopWindow {
		m.lastEsc = time.Time{}
		m.inputMode = false
		m.pendingGate = nil
		return m.emergencyStop(), true
	}
	m.lastEsc = now
	return nil, false
}

func (m *Model) emergencyStop() tea.Cmd {
	if m.srv != nil {
		m.srv.SignalEmergencyStop()
		m.readOnly = true
	}
	n := 0
	var err error
	if m.ctrl != nil {
		n, err = m.ctrl.InterruptAll()
	}
	if err != nil {
		m.setNotice(fmt.Sprintf("EMERGENCY STOP · session locked READ-ONLY · notified remote + interrupted %d local agent(s) (err: %v)", n, err), true)
		return nil
	}
	m.setNotice(fmt.Sprintf("EMERGENCY STOP · session locked READ-ONLY · notified remote + interrupted %d local agent(s)", n), true)
	return nil
}

func (m *Model) interruptFocused() tea.Cmd {
	if m.ctrl == nil || len(m.ctrl.All()) == 0 {
		m.setNotice("no local controllable agent to interrupt", false)
		return nil
	}
	all := m.ctrl.All()
	idx := min(max(0, m.focusedIdx), len(all)-1)
	a := all[idx]
	if err := a.Interrupt(); err != nil {
		m.setNotice("interrupt "+a.ID()+" failed: "+err.Error(), true)
		return nil
	}
	m.setNotice("interrupted "+a.ID()+" "+a.Name(), false)
	return nil
}

func (m *Model) handleInputKey(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	switch k {
	case "ctrl+c":
		return tea.Quit
	case "esc":
		if cmd, stopped := m.checkEmergencyEsc(); stopped {
			return cmd
		}
		m.inputMode = false
		return nil
	case "enter":
		text := strings.TrimSpace(string(m.inputBuf))
		m.inputBuf = m.inputBuf[:0]
		m.inputCur = 0
		m.inputMode = false
		if text == "" {
			return nil
		}
		return m.SubmitInput(text, false)
	case "backspace":
		if m.inputCur > 0 {
			m.inputBuf = append(m.inputBuf[:m.inputCur-1], m.inputBuf[m.inputCur:]...)
			m.inputCur--
		}
		return nil
	case "left":
		if m.inputCur > 0 {
			m.inputCur--
		}
		return nil
	case "right":
		if m.inputCur < len(m.inputBuf) {
			m.inputCur++
		}
		return nil
	case "ctrl+u":
		m.inputBuf = m.inputBuf[:0]
		m.inputCur = 0
		return nil
	case "space":
		m.insertRunes([]rune{' '})
		return nil
	}
	if msg.Text != "" {
		m.insertRunes([]rune(msg.Text))
		return nil
	}
	if utf8.RuneCountInString(k) == 1 {
		m.insertRunes([]rune(k))
	}
	return nil
}

func (m *Model) insertRunes(rs []rune) {
	next := make([]rune, 0, len(m.inputBuf)+len(rs))
	next = append(next, m.inputBuf[:m.inputCur]...)
	next = append(next, rs...)
	next = append(next, m.inputBuf[m.inputCur:]...)
	m.inputBuf = next
	m.inputCur += len(rs)
}

// SubmitInput routes a typed or spoken instruction through internal/gate and
// delivers it either to attached local agents (hs run) or directly to any
// connected remote agent polling GET /next.
func (m *Model) SubmitInput(text string, fromVoice bool) tea.Cmd {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	// Remote-agent path (no local PTY agent attached): deliver via GET /next!
	if m.ctrl == nil || len(m.ctrl.All()) == 0 {
		if m.srv == nil {
			m.setNotice("start a shared session first before sending instructions", true)
			return nil
		}
		low := strings.ToLower(text)
		if low == "stop" || low == "stop all" {
			return m.emergencyStop()
		}
		if low == "status" {
			link := "not polling /next yet"
			if m.srv.RemoteListening() {
				link = "listening on /next"
			}
			m.setNotice(fmt.Sprintf("remote session · %s · %s · %d queued · %s", m.srv.TargetLabel(), m.accessLabel(), m.srv.PendingInstructions(), link), false)
			return nil
		}
		if m.gate != nil {
			if check := m.gate.Check(text); check.Triggered {
				m.gateID++
				m.pendingGate = &pendingGate{
					id:        m.gateID,
					targetID:  "REMOTE",
					agentName: "remote agent",
					text:      text,
					rules:     check.Keywords,
					deadline:  m.clockNow().Add(m.gate.Countdown()),
					remote:    true,
					fromVoice: fromVoice,
				}
				return gateTick(m.gateID)
			}
		}
		m.deliverRemoteInstruction(text, fromVoice)
		return nil
	}
	all := m.ctrl.All()
	idx := min(max(0, m.focusedIdx), len(all)-1)
	focusedID := all[idx].ID()
	targets := make([]router.Target, 0, len(all))
	for _, a := range all {
		targets = append(targets, router.Target{ID: a.ID(), Name: a.Name()})
	}

	res := router.Dispatch(text, m.ctrl.Agents(), router.DispatchOptions{
		FocusedID: focusedID,
		Gate:      m.gate,
		FromVoice: fromVoice,
		Targets:   targets,
		ApprovalDetail: func(id string) string {
			return "pending prompt on " + id
		},
		StatusSummary: func() string {
			running := 0
			for _, a := range all {
				if a.Running() {
					running++
				}
			}
			return fmt.Sprintf("%d/%d local agent(s) running · share=%s", running, len(all), m.accessLabel())
		},
	})
	if res.NeedsConfirm {
		m.gateID++
		m.pendingGate = &pendingGate{
			id:        m.gateID,
			kind:      res.ConfirmKind,
			targetID:  res.ConfirmTarget,
			agentName: res.ConfirmAgent,
			text:      res.ConfirmText,
			rules:     res.MatchedRules,
			deadline:  m.clockNow().Add(res.Countdown),
		}
		return gateTick(m.gateID)
	}
	if res.FocusTargetID != "" {
		for i, a := range all {
			if strings.EqualFold(a.ID(), res.FocusTargetID) {
				m.focusedIdx = i
				break
			}
		}
	}
	if res.Message != "" {
		m.setNotice(res.Message, res.Err != nil)
	}
	return nil
}

func (m *Model) handleGateKey(k string) tea.Cmd {
	if k == "ctrl+c" {
		return tea.Quit
	}
	if k == "esc" {
		if cmd, stopped := m.checkEmergencyEsc(); stopped {
			return cmd
		}
		m.pendingGate = nil
		m.setNotice("cancelled · not sent", false)
		return nil
	}
	switch strings.ToLower(k) {
	case "y", "enter":
		pg := m.pendingGate
		m.pendingGate = nil
		if pg == nil {
			return nil
		}
		if pg.remote {
			m.deliverRemoteInstruction(pg.text, pg.fromVoice)
			return nil
		}
		if m.ctrl == nil {
			return nil
		}
		msg, err := router.ExecuteConfirmed(m.ctrl.Agents(), pg.targetID, pg.kind, pg.text)
		m.setNotice(msg, err != nil)
		return nil
	case "n":
		m.pendingGate = nil
		m.setNotice("cancelled · not sent", false)
	}
	return nil
}

func (m *Model) deliverRemoteInstruction(text string, fromVoice bool) {
	if m.srv == nil {
		return
	}
	listening := m.srv.RemoteListening()
	inst := m.srv.EnqueueInstruction(text, fromVoice)
	if listening {
		m.setNotice(fmt.Sprintf("delivered %s command #%d to remote agent", inst.Source, inst.ID), false)
	} else {
		m.setNotice(fmt.Sprintf("queued %s command #%d for remote agent (agent reads GET /next?wait=30)", inst.Source, inst.ID), false)
	}
}

func (m *Model) handleGateTick(id int) tea.Cmd {
	if m.pendingGate == nil || m.pendingGate.id != id {
		return nil
	}
	if !m.clockNow().Before(m.pendingGate.deadline) {
		m.pendingGate = nil
		m.setNotice("cancelled (countdown expired) · not sent", false)
		return nil
	}
	return gateTick(id)
}

func (m *Model) toggleVoice() tea.Cmd {
	if m.recorder == nil || m.stt == nil {
		m.setNotice("voice not configured · run 'hs devices' to set up your microphone", false)
		return nil
	}
	if m.transcribing {
		m.setNotice("still transcribing previous recording…", false)
		return nil
	}
	if !m.recording {
		if err := m.recorder.Start(context.Background()); err != nil {
			m.setNotice(err.Error(), true)
			return nil
		}
		m.recording = true
		if m.stt.IsRemote() && !m.remoteWarned {
			m.remoteWarned = true
			m.setNotice("● REC · notice: audio will be sent to remote STT host "+m.stt.RemoteHost(), true)
			return nil
		}
		m.setNotice("● REC · press v to stop and transcribe · esc to cancel", true)
		return nil
	}
	m.recording = false
	m.transcribing = true
	m.setNotice("transcribing…", false)
	rec := m.recorder
	stt := m.stt
	return func() tea.Msg {
		wav, err := rec.Stop()
		if err != nil {
			return voiceResultMsg{err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		text, err := stt.Transcribe(ctx, wav)
		return voiceResultMsg{text: text, err: err}
	}
}

func (m *Model) cancelRecording() {
	if m.recording && m.recorder != nil {
		m.recorder.Cancel()
	}
	m.recording = false
}

func (m *Model) handleVoiceResult(msg voiceResultMsg) tea.Cmd {
	m.transcribing = false
	if msg.err != nil {
		m.setNotice(msg.err.Error(), true)
		return nil
	}
	text := strings.TrimSpace(msg.text)
	if text == "" {
		m.setNotice("no speech detected", false)
		return nil
	}
	return m.SubmitInput(text, true)
}

func (m *Model) accessLabel() string {
	if m.srv != nil {
		if m.srv.ReadOnly() {
			return "READ-ONLY"
		}
		return "READ-WRITE"
	}
	if m.readOnly {
		return "read-only"
	}
	return "read-write"
}

func (m *Model) setupPreviewPrompt() string {
	switch m.via {
	case share.ViaUnix:
		return fmt.Sprintf("curl -s --unix-socket \"%s\" http://hs/\n# Remote machine:\nssh -N -R /tmp/hs-%s.sock:%s REMOTE",
			m.previewSock, m.session, m.previewSock)
	case share.ViaLocalhost:
		return "curl -s -H \"Authorization: Bearer <token>\" http://127.0.0.1:<port>/"
	case share.ViaAll:
		return "curl -s -H \"Authorization: Bearer <token>\" http://<lan-ip>:<port>/"
	case share.ViaTailscale:
		return "curl -s -H \"Authorization: Bearer <token>\" http://<tailscale-ip>:<port>/"
	case share.ViaTailcat:
		return "tailcat socks <tc-address> curl -s -H \"Authorization: Bearer <token>\" http://server.tailcat:<port>/"
	default:
		return ""
	}
}

// View renders either the setup launcher or the active isolated session TUI.
func (m *Model) View() tea.View {
	var body string
	if m.srv == nil {
		body = m.renderSetup()
	} else {
		body = m.renderSession()
	}
	v := tea.NewView(body)
	v.AltScreen = true
	v.WindowTitle = "Head & Shoulder · " + m.session
	return v
}

const (
	ansiReset   = "\x1b[0m"
	ansiBold    = "\x1b[1m"
	ansiDim     = "\x1b[2m"
	ansiInvert  = "\x1b[7m"
	ansiCyan    = "\x1b[36m"
	ansiGreen   = "\x1b[32m"
	ansiYellow  = "\x1b[33m"
	ansiRed     = "\x1b[31m"
	ansiBgRed   = "\x1b[41;97m"
	ansiBgGreen = "\x1b[42;30m"
	ansiBgYel   = "\x1b[43;30m"
)

func (m *Model) renderSetup() string {
	var b strings.Builder
	target := m.targets[m.targetIdx]

	fmt.Fprintf(&b, "\n  %sHead & Shoulder%s · session %s%s%s · %s\n\n",
		ansiBold, ansiReset, ansiCyan+ansiBold, m.session, ansiReset, target.Label)
	fmt.Fprintf(&b, "  Share an isolated terminal or browser so any local or remote agent\n")
	fmt.Fprintf(&b, "  operates strictly inside this session.\n\n")

	switch m.via {
	case share.ViaUnix:
		fmt.Fprintf(&b, "  %scurl -s --unix-socket \"%s\" http://hs/%s\n", ansiBold, m.previewSock, ansiReset)
		fmt.Fprintf(&b, "  %sLocal OS only (for WSL / SSH / remote agents, choose [h] localhost, [t] tailscale, or [k] tailcat)%s\n\n",
			ansiDim, ansiReset)
	case share.ViaLocalhost:
		fmt.Fprintf(&b, "  %sWill bind 127.0.0.1:<port> with a fresh Bearer token (supports ssh -N -R)%s\n\n", ansiDim, ansiReset)
	case share.ViaAll:
		fmt.Fprintf(&b, "  %sWill bind 0.0.0.0:<port> (LAN) with a fresh Bearer token%s\n\n", ansiDim, ansiReset)
	case share.ViaTailscale:
		fmt.Fprintf(&b, "  %sWill bind your Tailscale IPv4 (<100.x.y.z>:<port>) with a fresh Bearer token%s\n\n", ansiDim, ansiReset)
	case share.ViaTailcat:
		fmt.Fprintf(&b, "  %sWill start an ephemeral tailcat WireGuard tunnel (no Tailscale account needed) + Bearer token%s\n\n", ansiDim, ansiReset)
	}

	// Share target row
	b.WriteString("  share   ")
	for i, opt := range m.targets {
		tag := fmt.Sprintf("[%s] %s", opt.Key, opt.Label)
		if opt.Running.Debuggable {
			tag += " ●live"
		} else if opt.Running.Running {
			tag += " (running)"
		}
		switch {
		case i == m.targetIdx:
			b.WriteString(ansiInvert + " " + tag + " " + ansiReset + "  ")
		case !opt.Available:
			b.WriteString(ansiDim + tag + " (not found)" + ansiReset + "  ")
		default:
			b.WriteString(tag + "  ")
		}
	}
	b.WriteString("\n")

	// Browser profile & tab scope rows (shown when a browser target is selected)
	if target.Protocol == "cdp" || target.Protocol == "bidi" {
		b.WriteString("  profile ")
		profLbl := "existing browser"
		if len(target.Profiles) > 0 {
			pi := m.profileIdx[target.Kind]
			if pi >= 0 && pi < len(target.Profiles) {
				profLbl = target.Profiles[pi].Label
				if target.Profiles[pi].LastUsed {
					profLbl += " (last used)"
				}
			}
		}
		if !m.standalone {
			b.WriteString(ansiInvert + " [p] " + profLbl + " " + ansiReset + "  [o] standalone sandbox\n")
		} else {
			b.WriteString("[p] " + profLbl + "  " + ansiInvert + " [o] standalone sandbox " + ansiReset + "\n")
		}

		if target.Protocol == "cdp" {
			b.WriteString("  tabs    ")
			scopes := []struct {
				s share.TabScope
				l string
			}{
				{share.TabScopeCurrent, "[m] current tab"},
				{share.TabScopeNew, "[m] new tab"},
				{share.TabScopeAll, "[m] all tabs"},
			}
			for _, sc := range scopes {
				if sc.s == m.tabScope {
					b.WriteString(ansiInvert + " " + sc.l + " " + ansiReset + "  ")
				} else {
					b.WriteString(ansiDim + strings.TrimPrefix(sc.l, "[m] ") + ansiReset + "  ")
				}
			}
			b.WriteString("\n")
		}
	}

	// Via transport row
	b.WriteString("  via     ")
	vias := []struct {
		k     share.ViaKind
		label string
	}{
		{share.ViaUnix, "[u] unix socket"},
		{share.ViaLocalhost, "[h] localhost"},
		{share.ViaAll, "[*] all interfaces"},
		{share.ViaTailscale, "[t] tailscale"},
		{share.ViaTailcat, "[k] tailcat"},
	}
	for _, v := range vias {
		if v.k == m.via {
			b.WriteString(ansiInvert + " " + v.label + " " + ansiReset + "  ")
		} else {
			b.WriteString(v.label + "  ")
		}
	}
	b.WriteString("\n")

	// Access row
	b.WriteString("  access  ")
	if !m.readOnly {
		b.WriteString(ansiInvert + " [r] read-write " + ansiReset + "  [r] read-only\n\n")
	} else {
		b.WriteString("[r] read-write  " + ansiInvert + " [r] read-only " + ansiReset + "\n\n")
	}

	// Browser live readiness hint when attaching to an existing Chromium browser
	if target.Protocol == "cdp" && !m.standalone && m.opt.CDPURL == "" {
		inspectURL := share.InspectURLFor(target.Kind)
		switch {
		case target.Running.Debuggable:
			fmt.Fprintf(&b, "  %s● %s remote debugging is ON — press Enter to attach (click Allow if prompted)%s\n\n", ansiGreen, target.Label, ansiReset)
		case target.Running.Running:
			fmt.Fprintf(&b, "  %s! %s is running with remote debugging OFF. Open %s, turn it on once, then press [R] — or press [o] for standalone%s\n\n", ansiYellow, target.Label, inspectURL, ansiReset)
		default:
			fmt.Fprintf(&b, "  %s! %s is not running. Start it with %s enabled, or press [o] for standalone sandbox%s\n\n", ansiDim, target.Label, inspectURL, ansiReset)
		}
	}

	actionLabel := "start " + target.Label
	if target.Protocol == "cdp" && !m.standalone && target.Running.Debuggable {
		actionLabel = "attach to " + target.Label
	}
	fmt.Fprintf(&b, "  %s[enter]%s %s   %s[R]%s refresh   %s[c]%s copy   %s[q]%s quit\n",
		ansiBold, ansiReset, actionLabel, ansiBold, ansiReset, ansiBold, ansiReset, ansiBold, ansiReset)

	if m.notice != "" {
		col := ansiDim
		if m.noticeIsErr {
			col = ansiRed
		}
		fmt.Fprintf(&b, "\n  %s%s%s\n", col, m.notice, ansiReset)
	}
	return b.String()
}

func (m *Model) renderSession() string {
	var b strings.Builder
	info := m.srv.Info()

	accessBadge := ansiBgGreen + " READ-WRITE " + ansiReset
	if m.srv.ReadOnly() {
		accessBadge = ansiBgYel + " READ-ONLY " + ansiReset
	}
	voiceBadge := ""
	if m.recording {
		voiceBadge = " " + ansiBgRed + " ● REC " + ansiReset
	} else if m.transcribing {
		voiceBadge = " " + ansiYellow + "[STT…]" + ansiReset
	}
	remoteBadge := ""
	if m.srv.RemoteListening() {
		remoteBadge = " " + ansiGreen + "● REMOTE LISTENING" + ansiReset
	} else if n := m.srv.PendingInstructions(); n > 0 {
		remoteBadge = fmt.Sprintf(" %s(%d queued)%s", ansiYellow, n, ansiReset)
	}

	fmt.Fprintf(&b, "\n  %sHead & Shoulder%s · %s%s%s · %s · via %s  %s%s%s\n",
		ansiBold, ansiReset, ansiCyan+ansiBold, info.Session, ansiReset,
		m.srv.TargetLabel(), info.Via, accessBadge, voiceBadge, remoteBadge)

	// Connection snippet
	fmt.Fprintf(&b, "  %s%s%s\n", ansiGreen, info.CurlCmd, ansiReset)
	if info.SSHForward != "" {
		if info.Via == share.ViaTailcat {
			fmt.Fprintf(&b, "  %sOr forward: %s%s\n", ansiDim, info.SSHForward, ansiReset)
		} else {
			fmt.Fprintf(&b, "  %sSSH remote (run on THIS machine): %s%s\n", ansiDim, info.SSHForward, ansiReset)
		}
	}

	// Connected local agents (if launched with hs run)
	if m.ctrl != nil && len(m.ctrl.All()) > 0 {
		b.WriteString("  agents  ")
		for i, a := range m.ctrl.All() {
			state := "●"
			if !a.Running() {
				state = "✓"
			}
			lbl := fmt.Sprintf("%s %s %s", state, a.ID(), a.Name())
			if i == m.focusedIdx {
				b.WriteString(ansiInvert + " " + lbl + " " + ansiReset + "  ")
			} else {
				b.WriteString(lbl + "  ")
			}
		}
		b.WriteString("\n")
	}

	b.WriteString("  " + strings.Repeat("─", max(40, min(100, m.w-4))) + "\n")

	// Live Activity Log (audit trail of every AI action against this isolated session)
	fmt.Fprintf(&b, "  %sLive AI Activity (isolated to %s)%s\n", ansiBold, m.srv.TargetLabel(), ansiReset)
	maxRows := 12
	if m.h > 26 {
		maxRows = m.h - 14
	}
	if len(m.events) == 0 {
		fmt.Fprintf(&b, "  %sWaiting for agent requests… paste the curl command above or press i / v to instruct.%s\n", ansiDim, ansiReset)
	} else {
		start := max(0, len(m.events)-maxRows)
		for _, ev := range m.events[start:] {
			ts := ev.Time.Format("15:04:05")
			col := ansiReset
			if ev.Blocked {
				col = ansiRed
			} else if ev.Method == "POST" {
				col = ansiYellow
			}
			fmt.Fprintf(&b, "  %s%s%s  %s%-4s %-12s %d  %s%s\n",
				ansiDim, ts, ansiReset, col, ev.Method, ev.Path, ev.Status, ev.Detail, ansiReset)
		}
	}

	// Safety Gate confirmation modal
	if pg := m.pendingGate; pg != nil {
		rem := max(0, int(math.Ceil(pg.deadline.Sub(m.clockNow()).Seconds())))
		b.WriteString("\n  " + ansiBgRed + fmt.Sprintf(" SAFETY GATE · CONFIRM (%ds) ", rem) + ansiReset + "\n")
		fmt.Fprintf(&b, "  Target: %s %s · matched: %s\n", pg.targetID, pg.agentName, strings.Join(pg.rules, ", "))
		fmt.Fprintf(&b, "  %s> %s%s\n", ansiBold, pg.text, ansiReset)
		fmt.Fprintf(&b, "  %s[y / enter] confirm   [n / esc] cancel (timeout cancels)%s\n", ansiYellow, ansiReset)
	}

	if reply := m.srv.LastReply(); reply != "" {
		fmt.Fprintf(&b, "  %sAgent reply:%s %s\n", ansiCyan+ansiBold, ansiReset, reply)
	}

	// Input bar or key footer
	b.WriteString("\n")
	if m.inputMode {
		targetLbl := "[remote agent] "
		if m.ctrl != nil && len(m.ctrl.All()) > 0 {
			a := m.ctrl.All()[min(max(0, m.focusedIdx), len(m.ctrl.All())-1)]
			targetLbl = "[" + a.ID() + " " + a.Name() + "] "
		}
		fmt.Fprintf(&b, "  %s> %s%s█%s  %s(enter send · esc cancel)%s\n",
			ansiCyan+ansiBold, targetLbl, string(m.inputBuf), ansiReset, ansiDim, ansiReset)
	} else {
		fmt.Fprintf(&b, "  %s[i]%s instruct  %s[v]%s voice  %s[r]%s toggle read-only  %s[c]%s copy  %s[I]%s interrupt  %s[Esc×2]%s STOP  %s[q]%s quit\n",
			ansiBold, ansiReset, ansiBold, ansiReset, ansiBold, ansiReset,
			ansiBold, ansiReset, ansiBold, ansiReset, ansiBold, ansiReset, ansiBold, ansiReset)
	}

	if m.notice != "" {
		col := ansiDim
		if m.noticeIsErr {
			col = ansiRed
		}
		fmt.Fprintf(&b, "  %s%s%s\n", col, m.notice, ansiReset)
	}
	return b.String()
}

// ErrSessionClosed is returned when a shared session stops.
var ErrSessionClosed = errors.New("session closed")

// FormatPort formats an integer port for display.
func FormatPort(p int) string { return strconv.Itoa(p) }
