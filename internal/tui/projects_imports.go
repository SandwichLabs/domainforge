//go:build !js

package tui

import (
	"context"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Projects' Imports tab: the open project's imports from import list
// (docs/project-federation.md), read-only. Each import with its path as
// the entry writes it, namespace, pin, fingerprint and status, and the
// imported names this project writes, by the element that writes each.
// The import commands (add, rm, pin) stay on the command line; the tab
// says so. import list loads every import, so it runs only while the tab
// shows the session's project, once per snapshot (wants), as a read that
// a write cancels; its state is the session's (Model.imp, never copied in
// switchTo), so another project's list never shows here.

// maxUsesShown caps the uses drawn per import (the rest are counted).
const maxUsesShown = 200

// importsState is the Imports tab's read.
type importsState struct {
	out    []core.ImportView
	err    []contract.Problem
	snap   int // the snapshot generation it was read after; -1: none
	busy   bool
	seq    int // results of a cancelled read are dropped
	cancel context.CancelFunc
	ctx    context.Context // the read in flight's (under rctx: a switch or quit cancels it)
	off    int             // the tab's scroll
}

// impWants reads import list when the Imports tab shows the session's
// project and its list is not the current snapshot's.
func (m *Model) impWants() tea.Cmd {
	im := &m.imp
	e := m.pjProject()
	if m.pj.tab != pjImports || e == nil || m.absDir(e.Path) != m.pj.here || m.snap.state != stateReady {
		return nil
	}
	if im.busy || im.snap == m.snap.gen || m.busy > 0 || m.reloadW {
		return nil
	}
	return m.loadImports()
}

// loadImports runs import list.
func (m *Model) loadImports() tea.Cmd {
	im := &m.imp
	im.busy = true
	im.seq++
	seq, snap := im.seq, m.snap.gen
	// Under rctx: quitting and a session switch (cancelReads) cancel it.
	ctx, cancel := context.WithCancel(m.rctx)
	im.cancel, im.ctx = cancel, ctx
	return readOp(m, ctx, core.ImportList(), core.EmptyIn{}, func(m *Model, res core.Result[core.ImportListOut], err error, _ string) tea.Cmd {
		im := &m.imp
		if seq != im.seq {
			return nil // cancelled by a write: wants reads it again
		}
		cancel()
		im.busy, im.cancel, im.snap = false, nil, snap
		if err != nil {
			im.out, im.err = nil, contract.ProblemsOf(err)
			return nil
		}
		im.out, im.err = res.Data.Imports, nil
		return nil
	})
}

// domImpWants reads import list for Domain's Language panel, which
// lists the loaded imports' terms under the local ones (read-only): once
// per snapshot, only while the snapshot declares imports and Deps can
// read them, the same read (Model.imp) the Imports tab shows.
func (m *Model) domImpWants() tea.Cmd {
	im := &m.imp
	if m.o.Deps.Imports == nil || len(m.snap.doc.Imports) == 0 || m.snap.state != stateReady {
		return nil
	}
	if im.busy || im.snap == m.snap.gen || m.busy > 0 || m.reloadW {
		return nil
	}
	return m.loadImports()
}

// importedTerms are the Language panel's lines for the loaded imports'
// terms ("" filter: all), under a heading; none until import list has
// read this snapshot. No line is a row: no cursor, no verb.
func (m *Model) importedTerms(w int, filter string) []string {
	st, g := m.st, m.g
	im := &m.imp
	if im.snap != m.snap.gen || len(m.snap.doc.Imports) == 0 {
		return nil
	}
	var out []string
	if len(im.err) > 0 {
		// As the page says it: the local terms stand, the imported ones
		// could not be read (the Imports tab has the problem in full).
		return []string{" " + fitStyled(st.muted.Render(g.text(g.imported+"Imported terms could not be read: "+oneLine(im.err[0].Message))), w-1, g.ellipsis)}
	}
	for _, v := range im.out {
		var ts []core.ImportTerm
		for _, t := range v.Terms {
			if matches(t.Name, filter) {
				ts = append(ts, t)
			}
		}
		if len(ts) == 0 {
			continue
		}
		out = append(out, " "+fitStyled(st.muted.Render(g.text(g.imported+oneLine(v.Name)+" imported, read-only ("+strconv.Itoa(v.TermCount)+")")), w-1, g.ellipsis))
		for _, t := range ts[:min(len(ts), maxUsesShown)] {
			out = append(out, "  "+fitStyled(m.importedTermLine(v.Name, t), w-2, g.ellipsis))
		}
		if n := len(ts) - maxUsesShown; n > 0 {
			out = append(out, "  "+fitStyled(st.muted.Render(strconv.Itoa(n)+" more (domainforge import list lists them)"), w-2, g.ellipsis))
		}
	}
	return out
}

// importedTermLine is one imported term: its mark, name and definition.
func (m *Model) importedTermLine(imp string, t core.ImportTerm) string {
	st, g := m.st, m.g
	line := st.accent.Render(g.imported+oneLine(imp)+" ") + st.text.Render(oneLine(t.Name))
	if d := oneLine(t.Definition); d != "" {
		line += st.muted.Render(" " + g.dash + " " + d)
	}
	return line
}

// cancelImports cancels the import list in flight (a write).
func (m *Model) cancelImports() {
	im := &m.imp
	if im.cancel != nil {
		im.cancel()
		im.cancel = nil
		im.busy = false
		im.seq++
	}
}

// importStatus is a status as the tab shows it, with its style.
func (m *Model) importStatus(v core.ImportView) string {
	st, g := m.st, m.g
	switch v.Status {
	case core.ImportOK:
		return st.success.Render(g.check + " ok")
	case core.ImportChanged:
		return st.warning.Render(g.warn + " changed: not its pin")
	case core.ImportNotAllowed:
		return st.er.Render(g.errG + " not allowed")
	case core.ImportMissing:
		return st.er.Render(g.errG + " missing")
	case core.ImportUnloaded:
		return st.warning.Render(g.warn + " unloaded")
	}
	return st.er.Render(g.errG + " error " + oneLine(v.State))
}

// pjImports is the Imports tab's body, scrolled to im.off in h lines.
func (m *Model) pjImports(e core.ProjectInfo, iw, h int) []string {
	st, g := m.st, m.g
	im := &m.imp
	note := func(s string) []string {
		var out []string
		for _, l := range wrap(g.text(s), iw-2) {
			out = append(out, " "+st.muted.Render(l))
		}
		return out
	}
	if m.absDir(e.Path) != m.pj.here {
		return note("o opens this project; its Imports tab then lists what it imports (import list reads the open project).")
	}
	lines := note("Read-only: imported elements are edited in their own project; import add|rm|pin are CLI only (domainforge import add|rm|pin in a terminal; import_roots, a user setting, allows the reads).")
	switch {
	case len(im.err) > 0:
		lines = append(lines, " "+st.er.Render(fitStyled(g.errG+" "+oneLine(im.err[0].Message), iw-2, g.ellipsis)))
	case im.snap < 0:
		lines = append(lines, " "+st.muted.Render("Loading"+g.ellipsis))
	case len(im.out) == 0:
		lines = append(lines, " "+st.muted.Render("This project imports nothing."))
	}
	for _, v := range im.out {
		lines = append(lines, " "+fitStyled(st.bold.Render(oneLine(v.Name))+"  "+m.importStatus(v), iw-2, g.ellipsis))
		kv := func(k, val string) {
			lines = append(lines, "   "+fitStyled(st.muted.Render(fit(k, 12, ""))+st.text.Render(val), iw-4, g.ellipsis))
		}
		kv("path", oneLine(v.Path))
		kv("namespace", oneLine(v.Namespace))
		pin := oneLine(v.Pin)
		if pin == "" {
			pin = "not pinned: follows its files"
		}
		kv("pin", pin)
		fp := oneLine(v.Fingerprint)
		if fp == "" {
			fp = g.dash
		}
		kv("fingerprint", fp)
		if v.Message != "" {
			for _, l := range wrap(oneLine(v.Message), iw-6) {
				lines = append(lines, "   "+st.warning.Render(g.text(l)))
			}
		}
		if len(v.Uses) == 0 {
			lines = append(lines, "   "+st.muted.Render("nothing here names it"))
		} else {
			lines = append(lines, "   "+st.muted.Render(g.text("used here (imported, read-only):")))
		}
		for i, u := range v.Uses {
			if i == maxUsesShown {
				lines = append(lines, "     "+st.muted.Render(g.text(g.ellipsis+" "+strconv.Itoa(len(v.Uses)-i)+" more (domainforge import list --json lists them)")))
				break
			}
			left := st.accent.Render(g.imported+" ") + st.text.Render(oneLine(u.Name)) + st.muted.Render(" "+oneLine(u.As)+" "+g.dot+" "+oneLine(u.By.Label))
			lines = append(lines, "     "+fitStyled(left, iw-6, g.ellipsis))
		}
		if len(v.Terms) > 0 {
			lines = append(lines, "   "+st.muted.Render(g.text("its terms ("+strconv.Itoa(v.TermCount)+", read-only; they count for this glossary):")))
			for _, t := range v.Terms[:min(len(v.Terms), maxUsesShown)] {
				lines = append(lines, "     "+fitStyled(m.importedTermLine(v.Name, t), iw-6, g.ellipsis))
			}
		}
		lines = append(lines, "")
	}
	im.off = min(im.off, max(len(lines)-h, 0))
	return lines[im.off:]
}

// markImported is names as drawn, each imported one marked with its
// import: RLTO:REQ-012 ⇲RLTO.
func (m *Model) markImported(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = oneLine(n)
		if imp, ok := m.importedName(n); ok {
			out[i] += " " + m.g.imported + oneLine(imp)
		}
	}
	return strings.Join(out, ", ")
}

// importedName reports whether name is qualified by one of the project's
// imports (RLTO:Leasing.Money, RLTO:REQ-012, a type list RLTO:… or ref
// RLTO:…), and which: an imported element, read-only here. Syntactic,
// from the snapshot: no import is loaded.
func (m *Model) importedName(name string) (string, bool) {
	imp, ok := "", false
	if t, err := model.ParseType(name); err == nil && t.Import != "" {
		imp, ok = t.Import, true
	} else {
		// Core's rule: NAME:rest, rest never empty (RLTO: is no name).
		imp, _, ok = model.SplitImport(name)
	}
	if !ok {
		return "", false
	}
	for _, i := range m.snap.doc.Imports {
		if i.Name == imp {
			return imp, true
		}
	}
	return "", false
}
