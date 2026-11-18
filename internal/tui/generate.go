//go:build !js

package tui

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/diff"
	"github.com/SandwichLabs/domainforge/internal/gen"
)

// The Generate workspace: turn the model into specs, review what changed,
// trace a line back to its source, write the files and commit them.
//
// Entering it runs a dry run (gen all --dry-run) as a read: a dry run is a
// pure computation over the project, so it shares the project lock and
// never holds input; the keys that act on its result (w c t enter J K)
// wait in the input buffer while the result shown is not the current
// snapshot's (genWait), like Schema's verbs wait for current results. Every
// snapshot (a write anywhere, a change on disk) makes the dry run stale,
// and Generate runs it again when shown. Writing (w) is gen all (or gen
// <target> after x), a write like any other: runOp, the busy rule. A
// post-generate hook (H) is not configurable yet: gen: has no hook key.

// Generate panels.
const (
	gTargets = iota
	gOutputs
	gHistory
	numGenPanels
)

var genTabs = []string{"Diff", "Preview", "Trace", "Lint", "Settings"}

// Generate tabs, by index.
const (
	tabDiff = iota
	tabPreview
	tabTrace
	tabLint
	tabSettings
)

// genWS is the Generate workspace's state, a value on Model (View draws a
// copy; only Update writes its maps).
type genWS struct {
	targets     []core.GenTargetInfo
	targetsErr  []contract.Problem
	targetsSnap int // the snapshot generation the targets are for; -1: none
	targetsBusy bool

	run      *core.GenOut
	runProbs []contract.Problem
	runErr   []contract.Problem
	runSnap  int // the snapshot generation the dry run is for; -1: none
	running  bool
	runSeq   int    // results of another run are dropped
	only     string // the target x ran alone; "" for every enabled one
	quietRun bool   // a run again after a snapshot: not logged

	ranges    map[string][]core.TraceRange // whole-file traces of this dry run, per file
	rangeBusy map[string]bool

	chain     *core.TraceOut // the Trace tab: the source chain of chainFor
	chainErr  []contract.Problem
	chainFor  string // FILE:LINE
	chainBusy bool
	chainRow  int

	history  []histEntry
	histNote string
	histDone bool
	histBusy bool

	written []string // the files the last write wrote, which c commits
	summary string   // the commit message c starts from

	focus, last      int
	tCur, oCur, hCur int
	outSel           string // the focused output, by path, kept across runs
	tab              int
	row              int // the cursor in Diff (a diff row) or Preview (a line)
	lineTab          int // which of the two row is in: tabDiff or tabPreview
	off              int // the main pane's scroll
	side             bool
	lintRow          int
	want             *genWant // a jump to Preview that waits for the dry run
}

// genWant is a line of a generated file to show (Domain's Trace tab).
type genWant struct {
	path string
	line int
}

type histEntry struct{ sha, when, subject string }

func newGenWS() genWS {
	return genWS{targetsSnap: -1, runSnap: -1, ranges: map[string][]core.TraceRange{}, rangeBusy: map[string]bool{},
		focus: gOutputs, last: gOutputs}
}

// current reports whether the dry run shown is the current snapshot's.
func (m *Model) genCurrent() bool { return !m.gw.running && m.gw.runSnap == m.snap.gen }

// wants starts the reads the workspace on screen needs and does not have:
// Generate's targets, dry run, history and traces, Domain's Trace tab. It
// runs after every message, so each read has a busy flag.
func (m *Model) wants() tea.Cmd {
	if m.snap.state != stateReady {
		return nil
	}
	switch m.ws {
	case wsGenerate:
		return m.genWants()
	case wsDomain:
		// A jump (trace, Lint, the palette) selects without loading the
		// detail; detailCmd is a no-op when it is loaded or on its way.
		return tea.Batch(m.detailCmd(m.selKey()), m.traceWants())
	}
	return nil
}

