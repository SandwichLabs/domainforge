//go:build !js

package tui

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The command palette (: or ctrl+p) is one fuzzy box over every TUI
// action, with its key and its CLI form, the model's elements (jump),
// schema.org types (once db status says a database is installed; the
// search reads the database only, lock-free) and recent picks. enter runs
// or jumps; tab previews (an element is selected in Domain behind the box).
// A command runs as its key does, in its workspace, so the palette adds no
// second path to any action.

// Palette groups, in the order they are listed.
const (
	grpRecent   = "Recent"
	grpCommands = "Commands"
	grpObjects  = "Objects"
	grpSchema   = "Schema types"
)

type palette struct {
	in      input
	cursor  int
	off     int
	hits    []core.SchemaHit
	hitsFor string
	cancel  context.CancelFunc
	note    string // what tab previewed
}

// grpEverywhere is the group of the commands that run in any workspace
// (and the go-to commands), listed after the workspaces' own.
const grpEverywhere = "Everywhere"

// palItem is one row of the palette.
type palItem struct {
	group, id   string
	ws          int    // a command's workspace (-1: anywhere, and go-to)
	label, kind string // kind: the right-hand detail of an element
	key, cli    string // a command's binding and CLI form
	run         func(m *Model) tea.Cmd
	preview     func(m *Model) string
	score       int
}

// openPalette opens the palette.
func (m *Model) openPalette() tea.Cmd {
	m.pal = &palette{}
	return nil
}

func (m *Model) closePalette() {
	if p := m.pal; p != nil && p.cancel != nil {
		p.cancel()
	}
	m.pal = nil
}

// paletteKey handles a key while the palette is open.
func (m *Model) paletteKey(k tea.KeyPressMsg) tea.Cmd {
	p := m.pal
	items := m.paletteItems()
	switch k.String() {
	case "esc":
		m.closePalette()
		return nil
	case "up", "ctrl+k":
		p.cursor = max(p.cursor-1, 0)
		return nil
	case "down", "ctrl+j":
		p.cursor = min(p.cursor+1, max(len(items)-1, 0))
		return nil
	case "enter":
		if p.cursor >= len(items) {
			return nil
		}
		it := items[p.cursor]
		m.closePalette()
		m.remember(it.id)
		return it.run(m)
	case "tab":
		if p.cursor < len(items) && items[p.cursor].preview != nil {
			p.note = items[p.cursor].preview(m)
		}
		return nil
	}
	before := p.in.String()
	if !p.in.handle(k) {
		return nil
	}
	if p.in.String() != before {
		p.cursor, p.off, p.note = 0, 0, ""
		return m.paletteSearch()
	}
	return nil
}

// palettePaste types pasted text into the query.
func (m *Model) palettePaste(s string) tea.Cmd {
	m.pal.in.insert(oneLine(s))
	m.pal.cursor, m.pal.off = 0, 0
	return m.paletteSearch()
}

// remember records a pick for Recent.
func (m *Model) remember(id string) {
	m.recent = slices.DeleteFunc(m.recent, func(r string) bool { return r == id })
	m.recent = append([]string{id}, m.recent...)
	if len(m.recent) > 5 {
		m.recent = m.recent[:5]
	}
}

// paletteSearch looks the query up in schema.org: types only, keyword
// mode (no embedding: as fast as typing), once db status says a database
// is installed.
func (m *Model) paletteSearch() tea.Cmd {
	p := m.pal
	q := strings.TrimSpace(p.in.String())
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	if len([]rune(q)) < 2 {
		p.hits, p.hitsFor = nil, ""
		return nil
	}
	return m.withDB(func(m *Model) tea.Cmd {
		p := m.pal
		if p == nil || strings.TrimSpace(p.in.String()) != q {
			return nil
		}
		ctx, cancel := context.WithCancel(m.ctx)
		p.cancel = cancel
		in := core.SchemaSearchIn{Query: q, Limit: 5, Mode: core.ModeKeyword, Scope: core.ScopeType}
		return readOp(m, ctx, core.SchemaSearch(), in, func(m *Model, res core.Result[core.SchemaSearchOut], err error, _ string) tea.Cmd {
			cancel()
			if m.pal != p || strings.TrimSpace(p.in.String()) != q {
				return nil
			}
			p.cancel = nil
			if err == nil {
				p.hits, p.hitsFor = res.Data.Results, q
			}
			return nil
		})
	})
}

