//go:build !js

package tui

import (
	"slices"
	"strconv"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// onInput takes a key, paste or click: held while the TUI is busy, else
// handled.
func (m *Model) onInput(msg tea.Msg) tea.Cmd {
	if m.mustHold(msg) {
		return m.hold(msg)
	}
	return m.dispatch(msg)
}

// formKey is an esc or an alt+key typed while a form was open and held
// (its write in flight): it was aimed at that form. When it replays with
// no form open (the write closed it) it is dropped, so it never acts on
// the workspace behind (esc leaving Flows, alt+d deleting).
type formKey struct{ k tea.KeyPressMsg }

// aimedAtForm reports whether a key typed now is aimed at the open form
// whatever happens before it replays.
func (m *Model) aimedAtForm(msg tea.Msg) (tea.KeyPressMsg, bool) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok || m.form == nil || m.confirm != nil || m.pal != nil {
		return k, false
	}
	return k, k.Code == tea.KeyEscape || k.Mod.Contains(tea.ModAlt)
}

// altKey handles a key with alt. In NORMAL mode it is esc then the key (a
// terminal sends esc followed at once by a key as alt+key, and nothing is
// bound with alt); with a form, dialog, palette, filter or query capturing
// input it goes there as it is (alt+backspace and alt+left/right edit by
// word; any other alt+key is ignored), never cancelling it.
func (m *Model) altKey(k tea.KeyPressMsg) tea.Cmd {
	key, split := unAlt(k)
	if !split || m.mode() != modeNormal || m.overlay != overlayNone || m.pendingG {
		return m.onKey(k)
	}
	first := m.onKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	m.adopt()
	if m.gated() || m.waitResults(key) {
		// esc started something: the key waits first in line.
		m.keybuf = append([]tea.Msg{key}, m.keybuf...)
		return first
	}
	return tea.Batch(first, m.onKey(key))
}

// unAlt splits an alt-modified key into esc and the key: the terminal
// sends esc followed at once by a key as one alt+key sequence, and no key
// here is bound with alt, so alt+2 is esc then 2 (Bubble Tea has no
// setting for the wait that tells them apart).
func unAlt(k tea.KeyPressMsg) (tea.KeyPressMsg, bool) {
	if !k.Mod.Contains(tea.ModAlt) || k.Code == tea.KeyEscape {
		return k, false
	}
	k.Mod &^= tea.ModAlt
	switch {
	case k.Mod == 0 && unicode.IsPrint(k.Code):
		k.Text = string(k.Code)
	case k.Mod == tea.ModShift && k.ShiftedCode != 0 && unicode.IsPrint(k.ShiftedCode):
		k.Text = string(k.ShiftedCode)
	}
	return k, true
}

// dispatch handles one input event: a key, a paste or a click.
func (m *Model) dispatch(msg tea.Msg) tea.Cmd {
	if m.w > 0 && m.tooSmall() {
		// Nothing is shown to act on: only quitting works.
		if k, ok := msg.(tea.KeyPressMsg); ok && (k.String() == "ctrl+c" || (k.String() == "q" && m.immediate(k))) {
			return m.quit()
		}
		return nil
	}
	switch msg := msg.(type) {
	case tea.PasteMsg:
		if m.pal != nil {
			return m.palettePaste(msg.Content)
		}
		if m.form != nil {
			return m.form.paste(m, msg.Content)
		} else if q := m.sch.editingInput(m.ws); q != nil {
			q.insert(msg.Content)
			return m.queryChanged()
		} else if m.filtering && m.ws == wsRules {
			if p := m.rw.focus; p == rSets || p == rRules {
				m.rw.filter[p] += oneLine(msg.Content)
				m.rw.cur[p] = 0
				m.syncRules()
			}
			return nil
		} else if m.filtering && m.focus != focusMain {
			ls := &m.lists[m.focus]
			ls.filter += oneLine(msg.Content)
			ls.cursor, ls.offset = 0, 0
			return m.selectionChanged()
		}
		return nil
	case tea.MouseClickMsg:
		return m.onClick(msg.Mouse())
	case tea.MouseWheelMsg:
		return m.onWheel(msg.Mouse())
	case formKey:
		if m.form == nil {
			return nil // its form closed while it waited
		}
		return m.altKey(msg.k)
	case heldVerb:
		return m.replayVerb(msg)
	case aimedKey:
		return m.replayAimed(msg)
	case tea.KeyPressMsg:
		return m.altKey(msg)
	}
	return nil
}

// mustHold reports whether an input event waits in the buffer: while
// gated, behind input already waiting, or when it acts on Schema results
// that are not the current query's.
func (m *Model) mustHold(msg tea.Msg) bool {
	return (m.gated() || len(m.keybuf) > 0 || m.waitResults(msg)) && !m.immediate(msg)
}

