//go:build !js

package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The Projects workspace (S13): [1] Recent projects (the list of projects
// core keeps, core.Deps.Projects) and [2] Templates; the main pane shows
// the selected project's Overview, Activity and Settings, or what a
// template contains. Everything is read through core operations
// (project list, project show) and git through the GitIn seam; every
// change is a core write (init, project edit|archive|unarchive|forget|
// duplicate|delete), logged like any other.
//
// Opening a project switches the whole session to it (openProject): the
// model is rebuilt on the Session the Options.Session factory returns, so
// nothing of the previous project survives by accident (undo, selections,
// caches, searches); a new epoch makes every result still on its way from
// the previous one drop.

// Projects' panels and main-pane tabs.
const (
	pjRecent = iota
	pjTemplates
	numProjPanels
)

const (
	pjOverview = iota
	pjActivity
	pjSettings
)

var (
	projPanelTitles = []string{"Recent projects", "Templates"}
	projTabs        = []string{"Overview", "Activity", "Settings"}
)

// projWS is the Projects workspace's state. It survives opening another
// project (the list is the user's, not the project's).
type projWS struct {
	focus, last int
	cur         [numProjPanels]int
	sel         string // the Recent row's path: the selection, by identity
	tab         int

	list      []core.ProjectInfo
	canon     map[string]string  // each listed path's canonical name, when the list loaded (a project moved and linked back)
	listProbs []contract.Problem // the list's warning (projects.unreadable) or failure
	listDone  bool               // the list is current
	listBusy  bool

	// One read at a time for the rows' badges and the selected project's
	// git state, cached by path.
	shows    map[string]projShow
	showBusy string
	// showStop cancels the badge read in flight (a write, or leaving
	// Projects: it shares the project lane with writes); showGen drops
	// its result after.
	showStop context.CancelFunc
	showGen  int
	// viewFrom and viewTo are [1]'s rows in view at the last frame: the
	// rows that get a badge.
	viewFrom, viewTo int
	gits             map[string]projGit
	gitBusy          string
	logs             map[string]projLog
	logBusy          string

	here         string // the session's project directory, absolute
	hereArchived bool   // it is archived: it opens read-only
}

type projShow struct {
	out  *core.ProjectShowOut
	err  []contract.Problem
	snap int // for the session's project: the snapshot it was read after
}

type projGit struct {
	repo   bool
	branch string
	dirty  bool
}

type projLog struct {
	lines []string
	note  string // why there is none
}

func newProjWS() projWS {
	return projWS{shows: map[string]projShow{}, gits: map[string]projGit{}, logs: map[string]projLog{}}
}

// absDir is dir as the list keeps it: ~ expanded, a relative path
// resolved against where DomainForge was started (Options.Cwd), clean, and
// canonical (Deps.RealPath: links resolved, so an alias of a listed
// project is that project).
func (m *Model) absDir(dir string) string {
	if dir == "" {
		return ""
	}
	if home := m.o.Getenv("HOME"); home != "" && (dir == "~" || strings.HasPrefix(dir, "~/")) {
		dir = filepath.Join(home, dir[1:])
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(m.o.Cwd, dir)
	}
	dir = filepath.Clean(dir)
	if m.o.Deps.RealPath != nil {
		return m.o.Deps.RealPath(dir)
	}
	return dir
}

// pjListed is the listed entry for path, if any: stored as path, or
// resolving to it (as the list of projects finds entries).
func (m *Model) pjListed(path string) (core.ProjectInfo, bool) {
	i := slices.IndexFunc(m.pj.list, func(e core.ProjectInfo) bool { return e.Path == path || m.pj.canon[e.Path] == path })
	if i < 0 {
		return core.ProjectInfo{}, false
	}
	return m.pj.list[i], true
}

// readOnly reports whether the session's project is archived: writes to
// it are refused (runOp), and the footer dims the edit keys.
func (m *Model) readOnly() bool { return m.pj.hereArchived && m.snap.state == stateReady }

// pjList is Recent's rows: the list of projects, with the session's
// project first when the list does not have it (no list here, or it could
// not be written).
func (m *Model) pjList() []core.ProjectInfo {
	pj := &m.pj
	if _, listed := m.pjListed(pj.here); m.snap.state == stateReady && pj.here != "" && !listed {
		name := ""
		if p := m.snap.doc.Project; p != nil {
			name = deref(p.Name)
		}
		return append([]core.ProjectInfo{{Path: pj.here, Name: name, Exists: true}}, pj.list...)
	}
	return pj.list
}

// pjProject is the Recent row under the cursor, or nil.
func (m *Model) pjProject() *core.ProjectInfo {
	l := m.pjList()
	i := m.pj.cur[pjRecent]
	if i < 0 || i >= len(l) {
		return nil
	}
	return &l[i]
}

// pjTemplate is the Templates row under the cursor.
func (m *Model) pjTemplate() core.TemplateInfo {
	ts := core.ProjectTemplates()
	return ts[moveRow(m.pj.cur[pjTemplates], 0, len(ts))]
}

// pjShowsTemplate reports whether the main pane describes a template.
func (m *Model) pjShowsTemplate() bool {
	pj := &m.pj
	return pj.focus == pjTemplates || (pj.focus == focusMain && pj.last == pjTemplates)
}

// pjCount is a panel's row count.
func (m *Model) pjCount(p int) int {
	if p == pjTemplates {
		return len(core.ProjectTemplates())
	}
	return len(m.pjList())
}

// pjMove moves the focused panel's cursor by d (clamped).
func (m *Model) pjMove(d int) {
	pj := &m.pj
	p := pj.focus
	if p == focusMain {
		return
	}
	n := m.pjCount(p)
	if n == 0 {
		return
	}
	pj.cur[p] = moveRow(pj.cur[p], d, n)
	if p == pjRecent {
		pj.sel = m.pjList()[pj.cur[p]].Path
	}
}

func (m *Model) pjFocus(p int) {
	pj := &m.pj
	if p != focusMain {
		pj.last = p
	}
	pj.focus = p
}

// pjRestore puts the Recent cursor back on the selected path after the
// list changed: by identity, else clamped.
func (m *Model) pjRestore() {
	pj := &m.pj
	l := m.pjList()
	if i := slices.IndexFunc(l, func(e core.ProjectInfo) bool { return e.Path == pj.sel }); i >= 0 {
		pj.cur[pjRecent] = i
	} else {
		pj.cur[pjRecent] = moveRow(pj.cur[pjRecent], 0, len(l))
		if len(l) > 0 {
			pj.sel = l[pj.cur[pjRecent]].Path
		} else {
			pj.sel = ""
		}
	}
	if e, ok := m.pjListed(pj.here); ok {
		pj.hereArchived = e.Archived
	} else if pj.listDone && !slices.ContainsFunc(pj.listProbs, func(p contract.Problem) bool { return p.Severity == contract.SeverityError }) {
		// Not in the list (forgotten, or never there): nothing archives it.
		pj.hereArchived = false
	}
}

// pjInvalidate makes the list and the cached reads load again (after a
// change to the list or a project).
func (m *Model) pjInvalidate(paths ...string) {
	pj := &m.pj
	pj.listDone = false
	for _, p := range paths {
		delete(pj.shows, p)
		delete(pj.gits, p)
		delete(pj.logs, p)
	}
}

// pjWants starts the reads the Projects workspace lacks: the list, a
// badge for a visible row without one (one at a time), and the selected
// project's git state and, on Activity, its log.
func (m *Model) pjWants() tea.Cmd {
	pj := &m.pj
	if m.o.Deps.Projects != nil && !pj.listDone && !pj.listBusy {
		return m.loadProjList()
	}
	var cmds []tea.Cmd
	if pj.showBusy == "" {
		if p := m.pjNeedsShow(); p != "" {
			cmds = append(cmds, m.loadProjShow(p))
		}
	}
	if e := m.pjProject(); e != nil && e.Exists && m.o.GitIn != nil {
		if _, ok := pj.gits[e.Path]; !ok && pj.gitBusy == "" {
			cmds = append(cmds, m.loadProjGit(e.Path))
		}
		if _, ok := pj.logs[e.Path]; !ok && pj.tab == pjActivity && pj.logBusy == "" {
			cmds = append(cmds, m.loadProjLog(e.Path))
		}
	}
	return tea.Batch(cmds...)
}

// pjNeedsShow is the next project to read a badge for: the selected one
// (its Overview and Settings need it), then the rows in view that show a
// badge (not archived, still there); never the whole list.
func (m *Model) pjNeedsShow() string {
	pj := &m.pj
	l := m.pjList()
	need := func(e core.ProjectInfo) bool {
		s, ok := pj.shows[e.Path]
		return e.Exists && (!ok || (e.Path == pj.here && s.snap != m.snap.gen))
	}
	if e := m.pjProject(); e != nil && need(*e) {
		return e.Path
	}
	from, to := span(pj.viewFrom, pj.viewTo, len(l))
	for _, e := range l[from:to] {
		if !e.Archived && need(e) {
			return e.Path
		}
	}
	return ""
}

// cancelProjShows cancels the badge read in flight; wants() reads it
// again when Projects shows.
func (m *Model) cancelProjShows() {
	pj := &m.pj
	if pj.showStop != nil {
		pj.showStop()
		pj.showStop = nil
	}
	pj.showBusy = ""
	pj.showGen++
}

func (m *Model) loadProjList() tea.Cmd {
	m.pj.listBusy = true
	return readOp(m, m.rctx, core.ProjectList(), core.EmptyIn{}, func(m *Model, res core.Result[core.ProjectListOut], err error, _ string) tea.Cmd {
		pj := &m.pj
		pj.listBusy, pj.listDone = false, true
		if err != nil {
			pj.list, pj.listProbs = nil, contract.ProblemsOf(err)
		} else {
			pj.list, pj.listProbs = res.Data.Projects, res.Problems
		}
		pj.canon = make(map[string]string, len(pj.list))
		for _, e := range pj.list {
			pj.canon[e.Path] = m.absDir(e.Path)
		}
		m.pjRestore()
		return m.replay() // keys that waited for the list (pjWait)
	})
}

// pjWait holds keys and clicks aimed at Projects' list while it has not
// loaded: a cursor move or a verb must act on the rows the user will see,
// never on the session's project alone before the others arrive.
func (m *Model) pjWait(msg tea.Msg) bool {
	if m.o.Deps.Projects == nil || m.pj.listDone || m.form != nil || m.confirm != nil || m.pal != nil || m.overlay != overlayNone {
		return false
	}
	switch msg.(type) {
	case tea.KeyPressMsg, tea.MouseClickMsg, tea.MouseWheelMsg:
		return true
	}
	return false
}

func (m *Model) loadProjShow(path string) tea.Cmd {
	pj := &m.pj
	pj.showBusy = path
	pj.showGen++
	gen := pj.showGen
	ctx, stop := context.WithCancel(m.rctx)
	pj.showStop = stop
	snap := m.snap.gen
	in := core.ProjectShowIn{Dir: path}
	if path == pj.here {
		in.Dir = "" // the session's own project, through its files
	}
	return readOp(m, ctx, core.ProjectShow(), in, func(m *Model, res core.Result[core.ProjectShowOut], err error, _ string) tea.Cmd {
		pj := &m.pj
		if gen != pj.showGen {
			return nil // cancelled for a write, or Projects was left
		}
		pj.showBusy, pj.showStop = "", nil
		stop()
		s := projShow{snap: snap}
		if err != nil {
			s.err = contract.ProblemsOf(err)
		} else {
			out := res.Data
			s.out = &out
		}
		pj.shows[path] = s
		return nil
	})
}

// gitRead runs git in dir off the Update loop, as a read (never busy).
func (m *Model) gitRead(dir string, busy *string, f func(ctx context.Context, run func(ctx context.Context, args ...string) (string, error)) func(m *Model)) tea.Cmd {
	*busy = dir
	run := m.o.GitIn(dir)
	ctx, stop := context.WithTimeout(m.rctx, 5*time.Second)
	m.reading++
	epoch := m.epoch
	return tea.Batch(func() tea.Msg {
		defer stop()
		apply := f(ctx, run)
		return readMsg{epoch: epoch, apply: func(m *Model) tea.Cmd { apply(m); return nil }}
	}, m.spin())
}

func (m *Model) loadProjGit(path string) tea.Cmd {
	return m.gitRead(path, &m.pj.gitBusy, func(ctx context.Context, run func(ctx context.Context, args ...string) (string, error)) func(m *Model) {
		var g projGit
		if inside, err := run(ctx, "rev-parse", "--is-inside-work-tree"); err == nil && strings.TrimSpace(inside) == "true" {
			g.repo = true
			if b, err := run(ctx, "rev-parse", "--abbrev-ref", "HEAD"); err == nil {
				g.branch = strings.TrimSpace(b)
			}
			if st, err := run(ctx, "status", "--porcelain", "--", "."); err == nil {
				g.dirty = strings.TrimSpace(st) != ""
			}
		}
		return func(m *Model) {
			m.pj.gitBusy = ""
			m.pj.gits[path] = g
		}
	})
}

func (m *Model) loadProjLog(path string) tea.Cmd {
	return m.gitRead(path, &m.pj.logBusy, func(ctx context.Context, run func(ctx context.Context, args ...string) (string, error)) func(m *Model) {
		var l projLog
		inside, err := run(ctx, "rev-parse", "--is-inside-work-tree")
		switch {
		case err != nil || strings.TrimSpace(inside) != "true":
			l.note = "not a git repository"
		default:
			out, err := run(ctx, "log", "-n", "50", "--format=%h%x1f%cr%x1f%s", "--", ".")
			if err != nil {
				l.note = "no history yet"
				break
			}
			for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
				if line != "" {
					l.lines = append(l.lines, line)
				}
			}
			if len(l.lines) == 0 {
				l.note = "no commits touch this project yet"
			}
		}
		return func(m *Model) {
			m.pj.logBusy = ""
			m.pj.logs[path] = l
		}
	})
}