// paletteItems lists what the query matches, grouped. With no query:
// Recent, then the commands by workspace (the one shown first, the others
// in tab order, Everywhere last). With one: the matching commands ranked
// by score as one group (Commands), Objects, Schema types.
func (m *Model) paletteItems() []palItem {
	q := strings.TrimSpace(m.pal.in.String())
	cmds := m.paletteCommands()
	elems := m.paletteElements()
	var out []palItem
	if q == "" {
		all := append(slices.Clone(cmds), elems...)
		for _, id := range m.recent {
			if i := slices.IndexFunc(all, func(it palItem) bool { return it.id == id }); i >= 0 {
				it := all[i]
				it.group = grpRecent
				out = append(out, it)
			}
		}
		return append(out, m.byWorkspace(cmds)...)
	}
	match := func(items []palItem, limit int) []palItem {
		var got []palItem
		for _, it := range items {
			if s, ok := fuzzy(q, it.label+" "+it.kind); ok {
				if it.kind == "field" {
					s -= 2 // an object before its fields
				}
				it.score = s
				got = append(got, it)
			}
		}
		sort.SliceStable(got, func(i, j int) bool { return got[i].score > got[j].score })
		if len(got) > limit {
			got = got[:limit]
		}
		return got
	}
	out = append(out, match(cmds, 8)...)
	out = append(out, match(elems, 12)...)
	if p := m.pal; p.hitsFor == q {
		for _, h := range p.hits {
			id := h.ID
			out = append(out, palItem{group: grpSchema, id: "schema:" + id, label: oneLine(strings.TrimPrefix(id, "schema:")), kind: oneLine(h.Kind),
				run: func(m *Model) tea.Cmd { return m.schemaFor("", strings.TrimPrefix(id, "schema:")) }})
		}
	}
	return out
}

// byWorkspace groups the commands by the workspace they run in: the one
// shown first, then the others in tab order, then Everywhere; each group
// keeps the commands' order.
func (m *Model) byWorkspace(cmds []palItem) []palItem {
	rank := func(it palItem) int {
		switch {
		case it.ws < 0:
			return len(workspaceNames)
		case it.ws == m.ws:
			return -1
		}
		return it.ws
	}
	out := slices.Clone(cmds)
	for i := range out {
		out[i].group = grpEverywhere
		if out[i].ws >= 0 {
			out[i].group = workspaceNames[out[i].ws]
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i]) < rank(out[j]) })
	return out
}

// fuzzy scores s for q: every rune of q in order (case-insensitive), more
// for runs, word starts and a plain substring.
func fuzzy(q, s string) (int, bool) {
	qr := []rune(strings.ToLower(q))
	orig := []rune(s)
	sr := []rune(strings.ToLower(s))
	score, j, last, runs := 0, 0, -2, 0
	for i, r := range sr {
		if j < len(qr) && r == qr[j] {
			score++
			if i == last+1 {
				score += 3
			} else if qr[j] != ' ' {
				runs++
			}
			if i == 0 || !unicode.IsLetter(sr[i-1]) && !unicode.IsDigit(sr[i-1]) || unicode.IsUpper(orig[i]) {
				score += 2
			}
			last = i
			j++
		}
	}
	if j < len(qr) || runs > (len(qr)+1)/2 {
		return 0, false // scattered letters are not a match
	}
	ls, lq := strings.ToLower(s), strings.ToLower(q)
	if name, _, _ := strings.Cut(ls, " "); name == lq || strings.HasSuffix(name, "."+lq) {
		score += 20 // the name itself, or its last part (Ordering.Order for order)
	}
	if strings.HasPrefix(ls, lq) {
		score += 15
	} else if strings.Contains(ls, lq) {
		score += 10
	}
	return score - len(sr)/12, true
}

// pressOf is the key press a palette command stands for.
func pressOf(k string) tea.KeyPressMsg {
	switch k {
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	}
	if c, ok := strings.CutPrefix(k, "ctrl+"); ok {
		return tea.KeyPressMsg{Code: []rune(c)[0], Mod: tea.ModCtrl}
	}
	return tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
}

// palCmd is one palette command: what it is called, its key, the
// workspace it runs in (-1: anywhere) and its CLI form.
type palCmd struct {
	label, key string
	ws         int
	cli        string
}

