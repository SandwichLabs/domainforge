package model

import (
	"bytes"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Restoring files puts model files back to bytes recorded earlier: the
// TUI's undo and redo, through domainforge project restore. It is the one
// write that does not render a model, because the record is the bytes. It
// keeps Plan's guarantees another way: only model files are touched, each
// must hold what the record says it holds now (else model.conflict and
// nothing is written), and the plan carries the files on disk as its
// baseline, so Simulate can load the result before Apply writes it
// (temporary file and rename, writes before removals).

// RestoreFile is one file of a restore.
type RestoreFile struct {
	Path string
	// SHA256 is what the file holds now: the hex SHA-256 of its bytes, or
	// "" when it must not exist.
	SHA256 string
	// Data is what it gets; nil removes it.
	Data []byte
}

// IsModelPath reports whether name is a model file's path: domainforge.yaml,
// the glossary, the requirements, or a context, object or flow file under
// contexts/, written clean and relative, with no hidden part.
func IsModelPath(name string) bool {
	if name == "" || path.Clean(name) != name || path.IsAbs(name) || strings.Contains(name, "\\") {
		return false
	}
	switch name {
	case ProjectFile, GlossaryFile, RequirementsFile:
		return true
	}
	if isShardPath(name) {
		return true
	}
	parts := strings.Split(name, "/")
	if parts[0] != ContextsDir {
		return false
	}
	for _, p := range parts {
		if p == "" || p == ".." || strings.HasPrefix(p, ".") {
			return false
		}
	}
	switch {
	case len(parts) == 3:
		return parts[2] == "context.yaml"
	case len(parts) == 4 && (parts[2] == "objects" || parts[2] == "flows"):
		return strings.HasSuffix(parts[3], ".yaml")
	}
	return false
}

// PlanRestore checks a restore against fsys and returns its changes, sorted
// by path; files already as wanted are left out. Every path must be a model
// file (IsModelPath; else model.invalid, exit 2) and named once, and every
// file must hold what its SHA256 says (model.conflict, exit 5, listing each
// one that does not). Nothing is written.
func PlanRestore(fsys fs.FS, files []RestoreFile) (*Changes, error) {
	seen := map[string]bool{}
	var bad, changed []string
	for _, f := range files {
		switch {
		case !IsModelPath(f.Path):
			bad = append(bad, f.Path)
		case seen[f.Path]:
			bad = append(bad, f.Path+" (twice)")
		}
		seen[f.Path] = true
	}
	if len(bad) > 0 {
		return nil, contract.Fail(contract.ExitUsage, CodeInvalid,
			"a restore touches model files only, each once; not: "+strings.Join(bad, ", "), "")
	}
	ch := &Changes{Files: []Change{}}
	for _, f := range files {
		cur, err := readOptional(fsys, f.Path)
		if err != nil {
			return nil, err
		}
		switch {
		case f.SHA256 == "" && cur != nil:
			changed = append(changed, f.Path+" exists")
			continue
		case f.SHA256 != "" && cur == nil:
			changed = append(changed, f.Path+" is gone")
			continue
		case cur != nil && hashOf(cur) != f.SHA256:
			changed = append(changed, f.Path+" changed")
			continue
		}
		switch {
		case f.Data == nil && cur == nil:
		case f.Data == nil:
			ch.Files = append(ch.Files, Change{Op: OpDelete, Path: f.Path, Old: cur})
		case cur == nil:
			ch.Files = append(ch.Files, Change{Op: OpCreate, Path: f.Path, Data: f.Data})
		case !bytes.Equal(cur, f.Data):
			ch.Files = append(ch.Files, Change{Op: OpUpdate, Path: f.Path, Old: cur, Data: f.Data})
		}
	}
	if len(changed) > 0 {
		return nil, contract.Fail(contract.ExitConflict, CodeConflict,
			"the files are not as they were left: "+strings.Join(changed, ", ")+"; nothing was restored", "")
	}
	slices.SortFunc(ch.Files, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	ch.source = &Project{loaded: modelFilesOn(fsys)}
	return ch, nil
}

// modelFilesOn lists the model files on fsys (path -> hash), as a baseline
// for Simulate.
func modelFilesOn(fsys fs.FS) map[string]string {
	out := map[string]string{}
	add := func(name string) {
		if data, err := fs.ReadFile(fsys, name); err == nil {
			out[name] = hashOf(data)
		}
	}
	for _, name := range []string{ProjectFile, GlossaryFile, RequirementsFile} {
		add(name)
	}
	for _, dir := range []string{GlossaryDir, RequirementsDir} {
		entries, _ := fs.ReadDir(fsys, dir)
		for _, e := range entries {
			if name := dir + "/" + e.Name(); !e.IsDir() && isShardPath(name) {
				add(name)
			}
		}
	}
	_ = fs.WalkDir(fsys, ContextsDir, func(name string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() && IsModelPath(name) {
			add(name)
		}
		return nil
	})
	return out
}
