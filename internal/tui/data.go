//go:build !js

package tui

import (
	"context"
	"fmt"
	"hash/fnv"
	"io"
	"io/fs"
	"slices"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The TUI reads and writes the project only through core operations, the
// same table the CLI and MCP server are generated from. Operations run in
// tea.Cmds, off the Update loop. The executor is a readers-writer lock over
// the project files: writes take it alone, one at a time (two writes never
// race into model.conflict), and reads of the project share it, so a read
// never sees a write half committed. Reads of the schema.org database alone
// (search, show, tree, db and embed status) take no lock: a slow search
// never delays a write.

// A session's executor closes with it (switchTo): its files are released
// under the write lock once the reads in flight are done, and a read that
// reaches the lock after that does not run. The snapshot loads, details
// and polls a session started just before a switch hold no context that
// the switch cancels, so without this they would run on closed files
// (their results are dropped by epoch either way; docs/specs/SessionSwitch.tla,
// NoReadAfterClose).
type executor struct {
	mu     sync.RWMutex
	closed bool
}

// do runs a write.
func (x *executor) do(f func()) {
	x.mu.Lock()
	defer x.mu.Unlock()
	f()
}

// read runs a read of the project files, unless the session closed.
func (x *executor) read(f func()) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if !x.closed {
		f()
	}
}

// close runs release (nil: nothing to release) under the write lock and
// marks the session closed: no read runs after it.
func (x *executor) close(release func()) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.closed = true
	if release != nil {
		release()
	}
}

// readsProject reports whether a read-only operation loads the project
// (and so shares the executor); the others read only the database.
func readsProject(op string, in any) bool {
	switch op {
	case "schema.suggest":
		return true
	case "schema.search":
		s, _ := in.(core.SchemaSearchIn)
		return s.For != ""
	case "schema.show", "schema.tree", "db.status", "embed.status":
		return false
	}
	return true
}

// Snapshot states.
const (
	stateLoading   = iota // nothing loaded yet
	stateReady            // the model loaded
	stateNoProject        // no domainforge.yaml here
	stateError            // the project does not load (a parse error)
)

// snapshot is one read of the whole project: export for every list,
// validate for the problems, and term list --usage for the glossary's
// usage (three loads, whatever the project's size).
type snapshot struct {
	gen      int
	state    int
	doc      model.Document
	problems []contract.Problem // validate's, or the load error's
	errors   int
	warnings int
	terms    map[string]core.TermUsage
	stamp    string            // the project files' fingerprint when it was read
	files    map[string]string // each file's stamp then
}

type snapshotMsg struct {
	epoch int
	snap  snapshot
}

// loadSnapshot runs export, validate and term list --usage. A failure is data: it
// becomes the snapshot's state and problems, never an error.
func loadSnapshot(ctx context.Context, d core.Deps, gen int) snapshot {
	s := snapshot{gen: gen, terms: map[string]core.TermUsage{}}
	s.stamp, s.files = fingerprint(d)
	exp, err := core.Export().Run(ctx, d, core.ExportIn{})
	if err != nil {
		s.problems = contract.ProblemsOf(err)
		s.state = stateError
		s.errors, s.warnings = count(s.problems)
		if hasCode(s.problems, model.CodeProjectNotFound) {
			// Not a project yet is a state, not a problem to count.
			s.state, s.errors, s.warnings = stateNoProject, 0, 0
		}
		return s
	}
	s.state, s.doc = stateReady, exp.Data
	// validate's report: its problems at their severities (a stale import
	// pin a warning, as the gate would count it an error) are what the
	// header counts.
	val, err := core.Validate().Run(ctx, d, core.ValidateIn{Report: true})
	if err != nil {
		s.problems = contract.ProblemsOf(err)
	} else {
		s.problems = val.Problems
	}
	s.errors, s.warnings = count(s.problems)
	if res, err := core.TermList().Run(ctx, d, core.TermListIn{Usage: true}); err == nil {
		for _, u := range res.Data.Usage {
			s.terms[u.Term] = u
		}
	}
	return s
}