// registerHere adds the session's project to the list as opened now
// (project open), quietly: a list that cannot be written is not the
// project's problem. It also learns whether the project is archived.
func (m *Model) registerHere() tea.Cmd {
	if m.o.Deps.Projects == nil || m.o.Dir == "" {
		return nil
	}
	return runOp(m, core.ProjectOpen(), core.ProjectRegIn{Dir: m.o.Dir}, opSpec[core.ProjectRegOut]{quiet: true,
		then: func(m *Model, out core.ProjectRegOut) tea.Cmd {
			m.pj.hereArchived = out.Archived
			m.pjInvalidate()
			return nil
		},
		fail: func(m *Model, _ []contract.Problem) (bool, tea.Cmd) { return true, m.learnArchived(m.o.Dir) }})
}

// learnArchived reads whether the project in dir is archived when it could
// not be recorded as opened (a list a newer version wrote, a lock held
// too long): project open as a dry run only reads the list, so an archived
// project still opens read-only.
func (m *Model) learnArchived(dir string) tea.Cmd {
	in := core.ProjectRegIn{Dir: dir, DryRun: true}
	return runOp(m, core.ProjectOpen(), in, opSpec[core.ProjectRegOut]{quiet: true, noReload: true,
		then: func(m *Model, out core.ProjectRegOut) tea.Cmd {
			if m.absDir(dir) == m.pj.here {
				m.pj.hereArchived = out.Archived
			}
			return nil
		},
		fail: func(*Model, []contract.Problem) (bool, tea.Cmd) { return true, nil }})
}

