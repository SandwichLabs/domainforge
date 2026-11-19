//go:build !js

package tui

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// Workspaces, in tab order.
const (
	wsProjects = iota
	wsDomain
	wsSchema
	wsFlows
	wsRules
	wsGenerate
)

var workspaceNames = []string{"Projects", "Domain", "Schema", "Flows", "Rules", "Generate"}

// workspaceIndex maps --workspace to a tab; unknown names are Domain.
func workspaceIndex(name string) int {
	for i, n := range workspaceNames {
		if strings.EqualFold(n, name) {
			return i
		}
	}
	return wsDomain
}

// Modes, shown first in the footer.
const (
	modeNormal  = "NORMAL"
	modeInsert  = "INSERT"
	modeFilter  = "FILTER"
	modeConfirm = "CONFIRM"
	modePalette = "PALETTE"
)

var modes = []string{modeNormal, modeInsert, modeFilter, modeConfirm, modePalette}

// Overlays.
const (
	overlayNone = iota
	overlayHelp
	overlayProblems
)

// Screen modes (+).
const (
	screenNormal = iota
	screenHalf
	screenFull
)

// Options are what a front end gives the TUI: the same core.Deps the CLI
// builds, preferences, and the seams that touch the terminal's world.
type Options struct {
	// Deps are the core seams. Deps.Log must not write to the terminal the
	// TUI draws on.
	Deps core.Deps
	// Theme, Glyphs and Mouse are the tui.* settings.
	Theme, Glyphs string
	Mouse         bool
	// Workspace is the tab to open (--workspace); empty is Domain, or
	// Projects outside a project.
	Workspace string
	// Dir is the project directory, for $EDITOR paths.
	Dir string
	// Git reports the branch and dirty state; nil when not wanted.
	Git func(context.Context) (GitInfo, bool)
	// GitRun runs git with args in the project directory and returns its
	// standard output (Generate's history and commit; GitRunner natively).
	// nil: no git, so no history and no commit.
	GitRun func(ctx context.Context, args ...string) (string, error)
	// GitCmd builds the git command Generate's commit runs with the
	// terminal handed over (through Exec), so hooks and a signing pinentry
	// can ask; GitExec natively. nil: no commit.
	GitCmd func(args ...string) *exec.Cmd
	// EditFile builds the command that opens a file (at a line, if > 0) in
	// the user's editor; nil is $VISUAL, else $EDITOR, else vi.
	EditFile func(path string, line int) *exec.Cmd
	// EditText builds the command that edits text in the user's editor and
	// a function that reads the result back afterwards.
	EditText func(text string) (*exec.Cmd, func() (string, error), error)
	// Exec runs an editor command with the terminal handed over; nil is
	// tea.ExecProcess. Tests replace it.
	Exec func(c *exec.Cmd, done func(error) tea.Msg) tea.Cmd
	// Tick schedules msg after d; nil is tea.Tick. Tests return nil, and
	// send timer messages themselves.
	Tick func(d time.Duration, msg tea.Msg) tea.Cmd
	// Getenv reads the environment (NO_COLOR, TERM, LANG, EDITOR); nil is
	// os.Getenv.
	Getenv func(string) string
	// Context bounds every operation; nil is context.Background.
	Context context.Context
	// CanSuspend reports whether ctrl+z can stop the process (a job-control
	// shell started it); nil checks the process (canSuspend).
	CanSuspend func() bool
	// ProjectFlag, when set, is appended to every logged command as
	// --project: the TUI was opened on a directory other than the current
	// one.
	ProjectFlag string
	// Open opens a URL in the user's browser (o on a schema.org term); nil
	// is xdg-open, or open on macOS. Tests replace it.
	Open func(url string) error
	// Now is the clock for the search timings; nil is time.Now.
	Now func() time.Time
	// Cwd is the directory relative paths typed in Projects resolve
	// against (where DomainForge was started); empty is the process's.
	Cwd string
	// Session opens the project in another directory (made first when
	// create is set) for the Projects workspace: the Deps, directory and
	// git seams of a session on it. nil: projects cannot be switched.
	Session func(dir string, create bool) (Session, error)
	// GitIn runs git in another directory (a listed project's Activity and
	// git status); nil: no git for other projects.
	GitIn func(dir string) func(ctx context.Context, args ...string) (string, error)
}

