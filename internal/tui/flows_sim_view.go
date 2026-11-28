//go:build !js

package tui

// The Flows workspace's Simulate tab as drawn: the head, the summary, each step's outcome, guards and rule results.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// simView draws the Simulate tab: where the simulation started, where it
// is, and each event's outcome with its guards.
func (m *Model) simView(e machEntry, iw, ih int) []string {
	st, g := m.st, m.g
	sim := &m.fw.sim
	if sim.mach != e.ref() {
		return []string{" " + st.muted.Render("x on a state ([2], or the focused one) simulates from it: pick the events allowed,"),
			" " + st.muted.Render("give each a payload, see every guard pass or fail. Nothing is written.")}
	}
	out := m.simHead(e, iw)
	now := sim.now()
	if len(sim.events) == 0 {
		return append(out, " "+st.muted.Render(g.text("No events yet "+g.dash+" enter picks one allowed in "+oneLine(now)+".")))
	}
	var rows []string
	cursorAt := 0
	for i, ev := range sim.events {
		cur := m.fw.focus == focusMain && i == sim.row
		if cur {
			cursorAt = len(rows)
		}
		var step *model.SimStep
		if sim.out != nil && i < len(sim.out.Steps) {
			step = &sim.out.Steps[i]
		}
		rows = append(rows, m.simStepRows(i, ev, step, cur, iw)...)
	}
	rows = keepInView(rows, cursorAt, max(ih-len(out)-2, 2))
	out = append(out, rows...)
	return append(out, "", " "+st.muted.Render(fitStyled(g.text("enter next event "+g.dot+" backspace takes one back "+g.dot+" E object payload "+g.dot+" x restarts from the focused state"), iw-2, g.ellipsis)))
}

// simHead is the Simulate tab's head: start, now, the object's payload,
// a stale note and the last run's error.
func (m *Model) simHead(e machEntry, iw int) []string {
	st, g := m.st, m.g
	sim := &m.fw.sim
	now := sim.now()
	nowG := ""
	for _, s := range e.mach.States {
		if s.Name == now && deref(s.Terminal) {
			nowG = " " + g.terminal + " terminal"
		}
	}
	head := st.muted.Render("from ") + st.text.Render(oneLine(sim.from)) + st.muted.Render(" "+g.dot+" now ") + st.bold.Render(oneLine(now)) + st.success.Render(nowG)
	if sim.busy {
		head += "  " + st.accent.Render(m.spinGlyph()+" running")
	}
	obj := "{}"
	if sim.object != "" {
		obj = oneLine(sim.object)
	}
	out := []string{" " + fitStyled(head, iw-2, g.ellipsis),
		" " + fitStyled(st.muted.Render("object ")+st.text.Render(obj)+st.muted.Render("  (E edits it in $EDITOR)"), iw-2, g.ellipsis)}
	if sim.out != nil && sim.stamp != m.snap.stamp {
		out = append(out, " "+st.warning.Render(fitStyled(g.warn+" the model changed since this ran: x starts again", iw-2, g.ellipsis)))
	}
	for _, p := range sim.err {
		for _, l := range wrap(g.errG+" "+oneLine(p.Message), iw-3) {
			out = append(out, " "+st.er.Render(g.text(l)))
		}
	}
	if sim.out != nil {
		out = append(out, m.simSummary(sim.out, iw)...)
	}
	return append(out, "")
}

