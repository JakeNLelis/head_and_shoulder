package ui

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/JakeNLelis/head_and_shoulder/internal/agent"
	"github.com/JakeNLelis/head_and_shoulder/internal/router"
	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
)

const escStopWindow = time.Second

type gateTickMsg int

type voiceResultMsg struct {
	text string
	err  error
}

// pendingGate holds a gated instruction or voice approval waiting for explicit
// user confirmation before its countdown expires.
type pendingGate struct {
	id        int
	kind      router.Action
	targetID  string
	agentName string
	text      string
	rules     []string
	deadline  time.Time
}

func gateTick(id int) tea.Cmd {
	return tea.Tick(250*time.Millisecond, func(time.Time) tea.Msg { return gateTickMsg(id) })
}

func (m *Model) clockNow() time.Time {
	if m.clock != nil {
		return m.clock()
	}
	return time.Now()
}

// syncControlled merges controlled agents from m.ctrl into the snapshot so
// tier-1 PTY agents attach to their watched sessions and unmatched controlled
// agents (tier-2 generic agents or freshly launched tier-1 agents) remain
// visible and controllable in the UI.
func (m *Model) syncControlled(s watch.Snapshot) watch.Snapshot {
	if m.readOnly || m.ctrl == nil {
		m.matched = nil
		return s
	}
	matched, unmatched := m.ctrl.MatchWatched(s.Agents)
	m.matched = matched
	if len(unmatched) == 0 {
		return s
	}
	now := m.clockNow()
	agents := append([]watch.Agent(nil), s.Agents...)
	for _, c := range unmatched {
		m.matched[c.Key()] = c
		wa := c.WatchSnapshot(now)
		if wa.Key == "" {
			wa.Key = c.Key()
		}
		if wa.Name == "" {
			wa.Name = c.Name()
		}
		if wa.Cwd == "" {
			wa.Cwd = c.Dir()
		}
		agents = append(agents, wa)
	}
	s.Agents = agents
	return s
}

// tierOf returns the control/watch tier (1, 2, or 3) for visible agent i.
func (m *Model) tierOf(i int) int {
	if m.readOnly {
		return 3
	}
	if c := m.ctrlFor(i); c != nil {
		if t := c.Tier(); t == 1 || t == 2 {
			return t
		}
	}
	return 3
}

// tierBadge returns the short badge ("T1", "T2", or "T3") for visible agent i.
func (m *Model) tierBadge(i int) string {
	return "T" + strconv.Itoa(m.tierOf(i))
}

// syncTags updates each controlled agent's assigned tag ("A1".."A9") after
// m.number(s) runs.
func (m *Model) syncTags() {
	for key, c := range m.matched {
		if n, ok := m.nums[key]; ok {
			c.SetID(tagText(n))
		}
	}
}

// focusedCtrl returns the controller for the currently focused agent, or nil
// when the focused agent is watch-only (or no agent is focused).
func (m *Model) focusedCtrl() agent.Controlled {
	if len(m.matched) == 0 {
		return nil
	}
	fi := m.focusIndex()
	if fi < 0 || fi >= len(m.snap.Agents) {
		return nil
	}
	return m.matched[m.snap.Agents[fi].Key]
}

// ctrlFor returns the controller for visible agent index i, or nil.
func (m *Model) ctrlFor(i int) agent.Controlled {
	if len(m.matched) == 0 || i < 0 || i >= len(m.snap.Agents) {
		return nil
	}
	return m.matched[m.snap.Agents[i].Key]
}

func (m *Model) openInput() tea.Cmd {
	if m.readOnly {
		return m.flashNote("read-only mode · control and microphone are disabled", m.theme.Dim())
	}
	if m.ctrl == nil {
		return m.flashNote("watch-only mode · start an agent with 'head_and_shoulder run -- <cmd>' to send input", m.theme.Dim())
	}
	m.inputMode = true
	m.inputCur = len(m.inputBuf)
	return nil
}

// checkEmergencyEsc checks whether this Esc press is the second Esc within
// escStopWindow (1 s). If so, it triggers an emergency stop of every
// controllable agent and reports true.
func (m *Model) checkEmergencyEsc() (tea.Cmd, bool) {
	if m.readOnly {
		return nil, false
	}
	now := m.clockNow()
	if !m.lastEsc.IsZero() && now.Sub(m.lastEsc) <= escStopWindow {
		m.lastEsc = time.Time{}
		m.inputMode = false
		m.pendingGate = nil
		m.help = false
		return m.emergencyStop(), true
	}
	m.lastEsc = now
	return nil, false
}