// Session is what the TUI needs of one project directory: the seams in
// Options bound to it. Opening a project rebuilds the model on it.
type Session struct {
	Deps        core.Deps
	Dir         string
	Git         func(context.Context) (GitInfo, bool)
	GitRun      func(ctx context.Context, args ...string) (string, error)
	GitCmd      func(args ...string) *exec.Cmd
	ProjectFlag string
	// Close releases the session's files; nil: nothing to release.
	Close func()
	// Discard removes the directories the factory made for it (create),
	// deepest first and only while empty: for a new project whose init
	// failed. Nil: none were made.
	Discard func()
}

// readOnlyMsg explains an edit refused in an archived project.
const readOnlyMsg = "This project is archived, so it opens read-only: unarchive it in Projects (g p, then a) to change it"

// GitInfo is the header's git state.
type GitInfo struct {
	Branch string
	Dirty  bool
}

// listState is one list panel's cursor, scroll and filter.
type listState struct {
	cursor, offset int
	filter         string
	sel            selection // the selected item, kept across reloads
}

// selection names a selected element by identity (its URI fragment) and
// by name, so it survives reloads, renames and other elements appearing.
type selection struct{ id, name string }

// Model is the TUI's state. It is a tea.Model.
type Model struct {
	o    Options
	ctx  context.Context
	exec *executor
	keys keymap
	// rctx bounds every read; quitting cancels it (cancelReads), so a slow
	// read never delays the exit. Writes run on ctx and are waited for.
	rctx        context.Context
	cancelReads context.CancelFunc

	themeName string
	dark      bool
	st        styles
	g         glyphs

	w, h int
	ws   int

	focus    int // a list panel (0-3) or focusMain
	lastList int // the list the main pane describes
	lists    [4]listState
	tabs     map[string]int
	scroll   int // the main pane's scroll, for text tabs
	fieldRow int
	fieldCol int
	fieldSel selection // the field under the cursor, kept across reloads
	// The Lifecycle and Rules tabs' cursors, and the rows they are on by
	// identity (lcRow.key, ruleKey), kept across reloads.
	lcRow, ruleRow int
	lcSel, ruleSel string
	ruleRuns       map[string]ruleRun // the last test run of each rule
	// rwIdx indexes the snapshot for Rules (and elemProblems): built once
	// per snapshot. probScans counts the problems its builds looked at,
	// so tests can bound the work per frame.
	rwIdx     *rulesIndex
	probScans int
	// recentEvents are the events transitions were added with this
	// session, latest first: the event picker lists them first.
	recentEvents []string

	screen  int
	logPref int // 0 by size, 1 shown, 2 hidden
	log     []logEntry

	snap    snapshot
	loading bool
	gen     int
	details map[string]detail
	pending map[string]bool

	git   GitInfo
	gitOK bool

	form      *form
	confirm   *confirmBox
	overlay   int
	ovScroll  int
	ovCursor  int // the problems overlay's selected problem
	filtering bool

	pendingG  bool
	gSeq      int
	showWhich bool

	toast    string
	toastSeq int

	busy      int       // writes and dry runs in flight
	reloadW   bool      // the reload after a write is still on its way
	keybuf    []tea.Msg // input held while busy, replayed in order after
	quitting  bool      // q was pressed while busy: quit when they finish
	nextID    int       // ids for forms and dialogs
	owned     bool      // while a result's callbacks run: the form is the one it was for
	disk      map[string]string
	diskStamp string
	banner    bool
	opProbs   []contract.Problem // the last write's problems
	opFailed  bool

	spinning  bool
	spinFrame int

	reading int      // reads in flight (searches, shows, suggestions): never gated
	sch     schemaWS // the Schema workspace
	gw      genWS    // the Generate workspace
	fw      flowWS   // the Flows workspace
	rw      rulesWS  // the Rules workspace
	genDisk string   // the generated files' stamp at the last poll
	pal     *palette // the command palette, while open
	recent  []string // the palette's recent picks, newest first
	probF   int      // the problems panel's severity filter
	trace   domainTrace

	undo, redo []undoEntry // the session's undo stack and what undo undid
	// backWS is the workspace a jump came from (trace, palette): esc in
	// Domain goes back to it. -1: none.
	backWS  int
	jumping bool
	started bool
	rects   [5]rect
	// The clickable boxes of the frame (mouse.go), recorded as it is laid
	// out: hits, the main pane's tab spans, the workspace tabs' spans and
	// where the header's counts start.
	hits     []hit
	tabSpans [][2]int
	wsSpans  [][2]int
	countsX  int

	// epoch counts the sessions (projects opened); every asynchronous
	// result carries the epoch it started in, and one from an earlier
	// session is dropped (openSession).
	epoch   int
	pj      projWS                               // the Projects workspace
	close   func()                               // releases this session's files (Session.Close)
	tickRaw func(time.Duration, tea.Msg) tea.Cmd // Options.Tick as given (wrapTick wraps it)
}