func (m *Model) genWants() tea.Cmd {
	gw := &m.gw
	var cmds []tea.Cmd
	quiet := m.busy == 0 && !m.reloadW // a write's reload is on its way otherwise
	if quiet && gw.targetsSnap != m.snap.gen && !gw.targetsBusy {
		cmds = append(cmds, m.loadTargets())
	}
	if quiet && gw.runSnap != m.snap.gen && !gw.running {
		// The first run is logged; a run again after a change is not (x
		// and X are).
		gw.quietRun = gw.runSnap >= 0
		cmds = append(cmds, m.dryRun(gw.only))
	}
	if !gw.histDone && !gw.histBusy {
		cmds = append(cmds, m.loadHistory())
	}
	if f := m.genFile(); f != nil && m.genCurrent() && f.Status != gen.StatusRemoved && gw.ranges[f.Path] == nil && !gw.rangeBusy[f.Path] {
		cmds = append(cmds, m.loadRanges(f.Path))
	}
	if gw.tab == tabTrace && m.genCurrent() {
		if at := m.genTraceAt(); at != "" && at != gw.chainFor && !gw.chainBusy {
			cmds = append(cmds, m.loadChain(at))
		}
	}
	return tea.Batch(cmds...)
}

// loadTargets runs gen targets.
func (m *Model) loadTargets() tea.Cmd {
	gw := &m.gw
	gw.targetsBusy = true
	snap := m.snap.gen
	return readOp(m, m.ctx, core.GenTargets(), core.EmptyIn{}, func(m *Model, res core.Result[core.GenTargetsOut], err error, _ string) tea.Cmd {
		gw := &m.gw
		gw.targetsBusy, gw.targetsSnap = false, snap
		if err != nil {
			gw.targets, gw.targetsErr = nil, contract.ProblemsOf(err)
			return nil
		}
		gw.targets, gw.targetsErr = res.Data.Targets, nil
		gw.tCur = min(gw.tCur, max(len(gw.targets)-1, 0))
		return nil
	})
}

// genOp is gen <target>.
func genOp(target string) core.Op[core.GenTargetIn, core.GenOut] {
	if target == gen.TargetJSONSchema {
		return core.GenJsonschema()
	}
	return core.GenOpenapi()
}

// dryRun runs gen all --dry-run, or gen <only> --dry-run, as a read.
func (m *Model) dryRun(only string) tea.Cmd {
	gw := &m.gw
	gw.running, gw.only = true, only
	gw.runSeq++
	seq, snap, quiet := gw.runSeq, m.snap.gen, gw.quietRun
	gw.quietRun = false
	done := func(m *Model, res core.Result[core.GenOut], err error, line string) tea.Cmd {
		gw := &m.gw
		if seq != gw.runSeq {
			return nil
		}
		gw.running, gw.runSnap = false, snap
		if !quiet {
			m.logLine(line, err != nil, line)
		}
		gw.ranges, gw.rangeBusy = map[string][]core.TraceRange{}, map[string]bool{}
		gw.chain, gw.chainFor, gw.chainErr = nil, "", nil
		if err != nil {
			gw.run, gw.runProbs, gw.runErr = nil, nil, contract.ProblemsOf(err)
		} else {
			out := res.Data
			gw.run, gw.runProbs, gw.runErr = &out, res.Problems, nil
		}
		m.syncOutputs()
		return m.replay()
	}
	if only == "" {
		return readOp(m, m.ctx, core.GenAll(), core.GenAllIn{DryRun: true}, done)
	}
	return readOp(m, m.ctx, genOp(only), core.GenTargetIn{DryRun: true}, done)
}

// syncOutputs keeps the focused output on its path across runs (else the
// first file that changes), and applies a jump that waited for the run.
func (m *Model) syncOutputs() {
	gw := &m.gw
	files := m.genFiles()
	if w := gw.want; w != nil {
		gw.want = nil
		if slices.ContainsFunc(files, func(f core.GenFile) bool { return f.Path == w.path }) {
			gw.outSel, gw.tab, gw.lineTab, gw.focus, gw.last = w.path, tabPreview, tabPreview, focusMain, gOutputs
			gw.row, gw.off = max(w.line-1, 0), max(w.line-4, 0)
		}
	}
	i := slices.IndexFunc(files, func(f core.GenFile) bool { return f.Path == gw.outSel })
	if i < 0 {
		i = max(slices.IndexFunc(files, func(f core.GenFile) bool { return f.Status != gen.StatusUnchanged }), 0)
		gw.row, gw.off = 0, 0
	}
	gw.oCur = i
	gw.outSel = ""
	if i < len(files) {
		gw.outSel = files[i].Path
	}
	m.clampGenRow()
}

// genFiles are the dry run's files.
func (m *Model) genFiles() []core.GenFile {
	if m.gw.run == nil {
		return nil
	}
	return m.gw.run.Files
}

