package model

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Apply makes the changes: every write first (each to a temporary file in
// the same directory, then renamed over its target, so a crash leaves the
// old file or the new one, never half of one), then removals (deletes and
// move sources), then directories left empty. A failure stops it; the
// result lists the changes fully applied, and nothing a write would replace
// is lost.
func Apply(fsys FS, ch *Changes) (*Changes, error) {
	done := &Changes{Files: []Change{}}
	pending := map[string]int{} // move source -> index in done
	for _, c := range ch.Files {
		if c.Op == OpDelete {
			continue
		}
		if err := writeModelFile(fsys, c.Path, c.Data); err != nil {
			return done, WriteFailed(c.Path, err)
		}
		if c.Op == OpMove {
			pending[c.From] = len(done.Files)
			done.Files = append(done.Files, Change{Op: OpCreate, Path: c.Path, Data: c.Data})
			continue
		}
		done.Files = append(done.Files, c)
	}
	var gones []string
	for _, c := range ch.Files {
		var gone string
		switch c.Op {
		case OpDelete:
			gone = c.Path
		case OpMove:
			gone = c.From
		default:
			continue
		}
		if err := fsys.Remove(gone); err != nil {
			return done, WriteFailed(gone, err)
		}
		if i, ok := pending[gone]; ok {
			done.Files[i] = c
		} else {
			done.Files = append(done.Files, c)
		}
		gones = append(gones, gone)
	}
	// Deepest first, so objects/ goes before its context directory.
	if _, err := RemoveEmptyDirs(fsys, ParentDirs(gones, ContextsDir)); err != nil {
		if pe := (*PruneError)(nil); errors.As(err, &pe) {
			return done, WriteFailed(pe.Dir, pe.Err)
		}
		return done, WriteFailed(ContextsDir, err)
	}
	slices.SortFunc(done.Files, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	return done, nil
}

// writeModelFile writes a model file: data to a temporary file beside name,
// renamed over name. It is the one write that goes through a link
// (docs/project-format.md, Only changed files are written): a symbolic link
// at name (Lstat: the FS's own, else its
// directory's listing) is written through in place instead, so it stays a link; where it can also
// change modes (Chmod), the replacement keeps the old file's permissions.
func writeModelFile(fsys FS, name string, data []byte) error {
	var mode fs.FileMode
	if info, err := Lstat(fsys, name); err == nil {
		if info.Mode()&fs.ModeSymlink != 0 {
			return fsys.WriteFile(name, data)
		}
		mode = info.Mode().Perm()
	}
	tmp, err := WriteTemp(fsys, name, data)
	if err != nil {
		return err
	}
	if ch, ok := fsys.(interface {
		Chmod(name string, mode fs.FileMode) error
	}); ok && mode != 0 {
		if err := ch.Chmod(tmp, mode); err != nil {
			_ = fsys.Remove(tmp)
			return err
		}
	}
	if err := fsys.Rename(tmp, name); err != nil {
		_ = fsys.Remove(tmp)
		return err
	}
	return nil
}

// WriteTemp writes data to a new temporary file beside name, with a random
// name (.order.yaml.3f9a…tmp), created exclusively: a file or a symbolic
// link already at that name (planted to redirect the write) is never
// written through; another random name is tried. It returns the temporary
// file's name, for the caller to rename over name.
func WriteTemp(fsys FS, name string, data []byte) (string, error) {
	var last error
	for range 8 {
		var b [8]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		tmp := path.Join(path.Dir(name), "."+path.Base(name)+"."+hex.EncodeToString(b[:])+".tmp")
		err := fsys.WriteNew(tmp, data)
		if err == nil {
			return tmp, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		last = err
	}
	return "", last
}

// passThrough marks a storage's error as the command's answer rather than
// one file's failure: a conflict it detected (a disk project's
// files.changed, its lease lost or busy: model.conflict, exit 5), a
// refused token, a busy or absent server. WriteFailed returns it as it is.
type passThrough struct{ err *contract.Error }

func (p passThrough) Error() string { return p.err.Error() }
func (p passThrough) Unwrap() error { return p.err }

// PassThrough is e marked for WriteFailed to return unchanged
// (docs/contract.md, Files API: conflicts keep their code).
func PassThrough(e *contract.Error) error { return passThrough{e} }

// WriteFailed is the error for a file that did not write (exit 4), or the
// storage's own answer when it marked one (PassThrough).
func WriteFailed(name string, err error) *contract.Error {
	if pt := (passThrough{}); errors.As(err, &pt) {
		return pt.err
	}
	return &contract.Error{Exit: contract.ExitUnavailable, Err: err, Problems: []contract.Problem{{
		Code: CodeWriteFailed, Severity: contract.SeverityError, Location: name,
		Message: fmt.Sprintf("cannot write %s: %v", name, err),
	}}}
}