type rect struct{ x, y, w, h int }

func (r rect) has(x, y int) bool { return x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h }

type logEntry struct {
	line   string
	failed bool
}

const focusMain = 4

// List panels.
const (
	pContexts = iota
	pObjects
	pTerms
	pReqs
)

// New builds the TUI model.
func New(o Options) *Model {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.CanSuspend == nil {
		o.CanSuspend = canSuspend
	}
	if o.Tick == nil {
		o.Tick = func(d time.Duration, msg tea.Msg) tea.Cmd {
			return tea.Tick(d, func(time.Time) tea.Msg { return msg })
		}
	}
	if o.Exec == nil {
		o.Exec = func(c *exec.Cmd, done func(error) tea.Msg) tea.Cmd { return tea.ExecProcess(c, done) }
	}
	if o.EditFile == nil {
		o.EditFile = func(path string, line int) *exec.Cmd { return editorCmd(o.Getenv, path, line) }
	}
	if o.Open == nil {
		o.Open = openURL
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Cwd == "" {
		o.Cwd, _ = os.Getwd()
	}
	if o.EditText == nil {
		o.EditText = func(text string) (*exec.Cmd, func() (string, error), error) { return editTextCmd(o.Getenv, text) }
	}
	ctx := o.Context
	if ctx == nil {
		ctx = context.Background()
	}
	m := &Model{
		o: o, ctx: ctx, exec: &executor{}, disk: map[string]string{},
		themeName: o.Theme, dark: true,
		tabs: map[string]int{kindObject: 1}, details: map[string]detail{}, pending: map[string]bool{},
		ws: wsDomain, lastList: pContexts, sch: newSchemaWS(), gw: newGenWS(), fw: newFlowWS(), backWS: -1,
	}
	m.rctx, m.cancelReads = context.WithCancel(ctx)
	// Timers carry the session they were set in: a search debounce or an
	// expression check set before a project was opened is dropped after.
	m.tickRaw = o.Tick
	m.wrapTick()
	m.pj = newProjWS()
	m.pj.here = m.absDir(o.Dir)
	if o.Workspace != "" {
		m.ws = workspaceIndex(o.Workspace)
	}
	if o.Getenv("NO_COLOR") != "" {
		m.themeName = ThemeMono
	}
	m.g = unicodeGlyphs
	if UseASCII(o.Glyphs, o.Getenv) {
		m.g = asciiGlyphs
	}
	m.applyTheme()
	m.keys = newKeymap(m.g)
	return m
}

// applyTheme rebuilds the styles from the theme name and background.
func (m *Model) applyTheme() {
	r := themeRoles(m.themeName, m.dark)
	m.st = newStyles(r)
	g := unicodeGlyphs
	if m.g.ascii {
		g = asciiGlyphs
	}
	if r.mono {
		g = g.monoFocus()
	}
	m.g = g
}

// Init loads the project and starts the timers.
func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.loadCmd(), m.gitCmd(), m.o.Tick(pollEvery, pollTickMsg{})}
	if m.themeName == ThemeAuto || m.themeName == "" {
		// Dark until the terminal answers; never wait for it.
		cmds = append(cmds, tea.RequestBackgroundColor)
	}
	return tea.Batch(cmds...)
}

