//go:build !js

package tui

// The session switch (switchTo, spec-covered by docs/specs/SessionSwitch.tla) and the epoch on every timer.

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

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
		oldEx.close(oldClose)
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