// simSummary is what a run says as a whole: the rules that fail at the
// start (steps list a rule only when its result changes, so these are
// the baseline), the rules not checked, and its note.
func (m *Model) simSummary(o *model.SimOutput, iw int) []string {
	st, g := m.st, m.g
	var out []string
	// The run's baseline: steps list a rule only when its result
	// changes, so the rules that already fail at the start are here.
	for i, r := range o.StartRules {
		if i == maxSimRuleRows {
			out = append(out, " "+st.muted.Render(fitStyled("at the start: +"+strconv.Itoa(len(o.StartRules)-i)+" more", iw-2, g.ellipsis)))
			break
		}
		out = append(out, " "+m.simRuleLine(r, "at the start: ", iw-2))
	}
	if n := len(o.Unchecked); n > 0 {
		var parts []string
		for i, u := range o.Unchecked {
			if i == maxSimRuleRows {
				parts = append(parts, "+"+strconv.Itoa(n-i)+" more")
				break
			}
			parts = append(parts, oneLine(u.Rule)+" ("+oneLine(strings.Join(u.Missing, ", "))+")")
		}
		out = append(out, " "+st.muted.Render(fitStyled("not checked, the object leaves out: "+strings.Join(parts, "; "), iw-2, g.ellipsis)))
	}
	if o.Note != "" {
		for _, l := range wrap(oneLine(o.Note), max(iw-3, 8)) {
			out = append(out, " "+st.muted.Render(l))
		}
	}
	return out
}

// maxSimRuleRows is how many rules (or other machines) a part of the
// Simulate tab lists before "+N more".
const maxSimRuleRows = 8

// simRuleLine is one rule's result in a simulation, cut to w: fail is an
// error mark, error (it cannot be evaluated) a warning, pass a check (it
// holds again after a fail or an error, now holds after unchecked),
// unchecked a dot with the field it misses; a result this version does
// not know is shown as it is, muted.
func (m *Model) simRuleLine(r model.SimRuleResult, lead string, w int) string {
	st, g := m.st, m.g
	var mark, verb, why string
	style := st.muted
	switch r.Result {
	case "fail":
		mark, style, verb, why = g.errG, st.er, "fails", r.Message
	case "error":
		mark, style, verb, why = g.warn, st.warning, "cannot be evaluated", r.Error
	case "pass":
		mark, style, verb = g.check, st.success, "holds again"
		switch r.Was {
		case "":
			verb = "holds"
		case model.ResultUnchecked:
			verb = "now holds"
		}
	case model.ResultUnchecked:
		mark, verb, why = g.dot, "is not checked", "the object leaves out "+strings.Join(r.Missing, ", ")
	default:
		mark, verb = g.dot, oneLine(r.Result)
	}
	line := mark + " " + lead + "rule " + oneLine(r.Rule) + " " + verb
	if why != "" {
		line += ": " + oneLine(why)
	}
	return style.Render(fitStyled(line, max(w, 8), g.ellipsis))
}