// maxHeld caps the input held while busy; maxWheelHeld the wheel notches
// among it.
const (
	maxHeld      = 256
	maxWheelHeld = 16
)

// gated reports whether input waits: a write or dry run is in flight, or
// the reload after a write has not arrived (keys must see its result).
func (m *Model) gated() bool { return m.busy > 0 || m.reloadW || m.mappingEmpty() }

// immediate are the events never held: quitting (which itself waits for
// the writes). q only when it cannot be text: no form, dialog, palette or
// filter, and nothing held before it.
func (m *Model) immediate(msg tea.Msg) bool {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return false
	}
	switch k.String() {
	case "ctrl+c":
		return true
	case "q":
		return m.form == nil && m.confirm == nil && m.pal == nil && !m.filtering && m.overlay == overlayNone && len(m.keybuf) == 0 &&
			m.sch.editingInput(m.ws) == nil
	}
	return false
}

// hold queues an input event while busy. Past maxHeld the whole queue is
// dropped: replaying part of it could do something else entirely.
func (m *Model) hold(msg tea.Msg) tea.Cmd {
	if _, ok := msg.(tea.MouseWheelMsg); ok {
		// A wheel flood never pushes typed keys out: past maxWheelHeld
		// notches (or a full buffer) the wheel alone is dropped.
		wheels := 0
		for _, h := range m.keybuf {
			if _, ok := h.(tea.MouseWheelMsg); ok {
				wheels++
			}
		}
		if wheels >= maxWheelHeld || len(m.keybuf) >= maxHeld {
			return nil
		}
	}
	if len(m.keybuf) >= maxHeld {
		m.keybuf = nil
		return m.say("Input dropped while busy")
	}
	if k, ok := m.aimedAtForm(msg); ok {
		msg = formKey{k: k}
	} else if v, ok := m.aimedVerb(msg); ok {
		msg = v
	}
	m.keybuf = append(m.keybuf, msg)
	return nil
}

// replay runs the held input in order, through the normal handlers, until
// it is used up or one of the events starts another operation (the rest
// waits behind it).
func (m *Model) replay() tea.Cmd {
	var cmds []tea.Cmd
	for !m.gated() && len(m.keybuf) > 0 && !m.quitting && !m.waitResults(m.keybuf[0]) {
		msg := m.keybuf[0]
		m.keybuf = m.keybuf[1:]
		cmds = append(cmds, m.dispatch(msg))
		m.adopt() // a form opened by one event has its id before the next submits it
	}
	return tea.Batch(cmds...)
}

// waitResults reports whether an input event acts on a result while the
// results shown are stale: such keys wait in the input buffer (and the rest
// behind them) until the current query's results land, so m never maps the
// previous query's hit.
func (m *Model) waitResults(msg tea.Msg) bool {
	switch v := msg.(type) {
	case heldVerb:
		msg = v.k // waits as the key it is
	case aimedKey:
		msg = v.k
	}
	switch m.ws {
	case wsProjects:
		return m.pjWait(msg)
	case wsGenerate:
		return m.genWait(msg)
	case wsFlows:
		return m.fwWait(msg)
	case wsRules:
		return m.rwWait(msg)
	}
	s := &m.sch
	if c, ok := msg.(tea.MouseClickMsg); ok {
		// A click on a result picks it: it waits for the current query's.
		ms := c.Mouse()
		return m.ws == wsSchema && s.stale() && m.mouseOK() && m.rects[sSearch].has(ms.X, ms.Y)
	}
	k, ok := msg.(tea.KeyPressMsg)
	if !ok || m.ws != wsSchema || m.form != nil || m.confirm != nil || m.overlay != overlayNone || s.editing || s.propEd || !s.stale() {
		return false
	}
	if s.focus != sSearch && (s.focus != focusMain || s.last != sSearch || s.mapv.on) {
		return false
	}
	switch k.String() {
	case "m", "c", "o", "y", "enter", "space":
		return true
	}
	return false
}

// genWait reports whether a key acts on Generate's dry run while the one
// shown is not the current snapshot's: it waits in the input buffer (and
// everything behind it) until the run lands, so w never writes what an
// older dry run showed and t never traces a stale line.
func (m *Model) genWait(msg tea.Msg) bool {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok || m.form != nil || m.confirm != nil || m.pal != nil || m.overlay != overlayNone || m.snap.state != stateReady {
		return false
	}
	if m.setsTargets(k) {
		// Settings and [1]'s space act on the targets shown: they wait for
		// the current snapshot's, not for the dry run.
		return !m.targetsCurrent()
	}
	if m.genCurrent() {
		return false
	}
	switch k.String() {
	case "w", "c", "t", "enter", "J", "K":
		return true
	}
	return false
}

// heldVerb is a verb key (d, e, t) typed in Rules while input was held,
// with what it was aimed at then. When it replays after a reload that
// removed that element (the link it would unlink, the case it would
// remove), it is dropped, with whatever was typed after it, so type-ahead
// never acts on a row that was never highlighted.
type heldVerb struct {
	k      tea.KeyPressMsg
	what   string
	exists func(m *Model) bool
}

