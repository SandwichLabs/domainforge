//go:build !js

package tui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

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
// snapshot's (genWaits), like Schema's verbs wait for current results. Every
// snapshot (a write anywhere, a change on disk) makes the dry run stale,
// and Generate runs it again when shown. Writing (w) is gen all (or gen
// <target> after x), a write like any other: runOp, the busy rule. The
// Settings tab edits the targets' settings (gensettings.go); the Check tab
// model-checks the TLA+ (C, generate_check.go).

// Generate panels.
const (
	gTargets = iota
	gOutputs
	gHistory
	numGenPanels
)

var genTabs = []string{"Diff", "Preview", "Trace", "Lint", "Settings", "Check"}

// Generate tabs, by index.
const (
	tabDiff = iota
	tabPreview
	tabTrace
	tabLint
	tabSettings
	tabCheck
)

// genWS is the Generate workspace's state, a value on Model (View draws a
// copy; only Update writes its maps).
type genWS struct {
	targets     []core.GenTargetInfo
	targetsErr  []contract.Problem
	targetsSnap int // the snapshot generation the targets are for; -1: none
	targetsBusy bool

	// The Settings tab's rows: gen settings, which reads gen: as the file
	// has it, so a section that does not resolve (gen targets fails) can
	// still be shown and repaired.
	cfg     []core.GenTargetSettings
	cfgErr  []contract.Problem
	cfgSnap int // the snapshot generation cfg is for; -1: none
	cfgBusy bool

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

	runStamp, runGen string   // the model's and the generated files' stamps the dry run saw
	runPaths         []string // the generated files runGen fingerprints
	generated        []string // what gen/.manifest lists, and the manifest (gen targets)
	touched          []string // every file a write here created, changed or removed
	noRepo           string   // why c is off: not a git repository ("" when it is one, or not known yet)
	committing       bool     // c is reading git status

	focus, last int
	tCur, hCur  int
	outCur      cursor[string] // the focused output, by path, kept across runs
	tab         int
	row         int // the cursor in Diff (a diff row) or Preview (a line)
	lineTab     int // which of the two row is in: tabDiff or tabPreview
	off         int // the main pane's scroll
	side        bool
	lintRow     int
	want        *genWant   // a jump to Preview that waits for the dry run
	setKey      string     // the Settings tab's row, by key (gensettings.go)
	setTarget   string     // the target the Settings tab shows (followTarget)
	setHits     []setHit   // the Settings rows drawn: where, for the mouse
	chk         checkState // the Check tab: gen check --report (generate_check.go)
}

// setHit is a Settings row as drawn: its line in the main pane and key.
type setHit struct {
	y   int
	key string
}

// genWant is a line of a generated file to show (Domain's Trace tab).
type genWant struct {
	path string
	line int
}

type histEntry struct{ sha, when, subject string }

func newGenWS() genWS {
	return genWS{targetsSnap: -1, cfgSnap: -1, runSnap: -1, chk: checkState{snap: -1}, ranges: map[string][]core.TraceRange{}, rangeBusy: map[string]bool{},
		focus: gOutputs, last: gOutputs}
}

// current reports whether the dry run shown is the current snapshot's.
func (m *Model) genCurrent() bool {
	gw := &m.gw
	return !gw.running && gw.runSnap == m.snap.gen && (m.genDisk == "" || gw.runGen == m.genDisk)
}