// genFile is the focused output, or nil.
func (m *Model) genFile() *core.GenFile {
	files := m.genFiles()
	if i := slices.IndexFunc(files, func(f core.GenFile) bool { return f.Path == m.gw.outSel }); i >= 0 {
		return &files[i]
	}
	return nil
}

// genTarget is the focused target, or nil.
func (m *Model) genTarget() *core.GenTargetInfo {
	if t := m.gw.tCur; t < len(m.gw.targets) {
		return &m.gw.targets[t]
	}
	return nil
}

// loadRanges runs gen trace FILE: every line's source, for the trace strip.
func (m *Model) loadRanges(path string) tea.Cmd {
	gw := &m.gw
	gw.rangeBusy[path] = true
	seq := gw.runSeq
	return readOp(m, m.ctx, core.GenTrace(), core.TraceIn{Location: path}, func(m *Model, res core.Result[core.TraceOut], err error, _ string) tea.Cmd {
		gw := &m.gw
		if seq != gw.runSeq {
			return nil
		}
		delete(gw.rangeBusy, path)
		gw.ranges[path] = []core.TraceRange{}
		if err == nil {
			gw.ranges[path] = res.Data.Ranges
		}
		return nil
	})
}

// loadChain runs gen trace FILE:LINE, for the Trace tab.
func (m *Model) loadChain(at string) tea.Cmd {
	gw := &m.gw
	gw.chainBusy = true
	seq := gw.runSeq
	return readOp(m, m.ctx, core.GenTrace(), core.TraceIn{Location: at}, func(m *Model, res core.Result[core.TraceOut], err error, line string) tea.Cmd {
		gw := &m.gw
		gw.chainBusy = false
		if seq != gw.runSeq {
			return nil
		}
		m.logLine(line, err != nil, "domainforge gen trace ")
		gw.chainFor, gw.chainRow = at, 0
		if err != nil {
			gw.chain, gw.chainErr = nil, contract.ProblemsOf(err)
			return m.replay()
		}
		out := res.Data
		gw.chain, gw.chainErr = &out, nil
		return m.replay()
	})
}

// genTraceAt is FILE:LINE for the line under the cursor in Diff or
// Preview; "" when there is none (an unchanged file's diff, a removed
// file).
func (m *Model) genTraceAt() string {
	f := m.genFile()
	if f == nil || f.Status == gen.StatusRemoved {
		return ""
	}
	line := m.genCursorLine()
	if line <= 0 {
		return ""
	}
	return f.Path + ":" + strconv.Itoa(line)
}

// genCursorLine is the generated line the cursor is on: a diff row's new
// line (a removed line's nearest), or the Preview line.
func (m *Model) genCursorLine() int {
	gw := &m.gw
	if gw.lineTab == tabPreview {
		if gw.row < len(m.genLines()) {
			return gw.row + 1
		}
		return 0
	}
	if rows := m.diffRows(); gw.row < len(rows) {
		return rows[gw.row].at
	}
	return 0
}

// diffRow is one row of the diff viewer: a hunk's @@ line, or a line of
// it (side by side: the old line left, the new line right).
type diffRow struct {
	hunk int
	head bool
	l, r *diff.Line
	at   int // the new-side line it traces to
}

// diffRows lays the focused file's hunks out, unified or side by side.
func (m *Model) diffRows() []diffRow {
	f := m.genFile()
	if f == nil {
		return nil
	}
	side := m.sideBySide()
	var rows []diffRow
	for hi, h := range f.Hunks {
		rows = append(rows, diffRow{hunk: hi, head: true, at: max(h.NewStart, 1)})
		start := len(rows)
		if side {
			rows = append(rows, sideRows(hi, h.Lines)...)
		} else {
			for i := range h.Lines {
				rows = append(rows, diffRow{hunk: hi, l: &h.Lines[i]})
			}
		}
		traceRows(rows[start-1:], max(h.NewStart, 1))
	}
	return rows
}

