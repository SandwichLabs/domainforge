package core

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The project search (docs/project-format.md, Finding the project): what
// a command without --project acts on. It runs before Deps exist (the
// config layer reads the directory it finds), so it is a plain function
// over what it is handed, never the OS.

// MaxSearchLevels is how many directories the search, and the walk to a
// work tree's root, look at.
const MaxSearchLevels = 64

// FindIn is what the project search is handed: where it starts and how it
// may look at the filesystem.
type FindIn struct {
	// Start is the directory the search starts at (the current one).
	Start string
	// Home is the home directory, never looked at as a parent ("" none).
	Home string
	// Open opens a directory's files (store.Open natively).
	Open func(dir string) (Files, error)
	// RealPath is a directory's canonical name; nil is a lexical clean.
	RealPath func(dir string) string
	// Trusted reports whether the entry at an absolute path may decide
	// the search: its owner (Lstat) is the current user, root or the
	// start's owner. Nil trusts everything (no owners: Windows, tests).
	Trusted func(path string) bool
}

// ProjectSearch is what the search found, kept for the found-project note
// and the project.not_found message (Deps.Search).
type ProjectSearch struct {
	// Start is the directory the search started at, as given.
	Start string
	// Dir is the project found: the start as given, or a parent's real
	// path. Empty when none was found.
	Dir string
	// Above is true when Dir is a parent of the start.
	Above bool
	// Top is the last directory looked at.
	Top string
	// Root is the git work tree's root, when the search reached one.
	Root string
	// Stop says why the search stopped without a project: the boundary it
	// reached, or the parent's file that ended it.
	Stop string
}

// FindProject searches Start and its parents for the project.
func FindProject(in FindIn) ProjectSearch {
	out := ProjectSearch{Start: in.Start}
	if in.Open == nil || in.Start == "" {
		return out
	}
	start := realOf(in.RealPath, in.Start)
	home := ""
	if in.Home != "" {
		home = realOf(in.RealPath, in.Home)
	}
	dir := start
	for i := 0; ; i++ {
		isStart := dir == start
		switch {
		case i >= MaxSearchLevels:
			out.Stop = fmt.Sprintf("after %d levels", MaxSearchLevels)
			return out
		case !isStart && home != "" && dir == home:
			out.Stop = "below the home directory"
			return out
		case !isStart && isVolumeRoot(dir):
			out.Stop = "below the volume's root"
			return out
		}
		files, err := in.Open(dir)
		if err != nil {
			out.Stop = "at " + dir + ", which does not open"
			return out
		}
		out.Top = dir
		verdict, why := lookAt(files, dir, isStart, in.Trusted)
		root := verdict != lookFound && hasTrusted(files, dir, ".git", in.Trusted)
		closeFiles(files)
		switch verdict {
		case lookFound:
			out.Dir, out.Above = dir, !isStart
			if isStart {
				out.Dir = in.Start // today's form (the TUI's flagFor compares lexically)
			}
			return out
		case lookStop:
			out.Stop = why
			return out
		}
		if root {
			out.Root = dir
			out.Stop = "at " + dir + ", the git work tree's root"
			return out
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			out.Stop = "at the volume's root"
			return out
		}
		dir = parent
	}
}

type lookVerdict int

const (
	lookOn    lookVerdict = iota // nothing here (or tool config only): go on up
	lookFound                    // the project
	lookStop                     // the search ends here with nothing found
)