// openProject switches the session to the project in dir; opening the
// one the session is on only goes to Domain.
func (m *Model) openProject(dir string) tea.Cmd {
	if m.absDir(dir) == m.pj.here && m.snap.state != stateNoProject {
		m.ws = wsDomain
		return nil
	}
	if m.o.Session == nil {
		return m.say("Opening another project is not available here")
	}
	s, err := m.o.Session(dir, false)
	if err != nil {
		// Refused before any command ran: say why in the toast, and log
		// the open that did not happen.
		ps := sessionProblems(dir, err)
		m.fail(ps)
		m.logLine(cliLineAt("project.open", core.ProjectRegIn{Dir: dir}, ""), true, "")
		return m.say("Cannot open " + m.shortPath(dir) + ": " + ps[0].Message)
	}
	return m.switchTo(s, wsDomain)
}

// sessionProblems are why a session on dir could not open: its own
// problems (an invalid project config), else one project.not_found.
func sessionProblems(dir string, err error) []contract.Problem {
	var ce *contract.Error
	if errors.As(err, &ce) && len(ce.Problems) > 0 {
		return ce.Problems
	}
	return []contract.Problem{{Code: model.CodeProjectNotFound, Severity: contract.SeverityError, Message: "cannot open " + dir + ": " + err.Error()}}
}