const (
	pollEvery  = time.Second
	toastFor   = 3 * time.Second
	whichAfter = 300 * time.Millisecond
	spinEvery  = 100 * time.Millisecond
)

type (
	pollTickMsg struct{}
	spinMsg     struct{}
	toastMsg    struct{ seq int }
	whichMsg    struct{ seq int }
	editorMsg   struct {
		err     error
		then    func(m *Model) tea.Cmd
		cleanup func()
	}
	// quitMsg asks to quit (a signal): like q, it waits for writes.
	quitMsg struct{}
	// epochMsg is a timer's message with the session it was set in.
	epochMsg struct {
		epoch int
		msg   tea.Msg
	}
)

// stale reports whether msg comes from an earlier session (a project
// since closed: openProject): its timers and the results of its reads,
// loads and git calls. A session never closes with a write in flight, so
// an opDoneMsg of another is never acted on either.
func (m *Model) stale(msg tea.Msg) bool {
	epoch := m.epoch
	switch msg := msg.(type) {
	case epochMsg:
		if sessionTimer(msg.msg) {
			return false
		}
		epoch = msg.epoch
	case snapshotMsg:
		epoch = msg.epoch
	case detailMsg:
		epoch = msg.epoch
	case opDoneMsg:
		epoch = msg.epoch
	case gitMsg:
		epoch = msg.epoch
	case stampMsg:
		epoch = msg.epoch
	case readMsg:
		epoch = msg.epoch
	}
	return epoch != m.epoch
}

// sessionTimer reports whether a timer belongs to the whole TUI rather
// than one project: the file poll, the spinner, toasts and the which-key
// popup keep running across a switch (each is one chain).
func sessionTimer(msg tea.Msg) bool {
	switch msg.(type) {
	case pollTickMsg, spinMsg, toastMsg, whichMsg:
		return true
	}
	return false
}

// spin starts the spinner if it is not running.
func (m *Model) spin() tea.Cmd {
	if m.spinning {
		return nil
	}
	m.spinning = true
	return m.o.Tick(spinEvery, spinMsg{})
}

func (m *Model) working() bool {
	return m.loading || m.busy > 0 || len(m.pending) > 0 || m.reading > 0
}

// Update handles one message, then lays the frame out (panel rectangles,
// scroll offsets), so View only draws.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	prev := m.ws
	m.jumping = false
	_, cmd := m.update(msg)
	switch {
	case m.ws == wsSchema && !m.sch.entered:
		cmd = tea.Batch(cmd, m.enterSchema())
	case prev == wsSchema && m.ws != wsSchema:
		m.leftSchema()
	case prev != wsSchema && m.ws == wsSchema && m.sch.resume:
		cmd = tea.Batch(cmd, m.startSearch())
	}
	if m.ws != prev && !m.jumping {
		m.backWS = -1 // only a jump can be gone back from
	}
	if prev == wsProjects && m.ws != wsProjects {
		m.cancelProjShows() // badges load only while shown; they share the lane with writes
	}
	if !m.quitting {
		cmd = tea.Batch(cmd, m.wants())
	}
	m.adopt()
	if m.w > 0 && m.h > 0 {
		m.frame()
	}
	return m, cmd
}