func (m *Model) emergencyStop() tea.Cmd {
	if m.readOnly {
		return m.flashNote("read-only mode · control and microphone are disabled", m.theme.Dim())
	}
	if m.ctrl == nil {
		return m.flashNote("EMERGENCY STOP · no controllable agents", m.theme.Del())
	}
	n, err := m.ctrl.InterruptAll()
	if err != nil {
		return m.flashNote("EMERGENCY STOP · interrupted "+plural(n, "agent")+" (error: "+err.Error()+")", m.theme.Del())
	}
	if n == 0 {
		return m.flashNote("EMERGENCY STOP · no running controllable agents", m.theme.Del())
	}
	return m.flashNote("EMERGENCY STOP · interrupted "+plural(n, "agent"), m.theme.Del())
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
	case "delete":
		if m.inputCur < len(m.inputBuf) {
			m.inputBuf = append(m.inputBuf[:m.inputCur], m.inputBuf[m.inputCur+1:]...)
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
	case "home", "ctrl+a":
		m.inputCur = 0
		return nil
	case "end", "ctrl+e":
		m.inputCur = len(m.inputBuf)
		return nil
	case "ctrl+u":
		m.inputBuf = m.inputBuf[:0]
		m.inputCur = 0
		return nil
	case "space":
		m.insertInputRunes([]rune{' '})
		return nil
	}
	if msg.Text != "" {
		m.insertInputRunes([]rune(msg.Text))
		return nil
	}
	if utf8.RuneCountInString(k) == 1 {
		m.insertInputRunes([]rune(k))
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
		return m.flashNote("cancelled · not sent", m.theme.Dim())
	}
	switch strings.ToLower(k) {
	case "y", "enter":
		return m.confirmGate()
	case "n":
		m.pendingGate = nil
		return m.flashNote("cancelled · not sent", m.theme.Dim())
	}
	return nil
}

func (m *Model) handleGateTick(id int) tea.Cmd {
	if m.pendingGate == nil || m.pendingGate.id != id {
		return nil
	}
	if !m.clockNow().Before(m.pendingGate.deadline) {
		m.pendingGate = nil
		return m.flashNote("cancelled (countdown expired) · not sent", m.theme.Dim())
	}
	return gateTick(id)
}

func (m *Model) confirmGate() tea.Cmd {
	pg := m.pendingGate
	if pg == nil {
		return nil
	}
	m.pendingGate = nil
	msg, err := router.ExecuteConfirmed(m.controlledAgents(), pg.targetID, pg.kind, pg.text)
	if err != nil {
		return m.flashNote(msg, m.theme.Del())
	}
	return m.flashNote(msg, m.theme.Add())
}