// sideRows pairs a hunk's lines: equal lines on both sides, a run of
// deletes beside the inserts that replace it.
func sideRows(hi int, lines []diff.Line) []diffRow {
	var rows []diffRow
	for i := 0; i < len(lines); i++ {
		l := &lines[i]
		switch l.Kind {
		case diff.Equal:
			rows = append(rows, diffRow{hunk: hi, l: l, r: l})
		case diff.Insert:
			rows = append(rows, diffRow{hunk: hi, r: l})
		default:
			j := i
			for j < len(lines) && lines[j].Kind == diff.Delete {
				j++
			}
			k := j
			for k < len(lines) && lines[k].Kind == diff.Insert {
				k++
			}
			for n := 0; n < max(j-i, k-j); n++ {
				dr := diffRow{hunk: hi}
				if i+n < j {
					dr.l = &lines[i+n]
				}
				if j+n < k {
					dr.r = &lines[j+n]
				}
				rows = append(rows, dr)
			}
			i = k - 1
		}
	}
	return rows
}

// traceRows gives each row of a hunk (rows[0] is its @@ row) the new line
// it traces to: its own, a removed line's next one (else the previous),
// and for the @@ row its first change's.
func traceRows(rows []diffRow, first int) {
	next := 0
	for i := len(rows) - 1; i >= 1; i-- {
		if n := newLine(rows[i]); n > 0 {
			next = n
		}
		rows[i].at = next
	}
	prev := first
	for i := 1; i < len(rows); i++ {
		if n := newLine(rows[i]); n > 0 {
			prev = n
		}
		if rows[i].at == 0 {
			rows[i].at = prev
		}
	}
	for _, r := range rows[1:] {
		if r.l != nil && r.l.Kind != diff.Equal || r.r != nil && r.r.Kind != diff.Equal {
			rows[0].at = r.at
			return
		}
	}
}

func newLine(r diffRow) int {
	switch {
	case r.r != nil && r.r.New > 0:
		return r.r.New
	case r.l != nil && r.l.New > 0:
		return r.l.New
	}
	return 0
}

// sideBySide reports whether the diff is drawn side by side: s chose it
// and the terminal is 140 columns or wider.
func (m *Model) sideBySide() bool { return m.gw.side && m.w >= 140 }

// genLines are the focused file's generated lines (Preview).
func (m *Model) genLines() []string {
	f := m.genFile()
	if f == nil || f.Data == nil {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(f.Data), "\n"), "\n")
}

// clampGenRow keeps the cursor on a row of the tab.
func (m *Model) clampGenRow() {
	gw := &m.gw
	n := 0
	switch gw.lineTab {
	case tabPreview:
		n = len(m.genLines())
	default:
		n = len(m.diffRows())
	}
	gw.row = min(max(gw.row, 0), max(n-1, 0))
}

// blockReason is why w is off: the model has errors.
func (m *Model) blockReason() string {
	if n := m.snap.errors; n > 0 {
		return fmt.Sprintf("%d error%s %s press ! to view", n, plural(n), m.g.dash)
	}
	return ""
}

// generateKey handles a key in the Generate workspace.
func (m *Model) generateKey(k tea.KeyPressMsg) tea.Cmd {
	if m.snap.state != stateReady {
		return nil
	}
	if cmd, ok := m.genNavKey(k); ok {
		return cmd
	}
	return m.genVerb(k.String())
}

// genNavKey handles the navigation keys: moves, panels, tabs, enter, esc
// and space.
func (m *Model) genNavKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	gw := &m.gw
	km := m.keys
	switch {
	case key.Matches(k, km.Down):
		return m.genMove(1), true
	case key.Matches(k, km.Up):
		return m.genMove(-1), true
	case key.Matches(k, km.Top):
		return m.genMove(-1 << 30), true
	case key.Matches(k, km.Bottom):
		return m.genMove(1 << 30), true
	case key.Matches(k, km.NextPanel):
		m.genFocus((gw.focus + 1) % (numGenPanels + 1))
	case key.Matches(k, km.PrevPanel):
		m.genFocus((gw.focus + numGenPanels) % (numGenPanels + 1))
	case key.Matches(k, km.Panel):
		if p := int(k.String()[0] - '1'); p < numGenPanels {
			m.genFocus(p)
		}
	case key.Matches(k, km.NextTab), key.Matches(k, km.PrevTab):
		d := 1
		if key.Matches(k, km.PrevTab) {
			d = len(genTabs) - 1
		}
		m.genSetTab((gw.tab + d) % len(genTabs))
	case key.Matches(k, km.Toggle):
		if gw.focus == gTargets {
			return m.toggleTarget(), true
		}
		return m.say("space toggles the target under the cursor in [1] Targets"), true
	case key.Matches(k, km.Open):
		return m.genOpen(), true
	case key.Matches(k, km.Back):
		if gw.focus == focusMain {
			gw.focus = gw.last
		}
	default:
		return nil, false
	}
	return nil, true
}