// adopt gives a newly opened form or dialog its id (the results of the
// operation it starts close or annotate that one only) and, for an edit,
// the stamp of the file it edits, to notice it changing on disk.
func (m *Model) adopt() {
	if f := m.form; f != nil && f.id == 0 {
		m.nextID++
		f.id = m.nextID
		if !f.create && f.anyChange {
			// Not Domain's selection: the whole project's stamp is the
			// baseline (guardOverwrite with no file).
			f.projectStamp = m.snap.stamp
		} else if !f.create {
			// The form's values come from the snapshot, so the baseline is
			// the snapshot's stamp of that file. Without the detail yet the
			// file is filled in when it arrives (detailMsg). A form that
			// names its file (Generate's Settings: domainforge.yaml) keeps
			// it.
			if f.watch == "" {
				f.key = m.selKey()
				f.watch = m.selFile()
			}
			f.watchStamp = m.snap.files[f.watch]
			f.projectStamp = m.snap.stamp
		}
	}
	if c := m.confirm; c != nil && c.id == 0 {
		m.nextID++
		c.id = m.nextID
	}
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if m.stale(msg) {
		return m, nil // a result of a project since closed
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case tea.BackgroundColorMsg:
		if m.themeName == ThemeAuto || m.themeName == "" {
			m.dark = msg.IsDark()
			m.applyTheme()
		}
		return m, nil
	case tea.ColorProfileMsg:
		if msg.Profile == colorprofile.Ascii || msg.Profile == colorprofile.NoTTY {
			m.themeName = ThemeMono
			m.applyTheme()
		}
		return m, nil
	case epochMsg:
		return m.update(msg.msg)
	case snapshotMsg:
		return m, m.onSnapshot(msg.snap)
	case detailMsg:
		delete(m.pending, msg.key)
		if msg.gen == m.snap.gen {
			m.details[msg.key] = msg.d
			if f := m.form; f != nil && !f.create && f.watch == "" && f.key == msg.key {
				f.watch = m.selFile()
				f.watchStamp = m.snap.files[f.watch]
			}
		}
		return m, nil
	case opDoneMsg:
		return m, m.onOpDone(msg)
	case commitStagedMsg, commitDoneMsg:
		return m, m.commitMsg(msg)
	case readMsg, searchTickMsg:
		return m, m.schemaMsg(msg)
	case exprTickMsg:
		return m, m.onExprTick(msg)
	case gitMsg:
		m.git, m.gitOK = msg.info, msg.ok
		return m, nil
	case pollTickMsg:
		return m, tea.Batch(m.pollCmd(), m.o.Tick(pollEvery, pollTickMsg{}))
	case stampMsg:
		m.disk, m.diskStamp, m.genDisk = msg.files, msg.stamp, msg.gen
		return m, m.onStamp(msg.stamp)
	case quitMsg:
		return m, m.quit()
	case spinMsg:
		m.spinFrame++
		if m.working() {
			return m, m.o.Tick(spinEvery, spinMsg{})
		}
		m.spinning = false
		return m, nil
	case toastMsg:
		if msg.seq == m.toastSeq {
			m.toast = ""
		}
		return m, nil
	case whichMsg:
		if m.pendingG && msg.seq == m.gSeq {
			m.showWhich = true
		}
		return m, nil
	case editorMsg:
		if msg.err != nil && msg.cleanup != nil {
			msg.cleanup()
		}
		if msg.err != nil {
			m.fail([]contract.Problem{{Code: "editor.failed", Severity: contract.SeverityError, Message: "the editor failed: " + msg.err.Error()}})
			return m, m.loadCmd()
		}
		if msg.then != nil {
			return m, msg.then(m)
		}
		return m, m.loadCmd()
	case tea.PasteMsg, tea.MouseClickMsg, tea.MouseWheelMsg, tea.KeyPressMsg:
		return m, m.onInput(msg)
	}
	return m, nil
}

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