// lookAt decides one directory of the search. The start is used whatever
// its domainforge.yaml is, unless it is tool config only (or missing); a
// parent counts only for a trusted regular file with project: that
// config would load.
func lookAt(files Files, dir string, isStart bool, trusted func(string) bool) (lookVerdict, string) {
	name := filepath.Join(dir, model.ProjectFile)
	fi, err := model.Lstat(files, model.ProjectFile)
	if errors.Is(err, fs.ErrNotExist) {
		return lookOn, ""
	}
	if isStart {
		if err != nil || !fi.Mode().IsRegular() {
			return lookFound, ""
		}
		data, _, err := readProjectFile(files)
		if err != nil {
			return lookFound, ""
		}
		if keys, ok := model.TopKeys(data); ok && !slices.Contains(keys, "project") {
			return lookOn, ""
		}
		return lookFound, ""
	}
	if trusted != nil && !trusted(name) {
		return lookStop, "at " + name + ", which is not owned by you, root or the owner of the current directory"
	}
	if err != nil {
		return lookStop, "at " + name + ", which does not read: " + err.Error()
	}
	if !fi.Mode().IsRegular() {
		return lookStop, "at " + name + ", which is not a regular file"
	}
	data, _, err := readProjectFile(files)
	if err != nil {
		return lookStop, "at " + name + ", which does not read: " + err.Error()
	}
	keys, ok := model.TopKeys(data)
	if !ok {
		return lookStop, "at " + name + ", which is not a YAML mapping"
	}
	if k, err := config.ProjectFault(data); err != nil {
		return lookStop, "at " + name + ", which is not YAML config"
	} else if k != "" {
		return lookStop, "at " + name + ", which sets " + k + " as no project file may"
	}
	if slices.Contains(keys, "project") {
		return lookFound, ""
	}
	return lookOn, ""
}

// readProjectFile reads domainforge.yaml from files, capped.
func readProjectFile(files Files) ([]byte, bool, error) {
	f, err := files.Open(model.ProjectFile)
	if err != nil {
		return nil, true, err
	}
	defer func() { _ = f.Close() }()
	return config.ReadCapped(f, model.ProjectFile)
}

// hasTrusted reports whether dir holds a trusted entry name.
func hasTrusted(files Files, dir, name string, trusted func(string) bool) bool {
	if _, err := model.Lstat(files, name); err != nil {
		return false
	}
	return trusted == nil || trusted(filepath.Join(dir, name))
}

func realOf(real func(string) string, dir string) string {
	if real != nil {
		return real(dir)
	}
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return filepath.Clean(dir)
}

func isVolumeRoot(dir string) bool { return filepath.Dir(dir) == dir }

// workTreeRoot is the nearest directory, dir's real path included, with a
// trusted .git entry, at most MaxSearchLevels up, never looking at home
// (unless it is dir) or a volume's root; "" when there is none. The
// project search, agent init and sources.base share it.
func workTreeRoot(open func(string) (Files, error), real func(string) string, trusted func(string) bool, home, dir string) string {
	start := realOf(real, dir)
	if home != "" {
		home = realOf(real, home)
	}
	for d, i := start, 0; i < MaxSearchLevels; d, i = filepath.Dir(d), i+1 {
		if d != start && ((home != "" && d == home) || isVolumeRoot(d)) {
			return ""
		}
		files, err := open(d)
		if err != nil {
			return ""
		}
		ok := hasTrusted(files, d, ".git", trusted)
		closeFiles(files)
		if ok {
			return d
		}
		if isVolumeRoot(d) {
			return ""
		}
	}
	return ""
}

// Limits of the look one level down that the project.not_found message
// makes (docs/project-format.md, Finding the project).
const (
	nearbyEntries = 256
	nearbyFiles   = 16
	nearbyBytes   = 4 << 20
	nearbyShown   = 3
)

// nearbyProjects lists projects one level below the search's start: its
// subdirectories holding a project file a parent would count, and the
// list of projects' entries inside it; nearest, then by name, first.
func nearbyProjects(ctx context.Context, d Deps, s *ProjectSearch) []string {
	start := realOf(d.RealPath, s.Start)
	found := append(nearbySubdirs(d, start), nearbyListed(ctx, d, start)...)
	slices.SortStableFunc(found, func(a, b string) int {
		if da, db := strings.Count(a, "/"), strings.Count(b, "/"); da != db {
			return da - db
		}
		return strings.Compare(a, b)
	})
	found = slices.Compact(found)
	if len(found) > nearbyShown {
		found = found[:nearbyShown]
	}
	return found
}