func hasCode(ps []contract.Problem, code string) bool {
	for _, p := range ps {
		if p.Code == code {
			return true
		}
	}
	return false
}

func count(ps []contract.Problem) (errs, warns int) {
	for _, p := range ps {
		switch p.Severity {
		case contract.SeverityError:
			errs++
		case contract.SeverityWarning:
			warns++
		}
	}
	return errs, warns
}

// detail is what the main pane shows for one selected element, from its
// show operation.
type detail struct {
	object   *core.ObjectShowOut
	context  *core.ContextShowOut
	req      *core.ReqShowOut
	problems []contract.Problem // the element's own problems (object show)
	err      []contract.Problem
}

type detailMsg struct {
	epoch int
	gen   int
	key   string
	d     detail
}

// loadDetail runs the show operation for key ("object:Ordering.Order").
func loadDetail(ctx context.Context, d core.Deps, key string) detail {
	kind, ref, _ := strings.Cut(key, ":")
	var out detail
	switch kind {
	case kindObject:
		res, err := core.ObjectShow().Run(ctx, d, core.ObjectShowIn{Object: ref, Source: true})
		if err != nil {
			out.err = contract.ProblemsOf(err)
			break
		}
		out.object, out.problems = &res.Data, res.Problems
	case kindContext:
		res, err := core.ContextShow().Run(ctx, d, core.ContextShowIn{Context: ref})
		if err != nil {
			out.err = contract.ProblemsOf(err)
			break
		}
		out.context = &res.Data
	case kindReq:
		res, err := core.ReqShow().Run(ctx, d, core.ReqShowIn{ID: ref})
		if err != nil {
			out.err = contract.ProblemsOf(err)
			break
		}
		out.req = &res.Data
	}
	return out
}

// opDoneMsg is the outcome of a write.
type opDoneMsg struct {
	epoch    int
	formID   int // the form the operation was started from, if any
	op       string
	line     string // its command line, for the log
	problems []contract.Problem
	failed   bool
	totals   *core.Totals
	stamp    string
	then     func(m *Model) tea.Cmd // on success
	fail     func(m *Model, ps []contract.Problem) (bool, tea.Cmd)
	quiet    bool // a probe (rm without yes): not logged
	// undo is what the write changed, for the undo stack: the bytes of
	// every file before and after (an EditOut's files).
	undo *undoEntry
	// noReload: logged, but the snapshot is not reloaded after it.
	noReload bool
}

// opSpec is how one write is run and what follows it.
type opSpec[Out any] struct {
	then  func(m *Model, out Out) tea.Cmd
	fail  func(m *Model, ps []contract.Problem) (bool, tea.Cmd)
	quiet bool
	// line, when set, is logged instead of the operation's command line
	// (undo and redo: the restore's document is not a command line).
	line string
	// noUndo keeps the write off the undo stack (undo and redo themselves).
	noUndo bool
	// noReload: the snapshot is not reloaded after it (opening a project
	// loads it already).
	noReload bool
	// at runs the operation on another project (Projects: a rename of a
	// listed project, a new project's init): its Deps, and its directory
	// for the command line's --project. It is never undone here.
	at *Session
}

// codeReadOnly is a write refused because the project is archived (TUI
// only).
const codeReadOnly = "tui.read_only"

// writesProject reports whether a write changes the project the session
// is on, which an archived project refuses: every write but the list of
// projects' own (open, archive, unarchive, forget), a duplicate (it
// writes elsewhere) and a delete (asked for in Projects).
func writesProject(op string) bool {
	switch op {
	case "project.open", "project.archive", "project.unarchive", "project.forget", "project.duplicate", "project.delete", "init":
		return false
	}
	return true
}

