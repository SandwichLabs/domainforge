//go:build !js

package tui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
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
// The Settings tab edits the targets' settings (gensettings.go).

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
	setKey           string   // the Settings tab's row, by key (gensettings.go)
	setTarget        string   // the target the Settings tab shows (followTarget)
	setHits          []setHit // the Settings rows drawn: where, for the mouse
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
	return genWS{targetsSnap: -1, cfgSnap: -1, runSnap: -1, ranges: map[string][]core.TraceRange{}, rangeBusy: map[string]bool{},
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

// codeChangedSince refuses a write whose dry run is no longer what the
// files are (TUI only).
const codeChangedSince = "gen.changed_since_dry_run"

// guarded wraps a write so it refuses when the model or the generated
// files changed since the dry run shown: w writes exactly what was shown.
func guarded[In any](op core.Op[In, core.GenOut], paths []string, model, generated string) core.Op[In, core.GenOut] {
	run := op.Run
	op.Run = func(ctx context.Context, d core.Deps, in In) (core.Result[core.GenOut], error) {
		if now, _ := fingerprint(d); now != model || genStamp(d, paths) != generated {
			return core.Result[core.GenOut]{}, contract.Fail(contract.ExitConflict, codeChangedSince,
				"the model or the generated files changed since the dry run shown; nothing was written: review the new dry run, then write", "")
		}
		return run(ctx, d, in)
	}
	return op
}

// wants starts the reads the workspace on screen needs and does not have:
// Generate's targets, dry run, history and traces, Domain's Trace tab. It
// runs after every message, so each read has a busy flag.
func (m *Model) wants() tea.Cmd {
	if m.ws == wsProjects {
		return m.projWants() // with or without a project open
	}
	if m.snap.state != stateReady {
		return nil
	}
	switch m.ws {
	case wsGenerate:
		return m.genWants()
	case wsFlows:
		return m.fwWants()
	case wsRules:
		return m.rwWants()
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
			return m.replay()
		}
		gw.targets, gw.targetsErr, gw.generated = res.Data.Targets, nil, res.Data.Generated
		gw.tCur = min(gw.tCur, max(len(gw.targets)-1, 0))
		if gw.setTarget == "" {
			m.followTarget() // pinned: a run landing later does not retarget Settings
		}
		return m.replay() // keys on the targets waited for them (genWait)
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
			return m.replay()
		}
		gw.cfg, gw.cfgErr = res.Data.Targets, nil
		if len(gw.targets) == 0 {
			gw.tCur = min(gw.tCur, max(len(gw.cfg)-1, 0))
		}
		if gw.setTarget == "" {
			m.followTarget()
		}
		return m.replay() // keys on the Settings rows waited for them (genWait)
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
		return m.replay()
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
			gw.outSel, gw.tab, gw.lineTab, gw.focus, gw.last = w.path, tabPreview, tabPreview, focusMain, gOutputs
			gw.row, gw.off = max(w.line-1, 0), max(w.line-4, 0)
		}
	}
	i := slices.IndexFunc(files, func(f core.GenFile) bool { return f.Path == gw.outSel })
	if i < 0 {
		i = max(slices.IndexFunc(files, func(f core.GenFile) bool { return writes(f) }), 0)
		gw.row, gw.off = 0, 0
	}
	gw.oCur = i
	gw.outSel = ""
	if i < len(files) {
		gw.outSel = files[i].Path
	}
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
	clamp := func(v, n int) int { return min(max(v, 0), max(n-1, 0)) }
	switch gw.focus {
	case gTargets:
		gw.tCur = clamp(gw.tCur+d, m.targetRows())
		m.followTarget()
	case gOutputs:
		files := m.genFiles()
		gw.oCur = clamp(gw.oCur+d, len(files))
		if gw.oCur < len(files) && files[gw.oCur].Path != gw.outSel {
			gw.outSel, gw.row, gw.off = files[gw.oCur].Path, 0, 0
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
				gw.setKey = rows[min(max(i+d, 0), len(rows)-1)].key
			}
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
			return m.say(fmt.Sprintf("%s Wrote %d file%s %s c commits them", m.g.check, n, plural(n), m.g.dot))
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			switch {
			case len(ps) > 0 && ps[0].Code == codeChangedSince:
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

// gitChange is one generated file git reports as changed.
type gitChange struct {
	path   string
	status string // add, update or remove
}

// commitOff is why c cannot commit, or "".
func (m *Model) commitOff() string {
	switch {
	case m.o.GitRun == nil || m.o.GitCmd == nil:
		return "git is not available here"
	case m.gw.noRepo != "":
		return m.gw.noRepo
	}
	return ""
}

// genCommit asks git which generated files differ from the last commit
// (every file the manifest lists, the manifest, and anything a write here
// removed), then opens the commit form for exactly those.
func (m *Model) genCommit() tea.Cmd {
	gw := &m.gw
	if r := m.commitOff(); r != "" {
		return m.say("Commit is off: " + r)
	}
	if gw.committing {
		return nil
	}
	cands := append(slices.Clone(m.genPaths()), gw.touched...)
	slices.Sort(cands)
	cands = slices.Compact(cands)
	gw.committing = true
	ctx, stop := context.WithTimeout(m.rctx, 10*time.Second)
	run := m.o.GitRun
	m.reading++
	epoch := m.epoch
	return tea.Batch(func() tea.Msg {
		defer stop()
		// git runs in the project directory, which may be below the
		// repository's root: pathspecs are relative to it, but status
		// reports paths from the root, so its prefix comes off them.
		prefix, err := run(ctx, "rev-parse", "--show-prefix")
		var out string
		if err == nil {
			out, err = run(ctx, append([]string{"--literal-pathspecs", "status", "--porcelain", "-z", "--untracked-files=all", "--"}, cands...)...)
		}
		prefix = strings.TrimSpace(prefix)
		return readMsg{epoch: epoch, apply: func(m *Model) tea.Cmd {
			m.gw.committing = false
			if err != nil {
				return m.say("git status failed: " + oneLine(err.Error()))
			}
			changes := parsePorcelain(out, prefix)
			if len(changes) == 0 {
				return m.say("Nothing to commit: the generated files are as last committed")
			}
			return m.openCommitForm(changes)
		}}
	}, m.spin())
}

// parsePorcelain reads git status --porcelain -z.
func parsePorcelain(out, prefix string) []gitChange {
	var changes []gitChange
	parts := strings.Split(out, "\x00")
	for i := 0; i < len(parts); i++ {
		e := parts[i]
		if len(e) < 4 {
			continue
		}
		xy, path := e[:2], e[3:]
		if xy[0] == 'R' || xy[0] == 'C' {
			i++ // the source path follows
		}
		rel, ok := strings.CutPrefix(path, prefix)
		if !ok {
			continue // outside the project (a rename's other side)
		}
		path = rel
		st := "update"
		switch {
		case xy == "??" || strings.Contains(xy, "A"):
			st = "add"
		case strings.Contains(xy, "D"):
			st = "remove"
		}
		changes = append(changes, gitChange{path: path, status: st})
	}
	return changes
}

// openCommitForm opens the commit form for changes, its message built from
// them.
func (m *Model) openCommitForm(changes []gitChange) tea.Cmd {
	var names, parts []string
	for _, t := range m.gw.targets {
		if t.Enabled {
			names = append(names, t.Name)
		}
	}
	for _, c := range changes {
		if c.path != gen.ManifestFile {
			parts = append(parts, c.status+" "+c.path)
		}
	}
	msg := "Regenerate " + strings.Join(names, " and ")
	if len(parts) > 3 {
		parts = append(parts[:3], fmt.Sprintf("and %d more", len(parts)-3))
	}
	if len(parts) > 0 {
		msg += ": " + strings.Join(parts, ", ")
	}
	n := len(changes)
	m.form = &form{title: "Commit the generated files", fields: []*formField{textField("Message", msg)},
		hint: fmt.Sprintf("git add and commit %d file%s, nothing else; git gets the terminal %s enter commit %s esc cancel", n, plural(n), m.g.dot, m.g.dot),
		submit: func(m *Model, v []string) tea.Cmd {
			if strings.TrimSpace(v[0]) == "" {
				m.form.busy, m.form.err = false, "a commit needs a message"
				return nil
			}
			return m.gitCommit(v[0], changes)
		}}
	return nil
}

// Codes of the commit (they never leave the TUI).
const codeCommitFailed = "git.commit_failed"

type (
	// commitStagedMsg: the files are staged; the commit runs next, with
	// the terminal handed over.
	commitStagedMsg struct {
		formID int
		line   string
		paths  []string
		msg    string
		err    error
	}
	// commitDoneMsg: git commit returned.
	commitDoneMsg struct {
		formID int
		line   string
		err    error
		out    *lockedBuffer
	}
)

// lockedBuffer collects a command's output, written from its goroutines.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// gitCommit stages exactly the given files, then runs git commit with them
// as the pathspec (so nothing else staged is swept in) with the terminal
// handed over, as $EDITOR is: hooks and a signing pinentry can ask. Its
// output goes to the terminal and to the command log. It never pushes. It
// is a write: busy until it finishes, logged, serialised with the others.
func (m *Model) gitCommit(msg string, changes []gitChange) tea.Cmd {
	if m.readOnly() {
		return m.say(readOnlyMsg)
	}
	var paths, quoted []string
	for _, c := range changes {
		paths = append(paths, c.path)
		quoted = append(quoted, cliform.Quote(c.path))
	}
	line := "git add -- " + strings.Join(quoted, " ") + " && git commit -m " + cliform.Quote(msg) + " -- " + strings.Join(quoted, " ")
	formID := 0
	if m.form != nil {
		formID = m.form.id
	}
	ctx, run, ex := m.ctx, m.o.GitRun, m.exec
	m.busy++
	return func() tea.Msg {
		var err error
		ex.do(func() { err = stageFiles(ctx, run, changes) })
		return commitStagedMsg{formID: formID, line: line, paths: paths, msg: msg, err: err}
	}
}

// stageFiles is git add of the files there and git rm --cached of the
// ones removed.
func stageFiles(ctx context.Context, run func(context.Context, ...string) (string, error), changes []gitChange) error {
	var present, gone []string
	for _, c := range changes {
		if c.status == "remove" {
			gone = append(gone, c.path)
		} else {
			present = append(present, c.path)
		}
	}
	if len(present) > 0 {
		if _, err := run(ctx, append([]string{"--literal-pathspecs", "add", "--"}, present...)...); err != nil {
			return fmt.Errorf("git add failed: %w", err)
		}
	}
	if len(gone) > 0 {
		if _, err := run(ctx, append([]string{"--literal-pathspecs", "rm", "--cached", "-q", "--ignore-unmatch", "--"}, gone...)...); err != nil {
			return fmt.Errorf("git rm failed: %w", err)
		}
	}
	return nil
}

// commitMsg handles the commit's steps after staging.
func (m *Model) commitMsg(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case commitStagedMsg:
		if msg.err != nil {
			return m.commitFinished(msg.formID, msg.line, msg.err, "")
		}
		c := m.o.GitCmd(append([]string{"--literal-pathspecs", "commit", "-m", msg.msg, "--"}, msg.paths...)...)
		out := &lockedBuffer{}
		c.Stdout = io.MultiWriter(orStd(c.Stdout, os.Stdout), out)
		c.Stderr = io.MultiWriter(orStd(c.Stderr, os.Stderr), out)
		formID, line := msg.formID, msg.line
		return m.o.Exec(c, func(err error) tea.Msg { return commitDoneMsg{formID: formID, line: line, err: err, out: out} })
	case commitDoneMsg:
		return m.commitFinished(msg.formID, msg.line, msg.err, msg.out.String())
	}
	return nil
}

func orStd(w, std io.Writer) io.Writer {
	if w != nil {
		return w
	}
	return std
}

// commitFinished reports the commit as a write's outcome (opDoneMsg), its
// output in the log.
func (m *Model) commitFinished(formID int, line string, err error, output string) tea.Cmd {
	ctx, run, epoch := m.ctx, m.o.GitRun, m.epoch
	return func() tea.Msg {
		done := opDoneMsg{epoch: epoch, formID: formID, op: "git.commit", line: line, fail: formFail}
		if err != nil {
			msg := "git commit failed: " + err.Error()
			if o := strings.TrimSpace(output); o != "" {
				msg += ": " + lastLines(o, 3)
			}
			done.failed, done.problems = true, []contract.Problem{{Code: codeCommitFailed, Severity: contract.SeverityError, Message: msg}}
			return done
		}
		sha, _ := run(ctx, "rev-parse", "--short", "HEAD")
		done.then = func(m *Model) tea.Cmd {
			m.closeForm()
			for _, l := range strings.Split(strings.TrimSpace(output), "\n") {
				if l = strings.TrimSpace(l); l != "" {
					m.logLine("  "+l, false, "")
				}
			}
			m.gw.histDone = false
			return m.say(m.g.check + " Committed " + strings.TrimSpace(sha) + " (not pushed)")
		}
		return done
	}
}

// lastLines is the last n lines of s, joined.
func lastLines(s string, n int) string {
	ls := strings.Split(s, "\n")
	return strings.Join(ls[max(len(ls)-n, 0):], " / ")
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
	epoch := m.epoch
	return tea.Batch(func() tea.Msg {
		defer stop()
		inside, err := run(ctx, "rev-parse", "--is-inside-work-tree")
		repo := err == nil && strings.TrimSpace(inside) == "true"
		var out string
		if repo {
			out, err = run(ctx, append([]string{"--literal-pathspecs", "log", "-n", "20", "--format=%h%x1f%cr%x1f%s", "--"}, paths...)...)
		}
		return readMsg{epoch: epoch, apply: func(m *Model) tea.Cmd {
			gw := &m.gw
			gw.histBusy, gw.histDone = false, true
			gw.history, gw.histNote, gw.noRepo = nil, "", ""
			if !repo {
				gw.histNote, gw.noRepo = "not a git repository", "not a git repository"
				return nil
			}
			if err != nil {
				gw.histNote = "no commits yet"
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

// GitExec is the native GitCmd seam: the git command the commit hands the
// terminal to.
func GitExec(dir string) func(args ...string) *exec.Cmd {
	return func(args ...string) *exec.Cmd {
		return exec.Command("git", append([]string{"-C", dir}, args...)...) //nolint:gosec // fixed git subcommands
	}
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