// nearbySubdirs is start's subdirectories (no dot directories, no links)
// whose domainforge.yaml a parent would count, within the look's caps:
// nearbyEntries listed, nearbyFiles files and nearbyBytes read.
func nearbySubdirs(d Deps, start string) []string {
	if d.OpenFiles == nil {
		return nil
	}
	files, err := d.OpenFiles(start, false)
	if err != nil {
		return nil
	}
	entries := readDirCapped(files, nearbyEntries)
	closeFiles(files)
	var out []string
	read, size := 0, int64(0)
	for _, e := range entries {
		if read >= nearbyFiles || size >= nearbyBytes {
			break
		}
		if strings.HasPrefix(e.Name(), ".") || !e.IsDir() {
			continue
		}
		sub := filepath.Join(start, e.Name())
		sf, err := d.OpenFiles(sub, false)
		if err != nil {
			continue
		}
		// The size from Lstat, never an open: a FIFO would block.
		if fi, err := model.Lstat(sf, model.ProjectFile); err == nil {
			read++
			size += fi.Size()
			if v, _ := lookAt(sf, sub, false, d.Trusted); v == lookFound {
				out = append(out, e.Name())
			}
		}
		closeFiles(sf)
	}
	return out
}

// nearbyListed is the list of projects' entries inside start, as slash
// paths relative to it.
func nearbyListed(ctx context.Context, d Deps, start string) []string {
	if d.Projects == nil {
		return nil
	}
	list, err := d.Projects.List(ctx)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range list.Entries {
		rel, err := filepath.Rel(start, realOf(d.RealPath, e.Path))
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		out = append(out, filepath.ToSlash(rel))
	}
	return out
}

func readDirCapped(files Files, n int) []fs.DirEntry {
	f, err := files.Open(".")
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	rd, ok := f.(fs.ReadDirFile)
	if !ok {
		return nil
	}
	entries, err := rd.ReadDir(n)
	if err != nil && !errors.Is(err, io.EOF) {
		return entries
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries
}

// notFoundHere enriches the session project's project.not_found when the
// search ran and found nothing: where it looked, why it stopped, what is
// nearby, and the command that ran with --project. The CLI and MCP get
// the same envelope.
func notFoundHere(ctx context.Context, d Deps, err error) error {
	s := d.Search
	var ce *contract.Error
	if s == nil || s.Dir != "" || !errors.As(err, &ce) || len(ce.Problems) == 0 ||
		ce.Problems[0].Code != model.CodeProjectNotFound || !strings.Contains(ce.Problems[0].Message, "there is no "+model.ProjectFile+" here") {
		return err
	}
	near := nearbyProjects(ctx, d, s)
	msg := "not a DomainForge project: there is no " + model.ProjectFile + " here or above (the search stopped " + s.Stop + ")"
	switch len(near) {
	case 0:
	case 1:
		msg += "; " + near[0] + "/ holds one"
	default:
		ds := make([]string, len(near))
		for i, n := range near {
			ds[i] = n + "/"
		}
		msg += "; " + strings.Join(ds, ", ") + " hold one each"
	}
	cmd := ""
	if len(d.opPath) > 0 {
		cmd = "domainforge " + strings.Join(d.opPath, " ")
	}
	hint := "domainforge init <name>"
	switch {
	case cmd == "":
	case len(near) == 1:
		hint = cmd + " --project " + model.QuoteArg(near[0])
	case len(near) > 1:
		hint = cmd + " --project <dir>"
	default:
		hint = "domainforge init <name>, or " + cmd + " --project <dir> for a project elsewhere"
	}
	out := *ce
	out.Problems = slices.Clone(ce.Problems)
	out.Problems[0].Message, out.Problems[0].Hint = msg, hint
	return &out
}