// aimedVerb wraps a Rules verb typed now with its target, if it has one.
func (m *Model) aimedVerb(msg tea.Msg) (tea.Msg, bool) {
	k, ok := msg.(tea.KeyPressMsg)
	if !ok || m.ws != wsRules || m.form != nil || m.confirm != nil || m.pal != nil || m.overlay != overlayNone || m.filtering {
		return msg, false
	}
	switch k.String() {
	case "d", "e", "t":
	default:
		return msg, false
	}
	r := m.rwRule()
	if r == nil {
		return msg, false
	}
	hv := m.verbTarget(*r)
	hv.k = k
	return hv, true
}

// verbTarget is what a verb typed now acts on, and how to tell it still
// exists: the link or case under the main pane's cursor, else the rule.
func (m *Model) verbTarget(r ruleEntry) heldVerb {
	rw := &m.rw
	sel := r.sel()
	ruleOf := func(m *Model) *ruleEntry {
		x := m.ruleIdx()
		if e, ok := x.entryFrag[sel.id]; ok && sel.id != "" {
			return &e
		}
		for _, rs := range x.setRules {
			for i := range rs {
				if rs[i].ref() == sel.name {
					return &rs[i]
				}
			}
		}
		return nil
	}
	hv := heldVerb{what: r.id(), exists: func(m *Model) bool { return ruleOf(m) != nil }}
	if rw.focus != focusMain || r.kind != rkRule {
		return hv
	}
	switch {
	case rw.tab == rtLinks && rw.linkRow < len(r.rule.Requirements):
		req := r.rule.Requirements[rw.linkRow]
		hv.what = "the link from " + r.rule.ID + " to " + req
		hv.exists = func(m *Model) bool {
			e := ruleOf(m)
			return e != nil && e.kind == rkRule && slices.Contains(e.rule.Requirements, req)
		}
	case rw.tab == rtTests && rw.caseRow < len(r.rule.Tests):
		i, t := rw.caseRow, r.rule.Tests[rw.caseRow]
		name, payload := t.Name, payloadText(t.Payload)
		hv.what = "case " + caseRef(t, i) + " of " + r.rule.ID
		hv.exists = func(m *Model) bool {
			e := ruleOf(m)
			switch {
			case e == nil || e.kind != rkRule:
				return false
			case name != "":
				return slices.ContainsFunc(e.rule.Tests, func(t *model.DocRuleTest) bool { return t.Name == name })
			}
			return i < len(e.rule.Tests) && e.rule.Tests[i].Name == "" && payloadText(e.rule.Tests[i].Payload) == payload
		}
	}
	return hv
}

// replayVerb replays a held verb, or drops it (and what was typed after
// it) when what it was aimed at is gone.
func (m *Model) replayVerb(v heldVerb) tea.Cmd {
	// Whether it is a verb at all is decided where it lands: only in
	// NORMAL mode in Rules, with no g prefix pending, does d, e or t act
	// on a row. Text (a filter, a form, a query) and a chord's second key
	// (g d) pass through as typed.
	verb := m.ws == wsRules && m.mode() == modeNormal && m.overlay == overlayNone && !m.pendingG
	if !verb || v.exists(m) {
		return m.altKey(v.k)
	}
	n := len(m.keybuf)
	m.keybuf = nil
	msg := v.k.String() + " dropped: " + v.what + " is gone"
	if n > 0 {
		msg += " (and the " + plainCount(n, "key") + " typed after it)"
	}
	return m.say(msg)
}

// aimedKey is a palette command's key that acts on a value shown in its
// label (space in Generate flips one): dispatched only while what it
// aims at is still as the label said (spaceAim).
type aimedKey struct {
	k          tea.KeyPressMsg
	aim, label string
}

// spaceAim is what space in Generate acts on now: the Settings row under
// the cursor with its value, or [1]'s target with its enabled state; ""
// when neither.
func (m *Model) spaceAim() string {
	if m.inSettings() {
		if t, rows, i := m.setCur(); t != nil {
			return t.Name + "." + rows[i].id + "=" + rows[i].value
		}
		return ""
	}
	if m.gw.focus == gTargets {
		if name, on := m.genTargetName(); name != "" {
			return name + ".enabled=" + strconv.FormatBool(on)
		}
	}
	return ""
}

// replayAimed dispatches an aimedKey, or says why not: what it aimed at
// changed since the palette showed it.
func (m *Model) replayAimed(a aimedKey) tea.Cmd {
	if m.ws == wsGenerate && m.mode() == modeNormal && m.spaceAim() != a.aim {
		return m.say("Not done: " + a.label + " " + m.g.dash + " the value changed since the palette showed it")
	}
	return m.altKey(a.k)
}
