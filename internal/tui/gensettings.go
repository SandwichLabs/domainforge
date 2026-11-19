//go:build !js

package tui

import (
	"context"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Generate's Settings tab edits the shown target in place: a row for
// enabled (gen enable|disable) and one per key gen set takes (the output,
// then the target's settings), each with its resolved value and where it
// comes from. enter or e edits the row (a cell form; a choice is a
// picker, a yes/no flips), space flips enabled or a yes/no, x or
// backspace unsets (back to the default; undoable, so it asks nothing).
// Each is one runOp: one log line, one undo step, the busy rule and the
// read-only gate. The tab shows the target of the focused output, else
// the one under [1]'s cursor (genSetTarget); its cursor is anchored by
// key (gw.setKey). The keys wait while the targets shown are not the
// current snapshot's (genWait).

// enabledKey is the Settings tab's enabled row.
const enabledKey = "enabled"

// genSetAt is the at of a Settings cell form: gen:<target>/<key>.
const genSetAt = "gen:"

// setRow is one row of the Settings tab.
type setRow struct {
	key, value, source, kind, doc string
	values                        []string
}

// genSetTarget is the target the Settings tab shows: the focused
// output's, else the one under [1]'s cursor, as of the user's last move
// (gw.setTarget, followTarget).
func (m *Model) genSetTarget() *core.GenTargetInfo {
	name := m.gw.setTarget
	if name == "" {
		name = m.focusedTarget()
	}
	for i := range m.gw.targets {
		if m.gw.targets[i].Name == name {
			return &m.gw.targets[i]
		}
	}
	return nil
}

// focusedTarget is the focused output's target, else the one under [1]'s
// cursor.
func (m *Model) focusedTarget() string {
	if f := m.genFile(); f != nil && f.Target != "" {
		return f.Target
	}
	if t := m.genTarget(); t != nil {
		return t.Name
	}
	return ""
}

// followTarget makes the Settings tab show the focused target. It runs
// when the user moves in [1] or [2] or changes tab, never after a run: a
// write that disables the target shown (its outputs leave the dry run)
// keeps it shown.
func (m *Model) followTarget() { m.gw.setTarget = m.focusedTarget() }

// setRows are the Settings tab's rows for t: enabled, the output, then
// its settings, as gen targets resolved them.
func setRows(t *core.GenTargetInfo) []setRow {
	en := "false"
	if t.Enabled {
		en = "true"
	}
	rows := []setRow{{key: enabledKey, value: en, kind: enabledKey, doc: "whether gen all runs it (gen enable, gen disable)"}}
	gt := gen.TargetNamed(t.Name)
	add := func(k, v, src string) {
		r := setRow{key: k, value: v, source: src, kind: gen.KindString}
		if gt != nil {
			if s, ok := gt.Key(k); ok {
				r.kind, r.doc, r.values = s.Kind(), s.Doc, s.Values
			}
		}
		rows = append(rows, r)
	}
	add(gen.OutputKey, t.Output, t.OutputSource)
	for _, s := range t.Settings {
		add(s.Key, s.Value, s.Source)
	}
	return rows
}

// setCur is the Settings tab's row under the cursor (by key; the first
// row when the key is not the target's), its index, and the rows.
func (m *Model) setCur() (*core.GenTargetInfo, []setRow, int) {
	t := m.genSetTarget()
	if t == nil {
		return nil, nil, -1
	}
	rows := setRows(t)
	i := max(slices.IndexFunc(rows, func(r setRow) bool { return r.key == m.gw.setKey }), 0)
	return t, rows, i
}

// inSettings reports whether the Settings tab has the keys: the main pane
// focused on it.
func (m *Model) inSettings() bool { return m.gw.focus == focusMain && m.gw.tab == tabSettings }

// targetsCurrent reports whether the targets shown are the current
// snapshot's.
func (m *Model) targetsCurrent() bool {
	return !m.gw.targetsBusy && m.gw.targetsSnap == m.snap.gen
}

// setsTargets reports whether k, typed in Generate now, acts on the
// targets shown: space in [1], and every key the Settings tab takes (its
// moves too: a verb typed after them must land on the row they reach).
func (m *Model) setsTargets(k tea.KeyPressMsg) bool {
	km := m.keys
	switch {
	case m.inSettings():
		switch k.String() {
		case "space", "enter", "e", "x", "backspace":
			return true
		}
		return key.Matches(k, km.Down, km.Up, km.Top, km.Bottom)
	case m.gw.focus == gTargets:
		return k.String() == "space"
	}
	return false
}

// settingsKey handles a key on the Settings tab; ok is false for the keys
// it leaves to the workspace (tabs, panels, esc).
func (m *Model) settingsKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	gw := &m.gw
	km := m.keys
	t, rows, i := m.setCur()
	move := func(d int) {
		if len(rows) > 0 {
			gw.setKey = rows[min(max(i+d, 0), len(rows)-1)].key
		}
	}
	switch s := k.String(); {
	case key.Matches(k, km.Down):
		move(1)
	case key.Matches(k, km.Up):
		move(-1)
	case key.Matches(k, km.Top):
		move(-len(rows))
	case key.Matches(k, km.Bottom):
		move(len(rows))
	case s == "space" || s == "enter" || s == "e" || s == "x" || s == "backspace":
		if t == nil {
			return m.say("Select a target or an output to see its settings"), true
		}
		r := rows[i]
		gw.setKey = r.key
		switch s {
		case "space":
			if r.kind != enabledKey && r.kind != gen.KindBool {
				return m.say("space flips enabled and yes/no settings " + m.g.dash + " enter edits " + r.key), true
			}
			return m.flipSetting(t, r), true
		case "x", "backspace":
			return m.unsetSetting(t, r), true
		}
		if r.kind == enabledKey || r.kind == gen.KindBool {
			return m.flipSetting(t, r), true
		}
		return m.editSetting(t, r), true
	default:
		return nil, false
	}
	return nil, true
}