// genOpen is enter: focus the main pane, or go to the source of the
// traced line (Trace) or of the finding (Lint).
func (m *Model) genOpen() tea.Cmd {
	gw := &m.gw
	if gw.focus != focusMain {
		if gw.focus != gHistory {
			m.genFocus(focusMain)
		}
		return nil
	}
	switch gw.tab {
	case tabTrace:
		return m.traceJump()
	case tabLint:
		ps := m.lintProblems()
		if gw.lintRow < len(ps) && m.jumpTo(ps[gw.lintRow]) {
			m.backWS, m.jumping = wsGenerate, true
			return nil
		}
		return m.say("This finding names no element to go to")
	}
	return nil
}

// genVerb handles Generate's letter keys.
func (m *Model) genVerb(s string) tea.Cmd {
	gw := &m.gw
	switch s {
	case "x":
		t := m.genTarget()
		if f := m.genFile(); gw.focus != gTargets && f != nil && f.Target != "" {
			t = &core.GenTargetInfo{Name: f.Target}
		}
		if t == nil {
			return nil
		}
		return m.dryRun(t.Name)
	case "X":
		return m.dryRun("")
	case "w":
		return m.genWrite()
	case "c":
		return m.genCommit()
	case "t":
		if m.genTraceAt() == "" {
			return m.say("No generated line under the cursor to trace")
		}
		m.genSetTab(tabTrace)
		gw.focus = focusMain
	case "J", "K":
		m.nextHunk(s == "J")
	case "s":
		if m.w < 140 {
			return m.say("Side by side needs a terminal 140 columns wide")
		}
		gw.side = !gw.side
		gw.row, gw.off = 0, 0
	case "H":
		return m.say("No post-generate hook: domainforge.yaml's gen: has no hook setting yet")
	}
	return nil
}

// nextHunk moves the Diff cursor to the next (or previous) hunk.
func (m *Model) nextHunk(down bool) {
	gw := &m.gw
	if gw.tab != tabDiff {
		return
	}
	rows := m.diffRows()
	d := 1
	if !down {
		d = -1
	}
	for i := gw.row + d; i >= 0 && i < len(rows); i += d {
		if rows[i].head {
			gw.row = i
			break
		}
	}
	gw.lineTab = tabDiff
}

// genFocus focuses a panel (or the main pane).
func (m *Model) genFocus(p int) {
	gw := &m.gw
	gw.focus = p
	if p != focusMain {
		gw.last = p
	}
}

// genSetTab shows a main-pane tab; Diff and Preview keep their own cursor.
func (m *Model) genSetTab(t int) {
	gw := &m.gw
	if t != gw.tab && (t == tabDiff || t == tabPreview) && t != gw.lineTab {
		// Preview opens at the diff cursor's line, Diff at its top.
		line := m.genCursorLine()
		gw.lineTab = t
		gw.row, gw.off = 0, 0
		if t == tabPreview && line > 0 {
			gw.row, gw.off = line-1, max(line-4, 0)
		}
	}
	gw.tab = t
	m.clampGenRow()
}

// genMove moves the cursor of the focused panel, or of the main pane.
func (m *Model) genMove(d int) tea.Cmd {
	gw := &m.gw
	clamp := func(v, n int) int { return min(max(v, 0), max(n-1, 0)) }
	switch gw.focus {
	case gTargets:
		gw.tCur = clamp(gw.tCur+d, len(gw.targets))
	case gOutputs:
		files := m.genFiles()
		gw.oCur = clamp(gw.oCur+d, len(files))
		if gw.oCur < len(files) && files[gw.oCur].Path != gw.outSel {
			gw.outSel, gw.row, gw.off = files[gw.oCur].Path, 0, 0
		}
	case gHistory:
		gw.hCur = clamp(gw.hCur+d, len(gw.history))
	case focusMain:
		switch gw.tab {
		case tabTrace:
			if gw.chain != nil {
				gw.chainRow = clamp(gw.chainRow+d, len(gw.chain.Sources))
			}
		case tabLint:
			gw.lintRow = clamp(gw.lintRow+d, len(m.lintProblems()))
		case tabSettings:
			gw.off = max(gw.off+d, 0)
		default:
			gw.row += d
			m.clampGenRow()
		}
	}
	return nil
}

