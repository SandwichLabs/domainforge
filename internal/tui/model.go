//go:build !js

package tui

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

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
)

var modes = []string{modeNormal, modeInsert, modeFilter, modeConfirm}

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
	// ProjectFlag, when set, is appended to every logged command as
	// --project: the TUI was opened on a directory other than the current
	// one.
	ProjectFlag string
}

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

	busy     int  // writes and dry runs in flight
	quitting bool // q was pressed while busy: quit when they finish
	nextID   int  // ids for forms and dialogs
	owned    bool // while a result's callbacks run: the form is the one it was for
	disk     map[string]string
	banner   bool
	opProbs  []contract.Problem // the last write's problems
	opFailed bool

	spinning  bool
	spinFrame int

	schemaFor string
	started   bool
	rects     [5]rect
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
		ws: wsDomain, lastList: pContexts,
	}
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
)

// spin starts the spinner if it is not running.
func (m *Model) spin() tea.Cmd {
	if m.spinning {
		return nil
	}
	m.spinning = true
	return m.o.Tick(spinEvery, spinMsg{})
}

func (m *Model) working() bool { return m.loading || m.busy > 0 || len(m.pending) > 0 }

// Update handles one message, then lays the frame out (panel rectangles,
// scroll offsets), so View only draws.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	_, cmd := m.update(msg)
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
		if !f.create {
			f.watch = m.selFile()
			f.watchStamp = m.disk[f.watch]
		}
	}
	if c := m.confirm; c != nil && c.id == 0 {
		m.nextID++
		c.id = m.nextID
	}
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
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
	case snapshotMsg:
		return m, m.onSnapshot(msg.snap)
	case detailMsg:
		delete(m.pending, msg.key)
		if msg.gen == m.snap.gen {
			m.details[msg.key] = msg.d
		}
		return m, nil
	case opDoneMsg:
		return m, m.onOpDone(msg)
	case gitMsg:
		m.git, m.gitOK = msg.info, msg.ok
		return m, nil
	case pollTickMsg:
		return m, tea.Batch(m.pollCmd(), m.o.Tick(pollEvery, pollTickMsg{}))
	case stampMsg:
		m.disk = msg.files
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
	case tea.PasteMsg:
		if m.form != nil {
			m.form.paste(msg.Content)
		} else if m.filtering && m.focus != focusMain {
			ls := &m.lists[m.focus]
			ls.filter += oneLine(msg.Content)
			ls.cursor, ls.offset = 0, 0
			return m, m.selectionChanged()
		}
		return m, nil
	case tea.MouseClickMsg:
		return m, m.onClick(msg.Mouse())
	case tea.MouseWheelMsg:
		return m, m.onWheel(msg.Mouse())
	case tea.KeyPressMsg:
		return m, m.onKey(msg)
	}
	return m, nil
}

// onSnapshot installs a fresh read of the project.
func (m *Model) onSnapshot(s snapshot) tea.Cmd {
	if s.gen != m.gen {
		return nil // a newer load is on its way
	}
	m.loading = false
	m.snap = s
	m.disk = s.files
	m.details = map[string]detail{}
	m.pending = map[string]bool{}
	m.banner = false
	if !m.started {
		m.started = true
		if s.state == stateNoProject && m.o.Workspace == "" {
			m.ws = wsProjects
		}
	}
	m.restoreSelection()
	return m.detailCmd(m.selKey())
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
		m.log = append(m.log, logEntry{line: msg.line, failed: msg.failed})
		if len(m.log) > 50 {
			m.log = m.log[len(m.log)-50:]
		}
	}
	if m.quitting && m.busy == 0 {
		return tea.Quit
	}
	m.owned = msg.formID != 0 && m.form != nil && m.form.id == msg.formID
	defer func() { m.owned = false }()
	reload := !msg.failed && !msg.quiet
	if reload && msg.stamp != "" {
		// A reload follows, so the files as written are the baseline.
		m.snap.stamp = msg.stamp
	}
	if msg.failed {
		if msg.fail != nil {
			if handled, cmd := msg.fail(m, msg.problems); handled {
				return tea.Batch(cmd, m.stampCheck(msg.stamp))
			}
		}
		if m.owned {
			m.form.busy = false
			m.form.err = msg.problems[0].Message
		}
		m.fail(msg.problems)
		return m.stampCheck(msg.stamp)
	}
	m.opProbs, m.opFailed = msg.problems, false
	if msg.totals != nil && !msg.quiet {
		m.snap.errors, m.snap.warnings = msg.totals.Errors, msg.totals.Warnings
	}
	var then tea.Cmd
	if msg.then != nil {
		then = msg.then(m)
	}
	if msg.quiet {
		return tea.Batch(then, m.stampCheck(msg.stamp)) // a dry run: nothing changed
	}
	return tea.Batch(then, m.loadCmd(), m.gitCmd())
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
	if m.busy == 0 || m.quitting {
		return tea.Quit // a second request does not wait
	}
	m.quitting = true
	return nil
}

// mutating reports whether k would start a write or open a form or a
// dialog: while one is in flight such keys wait (busy rule).
func (m *Model) mutating(k tea.KeyPressMsg) bool {
	s := k.String()
	switch {
	case m.confirm != nil:
		return s == "enter"
	case m.form != nil:
		return s == "enter" && (m.form.row || m.form.cur == len(m.form.fields)-1)
	case m.overlay == overlayProblems:
		return s == "."
	case m.overlay != overlayNone || m.filtering || m.pendingG:
		return false
	}
	switch s {
	case "n", "e", "E", "d", "r", "m", "L", ".", "space":
		return true
	case "enter":
		return m.inFields()
	}
	return false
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
	case m.form != nil:
		return modeInsert
	case m.filtering:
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
		return tea.Suspend
	}
	if m.quitting {
		return nil // only another ctrl+c or q
	}
	if m.busy > 0 && m.mutating(k) {
		return m.say("Busy " + m.g.dash + " finishing" + m.g.ellipsis)
	}
	if m.banner && m.form != nil && s == "ctrl+l" {
		m.form = nil // the user chose the disk's version over the form
		return tea.Batch(m.loadCmd(), m.gitCmd())
	}
	switch {
	case m.confirm != nil:
		return m.confirmKey(k)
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
		m.overlay, m.ovScroll, m.ovCursor = overlayProblems, 0, 0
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
		return tea.Batch(m.loadCmd(), m.gitCmd())
	case key.Matches(k, km.Undo), key.Matches(k, km.Redo):
		return m.say("Undo and redo arrive in a later slice; every edit is in git meanwhile")
	case key.Matches(k, km.Palette):
		return m.say("The command palette arrives in a later slice")
	}
	switch m.ws {
	case wsDomain:
		return m.domainKey(k)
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
	return m.o.Exec(c, func(err error) tea.Msg { return editorMsg{err: err, then: then, cleanup: cleanup} })
}

func (m *Model) projectsKey(k tea.KeyPressMsg) tea.Cmd {
	if key.Matches(k, m.keys.New) && m.snap.state == stateNoProject {
		m.form = m.initForm()
	}
	return nil
}