// genSetGuard is the stamp of domainforge.yaml the targets shown were
// read from: a verb without a form (flip, unset, space in [1]) refuses
// once the file changed since (fileGuarded).
func (m *Model) genSetGuard() string { return m.snap.files[model.ProjectFile] }

// fileGuarded wraps op so it runs only while the file at path is as it
// was at stamp (checked under the executor's lock, like stampGuarded).
func fileGuarded[In, Out any](op core.Op[In, Out], path, stamp string) core.Op[In, Out] {
	run := op.Run
	op.Run = func(ctx context.Context, d core.Deps, in In) (core.Result[Out], error) {
		if _, now := fingerprint(d); now[path] != stamp {
			return core.Result[Out]{}, contract.Fail(contract.ExitConflict, codeChangedSinceShown,
				path+" changed since this was shown; nothing was written: look again, then retry", "")
		}
		return run(ctx, d, in)
	}
	return op
}

// setDone is a settings write's success: the targets are read again (the
// snapshot that follows makes the dry run stale too) and a toast says
// what changed.
func setDone(msg string) func(m *Model, out core.EditOut) tea.Cmd {
	return func(m *Model, out core.EditOut) tea.Cmd {
		m.closeForm()
		m.gw.targetsSnap = -1
		if out.Action == core.ActionUnchanged {
			return m.say("Nothing changed: domainforge.yaml already says so")
		}
		return m.say(m.g.check + " " + msg)
	}
}

// flipSetting flips enabled (gen enable|disable) or a yes/no setting
// (gen set KEY true|false).
func (m *Model) flipSetting(t *core.GenTargetInfo, r setRow) tea.Cmd {
	if r.kind == enabledKey {
		return m.toggleTargetNamed(t.Name, t.Enabled)
	}
	v := "true"
	if r.value == "true" {
		v = "false"
	}
	op := fileGuarded(core.GenSet(), model.ProjectFile, m.genSetGuard())
	return runOp(m, op, core.GenSetIn{Target: t.Name, Key: r.key, Value: v},
		opSpec[core.EditOut]{then: setDone(t.Name + "." + r.key + " set to " + v + " in domainforge.yaml")})
}