// lintProblems are the dry run's findings and the run's own problems.
func (m *Model) lintProblems() []contract.Problem {
	gw := &m.gw
	if gw.runErr != nil {
		return gw.runErr
	}
	return gw.runProbs
}

// traceJump goes from the Trace tab to the source element in Domain: the
// innermost element of the chain Domain shows (a rule or transition's
// object, a field in its object's Fields tab).
func (m *Model) traceJump() tea.Cmd {
	gw := &m.gw
	if gw.chain == nil || len(gw.chain.Sources) == 0 {
		return m.say("Nothing traced yet")
	}
	srcs := gw.chain.Sources[min(gw.chainRow, len(gw.chain.Sources)-1):]
	for _, s := range srcs {
		if s.Kind == "project" {
			break
		}
		loc := s.File
		if i := strings.IndexByte(s.Label, ' '); i >= 0 {
			loc += " (" + s.Label[i+1:] + ")"
		}
		if m.jumpTo(contract.Problem{URI: s.URI, Location: loc}) {
			m.backWS, m.jumping = wsGenerate, true
			return nil
		}
	}
	return m.say("The source is the project itself: nothing to go to in Domain")
}

// toggleTarget enables or disables the focused target in domainforge.yaml
// (gen enable|disable).
func (m *Model) toggleTarget() tea.Cmd {
	t := m.genTarget()
	if t == nil {
		return nil
	}
	name := t.Name
	spec := opSpec[core.EditOut]{then: func(m *Model, _ core.EditOut) tea.Cmd {
		m.gw.targetsSnap = -1
		state := "enabled"
		if t.Enabled {
			state = "disabled"
		}
		return m.say(m.g.check + " " + name + " " + state + " in domainforge.yaml")
	}}
	if t.Enabled {
		return runOp(m, core.GenDisable(), core.GenToggleIn{Target: name}, spec)
	}
	return runOp(m, core.GenEnable(), core.GenToggleIn{Target: name}, spec)
}

// genWrite writes what the dry run showed: gen all, or gen <target> after
// x. Errors in the model block it (the footer says why); replacing or
// removing files edited by hand asks first.
func (m *Model) genWrite() tea.Cmd {
	gw := &m.gw
	if r := m.blockReason(); r != "" {
		return m.say("Write is off: " + r)
	}
	if gw.run == nil {
		return m.say("Nothing to write: the dry run did not run")
	}
	changes := 0
	var edited []string
	for _, f := range gw.run.Files {
		if f.Status != gen.StatusUnchanged {
			changes++
		}
		if f.Edited {
			edited = append(edited, f.Path)
		}
	}
	if changes == 0 {
		return m.say("Nothing to write: every file is up to date")
	}
	if len(edited) > 0 {
		return m.confirmOverwrite(edited)
	}
	return m.genWriteRun(false)
}

// confirmOverwrite asks before replacing or removing hand-edited files
// (Cancel is the default).
func (m *Model) confirmOverwrite(paths []string) tea.Cmd {
	lines := []string{fmt.Sprintf("%d generated file%s changed by hand since the last run:", len(paths), plural(len(paths)))}
	for i, p := range paths {
		if i == 5 && len(paths) > 6 {
			lines = append(lines, fmt.Sprintf("  %s and %d more", m.g.ellipsis, len(paths)-5))
			break
		}
		lines = append(lines, "  "+m.g.warn+" "+p)
	}
	lines = append(lines, "Writing replaces the hand edits with what the model generates.")
	m.confirm = &confirmBox{title: "Overwrite hand edits?", lines: lines, action: "Overwrite",
		run: func(m *Model) tea.Cmd { return m.genWriteRun(true) }}
	return nil
}

