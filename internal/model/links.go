package model

import (
	"errors"
	"io/fs"
	"path"
	"slices"
	"strings"
)

// Lstat describes name without following a symbolic link: the FS's own
// Lstat where it is an fs.ReadLinkFS (the native store, os.Root), else
// name's entry in its directory's listing (fs.ReadDir's entries carry the
// entry's own type, never its target's). It never falls back to fs.Stat,
// which follows a link: an FS that cannot say what a name is reports
// what it lists, and one that lists no links has none. "." is the FS's
// root, which nothing inside it can see as a link: Stat.
//
// The listing is scanned whole (its order is not relied on); only when no
// entry is name exactly does one that matches ignoring case stand for it,
// and two such entries are ErrAmbiguousName.
//
// Every check for a symbolic link in model, gen, bundle and core goes
// through Lstat or LinkAlong, so they agree on every FS.
func Lstat(fsys fs.FS, name string) (fs.FileInfo, error) {
	if l, ok := fsys.(fs.ReadLinkFS); ok {
		return l.Lstat(name)
	}
	if name == "." {
		return fs.Stat(fsys, name)
	}
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "lstat", Path: name, Err: fs.ErrInvalid}
	}
	entries, err := fs.ReadDir(fsys, path.Dir(name))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, &fs.PathError{Op: "lstat", Path: name, Err: fs.ErrNotExist}
		}
		return nil, err
	}
	base := path.Base(name)
	// The listing's order is not relied on (a ReadDirFS may not sort): an
	// exact match first, by a full scan.
	var folded []fs.DirEntry
	for _, e := range entries {
		switch {
		case e.Name() == base:
			return e.Info()
		case strings.EqualFold(e.Name(), base):
			folded = append(folded, e)
		}
	}
	// A case-insensitive FS lists the spelling it keeps: the one entry that
	// matches ignoring case is name when the FS opens name at all (a link
	// is reported even when it dangles: the safe answer). Two such entries
	// cannot be told apart: an error, never "no link".
	switch len(folded) {
	case 0:
	case 1:
		if _, err := fs.Stat(fsys, name); err == nil || folded[0].Type()&fs.ModeSymlink != 0 {
			return folded[0].Info()
		}
	default:
		return nil, &fs.PathError{Op: "lstat", Path: name, Err: ErrAmbiguousName}
	}
	return nil, &fs.PathError{Op: "lstat", Path: name, Err: fs.ErrNotExist}
}

// ErrAmbiguousName is Lstat's error when a listing without name holds two
// entries that match it ignoring case.
var ErrAmbiguousName = errors.New("two entries match the name ignoring case")

// LinkAlong is the first of name's directories, or name itself, that is a
// symbolic link (seen through Lstat), or "" when there is none. A path
// along the way that is not there ends the walk with "" and no error:
// nothing below it can be a link. Any other failure to describe one is
// the error, with "" (callers decide whether that refuses).
func LinkAlong(fsys fs.FS, name string) (string, error) {
	if name == "." || name == "" {
		return "", nil
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		p := strings.Join(parts[:i+1], "/")
		info, err := Lstat(fsys, p)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return "", nil
		case err != nil:
			return "", err
		case info.Mode()&fs.ModeSymlink != 0:
			return p, nil
		}
	}
	return "", nil
}

// ParentDirs are the directories above each path, below top ("." for
// every one): ParentDirs([contexts/a/objects/x.yaml], "contexts") is
// contexts/a/objects and contexts/a. Each once, in no particular order
// (RemoveEmptyDirs sorts them).
func ParentDirs(paths []string, top string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		for d := path.Dir(p); d != top && d != "." && d != "/"; d = path.Dir(d) {
			if !seen[d] {
				seen[d] = true
				out = append(out, d)
			}
		}
	}
	return out
}

// RemoveEmptyDirs removes each of dirs that is an empty real directory,
// deepest first (then by name), so a directory emptied by removing the
// one below it goes too. One that is a symbolic link (Lstat), has one on
// its way (LinkAlong), is a file, not empty or not there is left alone: pruning never removes a link, even
// one to an empty directory, and never what it cannot list. It goes on
// past a failure and returns the directories it removed, sorted, and the
// first failure (a *PruneError naming the directory); callers that
// prune on a best-effort basis ignore it.
func RemoveEmptyDirs(fsys FS, dirs []string) ([]string, error) {
	order := slices.Clone(dirs)
	slices.SortFunc(order, func(a, b string) int {
		if c := strings.Count(b, "/") - strings.Count(a, "/"); c != 0 {
			return c
		}
		return strings.Compare(a, b)
	})
	order = slices.Compact(order)
	removed := []string{}
	var first error
	for _, d := range order {
		if d == "." || d == "" {
			continue
		}
		info, err := Lstat(fsys, d)
		if err != nil || !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			continue
		}
		if l, err := LinkAlong(fsys, path.Dir(d)); err != nil || l != "" {
			continue // a link on the way: removing would reach through it
		}
		entries, err := fs.ReadDir(fsys, d)
		if err != nil || len(entries) > 0 {
			continue
		}
		if err := fsys.Remove(d); err != nil {
			if first == nil {
				first = &PruneError{Dir: d, Err: err}
			}
			continue
		}
		removed = append(removed, d)
	}
	slices.Sort(removed)
	return removed, first
}

// PruneError is a directory RemoveEmptyDirs could not remove, with the
// FS's error as it was.
type PruneError struct {
	Dir string
	Err error
}

func (e *PruneError) Error() string { return "remove " + e.Dir + ": " + e.Err.Error() }
func (e *PruneError) Unwrap() error { return e.Err }