// paletteCommands is every TUI action that applies now: its key, its CLI
// form, and how it runs: as its key, in its workspace. Domain's verbs are
// labelled from the element the key would act on there (the field under
// the Fields cursor, else the selection), and left out when there is none.
func (m *Model) paletteCommands() []palItem {
	target, file := "openapi", "gen/openapi.yaml"
	if t := m.genTarget(); t != nil {
		target = t.Name
	}
	if f := m.genFile(); f != nil {
		file = f.Path
	}
	cli := m.cliLine
	list := []palCmd{{"Problems panel", "!", -1, cli("validate", core.EmptyIn{})}}
	if n := len(m.undo); n > 0 {
		list = append(list, palCmd{"Undo " + strings.TrimPrefix(m.undo[n-1].label, "domainforge "), "u", -1, undoLine(m.undo[n-1], "undo")})
	}
	if n := len(m.redo); n > 0 {
		list = append(list, palCmd{"Redo " + strings.TrimPrefix(m.redo[n-1].label, "domainforge "), "ctrl+r", -1, undoLine(m.redo[n-1], "redo")})
	}
	list = append(list,
		palCmd{"Reload the project", "R", -1, cli("export", core.EmptyIn{})},
		palCmd{"Toggle the command log", "@", -1, ""},
		palCmd{"Cycle screen mode", "+", -1, ""},
		palCmd{"Help", "?", -1, ""},
		palCmd{"Go to Projects", "g p", wsProjects, cli("project.list", core.EmptyIn{})},
		palCmd{"Go to Domain", "g d", wsDomain, ""},
		palCmd{"Go to Schema", "g s", wsSchema, ""},
		palCmd{"Go to Flows", "g f", wsFlows, ""},
		palCmd{"Go to Rules", "g r", wsRules, ""},
		palCmd{"Go to Generate", "g o", wsGenerate, ""})
	list = append(list, m.domainCommands()...)
	if m.ws == wsFlows {
		// Flows' verbs name what its cursors are on: listed where those
		// show.
		list = append(list, m.flowsCommands()...)
	}
	if m.ws == wsRules {
		list = append(list, m.rulesWSCommands()...)
	}
	if m.ws == wsProjects {
		list = append(list, m.projectsCommands()...)
	}
	list = append(list,
		palCmd{"Search schema.org", "/", wsSchema, cli("schema.search", core.SchemaSearchIn{Query: "<words>"})},
		palCmd{"Dry run every target", "X", wsGenerate, cli("gen.all", core.GenAllIn{DryRun: true})})
	if !m.inSettings() {
		// In the Settings tab x unsets: the palette lists that instead.
		list = append(list, palCmd{"Dry run " + target, "x", wsGenerate, cli("gen."+target, core.GenTargetIn{DryRun: true})})
	}
	list = append(list, palCmd{"Write the generated files", "w", wsGenerate, cli("gen.all", core.GenAllIn{})})
	list = append(list, palCmd{"Check the TLA+ (the Check tab)", "C", wsGenerate, cli("gen.check", core.GenCheckIn{Report: true})})
	if m.commitOff() == "" {
		list = append(list, palCmd{"Commit the generated files", "c", wsGenerate, "git add -- <files> && git commit -m <message> -- <files>"})
	}
	if name, on := m.genTargetName(); name != "" && m.gw.focus == gTargets {
		// space toggles the target under [1]'s cursor only there.
		verb, op := "Disable", "gen.disable"
		if !on {
			verb, op = "Enable", "gen.enable"
		}
		list = append(list, palCmd{verb + " " + name, "space", wsGenerate, cli(op, core.GenToggleIn{Target: name})})
	}
	if m.ws == wsGenerate {
		list = append(list, m.settingsCommands()...)
	}
	list = append(list, palCmd{"Trace the line under the cursor", "t", wsGenerate, cli("gen.trace", core.TraceIn{Location: file + ":<line>"})})
	out := make([]palItem, 0, len(list))
	for _, x := range list {
		out = append(out, m.commandItem(x))
	}
	return out
}

// commandItem is a palette command's row: it runs as its key does, in its
// workspace, through the same gates.
func (m *Model) commandItem(x palCmd) palItem {
	it := palItem{group: grpCommands, id: "cmd:" + strconv.Itoa(x.ws) + ":" + x.key, label: x.label, key: x.key, cli: x.cli, ws: x.ws}
	if strings.HasPrefix(x.key, "g ") {
		it.ws = -1 // going to a workspace is listed with Everywhere
	}
	// A flip (space in Generate) is labelled with the value it sets: it
	// runs only if space still aims at that value when it lands (it may
	// wait for a write or a read first), so it never sets the opposite of
	// what the label said.
	aim := ""
	if x.key == "space" && x.ws == wsGenerate {
		aim = m.spaceAim()
	}
	it.run = func(m *Model) tea.Cmd {
		if x.ws >= 0 {
			m.ws = x.ws
		}
		if strings.HasPrefix(x.key, "g ") {
			return nil
		}
		var msg tea.Msg = pressOf(x.key)
		if aim != "" {
			msg = aimedKey{k: pressOf(x.key), aim: aim, label: x.label}
		}
		if m.mustHold(msg) {
			return m.hold(msg) // the same gates as the key itself
		}
		return m.dispatch(msg)
	}
	it.preview = func(*Model) string {
		if x.cli == "" {
			return x.label + ": press " + x.key
		}
		return x.cli
	}
	return it
}

// domainCommands are Domain's verbs for the element each would act on
// there: in the Fields table the field under the cursor (n adds a field,
// e, r, d, y act on it; m, L, s, t on its object), elsewhere the selection.
func (m *Model) domainCommands() []palCmd {
	cli := m.cliLine
	kind, ref := m.selKind(), m.selRef()
	fields := m.inFields() && m.selField() != nil
	var out []palCmd
	add := func(label, key, c string) { out = append(out, palCmd{label, key, wsDomain, c}) }
	lifecycle, rules := m.inTab("Lifecycle"), m.inTab("Rules")
	switch {
	case m.inSources():
		// The tab takes n e E d x o y: its verbs act on the source under
		// its cursor, never on the item.
		out = append(out, m.sourcesCommands(m.domainSources(), wsDomain)...)
		if kind != kindReq {
			add("Rename "+kind+" "+ref, "r", cli("rename", core.RenameIn{Ref: ref, NewName: "<new>"}))
		}
	case lifecycle:
		out = append(out, m.lifecycleCommands()...)
	case rules:
		out = append(out, m.rulesCommands()...)
	}
	if sources := m.inSources(); !sources && (lifecycle || rules) {
		if rules {
			// In the Lifecycle tab e is a transition's effects only
			// (lifecycleCommands), on another row a toast.
			add("Edit object "+ref, "e", cli("object.edit", core.ObjectEditIn{Object: ref, Description: strPtr("<text>")}))
		}
		add("Rename object "+ref, "r", cli("rename", core.RenameIn{Ref: ref, NewName: "<new>"}))
	} else if !sources && fields {
		f := m.fieldRef()
		add("Add a field to "+ref, "n", cli("object.field.add", core.FieldAddIn{Object: ref, Name: "<name>", Type: "<type>"}))
		add("Edit field "+f, "e", cli("object.field.edit", core.FieldEditIn{Field: f, Type: strPtr("<type>")}))
		add("Rename field "+f, "r", cli("rename", core.RenameIn{Ref: f, NewName: "<new>"}))
		add("Delete field "+f, "d", cli("rm", core.RmIn{Ref: f, Yes: true}))
		add("Copy "+f, "y", "")
	} else if !sources {
		out = append(out, m.itemCommands(kind, ref)...)
	}
	if kind == kindObject {
		m.objectCommands(ref, rules, add)
	}
	return out
}

