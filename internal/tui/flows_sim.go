//go:build !js

package tui

// The Simulate tab: step a machine through events from a state, without
// writing anything. x starts from the focused state and opens the picker
// of the events allowed there; each event chosen (with its payload,
// inline) runs machine simulate over the whole history, a read, so the
// tab shows each step's outcome and every guard's pass or fail with the
// CEL message. E edits the object's sample payload in $EDITOR, backspace
// takes the last event back. While a step is in flight, the keys that
// pick the next event (and E) wait (flowsWait): the events allowed depend
// on the state it reaches. A run that fails (a payload that does not read)
// undoes only what its caller changed: the event just added, or the
// object's payload just edited; the error shows in the tab.

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// simRun is a simulation: where it starts, the events so far and the last
// run's result.
type simRun struct {
	mach   string // the machine it runs on
	from   string // the state it starts in
	object string // the object's sample payload (JSON or YAML); "" none
	draft  string // a payload E gave that did not read: E opens it again to fix
	events []simEv
	out    *model.SimOutput
	probs  []contract.Problem
	err    []contract.Problem
	busy   bool
	seq    int    // results of an older run (or a restart) are dropped
	stamp  string // the project stamp the result is for
	row    int
}

type simEv struct{ name, payload string }

// simNow is the state the simulation is in.
func (s *simRun) now() string {
	if s.out != nil && len(s.out.Steps) == len(s.events) {
		return s.out.Final
	}
	return s.from
}

// simStart is x: a new simulation from the focused state (the object's
// payload is kept for the same machine), then the event picker.
func (m *Model) simStart() tea.Cmd {
	e, s := m.fwMachine(), m.fwState()
	if e == nil || s == nil || m.fw.flowShown {
		return m.say("Select a state ([2]): x simulates from it")
	}
	fw := &m.fw
	obj := ""
	if fw.sim.mach == e.ref() {
		obj = fw.sim.object
	}
	fw.sim = simRun{mach: e.ref(), from: s.Name, object: obj, seq: fw.sim.seq + 1, stamp: m.snap.stamp}
	fw.tab = mtSimulate
	m.fwFocus(focusMain)
	return m.simNext()
}

// simAllowed are the events of the transitions out of state, in order.
func simAllowed(mach *model.DocMachine, state string) []string {
	var out []string
	for _, t := range mach.Transitions {
		if t.From == state && !contains(out, t.Event) {
			out = append(out, t.Event)
		}
	}
	return out
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// simNext opens the picker of the next event: those allowed in the state
// the simulation is in, with an inline payload.
func (m *Model) simNext() tea.Cmd {
	e := m.fwMachine()
	sim := &m.fw.sim
	if e == nil || sim.mach != e.ref() {
		return m.say("Select a state ([2]) and press x to simulate from it")
	}
	now := sim.now()
	allowed := simAllowed(e.mach, now)
	if len(allowed) == 0 {
		return m.say("No transition leaves " + now + ": the simulation ends here (x starts again)")
	}
	m.form = &form{create: true, row: true, sentence: true, at: "flows", title: "Next event in " + now,
		fields: []*formField{choiceField(m.g.event+" on", allowed, allowed[0]), textField("payload", "{}")},
		hint:   "an event allowed in " + now + " (" + m.g.updown + " picks) " + m.g.dot + " payload: its fields as JSON " + m.g.dot + " enter fire " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			m.closeFormNow()
			sim := &m.fw.sim
			sim.events = append(sim.events, simEv{name: v[0], payload: v[1]})
			return m.simRunCmd(func(sim *simRun) { sim.events = sim.events[:max(len(sim.events)-1, 0)] }, "")
		}}
	return nil
}

// simBack takes the last event back and runs the rest again.
func (m *Model) simBack() tea.Cmd {
	sim := &m.fw.sim
	if len(sim.events) == 0 {
		return nil
	}
	sim.events = sim.events[:len(sim.events)-1]
	if len(sim.events) == 0 {
		sim.out, sim.probs, sim.err = nil, nil, nil
		sim.seq++
		return nil
	}
	return m.simRunCmd(nil, "")
}

// simObjectPayload edits the object's sample payload in $EDITOR, then
// runs the events again on it (with none yet, the run only reads the
// payload). One that does not read leaves the payload as it was and the
// events in place.
func (m *Model) simObjectPayload() tea.Cmd {
	sim := &m.fw.sim
	if sim.mach == "" {
		return m.say("x starts a simulation first")
	}
	text := sim.object
	if sim.draft != "" {
		text = sim.draft
	}
	if strings.TrimSpace(text) == "" {
		text = "{}\n"
	}
	mach := sim.mach
	return m.editText(text, func(m *Model, s string) tea.Cmd {
		sim := &m.fw.sim
		if sim.mach != mach {
			return nil
		}
		was, bad := sim.object, strings.TrimSpace(s)
		sim.object, sim.draft = bad, ""
		ok := ""
		if len(sim.events) == 0 {
			ok = "The object's payload is set: x or enter picks an event"
		}
		return m.simRunCmd(func(sim *simRun) { sim.object, sim.draft = was, bad }, ok)
	})
}

// simRunCmd runs machine simulate over the whole history. A run that does
// not read (a payload that is not JSON, say) calls undo, which takes back
// what the caller changed, and keeps the last good result; toast is said
// when it runs.
func (m *Model) simRunCmd(undo func(sim *simRun), toast string) tea.Cmd {
	sim := &m.fw.sim
	sim.seq++
	sim.busy = true
	seq, stamp := sim.seq, m.snap.stamp
	in := core.MachineSimulateIn{Machine: sim.mach, From: sim.from, Object: sim.object}
	for _, e := range sim.events {
		ev := e.name
		if p := strings.TrimSpace(e.payload); p != "" && p != "{}" {
			ev += "=" + p
		}
		in.Event = append(in.Event, ev)
	}
	return readOp(m, m.ctx, core.MachineSimulate(), in, func(m *Model, res core.Result[model.SimOutput], err error, line string) tea.Cmd {
		sim := &m.fw.sim
		if sim.seq != seq {
			return nil // restarted, or a newer run
		}
		sim.busy = false
		m.logLine(line, err != nil, "domainforge machine simulate "+quoteRef(sim.mach))
		if err != nil {
			sim.err = contract.ProblemsOf(err)
			if len(sim.err) == 0 {
				sim.err = []contract.Problem{{Code: "internal", Severity: contract.SeverityError, Message: err.Error()}}
			}
			if undo != nil {
				undo(sim)
			}
		} else {
			out := res.Data
			sim.out, sim.probs, sim.err, sim.stamp = &out, res.Problems, nil, stamp
		}
		sim.row = max(len(sim.events)-1, 0)
		if err == nil && toast != "" {
			return tea.Batch(m.say(toast), m.replay())
		}
		return m.replay()
	})
}

// quoteRef is a machine reference as the command line shows it (the log
// line's prefix, to coalesce one simulation's runs).
func quoteRef(ref string) string {
	if strings.ContainsAny(ref, "#'\" ") {
		return "'" + ref + "'"
	}
	return ref
}