// unsetSetting returns a row to its default (gen unset); a row at its
// default already says so and writes nothing.
func (m *Model) unsetSetting(t *core.GenTargetInfo, r setRow) tea.Cmd {
	switch {
	case r.kind == enabledKey:
		return m.say("enabled has no unset: space enables or disables " + t.Name)
	case r.source == gen.FromDefault:
		return m.say(t.Name + "." + r.key + " is at its default already")
	}
	op := fileGuarded(core.GenUnset(), model.ProjectFile, m.genSetGuard())
	return runOp(m, op, core.GenUnsetIn{Target: t.Name, Key: r.key},
		opSpec[core.EditOut]{then: setDone(t.Name + "." + r.key + " back to its default")})
}

// editSetting opens the cell form for a row: a picker over a choice's
// values, else a text input with the value. Submitting the value shown
// writes nothing.
func (m *Model) editSetting(t *core.GenTargetInfo, r setRow) tea.Cmd {
	if m.readOnly() {
		return m.say(readOnlyMsg)
	}
	var fl *formField
	if r.kind == gen.KindEnum {
		fl = choiceField(r.key, r.values, r.value)
	} else {
		fl = textField(r.key, r.value)
	}
	name, cur := t.Name, r.value
	hint := "enter set " + m.g.dot + " esc cancel (x on the row unsets)"
	if r.kind == gen.KindEnum {
		hint = m.g.updown + " choose " + m.g.dot + " enter set " + m.g.dot + " esc cancel"
	}
	m.form = &form{at: genSetAt + name + "/" + r.key, watch: model.ProjectFile, row: true, rowIdx: -1,
		title: "Set " + name + "." + r.key, fields: []*formField{fl}, hint: hint,
		submit: func(m *Model, v []string) tea.Cmd {
			if v[0] == cur {
				m.closeFormNow()
				return m.say("Nothing changed")
			}
			return runOp(m, core.GenSet(), core.GenSetIn{Target: name, Key: r.key, Value: v[0]},
				opSpec[core.EditOut]{then: setDone(name + "." + r.key + " set to " + oneLine(v[0]) + " in domainforge.yaml"), fail: formFail})
		}}
	return nil
}

// toggleTargetNamed enables or disables a target (gen enable|disable),
// from what was shown: on is whether it showed enabled.
func (m *Model) toggleTargetNamed(name string, on bool) tea.Cmd {
	state, op := "enabled", core.GenEnable()
	if on {
		state, op = "disabled", core.GenDisable()
	}
	return runOp(m, fileGuarded(op, model.ProjectFile, m.genSetGuard()), core.GenToggleIn{Target: name},
		opSpec[core.EditOut]{then: setDone(name + " " + state + " in domainforge.yaml")})
}

// settingsCommands are the palette's Settings verbs, for the row under
// the cursor (listed while the tab has the keys).
func (m *Model) settingsCommands() []palCmd {
	t, rows, i := m.setCur()
	if t == nil || !m.inSettings() {
		return nil
	}
	r := rows[i]
	cli := m.cliLine
	if r.kind == enabledKey {
		verb, op := "Disable", "gen.disable"
		if !t.Enabled {
			verb, op = "Enable", "gen.enable"
		}
		return []palCmd{{verb + " " + t.Name, "space", wsGenerate, cli(op, core.GenToggleIn{Target: t.Name})}}
	}
	ref := t.Name + "." + r.key
	set := palCmd{"Edit " + ref, "e", wsGenerate, cli("gen.set", core.GenSetIn{Target: t.Name, Key: r.key, Value: "<value>"})}
	if r.kind == gen.KindBool {
		v := "true"
		if r.value == "true" {
			v = "false"
		}
		set = palCmd{"Set " + ref + " to " + v, "space", wsGenerate, cli("gen.set", core.GenSetIn{Target: t.Name, Key: r.key, Value: v})}
	}
	out := []palCmd{set}
	if r.source != gen.FromDefault {
		out = append(out, palCmd{"Unset " + ref + " (back to the default)", "x", wsGenerate, cli("gen.unset", core.GenUnsetIn{Target: t.Name, Key: r.key})})
	}
	return out
}

// sourceWord is how the Settings tab names where a value comes from.
func sourceWord(src string) string {
	if src == gen.FromProject {
		return "file"
	}
	return src
}

// isGenSetForm reports whether the open form is a Settings cell form.
func (m *Model) isGenSetForm() bool { return m.form != nil && strings.HasPrefix(m.form.at, genSetAt) }
