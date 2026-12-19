package ui

import (
	"errors"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/JakeNLelis/head_and_shoulder/internal/agent"
	"github.com/JakeNLelis/head_and_shoulder/internal/watch"
)

// syncControlled merges controlled agents from m.ctrl into the snapshot so
// tier-1 PTY agents attach to their watched sessions and unmatched controlled
// agents (tier-2 generic agents or freshly launched tier-1 agents) remain
// visible and controllable in the UI.
func (m *Model) syncControlled(s watch.Snapshot) watch.Snapshot {
	if m.ctrl == nil {
		m.matched = nil
		return s
	}
	matched, unmatched := m.ctrl.MatchWatched(s.Agents)
	m.matched = matched
	if len(unmatched) == 0 {
		return s
	}
	agents := append([]watch.Agent(nil), s.Agents...)
	for _, c := range unmatched {
		m.matched[c.Key()] = c
		agents = append(agents, watch.Agent{
			Key:       c.Key(),
			Source:    c.LogParser(),
			Name:      c.Name(),
			Cwd:       c.Dir(),
			Started:   c.StartedAt(),
			Updated:   c.StartedAt(),
			TurnEnded: !c.Running(),
		})
	}
	s.Agents = agents
	return s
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
	if m.ctrl == nil {
		return m.flashNote("watch-only mode · start an agent with 'head_and_shoulder run -- <cmd>' to send input", m.theme.Dim())
	}
	m.inputMode = true
	m.inputCur = len(m.inputBuf)
	return nil
}

func (m *Model) handleInputKey(msg tea.KeyPressMsg) tea.Cmd {
	k := msg.String()
	switch k {
	case "ctrl+c":
		return tea.Quit
	case "esc":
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
		return m.sendToFocused(text)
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

func (m *Model) sendToFocused(text string) tea.Cmd {
	fi := m.focusIndex()
	ctrl := m.focusedCtrl()
	if ctrl == nil {
		if fi >= 0 {
			return m.flashNote(m.tag(fi)+" "+m.snap.Agents[fi].Name+" is watch-only (no control)", m.theme.Dim())
		}
		return m.flashNote("no controllable agent focused", m.theme.Dim())
	}
	if err := ctrl.Send(text); err != nil {
		return m.flashNote("send to "+ctrl.ID()+" failed: "+err.Error(), m.theme.Del())
	}
	return m.flashNote("→ "+ctrl.ID()+" "+ctrl.Name()+": "+clip(text, 60), m.color(fi))
}

func (m *Model) interruptFocused() tea.Cmd {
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
	// Keep the cursor visible when the typed line is wider than avail.
	if width(before)+width(curChar) > avail {
		before = clipLeft(before, max(0, avail-width(curChar)))
	}
	cx := c.text(px, y, rx-1, before, Style{FG: t.FG()})
	cx = c.text(cx, y, rx-1, curChar, Style{FG: t.FG(), Reverse: true})
	if cx < rx-1 && after != "" {
		c.text(cx, y, rx-1, clip(after, rx-1-cx), Style{FG: t.FG()})
	}
}