// objectCommands adds the object's own verbs (m L s t), whatever the tab.
func (m *Model) objectCommands(ref string, rules bool, add func(label, key, c string)) {
	cli := m.cliLine
	add("Move "+ref+" to another context", "m", cli("object.mv", core.ObjectMvIn{Object: ref, Context: "<Context>"}))
	add("Link a requirement to "+ref, "L", cli("req.link", core.ReqLinkIn{ID: "REQ-<nnn>", Object: ref}))
	add("Find a schema.org type for "+ref, "s", cli("schema.search", core.SchemaSearchIn{Query: "<words>", For: ref}))
	if !rules { // t runs the rule's tests there
		add("Show "+ref+"'s spec lines (Trace)", "t", cli("gen.locate", core.GenLocateIn{Element: ref}))
	}
}

// itemCommands are the verbs of the focused list and Domain's selection.
func (m *Model) itemCommands(kind, ref string) []palCmd {
	cli := m.cliLine
	var out []palCmd
	add := func(label, key, c string) { out = append(out, palCmd{label, key, wsDomain, c}) }
	{
		list := m.lastList
		if m.focus != focusMain {
			list = m.focus
		}
		switch list {
		case pContexts:
			add("New context", "n", cli("context.add", core.ContextAddIn{Name: "<Name>"}))
		case pObjects:
			c := "<Context>"
			if ctx := m.selContext(); ctx != nil {
				c = ctx.Name
			}
			add("New object in "+c, "n", cli("object.add", core.ObjectAddIn{Object: c + ".<Name>", Kind: "aggregate"}))
		case pTerms:
			add("New term", "n", cli("term.add", core.TermAddIn{Name: "<term>"}))
		case pReqs:
			add("New requirement", "n", cli("req.add", core.ReqAddIn{Title: "<title>"}))
		}
		if kind != "" {
			label := kind + " " + ref
			if kind == kindReq {
				label = "requirement " + ref
			}
			switch kind {
			case kindObject:
				add("Edit "+label, "e", cli("object.edit", core.ObjectEditIn{Object: ref, Description: strPtr("<text>")}))
			case kindContext:
				add("Edit "+label, "e", cli("context.edit", core.ContextEditIn{Context: ref, Description: strPtr("<text>")}))
			case kindTerm:
				add("Edit "+label, "e", cli("term.edit", core.TermEditIn{Term: ref, Definition: strPtr("<text>")}))
			case kindReq:
				add("Edit "+label, "e", cli("req.edit", core.ReqEditIn{ID: ref, Title: strPtr("<title>")}))
			}
			if kind != kindReq {
				add("Rename "+label, "r", cli("rename", core.RenameIn{Ref: ref, NewName: "<new>"}))
			}
			add("Delete "+label, "d", cli("rm", core.RmIn{Ref: ref, Yes: true}))
			add("Copy "+ref, "y", "")
		}
	}
	return out
}

func strPtr(s string) *string { return &s }

// lifecycleCommands are the Lifecycle tab's verbs for the row under its
// cursor.
func (m *Model) lifecycleCommands() []palCmd {
	rows := m.lcRows()
	if m.lcCur.row >= len(rows) {
		return nil
	}
	r, cli := rows[m.lcCur.row], m.cliLine
	var out []palCmd
	add := func(label, key, c string) { out = append(out, palCmd{label, key, wsDomain, c}) }
	ref := m.lcRef(r)
	switch r.kind {
	case lcAddMachine:
		add("Add a lifecycle to "+ref, "n", cli("machine.add", core.MachineAddIn{Machine: ref + "#lifecycle", Field: "<field>"}))
		return out
	case lcState, lcAddState:
		mref := lcRow{kind: lcAddState, mach: r.mach}
		add("Add a state to "+m.lcRef(mref), "n", cli("machine.state.add", core.MachineStateAddIn{Machine: m.lcRef(mref), Name: "<State>"}))
	case lcTransition, lcAddTransition:
		mref := m.lcRef(lcRow{kind: lcAddTransition, mach: r.mach})
		add("Add a transition to "+mref, "n", cli("machine.transition.add", core.MachineTransitionAddIn{Machine: mref, From: "<From>", To: "<To>", Event: "<Event>"}))
	}
	switch r.kind {
	case lcState:
		mref := m.lcRef(lcRow{kind: lcAddTransition, mach: r.mach})
		add("Add a transition from "+ref, "enter", cli("machine.transition.add", core.MachineTransitionAddIn{Machine: mref, From: r.state.Name, To: "<To>", Event: "<Event>"}))
		add("Toggle initial on "+ref, "I", cli("machine.state.edit", core.MachineStateEditIn{State: ref, Initial: boolPtr(!deref(r.state.Initial))}))
		add("Toggle terminal on "+ref, "T", cli("machine.state.edit", core.MachineStateEditIn{State: ref, Terminal: boolPtr(!deref(r.state.Terminal))}))
		add("Delete state "+ref, "d", cli("rm", core.RmIn{Ref: ref, Kind: "state", Yes: true}))
		add("Copy "+ref, "y", "")
	case lcTransition:
		add("Edit the effects of "+ref, "e", cli("machine.transition.edit", core.MachineTransitionEditIn{Transition: ref, Effect: []string{"<field>=<CEL>"}}))
		add("Delete transition "+ref, "d", cli("rm", core.RmIn{Ref: ref, Kind: "transition", Yes: true}))
		add("Copy "+ref, "y", "")
	}
	return out
}