// runOp runs a core operation off the Update loop and reports it as an
// opDoneMsg carrying its command line (internal/cliform).
func runOp[In, Out any](m *Model, op core.Op[In, Out], in In, spec opSpec[Out]) tea.Cmd {
	line := m.cliLine(op.Name, in)
	d := m.o.Deps
	if spec.at != nil {
		d, spec.noUndo = spec.at.Deps, true
		line = cliLineAt(op.Name, in, spec.at.Dir)
	}
	if spec.line != "" {
		line = spec.line
	}
	formID := 0
	if m.form != nil {
		formID = m.form.id
	}
	epoch := m.epoch
	if spec.at == nil && !op.ReadOnly && m.readOnly() && writesProject(op.Name) {
		// The one gate for archived projects: every key, the palette, undo
		// and the mouse reach writes through here.
		m.busy++
		return func() tea.Msg {
			return opDoneMsg{epoch: epoch, formID: formID, op: op.Name, line: line, failed: true, fail: spec.fail, problems: []contract.Problem{{
				Code: codeReadOnly, Severity: contract.SeverityError, Message: readOnlyMsg,
			}}}
		}
	}
	said := m.cancelProjectReads() // a write never waits behind a suggestion or a check
	ctx, ex := m.ctx, m.exec
	m.busy++
	run := func() tea.Msg {
		var res core.Result[Out]
		var err error
		var stamp string
		elsewhere := spec.at != nil
		ex.do(func() {
			res, err = safeRun(ctx, d, op, in)
			if !elsewhere { // another project's stamp is no baseline for this one
				stamp, _ = fingerprint(d)
			}
		})
		msg := opDoneMsg{epoch: epoch, formID: formID, op: op.Name, line: line, problems: res.Problems, stamp: stamp, fail: spec.fail,
			quiet: spec.quiet, noReload: spec.noReload}
		if err != nil {
			msg.failed, msg.problems = true, contract.ProblemsOf(err)
			if len(msg.problems) == 0 {
				msg.problems = []contract.Problem{{Code: "internal", Severity: contract.SeverityError, Message: err.Error()}}
			}
			return msg
		}
		out := res.Data
		if e, ok := any(out).(core.EditOut); ok {
			msg.totals = &e.Totals
			if !e.DryRun && !spec.noUndo && !spec.quiet {
				msg.undo = undoOf(line, e.Files)
			}
		}
		if spec.then != nil {
			msg.then = func(m *Model) tea.Cmd { return spec.then(m, out) }
		}
		return msg
	}
	if said != nil {
		return tea.Batch(said, run)
	}
	return run
}

// readMsg is the outcome of a read: apply runs on the Update loop and
// decides, by the generation it captured, whether the result still counts.
type readMsg struct {
	epoch int
	apply func(m *Model) tea.Cmd
}

// readOp runs a read-only core operation off the Update loop, outside the
// busy rule (sharing the executor only when it loads the project): a read never
// holds input, never reloads the snapshot, and is not logged unless done
// logs it (line is its command line). A read whose ctx was cancelled before
// its turn (a superseded search) does not run; done still gets the error.
func readOp[In, Out any](m *Model, ctx context.Context, op core.Op[In, Out], in In,
	done func(m *Model, res core.Result[Out], err error, line string) tea.Cmd) tea.Cmd {
	line := m.cliLine(op.Name, in)
	d, ex := m.o.Deps, m.exec
	lane := func(f func()) { f() }
	if readsProject(op.Name, in) {
		lane = ex.read
	}
	// Quitting cancels every read at once (cancelReads): only writes are
	// waited for.
	ctx, stop := context.WithCancel(ctx)
	unhook := context.AfterFunc(m.rctx, stop)
	m.reading++
	epoch := m.epoch
	return tea.Batch(func() tea.Msg {
		defer stop()
		defer unhook()
		var res core.Result[Out]
		var err error
		lane(func() {
			if err = ctx.Err(); err == nil {
				res, err = safeRun(ctx, d, op, in)
			}
		})
		return readMsg{epoch: epoch, apply: func(m *Model) tea.Cmd { return done(m, res, err, line) }}
	}, m.spin())
}