// switchTo rebuilds the model on session s, keeping what belongs to the
// TUI rather than the project: the size, theme, command log, toast,
// screen mode, the Projects workspace and input held so far. The caller
// makes sure no write is in flight (input is held while one is, and every
// way here is input). Reads in flight are cancelled, and their results,
// and every timer and result of the old session, are dropped by epoch.
// The old session's files are released once its reads are done (under
// its executor's write lock). The new project is registered as opened
// (project open), and input waits for its first snapshot.
func (m *Model) switchTo(s Session, ws int) tea.Cmd {
	old := m
	oldEx, oldClose := m.exec, m.close
	m.cancelReads()
	o := m.o
	o.Tick = m.tickRaw
	o.Deps, o.Dir, o.Git, o.GitRun, o.GitCmd, o.ProjectFlag = s.Deps, s.Dir, s.Git, s.GitRun, s.GitCmd, s.ProjectFlag
	o.Workspace = ""
	fresh := New(o)
	fresh.w, fresh.h = old.w, old.h
	fresh.themeName, fresh.dark = old.themeName, old.dark
	fresh.applyTheme()
	fresh.log, fresh.toast, fresh.toastSeq = old.log, old.toast, old.toastSeq
	fresh.screen, fresh.logPref = old.screen, old.logPref
	fresh.nextID, fresh.gen, fresh.gSeq = old.nextID, old.gen, old.gSeq
	fresh.spinning, fresh.spinFrame = old.spinning, old.spinFrame
	fresh.keybuf = old.keybuf
	fresh.epoch = old.epoch + 1
	fresh.pj = old.pj
	fresh.pj.here, fresh.pj.hereArchived = fresh.absDir(s.Dir), false
	fresh.pj.showBusy, fresh.pj.gitBusy, fresh.pj.logBusy, fresh.pj.listBusy = "", "", "", false
	fresh.pj.showStop = nil
	fresh.pj.focus, fresh.pj.last, fresh.pj.sel = pjRecent, pjRecent, fresh.pj.here // back in Projects: on the open project
	fresh.started = true
	fresh.ws = ws
	fresh.close = s.Close
	*m = *fresh
	m.wrapTick() // the timer wrapper must read this model's epoch, not fresh's
	m.reloadW = true
	m.pjInvalidate(m.pj.here)
	if e, ok := m.pjListed(m.pj.here); ok {
		m.pj.hereArchived = e.Archived
	}
	release := func() tea.Msg {
		if oldClose != nil {
			oldEx.do(oldClose)
		}
		return nil
	}
	cmds := []tea.Cmd{release, m.loadCmd(), m.gitCmd()}
	if m.o.Deps.Projects != nil {
		in := core.ProjectRegIn{Dir: s.Dir}
		cmds = append(cmds, runOp(m, core.ProjectOpen(), in, opSpec[core.ProjectRegOut]{noReload: true, line: cliLineAt("project.open", in, ""),
			then: func(m *Model, out core.ProjectRegOut) tea.Cmd {
				m.pj.hereArchived = out.Archived
				return nil
			},
			// A list that cannot be written (a newer version's, locked)
			// is not the project's problem: say so, open it all the same.
			fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
				learn := m.learnArchived(m.o.Dir)
				if len(ps) == 0 {
					return true, learn
				}
				return true, tea.Batch(learn, m.say("The list of projects was not updated: "+ps[0].Message))
			}}))
	}
	return tea.Batch(cmds...)
}

// wrapTick makes every timer carry the session's epoch (epochMsg).
func (m *Model) wrapTick() {
	raw := m.tickRaw
	m.o.Tick = func(d time.Duration, msg tea.Msg) tea.Cmd { return raw(d, epochMsg{epoch: m.epoch, msg: msg}) }
}