// flowsCommands are Flows' verbs for what each key would act on there,
// from its focus: the state, transition, machine, flow or step under the
// cursors.
func (m *Model) flowsCommands() []palCmd {
	fw, cli := &m.fw, m.cliLine
	var out []palCmd
	add := func(label, key, c string) { out = append(out, palCmd{label, key, wsFlows, c}) }
	if fw.flowShown {
		f := m.fwFlow()
		if f == nil {
			return nil
		}
		ref := f.ref()
		stepIn := core.FlowStepAddIn{Flow: ref, Command: "<Command>", Aggregate: "<Object>", Event: "<Event>"}
		if len(f.f.Instances) > 0 { // a flow with instances: steps name one
			stepIn.Aggregate, stepIn.Instance = "", "<instance>"
		}
		add("Add a step to "+ref, "n", cli("flow.step.add", stepIn))
		runIn := core.FlowSimulateIn{Flow: ref}
		if r := &fw.run; r.flow == ref && r.frag == fragment(f.f.Meta) {
			runIn = r.in(f.c, f.f)
		}
		add("Run "+ref+" end to end", "x", cli("flow.simulate", runIn))
		add("Give the payloads of "+ref+"'s run", "p", "")
		if fw.focus != focusMain {
			add("Show the steps of "+ref, "enter", cli("flow.show", core.FlowShowIn{Flow: ref}))
			add("Delete flow "+ref, "d", cli("rm", core.RmIn{Ref: ref, Kind: "flow", Yes: true}))
			add("Copy "+ref, "y", "")
			return out
		}
		r := m.stepRowAt()
		if r == nil || r.step == nil {
			return out
		}
		sref := ref + "/" + r.step.Command
		if r.fail >= 0 {
			// e on a failure row edits that failure, as the palette says.
			when := r.step.Failures[r.fail].When
			add("Edit failure \""+oneLine(when)+"\" of "+sref, "e", cli("flow.failure.edit", core.FlowFailureEditIn{Step: sref, Failure: when, Compensation: strPtr("<text>")}))
		} else {
			add("Edit step "+sref, "e", cli("flow.step.edit", core.FlowStepEditIn{Step: sref, Policy: strPtr("<text>")}))
		}
		add("Add a failure to "+sref, "F", cli("flow.failure.add", core.FlowFailureAddIn{Step: sref, When: "<what goes wrong>"}))
		if r.fail >= 0 {
			when := r.step.Failures[r.fail].When
			add("Delete failure \""+oneLine(when)+"\" of "+sref, "d", cli("flow.failure.rm", core.FlowFailureRmIn{Step: sref, Failure: when, Yes: true}))
		} else {
			add("Rename step "+sref, "r", cli("rename", core.RenameIn{Ref: sref, NewName: "<New>", Kind: "step"}))
			add("Delete step "+sref, "d", cli("rm", core.RmIn{Ref: sref, Kind: "step", Yes: true}))
		}
		add("Copy "+sref, "y", "")
		return out
	}
	e := m.fwMachine()
	if e == nil {
		return nil
	}
	t := e.target()
	mref := t.ref()
	list := m.fwList()
	s, tr := m.fwState(), m.fwTransition()
	if list == fTransitions {
		add("Add a transition to "+mref, "n", cli("machine.transition.add", core.MachineTransitionAddIn{Machine: mref, From: "<From>", To: "<To>", Event: "<Event>"}))
	} else {
		add("Add a state to "+mref, "n", cli("machine.state.add", core.MachineStateAddIn{Machine: mref, Name: "<State>"}))
	}
	if s != nil {
		sref := t.stateRef(s.Name)
		add("Add a transition from "+sref, "a", cli("machine.transition.add", core.MachineTransitionAddIn{Machine: mref, From: s.Name, To: "<To>", Event: "<Event>"}))
		add("Simulate from "+sref, "x", cli("machine.simulate", core.MachineSimulateIn{Machine: mref, From: s.Name, Event: []string{"<Event>"}}))
		add("Toggle initial on "+sref, "I", cli("machine.state.edit", core.MachineStateEditIn{State: sref, Initial: boolPtr(!deref(s.Initial))}))
		add("Toggle terminal on "+sref, "T", cli("machine.state.edit", core.MachineStateEditIn{State: sref, Terminal: boolPtr(!deref(s.Terminal))}))
	}
	if list == fTransitions && tr != nil {
		add("Edit the guard of "+t.trRef(tr), "c", cli("machine.transition.edit", core.MachineTransitionEditIn{Transition: t.trRef(tr), Guard: strPtr("<CEL>")}))
		add("Edit the effects of "+t.trRef(tr), "e", cli("machine.transition.edit", core.MachineTransitionEditIn{Transition: t.trRef(tr), Effect: []string{"<field>=<CEL>"}}))
	}
	switch {
	case list == fStates && s != nil:
		sref := t.stateRef(s.Name)
		add("Rename state "+sref, "r", cli("rename", core.RenameIn{Ref: sref, NewName: "<New>", Kind: "state"}))
		add("Delete state "+sref, "d", cli("rm", core.RmIn{Ref: sref, Kind: "state", Yes: true}))
	case list == fTransitions && tr != nil:
		add("Delete transition "+t.trRef(tr), "d", cli("rm", core.RmIn{Ref: t.trRef(tr), Kind: "transition", Yes: true}))
	case list == fMachines:
		add("Delete machine "+mref, "d", cli("rm", core.RmIn{Ref: mref, Kind: "machine", Yes: true}))
	}
	add("Show "+m.fwRef()+" in Domain", "o", "")
	add("Copy "+m.fwRef(), "y", "")
	return out
}