// onSnapshot installs a fresh read of the project.
func (m *Model) onSnapshot(s snapshot) tea.Cmd {
	if s.gen != m.gen {
		return nil // a newer load is on its way
	}
	m.loading = false
	var toast tea.Cmd
	if !m.reloadW && m.snap.state == stateReady {
		// Not the reload after a write of ours: a file on the undo stack
		// that changed was changed by someone else.
		if path, ok := m.undoTouched(m.snap.files, s.files); ok {
			m.undo, m.redo = nil, nil
			toast = m.say("Undo history cleared: " + oneLine(path) + " changed on disk")
		}
	}
	m.reloadW = false
	m.snap = s
	m.disk, m.diskStamp = s.files, s.stamp
	m.details = map[string]detail{}
	m.pending = map[string]bool{}
	m.banner = false
	var register tea.Cmd
	if !m.started {
		m.started = true
		if s.state == stateNoProject && m.o.Workspace == "" {
			m.ws = wsProjects
		}
		if s.state == stateReady {
			register = m.registerHere()
		}
	}
	m.restoreSelection()
	m.restoreFlows()
	m.restoreRules()
	m.reanchor()
	return tea.Batch(m.detailCmd(m.selKey()), register, m.replay(), toast)
}

// onStamp reloads when the files changed on disk: silently, unless an
// edit is in progress, which a banner then warns about.
func (m *Model) onStamp(stamp string) tea.Cmd {
	if stamp == m.snap.stamp || m.loading || m.busy > 0 {
		return nil
	}
	if m.form != nil || m.confirm != nil {
		m.banner = true
		return nil
	}
	return tea.Batch(m.loadCmd(), m.gitCmd())
}

// onOpDone handles a write's outcome: log it, show its problems, reload.
// Its callbacks may touch the open form only if it is the form the
// operation was started from (m.owned).
func (m *Model) onOpDone(msg opDoneMsg) tea.Cmd {
	m.busy = max(m.busy-1, 0)
	if !msg.quiet {
		m.logLine(msg.line, msg.failed, "")
	}
	if m.quitting && m.busy == 0 {
		m.cancelReads()
		return tea.Quit
	}
	m.owned = msg.formID != 0 && m.form != nil && m.form.id == msg.formID
	defer func() { m.owned = false }()
	reload := !msg.failed && !msg.quiet && !msg.noReload
	if reload && msg.stamp != "" {
		// A reload follows, so the files as written are the baseline.
		m.snap.stamp = msg.stamp
	}
	if msg.failed {
		if msg.fail != nil {
			if handled, cmd := msg.fail(m, msg.problems); handled {
				return tea.Batch(cmd, m.stampCheck(msg.stamp), m.replay())
			}
		}
		if m.owned {
			m.form.busy = false
			m.form.err = msg.problems[0].Message
		}
		m.fail(msg.problems)
		return tea.Batch(m.stampCheck(msg.stamp), m.replay())
	}
	m.opProbs, m.opFailed = msg.problems, false
	if msg.undo != nil {
		m.pushUndo(msg.undo)
	}
	if msg.totals != nil && !msg.quiet {
		m.snap.errors, m.snap.warnings = msg.totals.Errors, msg.totals.Warnings
	}
	var then tea.Cmd
	if msg.then != nil {
		then = msg.then(m)
	}
	if msg.quiet || msg.noReload {
		// A dry run, or a write whose reload is on its way already:
		// nothing to wait for here.
		return tea.Batch(then, m.stampCheck(msg.stamp), m.replay())
	}
	load := m.loadCmd()
	m.reloadW = true
	return tea.Batch(then, load, m.gitCmd())
}

// stampCheck compares the stamp an operation saw with the snapshot's: a
// difference is a change made outside, handled as the poll would.
func (m *Model) stampCheck(stamp string) tea.Cmd {
	if stamp == "" {
		return nil
	}
	return m.onStamp(stamp)
}

// closeForm closes the form a result was for (and only that one).
func (m *Model) closeForm() {
	if m.owned {
		m.form = nil
	}
}

// quit quits now, or once the writes in flight finish.
func (m *Model) quit() tea.Cmd {
	m.cancelReads() // reads never delay quitting; writes do
	if m.busy == 0 || m.quitting {
		return tea.Quit // a second request does not wait
	}
	m.quitting = true
	return nil
}

