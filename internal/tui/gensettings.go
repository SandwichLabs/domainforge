//go:build !js

package tui

import (
	"context"
	"fmt"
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
// enabled (gen enable|disable) and one per key the file sets or gen set
// takes (the output, then the target's settings, then keys the file sets
// that the target does not have), each with its value, where it comes
// from and what is wrong with it. The rows come from gen settings, which
// reads gen: as the file has it, so a section that does not resolve (gen
// targets and the dry run fail) is shown and can be repaired. enter or e
// edits the row (a cell form; a choice is a picker, a yes/no flips),
// space flips enabled or a yes/no, x or backspace unsets (back to the
// default, or a key the target does not have removed; undoable, so it
// asks nothing). Each is one runOp: one log line, one undo step, the busy
// rule and the read-only gate. The tab shows the target under [1]'s
// cursor while [1] has the focus or was the last panel focused, else the
// focused output's (genSetTarget); its cursor is anchored by key
// (gw.setKey). The keys wait while the rows shown are not the current
// snapshot's (genWait).

// enabledKey is the Settings tab's enabled row.
const enabledKey = "enabled"

// genSetAt is the at of a Settings cell form: gen:<target>/<key>.
const genSetAt = "gen:"

// setRow is one row of the Settings tab. id is its identity and the key
// gen unset takes: the key, or for a key the target does not have whose
// name another row has (enabled or output written under settings:),
// settings.<key>.
type setRow struct {
	id                            string
	key, value, source, kind, doc string
	values                        []string
	problem                       string // why the value does not resolve
	declared                      bool   // false: a key the target does not have (x removes it)
}

// genSetTarget is the target the Settings tab shows (gw.setTarget, as of
// the user's last move: followTarget).
func (m *Model) genSetTarget() *core.GenTargetSettings {
	name := m.gw.setTarget
	if name == "" {
		name = m.focusedTarget()
	}
	for i := range m.gw.cfg {
		if m.gw.cfg[i].Name == name {
			return &m.gw.cfg[i]
		}
	}
	return nil
}

// focusedTarget is the target under [1]'s cursor while [1] has the focus
// or was the last panel focused (the main pane after it); else the
// focused output's, else [1]'s. A disabled target has no outputs in the
// dry run: [1] reaches it.
func (m *Model) focusedTarget() string {
	name, _ := m.genTargetName()
	if m.gw.focus == gTargets || m.gw.last == gTargets {
		return name
	}
	if f := m.genFile(); f != nil && f.Target != "" {
		return f.Target
	}
	return name
}

// followTarget makes the Settings tab show the focused target. It runs
// when the user moves in [1] or [2], focuses a panel or changes tab,
// never after a run: a write that disables the target shown (its outputs
// leave the dry run) keeps it shown.
func (m *Model) followTarget() { m.gw.setTarget = m.focusedTarget() }

// setRows are the Settings tab's rows for t: enabled, then its keys as
// gen settings read them.
func setRows(t *core.GenTargetSettings) []setRow {
	en := "false"
	if t.Enabled {
		en = "true"
	}
	rows := []setRow{{id: enabledKey, key: enabledKey, value: en, kind: enabledKey, declared: true,
		doc: "whether gen all runs it (gen enable, gen disable)"}}
	for _, k := range t.Keys {
		r := setRow{id: k.Key, key: k.Key, value: k.Value, source: k.Source, kind: k.Kind, doc: k.Doc,
			values: k.Values, problem: k.Problem, declared: k.Declared}
		if !k.Declared && (k.Key != strings.TrimSpace(k.Key) ||
			slices.ContainsFunc(rows, func(o setRow) bool { return o.key == k.Key })) {
			r.id = core.SettingsPrefix + k.Key
		}
		rows = append(rows, r)
	}
	return rows
}

// setCur is the Settings tab's row under the cursor (by key; the first
// row when the key is not the target's), its index, and the rows.
func (m *Model) setCur() (*core.GenTargetSettings, []setRow, int) {
	t := m.genSetTarget()
	if t == nil {
		return nil, nil, -1
	}
	rows := setRows(t)
	i := max(slices.IndexFunc(rows, func(r setRow) bool { return r.id == m.gw.setKey }), 0)
	return t, rows, i
}

// inSettings reports whether the Settings tab has the keys: the main pane
// focused on it.
func (m *Model) inSettings() bool { return m.gw.focus == focusMain && m.gw.tab == tabSettings }

// targetsCurrent reports whether the targets and the Settings rows shown
// are the current snapshot's.
func (m *Model) targetsCurrent() bool {
	gw := &m.gw
	return !gw.targetsBusy && gw.targetsSnap == m.snap.gen && !gw.cfgBusy && gw.cfgSnap == m.snap.gen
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
			gw.setKey = rows[min(max(i+d, 0), len(rows)-1)].id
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
			return m.say(m.noSettings()), true
		}
		r := rows[i]
		gw.setKey = r.id
		switch {
		case s == "x" || s == "backspace":
			return m.unsetSetting(t, r), true
		case !r.declared:
			return m.say(oneLine(t.Name+"."+r.key) + " is not a setting of " + t.Name + " " + m.g.dash + " x removes it"), true
		case s == "space" && r.kind != enabledKey && r.kind != gen.KindBool:
			return m.say("space flips enabled and yes/no settings " + m.g.dash + " enter edits " + r.key), true
		case r.kind == enabledKey || r.kind == gen.KindBool:
			return m.flipSetting(t, r), true
		}
		return m.editSetting(t, r), true
	default:
		return nil, false
	}
	return nil, true
}