// rulesCommands are the Rules tab's verbs for the rule under its cursor.
func (m *Model) rulesCommands() []palCmd {
	rows := m.ruleRows()
	ref, cli := m.selRef(), m.cliLine
	out := []palCmd{{"Add a rule to " + ref, "n", wsDomain, cli("rule.add", core.RuleAddIn{Object: ref, Expression: "<CEL>", Message: "<text>"})}}
	if m.ruleCur.row < len(rows) && rows[m.ruleCur.row] != nil {
		id := rows[m.ruleCur.row].ID
		out = append(out,
			palCmd{"Add a test case to " + id, "c", wsDomain, cli("rule.case.add", core.RuleCaseAddIn{Rule: id, Payload: "{…}", Expect: "pass"})},
			palCmd{"Run " + id + "'s tests", "t", wsDomain, cli("rule.test", core.RuleTestIn{Rule: id, Report: true})},
			palCmd{"Open " + id + " in the Rules workspace", "o", wsDomain, ""},
			palCmd{"Delete rule " + id, "d", wsDomain, cli("rm", core.RmIn{Ref: id, Kind: "rule", Yes: true})},
			palCmd{"Copy " + id, "y", wsDomain, ""})
	}
	return out
}

// paletteElements are the model's elements, each a jump to Domain.
func (m *Model) paletteElements() []palItem {
	var out []palItem
	add := func(id, label, kind string, t target) {
		out = append(out, palItem{group: grpObjects, id: "el:" + id, label: label, kind: kind,
			run: func(m *Model) tea.Cmd { m.selectTarget(t); return m.detailCmd(m.selKey()) },
			preview: func(m *Model) string {
				m.selectTarget(t)
				m.focus = m.lastList
				return label
			}})
	}
	for _, c := range m.snap.doc.Contexts {
		add(fragment(c.Meta)+c.Name, oneLine(c.Name), "context", target{ctx: c})
		for _, o := range c.Objects {
			add(fragment(o.Meta)+o.Name, oneLine(objRef(c, o)), kindLabel(deref(o.Kind)), target{ctx: c, obj: o})
			for _, f := range o.Fields {
				add(fragment(f.Meta)+f.Name, oneLine(objRef(c, o)+"."+f.Name), "field", target{ctx: c, obj: o, field: f})
			}
		}
	}
	for _, t := range m.snap.doc.Glossary {
		add(fragment(t.Meta)+t.Name, oneLine(t.Name), "term", target{term: t})
	}
	for _, q := range m.snap.doc.Requirements {
		add(q.ID, oneLine(q.ID+" "+deref(q.Title)), "requirement", target{req: q})
	}
	return out
}