// projectsKey handles Projects' keys in NORMAL mode.
func (m *Model) projectsKey(k tea.KeyPressMsg) tea.Cmd {
	pj, km := &m.pj, m.keys
	s := k.String()
	switch {
	case key.Matches(k, km.Down):
		m.pjMove(1)
	case key.Matches(k, km.Up):
		m.pjMove(-1)
	case key.Matches(k, km.Top):
		m.pjMove(-1 << 20)
	case key.Matches(k, km.Bottom):
		m.pjMove(1 << 20)
	case key.Matches(k, km.NextPanel):
		m.pjFocus(map[int]int{pjRecent: pjTemplates, pjTemplates: focusMain, focusMain: pjRecent}[pj.focus])
	case key.Matches(k, km.PrevPanel):
		m.pjFocus(map[int]int{pjRecent: focusMain, pjTemplates: pjRecent, focusMain: pjTemplates}[pj.focus])
	case s == "1" || s == "2":
		m.pjFocus(int(s[0] - '1'))
	case key.Matches(k, km.NextTab):
		pj.tab = (pj.tab + 1) % len(projTabs)
	case key.Matches(k, km.PrevTab):
		pj.tab = (pj.tab + len(projTabs) - 1) % len(projTabs)
	case key.Matches(k, km.Back):
		if pj.focus == focusMain {
			m.pjFocus(pj.last)
		}
	case s == "l" || s == "right":
		// Drill into the main pane (single-pane mode shows it); o and
		// enter open.
		m.pjFocus(focusMain)
	case s == "o" || s == "enter":
		if m.pjShowsTemplate() {
			if s == "enter" && pj.focus != focusMain {
				m.form = m.newProjectForm(m.pjTemplate().Name)
			}
			return nil
		}
		if s == "enter" && pj.focus == pjRecent && m.pjProject() == nil {
			return nil
		}
		return m.pjOpen()
	case key.Matches(k, km.New):
		tpl := "blank"
		if m.pjShowsTemplate() {
			tpl = m.pjTemplate().Name
		}
		m.form = m.newProjectForm(tpl)
	case key.Matches(k, km.Duplicate):
		return m.pjVerb(m.duplicateForm)
	case key.Matches(k, km.Rename):
		return m.pjVerb(m.unlessArchived(func(e core.ProjectInfo) tea.Cmd { m.form = m.renameProjectForm(e); return nil }))
	case key.Matches(k, km.Edit):
		if pj.tab != pjSettings {
			return m.say("e edits the Settings tab's name, namespace and schema.org version (] shows it)")
		}
		return m.pjVerb(m.unlessArchived(m.settingsForm))
	case s == "a":
		return m.pjVerb(m.archiveProject)
	case key.Matches(k, km.Delete):
		return m.pjVerb(m.deleteChoice)
	case s == "x":
		return m.pjVerb(m.forgetProject)
	}
	return nil
}

// pjVerb runs a verb on the selected Recent project; on a template or an
// empty list it says what the verb needs.
func (m *Model) pjVerb(f func(e core.ProjectInfo) tea.Cmd) tea.Cmd {
	if m.pjShowsTemplate() {
		return m.say("Select a project in [1] Recent projects first")
	}
	e := m.pjProject()
	if e == nil {
		return m.say("No project selected " + m.g.dash + " n creates one")
	}
	return f(*e)
}

// unlessArchived runs f on a project that is not archived; an archived
// one is read-only, which it says.
func (m *Model) unlessArchived(f func(e core.ProjectInfo) tea.Cmd) func(e core.ProjectInfo) tea.Cmd {
	return func(e core.ProjectInfo) tea.Cmd {
		if e.Archived {
			return m.say(oneLine(e.Name) + " is archived, so it is read-only " + m.g.dash + " a brings it back")
		}
		return f(e)
	}
}

// pjOpen opens the selected project.
func (m *Model) pjOpen() tea.Cmd {
	e := m.pjProject()
	if e == nil {
		return m.say("No project selected " + m.g.dash + " n creates one")
	}
	if !e.Exists {
		return m.say(oneLine(e.Path) + " no longer holds a project " + m.g.dash + " x removes it from the list")
	}
	return m.openProject(e.Path)
}

// newProjectForm creates a project: name, directory, template and
// schema.org release; enter on the last field creates it and opens it.
// The directory is shown absolute (~ for the home directory): the
// session's own when it has no project, else spec/ where DomainForge was
// started; a relative one typed resolves against where DomainForge was
// started, and the line under the fields shows where it will be written.
func (m *Model) newProjectForm(template string) *form {
	tpl := choiceField("Template", core.Templates(), template)
	dir := filepath.Join(m.o.Cwd, "spec")
	if m.snap.state == stateNoProject && m.pj.here != "" {
		dir = m.pj.here // started where there is no project: create it here, as the landing always did
	}
	return &form{create: true, at: "project:new", title: "New project",
		fields: []*formField{textField("Name", ""), textField("Directory", m.shortPath(dir)), tpl, textField("Schema.org", "")},
		hint:   "schema.org empty: the installed database's release " + m.g.dot + " enter create and open " + m.g.dot + " esc cancel",
		note: func(v []string) string {
			if strings.TrimSpace(v[1]) == "" {
				return "give the directory to create it in"
			}
			if at := m.shortPath(m.absDir(v[1])); at != strings.TrimSpace(v[1]) {
				return "in " + at // what a relative or untidy path resolves to
			}
			return ""
		},
		submit: func(m *Model, v []string) tea.Cmd { return m.createProject(v[0], v[1], v[2], v[3]) }}
}

