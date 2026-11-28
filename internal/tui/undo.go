//go:build !js

package tui

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Undo and redo (u, ctrl+r) are one project-wide stack for the session.
// Every write that returns an EditOut reports the bytes of each file it
// changed, before and after (core.FileChange's Old and New, from the plan
// it committed); runOp records them as an undoEntry. Undo puts the "before"
// bytes back through core's project restore, which refuses (model.conflict,
// nothing written) unless every file still holds the "after" bytes; redo
// puts the "after" bytes back the same way. Generated files (gen writes)
// are not model files and are not on the stack. A change on disk to a file
// on the stack (noticed when the snapshot reloads) clears the stack, with a
// toast: what it would restore is no longer what the TUI wrote.

// undoFile is one file of an entry; nil bytes mean the file is absent.
type undoFile struct {
	path          string
	before, after []byte
}

// undoEntry is one write: its command line and its files.
type undoEntry struct {
	label string
	files []undoFile
}

// maxUndo caps the stack.
const maxUndo = 100

// undoOf records a write's files; nil when it changed none.
func undoOf(line string, files []core.FileChange) *undoEntry {
	e := &undoEntry{label: line}
	for _, f := range files {
		switch f.Op {
		case model.OpCreate:
			e.files = append(e.files, undoFile{path: f.Path, after: f.New})
		case model.OpDelete:
			e.files = append(e.files, undoFile{path: f.Path, before: f.Old})
		case model.OpMove:
			e.files = append(e.files, undoFile{path: f.From, before: f.Old}, undoFile{path: f.Path, after: f.New})
		default:
			e.files = append(e.files, undoFile{path: f.Path, before: f.Old, after: f.New})
		}
	}
	if len(e.files) == 0 {
		return nil
	}
	return e
}

// pushUndo records a write that succeeded; a new write drops the redo
// stack.
func (m *Model) pushUndo(e *undoEntry) {
	m.undo = append(m.undo, *e)
	if len(m.undo) > maxUndo {
		m.undo = m.undo[len(m.undo)-maxUndo:]
	}
	m.redo = nil
}

func sha(b []byte) string {
	if b == nil {
		return ""
	}
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// restoreDoc is the project restore document that turns from into to.
func restoreDoc(e undoEntry, redo bool) string {
	doc := core.RestoreDoc{Files: []core.RestoreDocFile{}}
	for _, f := range e.files {
		now, want := f.after, f.before
		if redo {
			now, want = f.before, f.after
		}
		df := core.RestoreDocFile{Path: f.path, SHA256: sha(now)}
		if want != nil {
			s := string(want)
			df.Content = &s
		}
		doc.Files = append(doc.Files, df)
	}
	b, _ := json.Marshal(doc)
	return string(b)
}

// undoRedo undoes the last write (or redoes the last undo).
func (m *Model) undoRedo(redo bool) tea.Cmd {
	stack, verb := &m.undo, "undo"
	if redo {
		stack, verb = &m.redo, "redo"
	}
	if len(*stack) == 0 {
		return m.say("Nothing to " + verb)
	}
	e := (*stack)[len(*stack)-1]
	line := undoLine(e, verb)
	return runOp(m, core.ProjectRestore(), core.RestoreIn{Document: restoreDoc(e, redo), Yes: true}, opSpec[core.EditOut]{
		line: line, noUndo: true,
		then: func(m *Model, _ core.EditOut) tea.Cmd {
			if len(*stack) > 0 {
				*stack = (*stack)[:len(*stack)-1]
			}
			if redo {
				m.undo = append(m.undo, e)
			} else {
				m.redo = append(m.redo, e)
			}
			title := "Undid"
			if redo {
				title = "Redid"
			}
			return m.say(m.g.check + " " + title + ": " + strings.TrimPrefix(e.label, "domainforge "))
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			m.fail(ps)
			if len(ps) > 0 && ps[0].Code == model.CodeConflict {
				m.undo, m.redo = nil, nil
				return true, m.say("Can't " + verb + ": " + ps[0].Message + " (undo history cleared)")
			}
			return false, nil
		},
	})
}

// undoTouched reports whether a file on the undo or redo stack changed
// between two snapshots' stamps.
func (m *Model) undoTouched(before, after map[string]string) (string, bool) {
	for _, st := range [][]undoEntry{m.undo, m.redo} {
		for _, e := range st {
			for _, f := range e.files {
				if before[f.path] != after[f.path] {
					return f.path, true
				}
			}
		}
	}
	return "", false
}

// undoLine is how undo and redo are logged (and shown in the palette): the
// restore's document is not a command line.
func undoLine(e undoEntry, verb string) string {
	var paths []string
	for _, f := range e.files {
		paths = append(paths, f.path)
	}
	n := len(paths)
	return fmt.Sprintf("(%s: restore %d file%s: %s)", verb, n, pluralS(n), strings.Join(paths, ", "))
}