// cliLineAt is an operation's command line run on the project in dir.
func cliLineAt(op string, in any, dir string) string {
	args, err := cliform.Args(op, in)
	if err != nil {
		return op
	}
	if dir != "" {
		args = append(args, "--project", dir)
	}
	return cliform.Line(args)
}

// cliLine is an operation's command line, for the log.
func (m *Model) cliLine(op string, in any) string {
	args, err := cliform.Args(op, in)
	if err != nil {
		return op
	}
	if m.o.ProjectFlag != "" && !namesItsDir(op, in) {
		args = append(args, "--project", m.o.ProjectFlag)
	}
	return cliform.Line(args)
}

// namesItsDir reports whether an operation's input names the directory
// it acts on, so --project would add nothing: the list of projects' own
// commands, and project show, duplicate and delete of a directory.
func namesItsDir(op string, in any) bool {
	if op == "project.list" {
		return true // the list is the user's, not a project's
	}
	switch in := in.(type) {
	case core.ProjectRegIn:
		return in.Dir != ""
	case core.ProjectShowIn:
		return in.Dir != ""
	case core.ProjectDeleteIn:
		return in.Dir != ""
	case core.ProjectDuplicateIn:
		return true
	}
	return false
}

// logLine appends a command to the log; with coalesce, it replaces the
// last entry when that is the same command (a search refined as you type).
func (m *Model) logLine(line string, failed bool, coalesce string) {
	if n := len(m.log); n > 0 && coalesce != "" && sameCommand(m.log[n-1].line, coalesce) {
		m.log[n-1] = logEntry{line: line, failed: failed}
		return
	}
	m.log = append(m.log, logEntry{line: line, failed: failed})
	if len(m.log) > 50 {
		m.log = m.log[len(m.log)-50:]
	}
}

// sameCommand reports whether line runs the command key names: key whole,
// or key then a space and more. A key ends on a word: domainforge flow
// simulate Sales.Order is not a prefix of a Sales.OrderLine run.
func sameCommand(line, key string) bool {
	key = strings.TrimRight(key, " ")
	return line == key || strings.HasPrefix(line, key+" ")
}

// safeRun runs op, turning a panic into an error: the TUI never crashes on
// a bug in an operation.
func safeRun[In, Out any](ctx context.Context, d core.Deps, op core.Op[In, Out], in In) (res core.Result[Out], err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("operation %s panicked: %v", op.Name, r)
		}
	}()
	return op.Run(ctx, d, in)
}

// fingerprint hashes the project files' names, sizes and modification
// times, through the same Files seam core reads: domainforge.yaml, the
// glossary, the requirements and contexts/ (never the rest of the
// directory, which may be a whole repository). It changes when anything
// edits the project, which is how the TUI notices changes made on disk;
// the per-file stamps tell whether the file an edit form edits changed.
func fingerprint(d core.Deps) (string, map[string]string) {
	each := map[string]string{}
	if d.Files == nil {
		return "", each
	}
	files, err := d.Files()
	if err != nil {
		return "", each
	}
	h := fnv.New64a()
	stat := func(p string) {
		if info, err := fs.Stat(files, p); err == nil && !info.IsDir() {
			one := fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
			each[p] = one
			_, _ = fmt.Fprintf(h, "%s %s\n", p, one)
		}
	}
	stat(model.ProjectFile)
	if _, err := fs.Stat(files, model.ProjectFile); err != nil {
		return fmt.Sprintf("%016x", h.Sum64()), each // not a project: only its file matters
	}
	stat(model.GlossaryFile)
	stat(model.RequirementsFile)
	// The shard directories (a dir layout): their files directly, never
	// through a link, and at most a cap of entries (the load refuses more
	// than model.MaxShards anyway).
	for _, dir := range []string{model.GlossaryDir, model.RequirementsDir} {
		shardStamps(files, dir, h, each)
	}
	_ = fs.WalkDir(files, "contexts", func(p string, e fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil //nolint:nilerr // a vanished entry is a change the next poll sees
		case e.IsDir():
			if p != "contexts" && strings.HasPrefix(e.Name(), ".") {
				return fs.SkipDir
			}
		case strings.HasSuffix(p, ".yaml") || strings.HasSuffix(p, ".yml"):
			stat(p)
		}
		return nil
	})
	return fmt.Sprintf("%016x", h.Sum64()), each
}

