package cli

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// makeDir makes dir and its missing parents with mk, and returns the
// path it made (resolveDir's: the one string to open, register and clean
// up) and the directories it made, deepest first: those that did not
// exist before (nothing at the name, not even a link). It makes nothing
// through a symbolic link (linkedMissing): a missing dir whose nearest
// existing name is a link, a dangling link at dir, and a ".." after a link
// are refused with project.linked_dir. mk is given the resolved path;
// natively it is store.MakeDir, which makes it through an os.Root on the
// nearest existing directory, so a link swapped in since cannot be
// followed out of it.
func makeDir(mk func(string) error, dir string) (string, []string, error) {
	abs, err := resolveDir(dir)
	if err != nil {
		return "", nil, err
	}
	missing, link, err := missingDirs(abs)
	if err != nil {
		return "", nil, err
	}
	if link != "" {
		return "", nil, linkedDir(dir, link)
	}
	if err := mk(abs); err != nil {
		// It may have made some before failing (MkdirAll stops part way):
		// remove those, deepest first, only while empty.
		removeMade(missing)
		return "", nil, err
	}
	return abs, missing, nil
}

// resolveDir is dir as one absolute, clean path that names what the OS
// would open: a ".." is taken lexically only when what it leaves is not a
// symbolic link (the OS would go to the link target's parent: sl/../x is
// not ./x), and such a ".." is refused with project.linked_dir.
func resolveDir(dir string) (string, error) {
	abs := dir
	if !filepath.IsAbs(dir) {
		wd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		abs = filepath.Join(wd, dir) // Join cleans: check the raw parts first
		if !hasDotDot(dir) {
			return abs, nil
		}
		abs = wd + string(filepath.Separator) + dir
	} else if !hasDotDot(dir) {
		return filepath.Clean(dir), nil
	}
	vol := filepath.VolumeName(abs)
	cur := vol + string(filepath.Separator)
	for _, part := range strings.Split(abs[len(vol):], string(filepath.Separator)) {
		switch part {
		case "", ".":
		case "..":
			if info, err := os.Lstat(cur); err == nil && info.Mode()&fs.ModeSymlink != 0 {
				return "", contract.Fail(contract.ExitConflict, core.CodeProjectLinkedDir,
					dir+" goes up (..) out of "+cur+", a symbolic link: DomainForge never takes a project directory through one", "")
			}
			cur = filepath.Dir(cur)
		default:
			cur = filepath.Join(cur, part)
		}
	}
	return cur, nil
}

func hasDotDot(dir string) bool {
	return slices.Contains(strings.Split(filepath.ToSlash(dir), "/"), "..")
}

// missingDirs are the names of abs (resolveDir's) that do not exist,
// deepest first, and the link refusing them, if any: the nearest name
// that exists when it is a symbolic link, or abs itself when it is a
// dangling one. A dir that exists (a link to a directory included) is
// opened as given; links further up (a system's /home, a temporary
// directory's) are not its concern.
func missingDirs(abs string) ([]string, string, error) {
	if info, err := os.Lstat(abs); err == nil && info.Mode()&fs.ModeSymlink != 0 {
		if _, err := os.Stat(abs); errors.Is(err, fs.ErrNotExist) {
			return nil, abs, nil // dangling: making it would go through the link
		}
	}
	var missing []string
	for cur := abs; ; {
		info, err := os.Lstat(cur)
		if !errors.Is(err, fs.ErrNotExist) {
			if err == nil && len(missing) > 0 && info.Mode()&fs.ModeSymlink != 0 {
				return missing, cur, nil
			}
			return missing, "", nil
		}
		missing = append(missing, cur)
		parent := filepath.Dir(cur)
		if parent == cur {
			return missing, "", nil
		}
		cur = parent
	}
}

// linkedMissing is project.linked_dir when making dir would go through a
// symbolic link (makeDir's refusals). Every open of a project directory
// that fails checks it (the dry runs of init and duplicate too, so they
// refuse as the write would); nil otherwise.
func linkedMissing(dir string) error {
	abs, err := resolveDir(dir)
	if err != nil {
		if isLinked(err) {
			return err
		}
		return nil
	}
	if _, link, err := missingDirs(abs); err == nil && link != "" {
		return linkedDir(dir, link)
	}
	return nil
}

func isLinked(err error) bool {
	for _, p := range contract.ProblemsOf(err) {
		if p.Code == core.CodeProjectLinkedDir {
			return true
		}
	}
	return false
}

func linkedDir(dir, link string) error {
	if link == "" {
		return nil
	}
	return contract.Fail(contract.ExitConflict, core.CodeProjectLinkedDir,
		dir+" does not exist and "+link+" is a symbolic link: DomainForge never makes a project directory through one", "")
}

// removeMade removes the directories makeDir made, deepest first, each
// only while it is empty (os.Remove never removes a directory with
// anything in it). One that is missing is skipped (a make that failed part
// way did not get to it); one that is not empty stops it: its parents
// are not empty either.
func removeMade(made []string) {
	for _, d := range made {
		if err := os.Remove(d); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return
		}
	}
}

// madeFiles are project files whose directory was made when they were
// opened: core.DirMaker removes what was made, for a write that failed.
// It forwards what the files can do beyond core.Files (links, modes,
// closing), so wrapping them changes nothing else.
type madeFiles struct {
	core.Files
	made []string
}

var _ core.DirMaker = madeFiles{}

func (f madeFiles) RemoveMade() { removeMade(f.made) }

func (f madeFiles) Close() error {
	if c, ok := f.Files.(io.Closer); ok {
		return c.Close()
	}
	return nil
}

// Lstat is model.Lstat of the files it wraps: never fs.Stat, which
// follows a link, so wrapping keeps the one fallback.
func (f madeFiles) Lstat(name string) (fs.FileInfo, error) { return model.Lstat(f.Files, name) }

func (f madeFiles) ReadLink(name string) (string, error) {
	if l, ok := f.Files.(fs.ReadLinkFS); ok {
		return l.ReadLink(name)
	}
	return "", &fs.PathError{Op: "readlink", Path: name, Err: errors.ErrUnsupported}
}

func (f madeFiles) Chmod(name string, mode fs.FileMode) error {
	if c, ok := f.Files.(interface {
		Chmod(name string, mode fs.FileMode) error
	}); ok {
		return c.Chmod(name, mode)
	}
	return errors.ErrUnsupported
}