// genPaths are the generated files whose changes on disk make the dry run
// stale: what the manifest lists, the manifest, and the dry run's files.
func (m *Model) genPaths() []string {
	paths := append([]string{gen.ManifestFile}, m.gw.generated...)
	for _, f := range m.genFiles() {
		paths = append(paths, f.Path)
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

// stamped wraps an operation so it first records the stamps of the model
// and of the generated files, under the same lock as the operation.
func stamped[In, Out any](op core.Op[In, Out], paths []string, model, generated *string) core.Op[In, Out] {
	run := op.Run
	op.Run = func(ctx context.Context, d core.Deps, in In) (core.Result[Out], error) {
		*model, _ = fingerprint(d)
		*generated = genStamp(d, paths)
		return run(ctx, d, in)
	}
	return op
}

// guarded wraps a write so it refuses when the model or the generated
// files changed since the dry run shown: w writes exactly what was shown.
func guarded[In any](op core.Op[In, core.GenOut], paths []string, model, generated string) core.Op[In, core.GenOut] {
	run := op.Run
	op.Run = func(ctx context.Context, d core.Deps, in In) (core.Result[core.GenOut], error) {
		if now, _ := fingerprint(d); now != model || genStamp(d, paths) != generated {
			return core.Result[core.GenOut]{}, contract.Fail(contract.ExitConflict, core.CodeGenChangedSince,
				"the model or the generated files changed since the dry run shown; nothing was written: review the new dry run, then write", "")
		}
		return run(ctx, d, in)
	}
	return op
}

func (m *Model) genWants() tea.Cmd {
	gw := &m.gw
	var cmds []tea.Cmd
	quiet := m.busy == 0 && !m.reloadW // a write's reload is on its way otherwise
	if quiet && gw.targetsSnap != m.snap.gen && !gw.targetsBusy {
		cmds = append(cmds, m.loadTargets())
	}
	if quiet && gw.cfgSnap != m.snap.gen && !gw.cfgBusy {
		cmds = append(cmds, m.loadSettings())
	}
	if quiet && !gw.running && !m.genCurrent() {
		// The first run is logged; a run again after a change is not (x
		// and X are).
		gw.quietRun = gw.runSnap >= 0
		cmds = append(cmds, m.dryRun(gw.only))
	}
	if !gw.histDone && !gw.histBusy {
		cmds = append(cmds, m.loadHistory())
	}
	if f := m.genFile(); f != nil && m.genCurrent() && f.Status != gen.StatusRemoved && f.Status != gen.StatusStale &&
		gw.ranges[f.Path] == nil && !gw.rangeBusy[f.Path] {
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
		gw.targets, gw.targetsErr, gw.generated = res.Data.Targets, nil, res.Data.Generated
		gw.tCur = min(gw.tCur, max(len(gw.targets)-1, 0))
		if gw.setTarget == "" {
			m.followTarget() // pinned: a run landing later does not retarget Settings
		}
		return nil // keys on the targets waited for them (genWaits); readMsg replays them
	})
}

// loadSettings runs gen settings: the Settings tab's rows.
func (m *Model) loadSettings() tea.Cmd {
	gw := &m.gw
	gw.cfgBusy = true
	snap := m.snap.gen
	return readOp(m, m.ctx, core.GenSettings(), core.EmptyIn{}, func(m *Model, res core.Result[core.GenSettingsOut], err error, _ string) tea.Cmd {
		gw := &m.gw
		gw.cfgBusy, gw.cfgSnap = false, snap
		if err != nil {
			gw.cfg, gw.cfgErr = nil, contract.ProblemsOf(err)
			return nil
		}
		gw.cfg, gw.cfgErr = res.Data.Targets, nil
		if len(gw.targets) == 0 {
			gw.tCur = min(gw.tCur, max(len(gw.cfg)-1, 0))
		}
		if gw.setTarget == "" {
			m.followTarget()
		}
		return nil // keys on the Settings rows waited for them (genWaits); readMsg replays them
	})
}

// genOp is gen <target>.
// Every target's op, by name (a new target needs no change here); an
// unknown name is openapi's, as before.
func genOp(target string) core.Op[core.GenTargetIn, core.GenOut] {
	if op := core.GenTargetOp(target); op != nil {
		return *op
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
	paths := m.genPaths()
	var model, generated string
	done := func(m *Model, res core.Result[core.GenOut], err error, line string) tea.Cmd {
		gw := &m.gw
		if seq != gw.runSeq {
			return nil
		}
		gw.running, gw.runSnap = false, snap
		gw.runStamp, gw.runGen, gw.runPaths = model, generated, paths
		m.genDisk = generated // the latest look at the files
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
		if !gw.fingerprints(m.genPaths()) {
			// The run shows files its stamp did not cover (the first one):
			// run again, quietly, so an edit of them is noticed.
			gw.runSnap, gw.quietRun = -1, true
			return nil
		}
		return nil
	}
	if only == "" {
		return readOp(m, m.ctx, stamped(core.GenAll(), paths, &model, &generated), core.GenAllIn{DryRun: true}, done)
	}
	return readOp(m, m.ctx, stamped(genOp(only), paths, &model, &generated), core.GenTargetIn{DryRun: true}, done)
}

// syncOutputs keeps the focused output on its path across runs (else the
// first file that changes), and applies a jump that waited for the run.
func (m *Model) syncOutputs() {
	gw := &m.gw
	files := m.genFiles()
	if w := gw.want; w != nil {
		gw.want = nil
		if slices.ContainsFunc(files, func(f core.GenFile) bool { return f.Path == w.path }) {
			gw.outCur.key, gw.tab, gw.lineTab, gw.focus, gw.last = w.path, tabPreview, tabPreview, focusMain, gOutputs
			gw.row, gw.off = max(w.line-1, 0), max(w.line-4, 0)
		}
	}
	paths := make([]string, len(files))
	for i, f := range files {
		paths[i] = f.Path
	}
	if !slices.Contains(paths, gw.outCur.key) {
		// Gone (or the first run): the first file that changes.
		gw.outCur.row = max(slices.IndexFunc(files, func(f core.GenFile) bool { return writes(f) }), 0)
		gw.row, gw.off = 0, 0
	}
	gw.outCur.restore(paths)
	m.clampGenRow()
}

// writes reports whether a run writes or removes f: not when it is
// unchanged, nor stale (left alone outside where its target writes now).
func writes(f core.GenFile) bool {
	return f.Status != gen.StatusUnchanged && f.Status != gen.StatusStale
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
	if i := slices.IndexFunc(files, func(f core.GenFile) bool { return f.Path == m.gw.outCur.key }); i >= 0 {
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

// genTargetName is the name of the target under [1]'s cursor: from gen
// targets, else (when it fails: gen: does not resolve) from gen settings,
// which [1] then lists; "" when neither has read.
func (m *Model) genTargetName() (string, bool) {
	gw := &m.gw
	if t := m.genTarget(); t != nil {
		return t.Name, t.Enabled
	}
	if len(gw.targets) == 0 && gw.tCur < len(gw.cfg) {
		return gw.cfg[gw.tCur].Name, gw.cfg[gw.tCur].Enabled
	}
	return "", false
}

// targetRows is how many rows [1] lists.
func (m *Model) targetRows() int {
	if len(m.gw.targets) > 0 {
		return len(m.gw.targets)
	}
	return len(m.gw.cfg)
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
			return nil
		}
		out := res.Data
		gw.chain, gw.chainErr = &out, nil
		return nil
	})
}

// genTraceAt is FILE:LINE for the line under the cursor in Diff or
// Preview; "" when there is none (an unchanged file's diff, a removed
// file).
func (m *Model) genTraceAt() string {
	f := m.genFile()
	if f == nil || f.Status == gen.StatusRemoved || f.Status == gen.StatusStale {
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
	gw.row = moveRow(gw.row, 0, n)
}

// blockReason is why w is off: the model has errors.
func (m *Model) blockReason() string {
	if n := m.snap.errors; n > 0 {
		return fmt.Sprintf("%d error%s %s press ! to view", n, pluralS(n), m.g.dash)
	}
	return ""
}

// generateKey handles a key in the Generate workspace.
func (m *Model) generateKey(k tea.KeyPressMsg) tea.Cmd {
	if m.snap.state != stateReady {
		return nil
	}
	if m.inSettings() {
		if cmd, ok := m.settingsKey(k); ok {
			return cmd
		}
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
		if gw.chk.cancel != nil && gw.tab == tabCheck {
			return m.stopCheck("esc"), true
		}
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
		if gw.tab == tabCheck {
			m.checkScroll(map[bool]int{true: 1, false: -1}[s == "J"])
			return nil
		}
		m.nextHunk(s == "J")
	case "s":
		if m.w < 140 {
			return m.say("Side by side needs a terminal 140 columns wide")
		}
		gw.side = !gw.side
		gw.row, gw.off = 0, 0
	case "C":
		return m.runCheck()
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
		m.followTarget() // Settings shows [1]'s target or the output's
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
	m.followTarget()
}

// genMove moves the cursor of the focused panel, or of the main pane.
func (m *Model) genMove(d int) tea.Cmd {
	gw := &m.gw
	clamp := func(v, n int) int { return moveRow(v, 0, n) }
	switch gw.focus {
	case gTargets:
		gw.tCur = clamp(gw.tCur+d, m.targetRows())
		m.followTarget()
	case gOutputs:
		files := m.genFiles()
		gw.outCur.row = clamp(gw.outCur.row+d, len(files))
		if gw.outCur.row < len(files) && files[gw.outCur.row].Path != gw.outCur.key {
			gw.outCur.key, gw.row, gw.off = files[gw.outCur.row].Path, 0, 0
		}
		m.followTarget()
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
			if _, rows, i := m.setCur(); len(rows) > 0 {
				gw.setKey = rows[moveRow(i, d, len(rows))].key
			}
		case tabCheck:
			m.checkMove(d)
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
	name, on := m.genTargetName()
	if name == "" {
		return nil
	}
	return m.toggleTargetNamed(name, on)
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
		if writes(f) {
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
	lines := []string{fmt.Sprintf("%d generated file%s changed by hand since the last run:", len(paths), pluralS(len(paths)))}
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
			gw.targetsSnap = -1
			n := 0
			for _, f := range out.Files {
				if !writes(f) {
					continue
				}
				if !slices.Contains(gw.touched, f.Path) {
					gw.touched = append(gw.touched, f.Path)
				}
				if f.Path != gen.ManifestFile {
					n++
				}
			}
			return m.say(fmt.Sprintf("%s Wrote %d file%s %s c commits them", m.g.check, n, pluralS(n), m.g.dot))
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			switch {
			case len(ps) > 0 && ps[0].Code == core.CodeGenChangedSince:
				m.gw.runSnap = -1 // run it again, for review
				m.fail(ps)
				return true, m.say("The files changed since that dry run: review the new one, then w")
			case len(ps) > 0 && ps[0].Code == core.CodeConfirmRequired:
				var paths []string
				for _, p := range ps[1:] {
					if p.Location != "" {
						paths = append(paths, p.Location)
					}
				}
				m.gw.runSnap = -1 // the dry run did not show it: run it again
				return true, m.confirmOverwrite(paths)
			case slices.ContainsFunc(ps, func(p contract.Problem) bool {
				return p.Code == gen.CodeEvalUnsupported && p.Severity == contract.SeverityError
			}):
				// eval under strict: the run wrote (the other targets, eval's
				// files removed) and then failed, so what is shown is stale.
				m.gw.targetsSnap, m.gw.runSnap = -1, -1
				m.fail(ps)
				return true, m.say("Wrote the other targets; eval refuses an expression under strict (! shows which)")
			}
			return false, nil
		},
	}
	paths := gw.runPaths
	if gw.only == "" {
		return runOp(m, guarded(core.GenAll(), paths, gw.runStamp, gw.runGen), core.GenAllIn{Yes: yes}, spec)
	}
	return runOp(m, guarded(genOp(gw.only), paths, gw.runStamp, gw.runGen), core.GenTargetIn{Yes: yes}, spec)
}

// fingerprints reports whether the dry run's stamp covers every path.
func (gw *genWS) fingerprints(paths []string) bool {
	for _, p := range paths {
		if _, ok := slices.BinarySearch(gw.runPaths, p); !ok {
			return false
		}
	}
	return true
}