// maxShardEntries caps the YAML files fingerprint stamps in one shard
// directory (past model.MaxShards the project does not load), and
// maxShardScan the entries it looks at to find them: a directory cluttered
// with other files still has every shard stamped, and a bomb costs a
// bounded listing.
const (
	maxShardEntries = model.MaxShards + 64
	maxShardScan    = 1 << 16
)

// shardStamps adds the shard directory dir's YAML files to the
// fingerprint: each file's size and time as the listing has them (a link
// is recorded as one, never followed), so a hand edit, an added or a
// removed shard is a change on disk like any model file's. A shard
// directory that is itself a link is recorded as one and never listed, as
// the loader refuses it.
func shardStamps(files fs.FS, dir string, h io.Writer, each map[string]string) {
	info, err := model.Lstat(files, dir)
	switch {
	case err != nil:
		return
	case info.Mode()&fs.ModeSymlink != 0:
		_, _ = fmt.Fprintf(h, "%s link\n", dir)
		return
	case !info.IsDir():
		return
	}
	es, over := yamlEntries(files, dir)
	if over {
		_, _ = fmt.Fprintf(h, "%s/… over\n", dir)
	}
	for _, e := range es {
		p := dir + "/" + e.Name()
		one := "link"
		if e.Type()&fs.ModeSymlink == 0 {
			fi, err := e.Info()
			if err != nil {
				continue
			}
			one = fmt.Sprintf("%d %d", fi.Size(), fi.ModTime().UnixNano())
		}
		each[p] = one
		_, _ = fmt.Fprintf(h, "%s %s\n", p, one)
	}
}