// paletteLines draws the palette box's rows in w cells and h rows, keeping
// the cursor in view.
func (m *Model) paletteLines(w, h int) []string {
	st, g := m.st, m.g
	p := m.pal
	items := m.paletteItems()
	p.cursor = min(p.cursor, max(len(items)-1, 0))
	q := p.in.view(st, true, w-4)
	lines := []string{" " + st.accent.Render(g.prompt+" ") + q, ""}
	type row struct {
		text string
		item int
	}
	var rows []row
	group := ""
	for i, it := range items {
		if it.group != group {
			group = it.group
			rows = append(rows, row{text: " " + st.muted.Render(group), item: -1})
		}
		cur := i == p.cursor
		mark := "  "
		if cur {
			mark = st.accent.Render(g.cursor) + " "
		}
		left := mark + st.on(st.text, cur).Render(it.label)
		right := ""
		switch {
		case it.key != "":
			right = st.on(st.key, cur).Render(it.key)
			if it.cli != "" {
				right += st.on(st.muted, cur).Render("  " + fitStyled(oneLine(it.cli), max(w/2-6, 8), g.ellipsis))
			}
		case it.kind != "":
			right = st.on(st.muted, cur).Render(it.kind)
		}
		rows = append(rows, row{text: m.row(left, right, w-1, cur), item: i})
	}
	if len(items) == 0 {
		rows = append(rows, row{text: " " + st.muted.Render("No match"), item: -1})
	}
	if strings.TrimSpace(p.in.String()) == "" {
		rows = append(rows, row{text: " " + st.muted.Render("Type to search commands, objects, fields, terms, requirements and schema.org types"), item: -1})
	}
	vis := max(h-len(lines)-2, 1)
	at := slices.IndexFunc(rows, func(r row) bool { return r.item == p.cursor })
	if at < 0 {
		at = 0
	}
	p.off = window(at, p.off, len(rows), vis)
	if p.off > 0 && p.off == at && rows[at-1].item < 0 {
		p.off-- // keep the group's title with its first row
	}
	for _, r := range rows[p.off:min(p.off+vis, len(rows))] {
		lines = append(lines, r.text)
	}
	for len(lines) < h-1 {
		lines = append(lines, "")
	}
	foot := "enter run or go " + g.dot + " tab preview " + g.dot + " " + g.updown + " move " + g.dot + " esc close"
	if p.note != "" {
		foot = g.arrow + " " + oneLine(p.note)
	}
	return append(lines[:h-1], " "+st.muted.Render(fitStyled(foot, w-2, g.ellipsis)))
}

// target selection, shared by the problems panel, the palette and trace.

// selectTarget selects t in Domain and focuses the tab that shows it.
func (m *Model) selectTarget(t target) {
	if m.ws != wsDomain {
		m.backWS, m.ws, m.jumping = m.ws, wsDomain, true
	}
	for i := range m.lists {
		m.lists[i].filter = ""
	}
	switch {
	case t.req != nil:
		m.lists[pReqs].sel, m.lastList = selection{t.req.ID, t.req.ID}, pReqs
	case t.term != nil:
		m.lists[pTerms].sel, m.lastList = selection{fragment(t.term.Meta), t.term.Name}, pTerms
	case t.obj != nil:
		m.lists[pContexts].sel = selection{fragment(t.ctx.Meta), t.ctx.Name}
		m.lists[pObjects].sel, m.lastList = selection{fragment(t.obj.Meta), t.obj.Name}, pObjects
		if t.field != nil {
			m.tabs[kindObject] = 1 // Fields
			m.fieldCur.key = selection{fragment(t.field.Meta), t.field.Name}
		}
	default:
		m.lists[pContexts].sel, m.lastList = selection{fragment(t.ctx.Meta), t.ctx.Name}, pContexts
	}
	m.restoreSelection()
	m.focus = focusMain
	m.scroll = 0
}

// caseCommands are the Tests tab's verbs on rule r: add, and on the case
// under the cursor explain, edit and delete.
func (m *Model) caseCommands(r *model.DocRule) []palCmd {
	cli := m.cliLine
	var out []palCmd
	add := func(label, key, c string) { out = append(out, palCmd{label, key, wsRules, c}) }
	add("Add a test case to "+r.ID, "n", cli("rule.case.add", core.RuleCaseAddIn{Rule: r.ID, Payload: "{…}", Expect: "pass"}))
	if m.traceUnderCursor() != nil {
		add("Show every node of the trace, or the deciding ones", "z", "")
	}
	i := m.rw.caseCur.row
	if i >= len(r.Tests) {
		return out
	}
	// Left out when the number would name another case, as the keys
	// refuse e and d then (the x key, which sends the payload and names
	// no case, still explains it).
	ref, _, ok := caseRefOf(r.Tests, i)
	if !ok {
		return out
	}
	if deref(r.Expression) != "" {
		add(explainLabel(r, i), "x", cli("rule.test", explainIn(r.ID, r.Tests[i])))
	}
	add("Edit case "+ref+" of "+r.ID, "e", cli("rule.case.edit", core.RuleCaseEditIn{Rule: r.ID, Case: ref, Payload: strPtr("{…}")}))
	add("Delete case "+ref+" of "+r.ID, "d", cli("rule.case.rm", core.RuleCaseRmIn{Rule: r.ID, Case: ref, Yes: true}))
	return out
}