func (m *Model) genWriteRun(yes bool) tea.Cmd {
	gw := &m.gw
	spec := opSpec[core.GenOut]{
		then: func(m *Model, out core.GenOut) tea.Cmd {
			gw := &m.gw
			gw.written, gw.targetsSnap = nil, -1
			n := 0
			var parts []string
			for _, f := range out.Files {
				if f.Status == gen.StatusUnchanged {
					continue
				}
				gw.written = append(gw.written, f.Path)
				if f.Path != gen.ManifestFile {
					n++
					parts = append(parts, fmt.Sprintf("%s %s (+%d -%d)", statusWord(f.Status), f.Path, f.Added, f.Removed))
				}
			}
			gw.summary = commitSummary(out, parts)
			return m.say(fmt.Sprintf("%s Wrote %d file%s %s c commits them", m.g.check, n, plural(n), m.g.dot))
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			if len(ps) > 0 && ps[0].Code == core.CodeConfirmRequired {
				var paths []string
				for _, p := range ps[1:] {
					if p.Location != "" {
						paths = append(paths, p.Location)
					}
				}
				m.gw.runSnap = -1 // the dry run did not show it: run it again
				return true, m.confirmOverwrite(paths)
			}
			return false, nil
		},
	}
	if gw.only == "" {
		return runOp(m, core.GenAll(), core.GenAllIn{Yes: yes}, spec)
	}
	return runOp(m, genOp(gw.only), core.GenTargetIn{Yes: yes}, spec)
}

func statusWord(s string) string {
	switch s {
	case gen.StatusNew:
		return "add"
	case gen.StatusRemoved:
		return "remove"
	}
	return "update"
}

// commitSummary is the commit message c starts from.
func commitSummary(out core.GenOut, parts []string) string {
	var names []string
	for _, t := range out.Targets {
		names = append(names, t.Name)
	}
	head := "Regenerate " + strings.Join(names, " and ")
	if len(parts) == 0 {
		return head
	}
	if len(parts) > 3 {
		parts = append(parts[:3], fmt.Sprintf("and %d more", len(parts)-3))
	}
	return head + ": " + strings.Join(parts, ", ")
}

// genCommit opens the commit form for the files the last write wrote.
func (m *Model) genCommit() tea.Cmd {
	gw := &m.gw
	if len(gw.written) == 0 {
		return m.say("Nothing to commit: c commits the files w wrote")
	}
	if m.o.GitRun == nil {
		return m.say("git is not available here")
	}
	files := slices.Clone(gw.written)
	n := len(files)
	m.form = &form{title: "Commit the generated files", fields: []*formField{textField("Message", gw.summary)},
		hint: fmt.Sprintf("git add and commit %d file%s, nothing else %s enter commit %s esc cancel", n, plural(n), m.g.dot, m.g.dot),
		submit: func(m *Model, v []string) tea.Cmd {
			if strings.TrimSpace(v[0]) == "" {
				m.form.busy, m.form.err = false, "a commit needs a message"
				return nil
			}
			return m.gitCommit(v[0], files)
		}}
	return nil
}

// Codes of the commit (they never leave the TUI).
const (
	codeNotRepo      = "git.not_a_repo"
	codeCommitFailed = "git.commit_failed"
)

// gitCommit stages and commits exactly the given files (git add, then git
// commit with them as the pathspec, so nothing else staged is swept in). It
// never pushes. It is a write: busy, logged, serialised with the others.
func (m *Model) gitCommit(msg string, paths []string) tea.Cmd {
	quoted := make([]string, len(paths))
	for i, p := range paths {
		quoted[i] = cliform.Quote(p)
	}
	line := "git add -- " + strings.Join(quoted, " ") + " && git commit -m " + cliform.Quote(msg) + " -- " + strings.Join(quoted, " ")
	formID := 0
	if m.form != nil {
		formID = m.form.id
	}
	ctx, run, d, ex := m.ctx, m.o.GitRun, m.o.Deps, m.exec
	m.busy++
	return func() tea.Msg {
		out := opDoneMsg{formID: formID, op: "git.commit", line: line, fail: formFail}
		var sha string
		var err error
		ex.do(func() { sha, err = commitFiles(ctx, run, d, msg, paths) })
		if err != nil {
			code := codeCommitFailed
			if errors.Is(err, errNotRepo) {
				code = codeNotRepo
			}
			out.failed, out.problems = true, []contract.Problem{{Code: code, Severity: contract.SeverityError, Message: err.Error()}}
			return out
		}
		out.then = func(m *Model) tea.Cmd {
			m.closeForm()
			m.gw.written, m.gw.histDone = nil, false
			return m.say(m.g.check + " Committed " + sha + " (not pushed)")
		}
		return out
	}
}

var errNotRepo = errors.New("the project is not in a git repository, so there is nothing to commit to")