// createProject runs init in dir and, once it is written, opens it. dir
// resolves like every directory typed here (absDir). Init is checked
// first as a dry run, with no directory made; only then is the directory
// made and the project written, and a write that fails removes the
// directories made for it (Session.Discard).
func (m *Model) createProject(name, dir, template, version string) tea.Cmd {
	in := core.InitIn{Name: name, Template: template, SchemaorgVersion: version}
	if template == "blank" {
		in.Template = ""
	}
	if strings.TrimSpace(dir) == "" {
		return m.formError("give the directory to create the project in")
	}
	abs := m.absDir(dir)
	if abs == m.pj.here {
		if m.snap.state != stateNoProject {
			return m.formError("there is a project here already; give another directory")
		}
		// The session's own directory: init it and stay.
		return runOp(m, core.Init(), in, opSpec[core.InitOut]{
			then: func(m *Model, out core.InitOut) tea.Cmd {
				m.closeForm()
				m.ws, m.focus, m.lastList = wsDomain, pContexts, pContexts
				m.pjInvalidate(m.pj.here)
				return m.say(m.g.check + " Created project " + out.Name)
			},
			fail: formFail,
		})
	}
	if m.o.Session == nil {
		return m.formError("creating a project in another directory is not available here")
	}
	// The directory as it is: open it if it exists, else a dry run where
	// nothing is there (init reads a missing directory as empty).
	s, err := m.o.Session(abs, false)
	exists := err == nil
	if !exists {
		d := m.o.Deps
		d.ProjectDir = abs
		d.Files = func() (core.Files, error) {
			return nil, contract.Fail(contract.ExitNotFound, model.CodeProjectNotFound, abs+" does not exist yet", "")
		}
		s = Session{Deps: d, Dir: abs}
	}
	release := func(s Session, discard bool) {
		if s.Close != nil {
			s.Close()
		}
		if discard && s.Discard != nil {
			s.Discard()
		}
	}
	dry := in
	dry.DryRun = true
	return runOp(m, core.Init(), dry, opSpec[core.InitOut]{at: &s, quiet: true,
		then: func(m *Model, _ core.InitOut) tea.Cmd {
			at := s
			if !exists {
				made, err := m.o.Session(abs, true)
				if err != nil {
					return m.formError("cannot use " + m.shortPath(abs) + ": " + err.Error())
				}
				at = made
			}
			return runOp(m, core.Init(), in, opSpec[core.InitOut]{at: &at, noReload: true,
				then: func(m *Model, out core.InitOut) tea.Cmd {
					m.closeForm()
					say := m.say(m.g.check + " Created project " + out.Name)
					return tea.Batch(m.switchTo(at, wsDomain), say)
				},
				fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
					release(at, !exists)
					return formFail(m, ps)
				}})
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			release(s, false)
			return formFail(m, ps)
		}})
}

// formError shows msg on the open form, which stays open.
func (m *Model) formError(msg string) tea.Cmd {
	if m.form != nil {
		m.form.busy, m.form.err = false, msg
	}
	return nil
}

// duplicateForm copies the selected project: destination and name.
func (m *Model) duplicateForm(e core.ProjectInfo) tea.Cmd {
	if !e.Exists {
		return m.say(oneLine(e.Path) + " no longer holds a project")
	}
	dest := m.shortPath(e.Path + "-copy")
	m.form = &form{create: true, at: "project:duplicate", title: "Duplicate " + oneLine(e.Name),
		fields: []*formField{textField("Destination", dest), textField("Name", e.Name+" Copy")},
		note: func(v []string) string {
			if at := m.shortPath(m.absDir(v[0])); strings.TrimSpace(v[0]) != "" && at != strings.TrimSpace(v[0]) {
				return "in " + at
			}
			return ""
		},
		hint: "new identities; generated files are not copied " + m.g.dot + " enter duplicate " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			in := core.ProjectDuplicateIn{Source: e.Path, Dest: m.absDir(v[0]), Name: v[1]}
			return runOp(m, core.ProjectDuplicate(), in, opSpec[core.ProjectDuplicateOut]{noReload: true,
				then: func(m *Model, out core.ProjectDuplicateOut) tea.Cmd {
					m.closeForm()
					m.pjInvalidate()
					m.pj.sel = m.absDir(out.Path)
					return m.say(m.g.check + " Duplicated as " + out.Name + " " + m.g.dash + " o opens it")
				}, fail: formFail})
		}}
	return nil
}