// SubmitInput routes typed or voice-transcribed text through internal/router
// and internal/gate, executing non-gated commands immediately or opening the
// safety-gate confirmation prompt with countdown.
func (m *Model) SubmitInput(text string, fromVoice bool) tea.Cmd {
	if m.readOnly {
		return m.flashNote("read-only mode · control and microphone are disabled", m.theme.Dim())
	}
	focusedID := ""
	if fi := m.focusIndex(); fi >= 0 {
		focusedID = m.tag(fi)
	}
	targets := make([]router.Target, 0, len(m.snap.Agents))
	for i := range m.snap.Agents {
		targets = append(targets, router.Target{
			ID:   m.tag(i),
			Name: m.snap.Agents[i].Name,
		})
	}
	res := router.Dispatch(text, m.controlledAgents(), router.DispatchOptions{
		FocusedID:      focusedID,
		Gate:           m.gate,
		FromVoice:      fromVoice,
		Targets:        targets,
		ApprovalDetail: m.approvalDetail,
		StatusSummary:  m.statusSummary,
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
		if n, err := strconv.Atoi(strings.TrimPrefix(strings.ToUpper(res.FocusTargetID), "A")); err == nil && n > 0 {
			return m.pinTag(n)
		}
	}
	if res.Message == "" {
		return nil
	}
	c := m.theme.Dim()
	if res.Err != nil {
		c = m.theme.Del()
	} else if fi := m.focusIndex(); fi >= 0 && res.Command.Action == router.ActionSend {
		c = m.color(fi)
	}
	return m.flashNote(clip(res.Message, 120), c)
}

func (m *Model) controlledAgents() []agent.Agent {
	if len(m.matched) == 0 {
		return nil
	}
	out := make([]agent.Agent, 0, len(m.matched))
	seen := map[string]bool{}
	for i := range m.snap.Agents {
		if c := m.matched[m.snap.Agents[i].Key]; c != nil && !seen[c.Key()] {
			seen[c.Key()] = true
			out = append(out, c)
		}
	}
	for _, c := range m.matched {
		if c != nil && !seen[c.Key()] {
			seen[c.Key()] = true
			out = append(out, c)
		}
	}
	return out
}

func (m *Model) approvalDetail(tagID string) string {
	for i := range m.snap.Agents {
		if strings.EqualFold(m.tag(i), tagID) {
			if i < len(m.acts) && m.acts[i].Detail != "" {
				return m.acts[i].Detail
			}
			a := &m.snap.Agents[i]
			for j := len(a.Events) - 1; j >= 0; j-- {
				e := &a.Events[j]
				if e.Result == watch.Pending {
					if e.Cmd != "" {
						return e.Tool + ": " + firstLine(e.Cmd)
					}
					if e.Text != "" {
						return e.Tool + ": " + firstLine(e.Text)
					}
					if e.Tool != "" {
						return e.Tool
					}
				}
			}
		}
	}
	return "pending prompt"
}

func (m *Model) statusSummary() string {
	if len(m.snap.Agents) == 0 {
		return "no active agents"
	}
	var act, wait, done int
	for i := range m.acts {
		switch m.acts[i].Status {
		case watch.Active:
			act++
		case watch.Waiting:
			wait++
		default:
			done++
		}
	}
	return "agents: ●" + strconv.Itoa(act) + " active · ○" + strconv.Itoa(wait) + " waiting · ✓" + strconv.Itoa(done) + " done"
}

func (m *Model) insertInputRunes(rs []rune) {
	if len(rs) == 0 {
		return
	}
	next := make([]rune, 0, len(m.inputBuf)+len(rs))
	next = append(next, m.inputBuf[:m.inputCur]...)
	next = append(next, rs...)
	next = append(next, m.inputBuf[m.inputCur:]...)
	m.inputBuf = next
	m.inputCur += len(rs)
}

func (m *Model) interruptFocused() tea.Cmd {
	if m.readOnly {
		return m.flashNote("read-only mode · control and microphone are disabled", m.theme.Dim())
	}
	fi := m.focusIndex()
	ctrl := m.focusedCtrl()
	if ctrl == nil {
		if fi >= 0 {
			return m.flashNote(m.tag(fi)+" "+m.snap.Agents[fi].Name+" is watch-only (no control)", m.theme.Dim())
		}
		return m.flashNote("no controllable agent to interrupt", m.theme.Dim())
	}
	if err := ctrl.Interrupt(); err != nil {
		return m.flashNote("interrupt "+ctrl.ID()+" failed: "+err.Error(), m.theme.Del())
	}
	return m.flashNote("interrupted "+ctrl.ID()+" "+ctrl.Name(), m.theme.Syn(rTy))
}

func (m *Model) approveFocused(yes bool) tea.Cmd {
	if m.readOnly {
		return m.flashNote("read-only mode · control and microphone are disabled", m.theme.Dim())
	}
	fi := m.focusIndex()
	ctrl := m.focusedCtrl()
	if ctrl == nil {
		if fi >= 0 {
			return m.flashNote(m.tag(fi)+" "+m.snap.Agents[fi].Name+" is watch-only (no control)", m.theme.Dim())
		}
		return m.flashNote("no controllable agent focused", m.theme.Dim())
	}
	if err := ctrl.Approve(yes); err != nil {
		if errors.Is(err, agent.ErrUnsupported) {
			return m.flashNote("this agent has no approve key configured · press i to answer by typing", m.theme.Dim())
		}
		return m.flashNote("approve "+ctrl.ID()+" failed: "+err.Error(), m.theme.Del())
	}
	verb := "denied"
	if yes {
		verb = "approved"
	}
	return m.flashNote(verb+" "+ctrl.ID()+" "+ctrl.Name(), m.color(fi))
}

func (m *Model) toggleVoice() tea.Cmd {
	if m.readOnly {
		return m.flashNote("read-only mode · control and microphone are disabled", m.theme.Dim())
	}
	if m.recorder == nil || m.stt == nil {
		return m.flashNote("voice not configured · run 'head_and_shoulder devices' to set up your microphone", m.theme.Dim())
	}
	if m.transcribing {
		return m.flashNote("still transcribing previous recording…", m.theme.Dim())
	}
	if !m.recording {
		if err := m.recorder.Start(context.Background()); err != nil {
			return m.flashNote(err.Error(), m.theme.Del())
		}
		m.recording = true
		if m.stt.IsRemote() && !m.remoteWarned {
			m.remoteWarned = true
			return m.flashNote("● REC · notice: audio will be sent to remote STT host "+m.stt.RemoteHost(), m.theme.Del())
		}
		vk := m.keys.first(actVoice)
		if vk == "" {
			vk = "v"
		}
		return m.flashNote("● REC · press "+vk+" to stop and transcribe · esc to cancel", m.theme.Del())
	}

	m.recording = false
	m.transcribing = true
	rec := m.recorder
	stt := m.stt
	transcribeCmd := func() tea.Msg {
		wav, err := rec.Stop()
		if err != nil {
			return voiceResultMsg{err: err}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		text, err := stt.Transcribe(ctx, wav)
		return voiceResultMsg{text: text, err: err}
	}
	return tea.Batch(m.flashNote("transcribing…", m.theme.Key()), transcribeCmd)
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
		return m.flashNote(msg.err.Error(), m.theme.Del())
	}
	text := strings.TrimSpace(msg.text)
	if text == "" {
		return m.flashNote("no speech detected", m.theme.Dim())
	}
	return m.SubmitInput(text, true)
}

func (m *Model) drawInputBar(c *Canvas, y int) {
	t := &m.theme
	c.fill(0, y, m.w, 1, t.Raised())
	hint := "enter send · esc cancel"
	rx := m.w - 1 - width(hint)
	if rx > 20 {
		c.text(rx, y, m.w, hint, Style{FG: t.Faint()})
	} else {
		rx = m.w - 1
	}

	prompt := "> "
	if fi := m.focusIndex(); fi >= 0 {
		label := m.tag(fi) + " " + m.snap.Agents[fi].Name
		if m.focusedCtrl() == nil {
			label += " [watch-only]"
		}
		prompt = "> [" + label + "] "
	}
	px := c.text(1, y, rx-1, prompt, Style{FG: t.Key(), Bold: true})
	avail := rx - 2 - px
	if avail <= 0 {
		return
	}

	before := string(m.inputBuf[:m.inputCur])
	after := string(m.inputBuf[m.inputCur:])
	curChar := " "
	if len(m.inputBuf) > m.inputCur {
		curChar = string(m.inputBuf[m.inputCur : m.inputCur+1])
		after = string(m.inputBuf[m.inputCur+1:])
	}
	if width(before)+width(curChar) > avail {
		before = clipLeft(before, max(0, avail-width(curChar)))
	}
	cx := c.text(px, y, rx-1, before, Style{FG: t.FG()})
	cx = c.text(cx, y, rx-1, curChar, Style{FG: t.FG(), Reverse: true})
	if cx < rx-1 && after != "" {
		c.text(cx, y, rx-1, clip(after, rx-1-cx), Style{FG: t.FG()})
	}
}

func (m *Model) drawGateModal(c *Canvas) {
	pg := m.pendingGate
	if pg == nil {
		return
	}
	t := &m.theme
	for i := range c.cells {
		st := &c.cells[i].st
		if bg, ok := t.dimmed(st.BG, true); ok {
			st.BG = bg
		}
		if fg, ok := t.dimmed(st.FG, false); ok {
			st.FG = fg
		} else {
			st.Faint = true
		}
	}

	rem := max(0, int(math.Ceil(pg.deadline.Sub(m.clockNow()).Seconds())))
	w := min(max(56, m.w*2/3), m.w-4)
	inner := max(10, w-6)

	bodyLines := wrap(pg.text, inner)
	if len(bodyLines) == 0 {
		bodyLines = []string{""}
	}
	if len(bodyLines) > 5 {
		bodyLines = bodyLines[:5]
		bodyLines[4] = clip(bodyLines[4]+" …", inner)
	}

	h := min(m.h-2, len(bodyLines)+8)
	x := max(0, (m.w-w)/2)
	y := max(0, (m.h-h)/2)

	bg := t.Sunk()
	if bg == none {
		bg = defColor
	}
	c.fill(x, y, w, h, bg)
	bc := Style{FG: t.Del()}
	c.text(x, y, x+w, "┌"+strings.Repeat("─", max(0, w-2))+"┐", bc)
	c.text(x, y+h-1, x+w, "└"+strings.Repeat("─", max(0, w-2))+"┘", bc)
	for yy := y + 1; yy < y+h-1; yy++ {
		c.text(x, yy, x+1, "│", bc)
		c.text(x+w-1, yy, x+w, "│", bc)
	}

	title := "SAFETY GATE · CONFIRM (" + strconv.Itoa(rem) + "s)"
	if pg.kind == router.ActionApprove {
		title = "CONFIRM APPROVAL (" + strconv.Itoa(rem) + "s)"
	}
	c.text(x+3, y+1, x+w-2, clip(title, inner), Style{FG: t.Del(), Bold: true})

	meta := "Target: " + pg.targetID + " " + pg.agentName
	if len(pg.rules) > 0 {
		meta += " · matched: " + strings.Join(pg.rules, ", ")
	}
	c.text(x+3, y+2, x+w-2, clip(meta, inner), Style{FG: t.Dim()})

	for i, l := range bodyLines {
		yy := y + 4 + i
		if yy >= y+h-2 {
			break
		}
		c.text(x+3, yy, x+w-2, clip(l, inner), Style{FG: t.FG()})
	}

	footer := "y / enter confirm · n / esc cancel (timeout cancels)"
	c.text(x+3, y+h-2, x+w-2, clip(footer, inner), Style{FG: t.Key()})
	m.zones = m.zones[:0]
}