// noSettings says why the Settings tab shows no target.
func (m *Model) noSettings() string {
	gw := &m.gw
	switch {
	case len(gw.cfgErr) > 0:
		return "The settings did not read: " + oneLine(gw.cfgErr[0].Message)
	case gw.cfg == nil:
		return "Reading the settings" + m.g.ellipsis
	}
	return "Select a target in [1] or an output in [2] to see its settings"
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

// setDone is a settings write's success: the targets and rows are read
// again (the snapshot that follows makes the dry run stale too) and a
// toast says what changed. A write that left domainforge.yaml as it was
// may still have written the project's pending normalisation (a hand
// rename moves a file): the toast says so.
func setDone(msg string) func(m *Model, out core.EditOut) tea.Cmd {
	return func(m *Model, out core.EditOut) tea.Cmd {
		m.closeForm()
		m.gw.targetsSnap, m.gw.cfgSnap = -1, -1
		wrote := slices.ContainsFunc(out.Files, func(f core.FileChange) bool { return f.Path == model.ProjectFile })
		switch {
		case out.Action == core.ActionUnchanged:
			return m.say("Nothing changed: domainforge.yaml already says so")
		case !wrote:
			n := len(out.Files)
			return m.say(fmt.Sprintf("domainforge.yaml already says so %s wrote the project's pending changes (%d file%s, as fmt would)",
				m.g.dash, n, plural(n)))
		}
		return m.say(m.g.check + " " + msg)
	}
}

// flipSetting flips enabled (gen enable|disable) or a yes/no setting
// (gen set KEY true|false).
func (m *Model) flipSetting(t *core.GenTargetSettings, r setRow) tea.Cmd {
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

// unsetSetting returns a row to its default, or removes a key the target
// does not have (gen unset); a row at its default already says so and
// writes nothing.
func (m *Model) unsetSetting(t *core.GenTargetSettings, r setRow) tea.Cmd {
	switch {
	case r.kind == enabledKey:
		return m.say("enabled has no unset: space enables or disables " + t.Name)
	case r.source == gen.FromDefault:
		return m.say(t.Name + "." + r.key + " is at its default already")
	}
	done := t.Name + "." + oneLine(r.key) + " back to its default"
	switch {
	case !r.declared:
		done = oneLine(r.key) + " removed from " + t.Name + "'s settings"
	case r.key == gen.OutputKey && m.generatedBy(t.Name):
		done += movedNote(r.value)
	}
	then := setDone(done)
	if !r.declared {
		// The row goes: the cursor moves to the one after it (by
		// identity), else the one before.
		rows := setRows(t)
		i := slices.IndexFunc(rows, func(o setRow) bool { return o.id == r.id })
		next := rows[max(i-1, 0)].id
		if i+1 < len(rows) {
			next = rows[i+1].id
		}
		then = func(m *Model, out core.EditOut) tea.Cmd {
			cmd := setDone(done)(m, out)
			m.gw.setKey = next
			return cmd
		}
	}
	op := fileGuarded(core.GenUnset(), model.ProjectFile, m.genSetGuard())
	return runOp(m, op, core.GenUnsetIn{Target: t.Name, Key: r.id}, opSpec[core.EditOut]{then: then})
}

// generatedBy reports whether gen/.manifest lists files of the target
// (gen targets' hash): moving its output then leaves them behind.
func (m *Model) generatedBy(name string) bool {
	return slices.ContainsFunc(m.gw.targets, func(t core.GenTargetInfo) bool { return t.Name == name && t.Hash != "" })
}

// movedNote is what a toast adds after an output moved from old: the
// files generated there stay (a run never removes outside where its
// target writes; the dry run lists them as stale).
func movedNote(old string) string {
	return "; files generated at " + oneLine(old) + " stay (remove them by hand)"
}

// editSetting opens the cell form for a row: a picker over a choice's
// values, else a text input with the value. Submitting the value shown
// writes nothing.
func (m *Model) editSetting(t *core.GenTargetSettings, r setRow) tea.Cmd {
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
	hint := "enter set " + m.g.dot + " esc cancel"
	if r.kind == gen.KindEnum {
		hint = m.g.updown + " choose " + m.g.dot + " enter set " + m.g.dot + " esc cancel"
	}
	m.form = &form{at: genSetAt + name + "/" + r.id, watch: model.ProjectFile, row: true, rowIdx: -1,
		title: "Set " + name + "." + r.key, fields: []*formField{fl}, hint: hint,
		submit: func(m *Model, v []string) tea.Cmd {
			if v[0] == cur {
				m.closeFormNow()
				return m.say("Nothing changed")
			}
			done := name + "." + r.key + " set to " + oneLine(v[0]) + " in domainforge.yaml"
			if r.key == gen.OutputKey && m.generatedBy(name) {
				done += movedNote(cur)
			}
			return runOp(m, core.GenSet(), core.GenSetIn{Target: name, Key: r.key, Value: v[0]},
				opSpec[core.EditOut]{then: setDone(done), fail: formFail})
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
	ref := t.Name + "." + oneLine(r.key)
	var set []palCmd
	if r.declared {
		set = []palCmd{{"Edit " + ref, "e", wsGenerate, cli("gen.set", core.GenSetIn{Target: t.Name, Key: r.key, Value: "<value>"})}}
	}
	if r.kind == gen.KindBool {
		v := "true"
		if r.value == "true" {
			v = "false"
		}
		set = []palCmd{{"Set " + ref + " to " + v, "space", wsGenerate, cli("gen.set", core.GenSetIn{Target: t.Name, Key: r.key, Value: v})}}
	}
	out := set
	if r.source != gen.FromDefault {
		label := "Unset " + ref + " (back to the default)"
		if !r.declared {
			label = "Remove " + ref + " (not a setting of " + t.Name + ")"
		}
		out = append(out, palCmd{label, "x", wsGenerate, cli("gen.unset", core.GenUnsetIn{Target: t.Name, Key: r.id})})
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