// yamlEntries lists dir's .yaml and .yml entries (any case, not
// directories), by name, reading the listing in batches: at most
// maxShardEntries of them, from at most maxShardScan entries; over
// reports that either cap was reached.
func yamlEntries(files fs.FS, dir string) ([]fs.DirEntry, bool) {
	f, err := files.Open(dir)
	if err != nil {
		return nil, false
	}
	defer func() { _ = f.Close() }()
	rd, ok := f.(fs.ReadDirFile)
	if !ok {
		return nil, false
	}
	var out []fs.DirEntry
	over := false
	for scanned := 0; ; {
		batch, err := rd.ReadDir(512)
		for _, e := range batch {
			low := strings.ToLower(e.Name())
			if !e.IsDir() && (strings.HasSuffix(low, ".yaml") || strings.HasSuffix(low, ".yml")) {
				out = append(out, e)
			}
		}
		scanned += len(batch)
		if len(out) > maxShardEntries || scanned >= maxShardScan {
			over = true
			break
		}
		if err != nil || len(batch) == 0 {
			break // io.EOF is the end; after another error what was read stands
		}
	}
	slices.SortFunc(out, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	if len(out) > maxShardEntries {
		out = out[:maxShardEntries]
	}
	return out, over
}

type stampMsg struct {
	epoch int
	stamp string
	files map[string]string
	gen   string // the generated files' stamp (genStamp)
}

// genStamp fingerprints the generated files (sizes and modification
// times), so a hand edit of one makes the dry run stale, as a model edit
// does. Missing files count too.
func genStamp(d core.Deps, paths []string) string {
	if d.Files == nil {
		return ""
	}
	files, err := d.Files()
	if err != nil {
		return ""
	}
	h := fnv.New64a()
	for _, p := range paths {
		if info, err := fs.Stat(files, p); err == nil {
			_, _ = fmt.Fprintf(h, "%s %d %d\n", p, info.Size(), info.ModTime().UnixNano())
		} else {
			_, _ = fmt.Fprintf(h, "%s -\n", p)
		}
	}
	return fmt.Sprintf("%016x", h.Sum64())
}

// pollCmd fingerprints the project off the Update loop.
func (m *Model) pollCmd() tea.Cmd {
	d, ex, paths, epoch := m.o.Deps, m.exec, m.gw.runPaths, m.epoch
	return func() tea.Msg {
		msg := stampMsg{epoch: epoch}
		ex.read(func() {
			msg.stamp, msg.files = fingerprint(d)
			msg.gen = genStamp(d, paths)
		})
		return msg
	}
}

// loadCmd reloads the snapshot.
func (m *Model) loadCmd() tea.Cmd {
	m.gen++
	m.loading = true
	ctx, d, ex, gen, epoch := m.ctx, m.o.Deps, m.exec, m.gen, m.epoch
	return tea.Batch(func() tea.Msg {
		var s snapshot
		ex.read(func() { s = loadSnapshot(ctx, d, gen) })
		return snapshotMsg{epoch: epoch, snap: s}
	}, m.spin())
}

// detailCmd loads the detail for key unless it is cached for this
// snapshot.
func (m *Model) detailCmd(key string) tea.Cmd {
	if key == "" || m.snap.state != stateReady {
		return nil
	}
	if _, ok := m.details[key]; ok {
		return nil
	}
	if m.pending[key] {
		return nil
	}
	m.pending[key] = true
	ctx, d, ex, gen, epoch := m.ctx, m.o.Deps, m.exec, m.snap.gen, m.epoch
	return tea.Batch(func() tea.Msg {
		var out detail
		ex.read(func() { out = loadDetail(ctx, d, key) })
		return detailMsg{epoch: epoch, gen: gen, key: key, d: out}
	}, m.spin())
}

type gitMsg struct {
	epoch int
	info  GitInfo
	ok    bool
}

// gitCmd asks the git seam for the branch and dirty state.
func (m *Model) gitCmd() tea.Cmd {
	if m.o.Git == nil {
		return nil
	}
	ctx, git, epoch := m.ctx, m.o.Git, m.epoch
	return func() tea.Msg {
		info, ok := git(ctx)
		return gitMsg{epoch: epoch, info: info, ok: ok}
	}
}

// schemaMsg handles a read's result and the search debounce's tick.
func (m *Model) schemaMsg(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case readMsg:
		// Every read's result replays the input that waited for it (the
		// callbacks never do): a form the result opened gets its id first,
		// so a held enter submits a form its result can close.
		m.reading = max(m.reading-1, 0)
		cmd := msg.apply(m)
		m.adopt()
		return tea.Batch(cmd, m.replay())
	case searchTickMsg:
		if msg.seq == m.sch.seq {
			return tea.Batch(m.startSearch(), m.replay())
		}
	}
	return nil
}

// wants starts the reads the workspace on screen needs and does not have:
// Generate's targets, dry run, history and traces, Domain's Trace tab. It
// runs after every message, so each read has a busy flag.
func (m *Model) wants() tea.Cmd {
	if m.ws == wsProjects {
		return m.pjWants() // with or without a project open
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
	case wsSchema:
		return m.batchWants()
	case wsDomain:
		// A jump (trace, Lint, the palette) selects without loading the
		// detail; detailCmd is a no-op when it is loaded or on its way.
		return tea.Batch(m.detailCmd(m.selKey()), m.traceWants(), m.domImpWants())
	}
	return nil
}