// atProject is the session to run a write on project e: nil for the
// session's own project (an ordinary write, undoable), else one on e.
func (m *Model) atProject(e core.ProjectInfo) (*Session, error) {
	if m.absDir(e.Path) == m.pj.here {
		return nil, nil
	}
	if m.o.Session == nil {
		return nil, fmt.Errorf("changing another project is not available here")
	}
	s, err := m.o.Session(e.Path, false)
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// editProject runs project edit on e with in, then refreshes what shows
// it.
func (m *Model) editProject(e core.ProjectInfo, in core.ProjectEditIn, done string) tea.Cmd {
	// Archived now, not when the form opened: the list may have changed
	// since (a held a, another process).
	if cur, ok := m.pjListed(m.absDir(e.Path)); ok && cur.Archived {
		return m.formError("this project is archived, so it is read-only: a unarchives it")
	}
	at, err := m.atProject(e)
	if err != nil {
		return m.formError(err.Error())
	}
	if at == nil && m.readOnly() {
		// runOp refuses it too; the form says why at once.
		return m.formError("this project is archived, so it opens read-only: a unarchives it")
	}
	closeAt := func() {
		if at != nil && at.Close != nil {
			at.Close()
		}
	}
	return runOp(m, core.ProjectEdit(), in, opSpec[core.EditOut]{at: at,
		then: func(m *Model, _ core.EditOut) tea.Cmd {
			closeAt()
			m.closeForm()
			m.pjInvalidate(e.Path)
			return m.say(m.g.check + " " + done)
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			closeAt()
			return formFail(m, ps)
		}})
}

// renameProjectForm renames a project (project edit --name).
func (m *Model) renameProjectForm(e core.ProjectInfo) *form {
	if !e.Exists {
		return nil
	}
	return &form{create: true, at: "project:rename", title: "Rename " + oneLine(e.Name),
		fields: []*formField{textField("Name", e.Name)},
		hint:   "enter rename " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			name := v[0]
			return m.editProject(e, core.ProjectEditIn{Name: &name}, "Renamed to "+name)
		}}
}

// settingsForm edits the Settings tab's name, namespace and pinned
// schema.org release (project edit with what changed).
func (m *Model) settingsForm(e core.ProjectInfo) tea.Cmd {
	sh, ok := m.pj.shows[e.Path]
	if !ok || sh.out == nil {
		return m.say("The project's settings have not loaded yet")
	}
	cur := *sh.out
	m.form = &form{create: true, at: "project:settings", title: "Settings of " + oneLine(cur.Name),
		fields: []*formField{textField("Name", cur.Name), textField("Namespace", cur.Namespace), textField("Schema.org", cur.SchemaorgVersion)},
		hint:   "a new namespace rewrites every meta URI; identities stay " + m.g.dot + " enter save " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			var in core.ProjectEditIn
			if v[0] != cur.Name {
				in.Name = &v[0]
			}
			if v[1] != cur.Namespace {
				in.Namespace = &v[1]
			}
			if v[2] != cur.SchemaorgVersion {
				in.SchemaorgVersion = &v[2]
			}
			if in.Name == nil && in.Namespace == nil && in.SchemaorgVersion == nil {
				m.closeFormNow()
				return m.say("Nothing changed")
			}
			return m.editProject(e, in, "Saved the settings of "+v[0])
		}}
	return nil
}

// archiveProject archives the project, or brings it back.
func (m *Model) archiveProject(e core.ProjectInfo) tea.Cmd {
	if _, ok := m.pjListed(e.Path); !ok && m.pj.listDone {
		// The session's project, shown though the list lacks it (a list
		// that could not be written, or forgotten): add it first, then
		// archive it, one write after the other.
		if !e.Exists {
			return m.say(oneLine(e.Path) + " no longer holds a project")
		}
		open := core.ProjectRegIn{Dir: e.Path}
		return runOp(m, core.ProjectOpen(), open, opSpec[core.ProjectRegOut]{noReload: true,
			then: func(m *Model, out core.ProjectRegOut) tea.Cmd {
				m.pj.list = append(m.pj.list, core.ProjectInfo{Path: e.Path, Name: out.Name, Archived: out.Archived, Exists: true})
				m.pjInvalidate()
				e.Archived = out.Archived
				return m.archiveProject(e)
			}})
	}
	in := core.ProjectRegIn{Dir: e.Path}
	op, verb := core.ProjectArchive(), "Archived "
	if e.Archived {
		op, verb = core.ProjectUnarchive(), "Unarchived "
	}
	return runOp(m, op, in, opSpec[core.ProjectRegOut]{noReload: true,
		then: func(m *Model, out core.ProjectRegOut) tea.Cmd {
			m.pjInvalidate()
			if m.absDir(e.Path) == m.pj.here {
				m.pj.hereArchived = out.Archived
			}
			for i := range m.pj.list {
				if m.pj.list[i].Path == e.Path {
					m.pj.list[i].Archived = out.Archived
				}
			}
			msg := verb + e.Name
			if out.Archived {
				msg += ": it opens read-only " + m.g.dash + " a brings it back"
			}
			return m.say(m.g.check + " " + msg)
		}})
}

// forgetProject removes the project from the list; its files stay.
func (m *Model) forgetProject(e core.ProjectInfo) tea.Cmd {
	return runOp(m, core.ProjectForget(), core.ProjectRegIn{Dir: e.Path}, opSpec[core.ProjectRegOut]{noReload: true,
		then: func(m *Model, _ core.ProjectRegOut) tea.Cmd {
			m.pjInvalidate(e.Path)
			m.pj.list = slices.DeleteFunc(m.pj.list, func(x core.ProjectInfo) bool { return x.Path == e.Path })
			m.pjRestore()
			return m.say(m.g.check + " Removed " + e.Name + " from the list; its files stay")
		}})
}