// commitFiles is git add and git commit of paths; it returns the new
// commit's short hash.
func commitFiles(ctx context.Context, run func(context.Context, ...string) (string, error), d core.Deps, msg string, paths []string) (string, error) {
	if out, err := run(ctx, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(out) != "true" {
		return "", errNotRepo
	}
	var present, gone []string
	files, ferr := d.Files()
	for _, p := range paths {
		if ferr == nil {
			if _, err := fs.Stat(files, p); err != nil {
				gone = append(gone, p)
				continue
			}
		}
		present = append(present, p)
	}
	commit := slices.Clone(present)
	if len(present) > 0 {
		if _, err := run(ctx, append([]string{"add", "--"}, present...)...); err != nil {
			return "", fmt.Errorf("git add failed: %w", err)
		}
	}
	if len(gone) > 0 {
		// A removed file is committed only if git knows it.
		out, err := run(ctx, append([]string{"ls-files", "--"}, gone...)...)
		if err != nil {
			return "", fmt.Errorf("git ls-files failed: %w", err)
		}
		if tracked := strings.Fields(out); len(tracked) > 0 {
			if _, err := run(ctx, append([]string{"rm", "--cached", "-q", "--ignore-unmatch", "--"}, tracked...)...); err != nil {
				return "", fmt.Errorf("git rm failed: %w", err)
			}
			commit = append(commit, tracked...)
		}
	}
	if len(commit) == 0 {
		return "", errors.New("none of the written files is there to commit")
	}
	if _, err := run(ctx, append([]string{"commit", "-q", "-m", msg, "--"}, commit...)...); err != nil {
		return "", fmt.Errorf("git commit failed: %w", err)
	}
	sha, err := run(ctx, "rev-parse", "--short", "HEAD")
	if err != nil {
		return "", fmt.Errorf("git rev-parse failed: %w", err)
	}
	return strings.TrimSpace(sha), nil
}

// loadHistory reads git log of the generated files: History. It is a read
// (cancelled on quit), off the executor: git's own files only.
func (m *Model) loadHistory() tea.Cmd {
	gw := &m.gw
	gw.histBusy = true
	if m.o.GitRun == nil {
		gw.histBusy, gw.histDone, gw.histNote = false, true, "git is not available here"
		return nil
	}
	paths := []string{"gen"}
	for _, t := range gw.targets {
		if !strings.HasPrefix(t.Output, "gen/") {
			paths = append(paths, t.Output)
		}
	}
	ctx, stop := context.WithTimeout(m.rctx, 5*time.Second)
	run := m.o.GitRun
	m.reading++
	return tea.Batch(func() tea.Msg {
		defer stop()
		out, err := run(ctx, append([]string{"log", "-n", "20", "--format=%h%x1f%cr%x1f%s", "--"}, paths...)...)
		return readMsg{apply: func(m *Model) tea.Cmd {
			gw := &m.gw
			gw.histBusy, gw.histDone = false, true
			gw.history, gw.histNote = nil, ""
			if err != nil {
				gw.histNote = "not a git repository"
				return nil
			}
			for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
				if parts := strings.SplitN(l, "\x1f", 3); len(parts) == 3 {
					gw.history = append(gw.history, histEntry{sha: parts[0], when: shortAgo(parts[1]), subject: parts[2]})
				}
			}
			if len(gw.history) == 0 {
				gw.histNote = "no commits of the generated files yet"
			}
			gw.hCur = min(gw.hCur, max(len(gw.history)-1, 0))
			return nil
		}}
	}, m.spin())
}

// shortAgo turns git's "2 hours ago" into "2h".
func shortAgo(s string) string {
	f := strings.Fields(s)
	if len(f) < 2 {
		return s
	}
	unit := map[string]string{"second": "s", "minute": "m", "hour": "h", "day": "d", "week": "w", "month": "mo", "year": "y"}
	if u, ok := unit[strings.TrimSuffix(f[1], "s")]; ok {
		return f[0] + u
	}
	return s
}

// GitRunner is the native GitRun seam: git -C dir with args, its standard
// output, and an error carrying its standard error.
func GitRunner(dir string) func(context.Context, ...string) (string, error) {
	return func(ctx context.Context, args ...string) (string, error) {
		c := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...) //nolint:gosec // fixed git subcommands
		var stderr strings.Builder
		c.Stderr = &stderr
		out, err := c.Output()
		if err != nil {
			if msg := strings.TrimSpace(stderr.String()); msg != "" {
				return string(out), fmt.Errorf("%w: %s", err, msg)
			}
			return string(out), err
		}
		return string(out), nil
	}
}