// fail shows a failed command's problems; they stay until the next
// command, and the problems overlay lists them.
func (m *Model) fail(ps []contract.Problem) {
	m.opProbs, m.opFailed = ps, true
}

// say shows a toast for three seconds: success and info only.
func (m *Model) say(s string) tea.Cmd {
	m.toast = m.g.text(oneLine(s))
	m.toastSeq++
	return m.o.Tick(toastFor, toastMsg{seq: m.toastSeq})
}

// mode is the footer's mode chip.
func (m *Model) mode() string {
	switch {
	case m.confirm != nil:
		return modeConfirm
	case m.pal != nil:
		return modePalette
	case m.form != nil:
		return modeInsert
	case m.filtering, m.sch.editingInput(m.ws) != nil:
		return modeFilter
	}
	return modeNormal
}

// onKey dispatches a key: the confirm dialog, overlays, the inline form
// and the filter come first, so typing never fires a global key.
func (m *Model) onKey(k tea.KeyPressMsg) tea.Cmd {
	s := k.String()
	switch s {
	case "ctrl+c":
		return m.quit()
	case "ctrl+z":
		if m.o.CanSuspend() {
			return tea.Suspend
		}
		return m.say("Suspend isn't available here: no job-control shell started DomainForge")
	}
	if m.quitting {
		return nil // only another ctrl+c or q
	}
	if m.banner && m.form != nil && s == "ctrl+l" {
		m.form = nil // the user chose the disk's version over the form
		return tea.Batch(m.loadCmd(), m.gitCmd())
	}
	switch {
	case m.confirm != nil:
		return m.confirmKey(k)
	case m.pal != nil:
		return m.paletteKey(k)
	case m.overlay != overlayNone:
		return m.overlayKey(k)
	case m.form != nil:
		if cmd, ok := m.guardOverwrite(k); ok {
			return cmd
		}
		cmd, done := m.form.handle(m, k)
		if done {
			m.form = nil
		}
		return cmd
	case m.filtering:
		return m.filterKey(k)
	case m.sch.editingInput(m.ws) != nil:
		return m.queryKey(k)
	case m.pendingG:
		return m.goTo(s)
	}
	km := m.keys
	switch {
	case key.Matches(k, km.Quit):
		return m.quit()
	case key.Matches(k, km.Help):
		m.overlay, m.ovScroll = overlayHelp, 0
		return nil
	case key.Matches(k, km.Problems):
		m.openProblems()
		return nil
	case key.Matches(k, km.Log):
		if m.logShown() {
			m.logPref = 2
		} else {
			m.logPref = 1
		}
		return nil
	case key.Matches(k, km.Screen):
		m.screen = (m.screen + 1) % 3
		return nil
	case key.Matches(k, km.NextWorkspace):
		m.ws = (m.ws + 1) % len(workspaceNames)
		return nil
	case key.Matches(k, km.PrevWorkspace):
		m.ws = (m.ws + len(workspaceNames) - 1) % len(workspaceNames)
		return nil
	case key.Matches(k, km.GoTo):
		m.pendingG, m.showWhich = true, false
		m.gSeq++
		return m.o.Tick(whichAfter, whichMsg{seq: m.gSeq})
	case key.Matches(k, km.Reload):
		m.pjInvalidate(m.pjPaths()...)
		if m.ws == wsSchema && m.sch.status == dbMissing {
			m.sch.entered, m.sch.status = false, dbUnknown // check for the database again
		}
		return tea.Batch(m.loadCmd(), m.gitCmd())
	case key.Matches(k, km.Undo):
		return m.undoRedo(false)
	case key.Matches(k, km.Redo):
		return m.undoRedo(true)
	case key.Matches(k, km.Palette):
		return m.openPalette()
	}
	switch m.ws {
	case wsDomain:
		return m.domainKey(k)
	case wsSchema:
		return m.schemaKey(k)
	case wsGenerate:
		return m.generateKey(k)
	case wsFlows:
		return m.flowsKey(k)
	case wsRules:
		return m.rulesWSKey(k)
	case wsProjects:
		return m.projectsKey(k)
	}
	return nil
}