// simStepRows are one event's rows: its outcome, then each guard tried
// (pass, fail or the error) and the note.
func (m *Model) simStepRows(i int, ev simEv, step *model.SimStep, cur bool, iw int) []string {
	st, g := m.st, m.g
	num := st.on(st.muted, cur).Render(fmt.Sprintf("%2d ", i+1))
	name := st.on(st.warning, cur).Render(g.event + " " + oneLine(ev.name))
	pl := ""
	if p := strings.TrimSpace(ev.payload); p != "" && p != "{}" {
		pl = st.on(st.muted, cur).Render("  " + oneLine(p))
	}
	if step == nil {
		return []string{" " + m.row(num+st.on(st.muted, cur).Render(m.spinGlyph()+" ")+name+pl, "", iw-2, cur)}
	}
	mark := st.on(st.success, cur).Render(g.check + " ")
	what := st.on(st.text, cur).Render("  " + oneLine(step.From+" "+g.arrow+" "+step.To))
	if step.Outcome != model.SimFired {
		mark = st.on(st.er, cur).Render(g.errG + " ")
		what = st.on(st.er, cur).Render("  " + step.Outcome + " in " + oneLine(step.From))
	}
	rows := []string{" " + m.row(num+mark+name+what+pl, "", iw-2, cur)}
	for _, c := range step.Candidates {
		if c.Guard == "" && c.Result == "pass" && step.Outcome == model.SimFired {
			continue
		}
		res := st.success.Render("pass")
		switch c.Result {
		case "fail":
			res = st.er.Render("fail")
		case "error":
			res = st.er.Render("error")
		}
		guard := st.muted.Render("no guard")
		if c.Guard != "" {
			guard = st.accent.Render(g.guard) + " " + st.text.Render(oneLine(c.Guard))
		}
		// The result stays in view: the transition and guard give way.
		room := iw - 7
		left := fitStyled(st.muted.Render(oneLine(c.Transition)+"  ")+guard, max(room-width(res)-2, 1), g.ellipsis)
		rows = append(rows, "      "+left+"  "+res)
		if c.Result == "error" && c.Error != "" {
			// The engine's message, whole: it says why the guard could
			// not be evaluated.
			for _, l := range wrap(oneLine(c.Error), max(room-2, 8)) {
				rows = append(rows, "        "+st.er.Render(l))
			}
		}
	}
	// The object's other machines that took the event with it (or kept
	// it from firing), then what the fired transitions' effects changed,
	// then the rules whose result changed with the step (a report: the
	// step still fired).
	for i, o := range step.Others {
		if i == maxSimRuleRows {
			rows = append(rows, "      "+st.muted.Render(fitStyled("+"+strconv.Itoa(len(step.Others)-i)+" more machines", max(iw-7, 8), g.ellipsis)))
			break
		}
		style, what := st.text, oneLine(o.From+" "+g.arrow+" "+o.To)
		if o.Outcome != model.SimFired {
			style, what = st.er, oneLine(o.Outcome+" in "+o.From)
		}
		line := st.muted.Render("with ") + st.text.Render(oneLine(o.Machine)) + st.muted.Render(": ") + style.Render(what)
		if o.Note != "" {
			line += st.muted.Render(" " + g.dash + " " + oneLine(o.Note))
		}
		rows = append(rows, "      "+fitStyled(line, max(iw-7, 8), g.ellipsis))
	}
	for _, c := range step.Changes {
		line := st.muted.Render("set ") + st.text.Render(oneLine(c.Path)) + st.muted.Render(": ") +
			st.text.Render(simChangeValue(c.Before, c.Truncated, g.ellipsis)) + st.muted.Render(" "+g.arrow+" ") + st.text.Render(simChangeValue(c.After, c.Truncated, g.ellipsis))
		rows = append(rows, "      "+fitStyled(line, max(iw-7, 8), g.ellipsis))
	}
	for _, r := range step.Rules {
		rows = append(rows, "      "+m.simRuleLine(r, "", iw-7))
	}
	if step.Note != "" {
		for _, l := range wrap(oneLine(step.Note), max(iw-7, 8)) {
			rows = append(rows, "      "+st.muted.Render(l))
		}
	}
	return rows
}

// simValue is a value of a simulated object as compact JSON, as payloads
// are written; absent (nil) says so.
func simValue(v any, ell string) string {
	if v == nil {
		return "(absent)"
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return oneLine(fmt.Sprint(v))
	}
	out := strings.TrimSpace(b.String())
	if r := []rune(out); len(r) > maxSimValue {
		// Drawn on one line and cut to the pane anyway: a large list is
		// never escaped whole each frame.
		out = string(r[:maxSimValue]) + ell
	}
	return oneLine(out)
}

// simChangeValue is one side of a change: a value core cut (its change
// marked truncated; core's text, "… (truncated: N bytes)") as that text,
// else as simValue draws it.
func simChangeValue(v any, truncated bool, ell string) string {
	if t, ok := v.(string); ok && truncated && strings.Contains(t, "(truncated: ") {
		if r := []rune(t); len(r) > maxSimValue {
			t = string(r[:maxSimValue]) + ell
		}
		return oneLine(t)
	}
	return simValue(v, ell)
}

// maxSimValue is how many characters of a value the simulator draws.
const maxSimValue = 400
