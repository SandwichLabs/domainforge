package model

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Narrow returns the part of ch that differs from base, two plans of the
// same directory: the files whose outcome (new bytes, or removal) under ch
// is not already their outcome under base. Edit commands plan the project
// as loaded and normalised (base: identities assigned, URIs refreshed) and
// as changed (ch), and write only the narrowed plan, so an edit touches
// the files its own change touches and leaves pending normalisation to
// fmt.
//
// It narrows only when that normalisation is content-only: every change in
// base is an update of a file in place. Anything that changes the layout
// (a create, delete or move: a hand rename, a hand-added file) couples
// files in ways a per-file comparison cannot see, so then ch is returned
// whole and narrowed is false. Either way incidental lists the paths of
// ch's changes that base makes too: left out when narrowed, written anyway
// when not. A left-out file that newly writes an identity a kept file
// refers to (meta.refs) is kept. The narrowed plan commits like ch; its
// load baseline keeps the old hash of every file it leaves alone.
func Narrow(ch, base *Changes) (out *Changes, incidental []string, narrowed bool) {
	kept, left := splitIncidental(ch, base)
	// Content only: every base change updates a file in place, and the file
	// still holds the same element (swapped names keep their files but
	// trade identities).
	contentOnly := !slices.ContainsFunc(base.Files, func(c Change) bool {
		was := ownFragment(c.Old) // none: written by hand, given one now
		return c.Op != OpUpdate || (was != "" && was != ownFragment(c.Data))
	})
	if contentOnly {
		kept, left = pullIn(kept, left)
		narrowed = true
	}
	for _, c := range left {
		incidental = append(incidental, c.Path)
	}
	if !narrowed {
		return ch, incidental, false
	}
	out = &Changes{Files: kept, source: ch.source, next: ch.next, baseline: maps.Clone(ch.baseline)}
	for _, c := range left {
		// Only updates are left out (base, content-only, made only updates).
		out.baseline[c.Path] = hashOf(c.Old)
	}
	return out, incidental, true
}

// splitIncidental separates ch's changes into those that differ from base
// (kept) and those base makes as well (left).
func splitIncidental(ch, base *Changes) (kept, left []Change) {
	type outcome struct {
		data    []byte
		removed bool
	}
	baseOut := map[string]outcome{}
	for _, c := range base.Files {
		switch c.Op {
		case OpDelete:
			baseOut[c.Path] = outcome{removed: true}
		case OpMove:
			baseOut[c.Path] = outcome{data: c.Data}
			baseOut[c.From] = outcome{removed: true}
		default:
			baseOut[c.Path] = outcome{data: c.Data}
		}
	}
	same := func(path string, want outcome) bool {
		got, ok := baseOut[path]
		return ok && got.removed == want.removed && bytes.Equal(got.data, want.data)
	}
	kept = []Change{}
	for _, c := range ch.Files {
		var incidental bool
		switch c.Op {
		case OpDelete:
			incidental = same(c.Path, outcome{removed: true})
		case OpMove:
			incidental = same(c.Path, outcome{data: c.Data}) && same(c.From, outcome{removed: true})
		default:
			incidental = same(c.Path, outcome{data: c.Data})
		}
		if incidental {
			left = append(left, c)
		} else {
			kept = append(kept, c)
		}
	}
	return kept, left
}

// pullIn moves left-out changes into kept until stable: a file that newly
// writes an identity a kept file refers to (meta.refs to an element of a
// hand-written file, given its identity in memory).
func pullIn(kept, left []Change) ([]Change, []Change) {
	for changed := true; changed; {
		changed = false
		for i := 0; i < len(left); i++ {
			if refersTo(kept, newFragments(left[i])) {
				kept = append(kept, left[i])
				left = append(left[:i], left[i+1:]...)
				i--
				changed = true
			}
		}
	}
	slices.SortFunc(kept, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	return kept, left
}

// ownURIRE matches a file's own meta URI: meta.uri, indented once.
var ownURIRE = regexp.MustCompile(`(?m)^  uri: (\S+)`)

// ownFragment is the identity a model file's meta.uri gives its element,
// or "" when it has none.
func ownFragment(data []byte) string {
	if m := ownURIRE.FindSubmatch(data); m != nil {
		return Fragment(string(m[1]))
	}
	return ""
}

// fragmentRE matches the ULID fragment of a meta URI.
var fragmentRE = regexp.MustCompile(`#[0-9A-HJKMNP-TV-Z]{26}`)

// newFragments are the identities a change writes that its file did not
// hold before.
func newFragments(c Change) []string {
	var out []string
	for _, f := range fragmentRE.FindAll(c.Data, -1) {
		if !bytes.Contains(c.Old, f) {
			out = append(out, string(f))
		}
	}
	return out
}

func refersTo(files []Change, fragments []string) bool {
	for _, c := range files {
		for _, f := range fragments {
			if bytes.Contains(c.Data, []byte(f)) {
				return true
			}
		}
	}
	return false
}

// Identities lists the identities p's elements carry (contexts, objects,
// fields, terms; ULIDs only), each with a label for messages.
func Identities(p *Project) map[string]string {
	out := map[string]string{}
	for _, c := range claims(p) {
		if IsULID(*c.id) && c.what != "the project" {
			out[*c.id] = c.what
		}
	}
	return out
}

// Simulate loads the project as it would be on disk after ch: the files ch
// was planned from, with ch applied, in memory. Edit commands check a plan
// with it before writing.
//
// Paths are resolved as Plan resolves them (locate): each file is kept
// under its spelling on disk, so on a case-insensitive disk a file loaded
// as contexts/ordering/objects/x.yaml and written as
// contexts/ordering/Objects/x.yaml is one file, as it is there. The
// simulated disk is read case-insensitively when a name has no exact
// entry, as fsys was.
func (c *Changes) Simulate(fsys fs.FS) (*Project, error) {
	dirs := newDirCache(fsys)
	at := func(name string) (string, error) {
		loc, _, err := dirs.locate(name)
		return loc, err
	}
	files := mapFS{}
	for name := range c.source.loaded {
		data, err := readOptional(fsys, name)
		if err != nil {
			return nil, err
		}
		if data == nil {
			continue
		}
		loc, err := at(name)
		if err != nil {
			return nil, err
		}
		files[loc] = data
	}
	for _, ch := range c.Files {
		to, err := at(ch.Path)
		if err != nil {
			return nil, err
		}
		switch ch.Op {
		case OpDelete:
			delete(files, to)
		case OpMove:
			from, err := at(ch.From)
			if err != nil {
				return nil, err
			}
			delete(files, from)
			files[to] = ch.Data
		default:
			files[to] = ch.Data
		}
	}
	return Load(newFoldFS(files))
}

// foldFS reads a simulated disk the way locate finds files: each part of
// a name is the entry spelled exactly so, else the first one equal to it
// ignoring case.
type foldFS struct {
	m    mapFS
	dirs *dirCache
}

func newFoldFS(m mapFS) foldFS { return foldFS{m: m, dirs: newDirCache(m)} }

func (f foldFS) Open(name string) (fs.File, error) {
	file, err := f.m.Open(name)
	if !errors.Is(err, fs.ErrNotExist) || name == "." {
		return file, err
	}
	actual := "."
	for seg := range strings.SplitSeq(name, "/") {
		actual = path.Join(actual, f.dirs.listedName(actual, seg))
	}
	return f.m.Open(actual)
}
