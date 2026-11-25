//go:build !js

package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Imports is the native core.ImportOpener (docs/project-format.md,
// Federation: imports, Who allows the read). Only a directory under one of
// the user's import_roots is read, through its own os.Root, never through
// a symbolic link.
type Imports struct {
	roots []string // the allowed roots, canonical
}

var _ core.ImportOpener = (*Imports)(nil)

// NewImports is the opener allowing roots (absolute directories; one that
// does not resolve allows nothing, nor one that resolves to a volume's root
// or the home directory: config refuses those as written, and a link must
// not get around it).
func NewImports(roots []string) *Imports {
	im := &Imports{}
	home := ""
	if h, err := os.UserHomeDir(); err == nil {
		home = canonical(h)
	}
	for _, r := range roots {
		c, err := filepath.EvalSymlinks(r)
		if err != nil || !filepath.IsAbs(c) {
			continue
		}
		c = filepath.Clean(c)
		if c == filepath.VolumeName(c)+string(filepath.Separator) || (home != "" && c == home) {
			continue
		}
		im.roots = append(im.roots, c)
	}
	return im
}

// canonical is dir absolute, clean and with links resolved, or as given
// (cleaned) when it does not resolve.
func canonical(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	if c, err := filepath.EvalSymlinks(abs); err == nil {
		return c
	}
	return abs
}

func notAllowed(path, why string) error {
	return contract.Fail(contract.ExitUsage, model.CodeImportNotAllowed,
		"import path "+path+" "+why, "domainforge config set import_roots <directory holding the projects>")
}

func importNotFound(path, why string) error {
	return contract.Fail(contract.ExitNotFound, model.CodeImportNotFound, "import path "+path+" "+why, "")
}

// Open implements core.ImportOpener. The order is the spec's: join the
// path to the project's canonical directory and clean it; compare it by
// whole segments, exactly, with each allowed root (outside them: refused,
// and the path is never opened, listed or stat'd, so the answer is the
// same whether it exists); then walk it from the root without following a
// link (a link, or a failure to tell, refuses); then open it as its own
// root. A race that swaps a directory for a link after the walk can only
// lead somewhere under the same root: os.Root never leaves it.
func (im *Imports) Open(projectDir, path string) (*core.ImportDir, error) {
	sub, info, err := im.open(projectDir, path)
	if err != nil {
		return nil, err
	}
	return &core.ImportDir{FS: noLinks{&OSFiles{root: sub, fsys: sub.FS()}}, Info: info, Close: sub.Close}, nil
}

// OpenRoot is Open's checks, answering the import's directory as an
// os.Root the caller closes: serve's files API walks it for the page
// (filesapi.ImportOpener; docs/playground.md, Disk projects), under the
// same rules as the project's own tree.
func (im *Imports) OpenRoot(projectDir, path string) (*os.Root, error) {
	sub, _, err := im.open(projectDir, path)
	return sub, err
}

func (im *Imports) open(projectDir, path string) (*os.Root, os.FileInfo, error) {
	if model.ImportPathFault(path) != "" || projectDir == "" {
		return nil, nil, notAllowed(path, "is not a relative path of .. segments then names")
	}
	target := filepath.Join(canonical(projectDir), filepath.FromSlash(path))
	root, rel := "", ""
	for _, r := range im.roots {
		if target == r {
			root, rel = r, "."
			break
		}
		if rest, ok := strings.CutPrefix(target, r+string(filepath.Separator)); ok || (strings.HasSuffix(r, string(filepath.Separator)) && strings.HasPrefix(target, r)) {
			if !ok {
				rest = strings.TrimPrefix(target, r)
			}
			root, rel = r, filepath.ToSlash(rest)
			break
		}
	}
	if root == "" {
		return nil, nil, notAllowed(path, "is outside the directories import_roots allows")
	}
	rr, err := os.OpenRoot(root)
	if err != nil {
		return nil, nil, importNotFound(path, "cannot be opened: its import root does not open")
	}
	closeRoot := func() { _ = rr.Close() }
	if rel != "." {
		link, err := model.LinkAlong(&OSFiles{root: rr, fsys: rr.FS()}, rel)
		switch {
		case err != nil:
			closeRoot()
			return nil, nil, notAllowed(path, "cannot be checked for symbolic links, so it is not read")
		case link != "":
			closeRoot()
			return nil, nil, notAllowed(path, "passes a symbolic link, which imports never follow")
		}
	}
	sub, err := rr.OpenRoot(rel)
	closeRoot()
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil, importNotFound(path, "is not there")
		}
		return nil, nil, importNotFound(path, "does not open as a directory")
	}
	info, err := sub.Stat(".")
	if err != nil || !info.IsDir() {
		_ = sub.Close()
		return nil, nil, importNotFound(path, "is not a directory")
	}
	return sub, info, nil
}

// noLinks opens a name only when neither it nor a directory along it is a
// symbolic link.
type noLinks struct{ f *OSFiles }

func (n noLinks) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	link, err := model.LinkAlong(n.f, name)
	if err != nil {
		return nil, err
	}
	if link != "" {
		return nil, &fs.PathError{Op: "open", Path: name, Err: errors.New("is or passes a symbolic link, which an import never follows")}
	}
	return n.f.Open(name)
}