// goTo resolves the g prefix.
func (m *Model) goTo(s string) tea.Cmd {
	m.pendingG, m.showWhich = false, false
	if i, ok := goToKeys[s]; ok {
		m.ws = i
	}
	return nil
}

var goToKeys = map[string]int{"p": wsProjects, "d": wsDomain, "s": wsSchema, "f": wsFlows, "r": wsRules, "o": wsGenerate}

// goToHelp lists the which-key popup's rows.
var goToHelp = [][2]string{{"p", "Projects"}, {"d", "Domain"}, {"s", "Schema"}, {"f", "Flows"}, {"r", "Rules"}, {"o", "Generate (output)"}}

func (m *Model) confirmKey(k tea.KeyPressMsg) tea.Cmd {
	c := m.confirm
	if len(c.options) > 0 {
		n := len(c.options) + 1
		switch k.String() {
		case "esc":
			m.confirm = nil
		case "tab", "right", "l", "j", "down":
			c.pick = (c.pick + 1) % n
		case "shift+tab", "left", "h", "k", "up":
			c.pick = (c.pick + n - 1) % n
		case "enter":
			m.confirm = nil
			if c.pick > 0 {
				return c.choose(m, c.pick)
			}
		}
		return nil
	}
	switch k.String() {
	case "esc", "n":
		m.confirm = nil
	case "tab", "shift+tab", "left", "right", "h", "l":
		c.yes = !c.yes
	case "enter":
		m.confirm = nil
		if c.yes {
			return c.run(m)
		}
	}
	return nil
}

func (m *Model) overlayKey(k tea.KeyPressMsg) tea.Cmd {
	if m.overlay == overlayProblems {
		if cmd, ok := m.problemsKey(k); ok {
			return cmd
		}
	}
	switch k.String() {
	case "esc", "q", "?", "!", "enter":
		m.overlay = overlayNone
	case "j", "down":
		m.ovScroll++
	case "k", "up":
		m.ovScroll = max(m.ovScroll-1, 0)
	case "<", "home":
		m.ovScroll = 0
	}
	return nil
}

func (m *Model) filterKey(k tea.KeyPressMsg) tea.Cmd {
	if m.ws == wsRules {
		return m.rulesFilterKey(k)
	}
	if m.focus == focusMain {
		m.filtering = false
		return nil
	}
	ls := &m.lists[m.focus]
	switch k.String() {
	case "esc":
		ls.filter, m.filtering = "", false
	case "enter":
		m.filtering = false
	case "backspace":
		if r := []rune(ls.filter); len(r) > 0 {
			ls.filter = string(r[:len(r)-1])
		}
	case "up", "down":
		m.filtering = false
		return m.domainKey(k)
	default:
		if k.Text == "" || k.Mod&(tea.ModCtrl|tea.ModAlt) != 0 {
			return nil
		}
		ls.filter += k.Text
	}
	ls.cursor, ls.offset = 0, 0
	return m.selectionChanged()
}

// logShown reports whether the command log is visible: by size unless @
// chose.
func (m *Model) logShown() bool {
	switch m.logPref {
	case 1:
		return true
	case 2:
		return false
	}
	return m.w >= 120 && m.h >= 30
}

// single is single-pane mode: under 80 columns or 24 rows.
func (m *Model) single() bool { return m.w < 80 || m.h < 24 }

// runEditor hands the terminal to the editor, then runs then (or
// reloads); cleanup runs when the editor fails.
func (m *Model) runEditor(c *exec.Cmd, then func(m *Model) tea.Cmd, cleanup func()) tea.Cmd {
	if m.readOnly() {
		if cleanup != nil {
			cleanup()
		}
		return m.say(readOnlyMsg)
	}
	return m.o.Exec(c, func(err error) tea.Msg { return editorMsg{err: err, then: then, cleanup: cleanup} })
}