// deleteChoice is d: remove from the list, or delete the files (a second
// step with the file count and the name typed), Cancel by default. The
// project is captured now: the dialog acts on it whatever moves after.
func (m *Model) deleteChoice(e core.ProjectInfo) tea.Cmd {
	lines := []string{"Remove from list: the files stay, and opening the directory again lists it again."}
	opts := []string{"Remove from list"}
	if e.Exists {
		lines = append(lines, "Delete files: removes the project's own files from "+oneLine(m.shortPath(e.Path))+" (next: their count, and its name typed to confirm).")
		opts = append(opts, "Delete files"+m.g.ellipsis)
	}
	m.confirm = &confirmBox{title: "Delete " + oneLine(e.Name) + "?", lines: lines, options: opts,
		choose: func(m *Model, i int) tea.Cmd {
			switch i {
			case 1:
				return m.forgetProject(e)
			case 2:
				return m.deleteFilesStep(e)
			}
			return nil
		}}
	return nil
}

// deleteFilesStep runs project delete as a dry run for the file count,
// then asks for the project's name. The delete passes the dry run's
// digest (expect): if the files changed since, core refuses
// (project.changed_since_dry_run) and the dry run runs again, so the form
// shows the count of what would go now.
func (m *Model) deleteFilesStep(e core.ProjectInfo) tea.Cmd {
	return m.deleteDryRun(e, nil)
}

// deleteDryRun runs the dry run; with st, it refreshes that open form
// (only the one it was for) instead of opening one.
func (m *Model) deleteDryRun(e core.ProjectInfo, st *deleteState) tea.Cmd {
	dry := core.ProjectDeleteIn{Dir: e.Path, DryRun: true}
	return runOp(m, core.ProjectDelete(), dry, opSpec[core.ProjectDeleteOut]{quiet: true,
		then: func(m *Model, out core.ProjectDeleteOut) tea.Cmd {
			if st != nil {
				if !m.owned {
					return nil // the form it was for is gone
				}
				st.out = out
				m.form.title = st.title()
				m.form.busy = false
				m.form.err = fmt.Sprintf("the project's files changed since: it now removes %d %s; type its name again to delete them",
					len(out.Files), plurals(len(out.Files), "file", "files"))
				m.form.fields[0].in = newInput("")
				return nil
			}
			st := &deleteState{out: out}
			m.form = &form{create: true, at: "project:delete", title: st.title(),
				fields: []*formField{textField("Name", "")},
				hint:   "other files in the directory stay " + m.g.dot + " enter delete " + m.g.dot + " esc cancel",
				submit: func(m *Model, v []string) tea.Cmd { return m.deleteFiles(e, st, v[0]) }}
			return nil
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			if st != nil {
				return formFail(m, ps)
			}
			return false, nil
		}})
}

// deleteState is what the delete form shows and passes: the dry run.
type deleteState struct{ out core.ProjectDeleteOut }

func (st *deleteState) title() string {
	n := len(st.out.Files)
	return fmt.Sprintf("Delete %d %s of %s: type its name", n, plurals(n, "file", "files"), oneLine(st.out.Name))
}

// deleteFiles deletes the files the dry run listed (expect: its digest).
func (m *Model) deleteFiles(e core.ProjectInfo, st *deleteState, typed string) tea.Cmd {
	if typed != st.out.Name {
		return m.formError("type " + st.out.Name + " exactly to delete it, or esc to cancel")
	}
	in := core.ProjectDeleteIn{Dir: e.Path, Yes: true, ConfirmName: typed, Expect: st.out.Digest}
	return runOp(m, core.ProjectDelete(), in, opSpec[core.ProjectDeleteOut]{
		then: func(m *Model, out core.ProjectDeleteOut) tea.Cmd {
			m.closeForm()
			m.pjInvalidate(e.Path)
			m.pj.list = slices.DeleteFunc(m.pj.list, func(x core.ProjectInfo) bool { return x.Path == e.Path })
			m.pjRestore()
			msg := fmt.Sprintf("%s Deleted %s: %d %s", m.g.check, out.Name, len(out.Files), plurals(len(out.Files), "file", "files"))
			if n := len(out.LeftBehind); n > 0 {
				msg += fmt.Sprintf("; %d listed outside gen/ left in place", n)
			}
			return m.say(msg)
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			if m.owned && slices.ContainsFunc(ps, func(p contract.Problem) bool { return p.Code == core.CodeChangedSinceDryRun }) {
				m.form.busy = true // until the new count arrives
				return true, m.deleteDryRun(e, st)
			}
			m.pjInvalidate(e.Path) // a delete that failed part way changed the files
			return formFail(m, ps)
		}})
}

// plurals is one or many by n.
func plurals(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// ago is how long before now t was, in a few characters.
func ago(now time.Time, rfc string) string {
	t, err := time.Parse(time.RFC3339, rfc)
	if err != nil {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
	return t.Format("2006-01-02")
}

// shortPath shows a path with the home directory as ~.
func (m *Model) shortPath(p string) string {
	if home := m.o.Getenv("HOME"); home != "" && (p == home || strings.HasPrefix(p, home+string(filepath.Separator))) {
		return "~" + strings.TrimPrefix(p, home)
	}
	return p
}

// pjPaths are the listed projects' paths.
func (m *Model) pjPaths() []string {
	out := make([]string, 0, len(m.pj.list))
	for _, e := range m.pj.list {
		out = append(out, e.Path)
	}
	return out
}