// rulesWSCommands are the Rules workspace's verbs for what each key acts
// on there: the rule under [2]'s cursor (rwRule), and in the main pane's
// Tests and Links tabs the case or link under theirs.
func (m *Model) rulesWSCommands() []palCmd {
	rw, cli := &m.rw, m.cliLine
	var out []palCmd
	add := func(label, key, c string) { out = append(out, palCmd{label, key, wsRules, c}) }
	r := m.rwRule()
	inTab := func(t int) bool { return rw.focus == focusMain && rw.tab == t }
	if inTab(rtSources) && r != nil {
		// The tab takes n e E d x o y: its verbs act on the source under
		// its cursor, never on the rule.
		out = append(out, m.sourcesCommands(m.rulesSources(*r), wsRules)...)
		if r.kind == rkRule {
			add("Run "+r.rule.ID+"'s tests", "t", cli("rule.test", core.RuleTestIn{Rule: r.rule.ID, Report: true}))
		}
		add("Run every rule's tests", "T", cli("rule.test", core.RuleTestIn{Report: true}))
		return out
	}
	switch {
	case inTab(rtTests) && r != nil && r.kind == rkRule:
		out = append(out, m.caseCommands(r.rule)...)
	case inTab(rtLinks) && r != nil && r.kind == rkRule:
		add("Link "+r.rule.ID+" to a requirement", "L", cli("rule.link", core.RuleLinkIn{Rule: r.rule.ID, ID: "REQ-nnn"}))
		if rw.linkCur.row < len(r.rule.Requirements) {
			req := r.rule.Requirements[rw.linkCur.row]
			add("Unlink "+r.rule.ID+" from "+req, "d", cli("rule.unlink", core.RuleLinkIn{Rule: r.rule.ID, ID: req}))
		}
	default:
		obj := "<Context.Object>"
		if s := m.rwSet(); s != nil && s.o != nil {
			obj = s.ref()
		}
		add("Add a rule", "n", cli("rule.add", core.RuleAddIn{Object: obj, Expression: "<CEL>"}))
	}
	if sc := m.scaffoldShown(); r != nil && sc != nil && sc.out != nil {
		// a works wherever the proposal is shown, whatever the focus.
		add("Add the scaffolded cases to "+r.rule.ID, "a", cli("rule.case.add", core.RuleCaseAddIn{Rule: r.rule.ID, Case: []string{"{…}"}}))
	}
	add("Run every rule's tests", "T", cli("rule.test", core.RuleTestIn{Report: true}))
	if rw.focus == rProblems {
		if ps := m.rwProblems(); rw.cur[rProblems].row < len(ps) {
			add("Go to the rule of the problem", "enter", "")
			add("Quick fix the problem", ".", "")
		}
	}
	if r == nil {
		return out
	}
	ref := r.ref()
	switch r.kind {
	case rkRule:
		id := r.rule.ID
		add("Edit rule "+id, "e", cli("rule.edit", core.RuleEditIn{Rule: id, Expression: strPtr("<CEL>")}))
		add("Run "+id+"'s tests", "t", cli("rule.test", core.RuleTestIn{Rule: id, Report: true}))
		add("Scaffold test cases for "+id, "S", cli("rule.scaffold", core.RuleScaffoldIn{Rule: id}))
		if !inTab(rtLinks) {
			add("Link "+id+" to a requirement", "L", cli("rule.link", core.RuleLinkIn{Rule: id, ID: "REQ-nnn"}))
		}
		if !inTab(rtTests) && !inTab(rtLinks) {
			add("Delete rule "+id, "d", cli("rm", core.RmIn{Ref: id, Kind: "rule", Yes: true}))
		}
		add("Show "+id+" in Domain", "o", "")
	case rkGuard:
		add("Edit the guard of "+ref, "e", cli("machine.transition.edit", core.MachineTransitionEditIn{Transition: ref, Guard: strPtr("<CEL>")}))
		add("Show "+ref+" in Domain", "o", "")
	case rkField:
		add("Edit the constraints of "+ref+" in Domain", "o", cli("object.field.edit", core.FieldEditIn{Field: ref, Min: strPtr("<n>")}))
	}
	add("Copy "+ref, "y", "")
	return out
}

// projectsCommands are Projects' verbs for the project under [1]'s
// cursor (listed while Projects is shown), each with its CLI form.
func (m *Model) projectsCommands() []palCmd {
	var out []palCmd
	add := func(label, key, c string) { out = append(out, palCmd{label, key, wsProjects, c}) }
	tpl := "blank"
	if m.pjShowsTemplate() {
		tpl = m.pjTemplate().Name
	}
	in := core.InitIn{Name: "<name>", Template: tpl}
	if tpl == "blank" {
		in.Template = ""
	}
	add("New project", "n", cliLineAt("init", in, "<dir>"))
	e := m.pjProject()
	if e == nil || m.pjShowsTemplate() {
		return out
	}
	dir, name := e.Path, e.Name
	add("Open "+name, "o", cliLineAt("project.open", core.ProjectRegIn{Dir: dir}, ""))
	add("Duplicate "+name, "D", cliLineAt("project.duplicate", core.ProjectDuplicateIn{Source: dir, Dest: "<dest>"}, ""))
	newName := "<name>"
	add("Rename "+name, "r", cliLineAt("project.edit", core.ProjectEditIn{Name: &newName}, dir))
	if m.pj.tab == pjSettings {
		ns := "<namespace>"
		add("Edit the settings of "+name, "e", cliLineAt("project.edit", core.ProjectEditIn{Namespace: &ns}, dir))
	}
	if e.Archived {
		add("Unarchive "+name, "a", cliLineAt("project.unarchive", core.ProjectRegIn{Dir: dir}, ""))
	} else {
		add("Archive "+name, "a", cliLineAt("project.archive", core.ProjectRegIn{Dir: dir}, ""))
	}
	add("Delete "+name+" (remove from list or delete files)", "d", cliLineAt("project.delete", core.ProjectDeleteIn{Dir: dir, ConfirmName: name, Yes: true}, ""))
	add("Remove "+name+" from the list", "x", cliLineAt("project.forget", core.ProjectRegIn{Dir: dir}, ""))
	return out
}
