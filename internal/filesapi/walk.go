//go:build !js

package filesapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// walkAttempts is how often a walk starts again when an entry changed
// between its Lstat and its open (docs/playground.md, The tree).
const walkAttempts = 3

// errChanged is an entry that is not what its Lstat described when it is
// opened: the walk starts again.
var errChanged = errors.New("an entry changed while it was read")

// dirBatch is how many names a directory read takes at once, so a
// directory of a million names fails at the entry cap without listing
// them all.
const dirBatch = 256

// walker is one walk of a project's tree. Every entry is Lstat'ed through
// its own directory's os.Root (one name, never a path through a link),
// and a directory or a file is opened only after that and checked to be
// the one the Lstat described, so nothing is ever followed.
type walker struct {
	ctx       context.Context
	name      string // the project's name, for messages
	mode      walkMode
	n         int   // entries seen (files, directories, links, skipped)
	raw       int   // names seen, left-out ones too
	bytes     int64 // bytes of the files read (or that would be)
	nameBytes int   // the JSON-encoded bytes of every listed path and link target
	// afterLstat, when set (tests only), runs between an entry's Lstat and
	// its open, so a test can swap the entry there.
	afterLstat func(rel string)
	// imp, when set, makes this an import's walk (importWalk).
	imp   *importWalk
	out   TreeOut
	stamp []stampEntry
}

// importWalk is how an import's walk differs from a project tree's: only
// the entries model.Load looks at are walked (model.LoadReads; every
// other entry is left out entirely: not listed, not read, not in the
// stamp), and the stamp counts a file by its metadata (size, times,
// inode), never its bytes, so a stamp check reads none
// (docs/playground.md, A disk project's imports).
type importWalk struct {
	fold bool // the import's disk folds case
}

// keeps reports whether an import's walk lists the entry at p, described
// by info: what Load would look at, a link or an irregular entry where
// Load would look at either.
func (iw *importWalk) keeps(p string, info fs.FileInfo) bool {
	m := info.Mode()
	switch {
	case m.IsDir():
		return model.LoadReads(p, true, iw.fold)
	case m.IsRegular():
		return model.LoadReads(p, false, iw.fold)
	}
	return model.LoadReads(p, true, iw.fold) || model.LoadReads(p, false, iw.fold)
}

// statStamp is a file's metadata as an import's stamp counts it: its
// size, modification time, inode and change time (where the platform has
// them), so any write (which moves the change time) changes it.
func statStamp(info fs.FileInfo) string {
	ino, _ := inode(info)
	ct, _ := ctime(info)
	return "stat\x00" + strconv.FormatInt(info.Size(), 10) + "\x00" + strconv.FormatInt(info.ModTime().UnixNano(), 10) +
		"\x00" + strconv.FormatUint(ino, 10) + "\x00" + strconv.FormatInt(ct, 10)
}

// walkMode is what a walk does with a regular file.
type walkMode int

const (
	walkCount walkMode = iota // count what a tree would read, read nothing (the list)
	walkHash                  // read and hash each file, keep no bytes (the stamp)
	walkRead                  // read, hash and keep each file's bytes (the tree)
	walkStat                  // stamp each file by its metadata, read nothing (an import's stamp)
)

// stampEntry is one listed entry as the stamp counts it.
type stampEntry struct{ path, kind, extra string }

// walk walks root (the project's directory) and returns its tree. Over a
// cap is project.too_large; an entry that changes under the walk starts it
// again, at most walkAttempts times.
func walk(ctx context.Context, root *os.Root, name string, mode walkMode, afterLstat func(string)) (TreeOut, error) {
	return walkWith(ctx, root, name, mode, afterLstat, nil)
}

// walkWith is walk, an import's when imp is set.
func walkWith(ctx context.Context, root *os.Root, name string, mode walkMode, afterLstat func(string), imp *importWalk) (TreeOut, error) {
	for range walkAttempts {
		w := &walker{ctx: ctx, name: name, mode: mode, afterLstat: afterLstat, imp: imp}
		err := w.dir(root, ".", 0)
		if errors.Is(err, errChanged) {
			continue
		}
		if err != nil {
			return TreeOut{}, err
		}
		w.out.Name = name
		w.out.Stamp = w.sum()
		return w.out, nil
	}
	return TreeOut{}, contract.Fail(contract.ExitUnavailable, model.CodeUnreadable,
		"project "+name+" kept changing while it was read", "run the command again")
}

func (w *walker) tooLarge(why string) error {
	return contract.Fail(contract.ExitUsage, model.CodeProjectTooLarge, "project "+w.name+" is too large: "+why,
		"the playground loads at most "+strconv.Itoa(MaxEntries)+" files and directories, "+
			strconv.Itoa(MaxDepth)+" deep, "+strconv.Itoa(MaxTree>>20)+" MiB, "+
			strconv.Itoa(MaxNames>>20)+" MiB of names")
}

// countName counts s (a listed path or a link's target) against MaxNames, as
// the reply encodes it (quoted, escaped), so a legal tree's reply always
// fits MaxResponse.
func (w *walker) countName(s string) error {
	if w.nameBytes += EncodedLen(s); w.nameBytes > MaxNames {
		return w.tooLarge("over " + strconv.Itoa(MaxNames>>20) + " MiB of names")
	}
	return nil
}

// EncodedLen is the bytes s takes in the reply: its JSON string, quotes
// and escapes included (json.Marshal's, HTML escaping too).
func EncodedLen(s string) int {
	b, _ := json.Marshal(s)
	return len(b)
}

// unreadable words an OS failure with the project's name and the entry's
// relative path only: an os error's text carries the server's path.
func (w *walker) unreadable(rel string, err error) error {
	why := "it cannot be read"
	if errors.Is(err, fs.ErrPermission) {
		why = "permission denied"
	}
	return contract.Fail(contract.ExitUnavailable, model.CodeUnreadable,
		"cannot read "+rel+" in project "+w.name+": "+why, "fix it on disk, then run the command again")
}

// count adds one listed entry, refusing the one over the cap.
func (w *walker) count() error {
	if w.n++; w.n > MaxEntries {
		return w.tooLarge("over " + strconv.Itoa(MaxEntries) + " files and directories")
	}
	return nil
}

// dir walks the directory open as d, whose path is rel and which is
// depth directories deep (the root 0).
func (w *walker) dir(d *os.Root, rel string, depth int) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	names, err := w.names(d, rel)
	if err != nil {
		return err
	}
	var listed map[string]bool // the directory's names, made on its first bad name
	for _, n := range names {
		if n == gitName || IsTemp(n) {
			continue // left out entirely: not listed, not read, not in the stamp
		}
		bad := !utf8.ValidString(n)
		shown := n
		if bad {
			// The reply's JSON would make it U+FFFD (two names one path,
			// a path that is not on disk): listed skipped, escaped
			// losslessly, unless that spelling is a real name beside it.
			if listed == nil {
				listed = make(map[string]bool, len(names))
				for _, m := range names {
					listed[m] = true
				}
			}
			if shown = EscapeName(n); listed[shown] {
				continue
			}
		}
		p := shown
		if rel != "." {
			p = rel + "/" + shown
		}
		if err := w.entry(d, n, p, depth, bad); err != nil {
			return err
		}
	}
	return nil
}

// EscapeName spells a name that is not valid UTF-8 in ASCII, losslessly:
// each byte of an invalid sequence as \xNN and a backslash as \\; the
// rest as it is.
func EscapeName(n string) string {
	var b strings.Builder
	for i := 0; i < len(n); {
		r, size := utf8.DecodeRuneInString(n[i:])
		switch {
		case r == utf8.RuneError && size <= 1:
			b.WriteString(`\x`)
			b.WriteString(hex.EncodeToString([]byte{n[i]}))
		case r == '\\':
			b.WriteString(`\\`)
		default:
			b.WriteString(n[i : i+size])
		}
		i += max(size, 1)
	}
	return b.String()
}

// names lists a directory in batches, refusing one over the caps before
// it is listed whole; sorted.
func (w *walker) names(d *os.Root, rel string) ([]string, error) {
	f, err := d.Open(".")
	if err != nil {
		return nil, w.unreadable(rel, err)
	}
	defer func() { _ = f.Close() }()
	var out []string
	for {
		batch, err := f.ReadDir(dirBatch)
		for _, e := range batch {
			if w.raw++; w.raw > 2*MaxEntries {
				return nil, w.tooLarge("over " + strconv.Itoa(MaxEntries) + " files and directories")
			}
			out = append(out, e.Name())
		}
		if errors.Is(err, io.EOF) || (err == nil && len(batch) == 0) {
			break
		}
		if err != nil {
			return nil, w.unreadable(rel, err)
		}
	}
	slices.Sort(out)
	return out, nil
}

// entry lists one name of d (n, at path p; bad: n is not valid UTF-8, so
// it is listed skipped, never read or walked).
func (w *walker) entry(d *os.Root, n, p string, depth int, bad bool) error {
	info, err := d.Lstat(n)
	if errors.Is(err, fs.ErrNotExist) {
		return errChanged // removed since it was listed
	}
	if err != nil {
		return w.unreadable(p, err)
	}
	if w.afterLstat != nil {
		w.afterLstat(p)
	}
	if w.imp != nil && !w.imp.keeps(p, info) {
		return nil // not what Load reads: left out entirely
	}
	if err := w.count(); err != nil {
		return err
	}
	if err := w.countName(p); err != nil {
		return err
	}
	mode := info.Mode()
	switch {
	case bad:
		w.badName(p, info)
	case mode&fs.ModeSymlink != 0:
		target, err := d.Readlink(n)
		if err != nil {
			return w.unreadable(p, err)
		}
		if !utf8.ValidString(target) {
			target = EscapeName(target) // shown only, never followed
		}
		if err := w.countName(target); err != nil {
			return err
		}
		w.out.Links = append(w.out.Links, LinkWire{Path: p, Target: target})
		w.stamp = append(w.stamp, stampEntry{p, "link", target})
	case strings.HasPrefix(n, ".") && (p != ManifestPath || !mode.IsRegular()):
		// gen/.manifest is read only as a regular file: a directory (or
		// anything else) there is a dot entry like any other.
		w.dot(p, info)
	case mode.IsDir() && n == modulesName:
		w.skip(p, KindDir, 0, WhyModules)
	case mode.IsDir():
		if depth+1 > MaxDepth {
			return w.tooLarge("nested over " + strconv.Itoa(MaxDepth) + " directories deep")
		}
		w.out.Dirs = append(w.out.Dirs, p)
		w.stamp = append(w.stamp, stampEntry{p, "dir", ""})
		sub, err := d.OpenRoot(n)
		if err != nil {
			return w.unreadable(p, err)
		}
		defer func() { _ = sub.Close() }()
		if st, err := sub.Stat("."); err != nil || !sameStat(info, st) {
			return errChanged // replaced (by a link, or another directory) since its Lstat
		}
		return w.dir(sub, p, depth+1)
	case !mode.IsRegular():
		w.skip(p, KindOther, 0, WhyIrregular) // a FIFO, a device, a socket: never opened
	case info.Size() > MaxFile:
		w.skip(p, KindFile, info.Size(), WhyOversized)
	default:
		return w.file(d, n, p, info)
	}
	return nil
}

// badName lists an entry whose name is not valid UTF-8 (p escaped), by
// its kind and a file's size: never read, a directory never walked.
func (w *walker) badName(p string, info fs.FileInfo) {
	switch {
	case info.IsDir():
		w.skip(p, KindDir, 0, WhyBadName)
	case info.Mode().IsRegular():
		w.skip(p, KindFile, info.Size(), WhyBadName)
	default:
		w.skip(p, KindOther, 0, WhyBadName)
	}
}

// dot lists a dot entry by name (a file with its size): never read.
func (w *walker) dot(p string, info fs.FileInfo) {
	switch {
	case info.IsDir():
		w.out.Skipped = append(w.out.Skipped, SkippedWire{Path: p, Kind: KindDir, Why: WhyDotDir})
		w.stamp = append(w.stamp, stampEntry{p, "skipped", WhyDotDir})
	case info.Mode().IsRegular():
		w.out.Skipped = append(w.out.Skipped, SkippedWire{Path: p, Kind: KindFile, Size: info.Size(), Why: WhyDotFile})
		w.stamp = append(w.stamp, stampEntry{p, "skipped", WhyDotFile + "\x00" + strconv.FormatInt(info.Size(), 10) +
			"\x00" + strconv.FormatInt(info.ModTime().UnixNano(), 10)})
	default:
		w.skip(p, KindOther, 0, WhyIrregular)
	}
}

func (w *walker) skip(p, kind string, size int64, why string) {
	w.out.Skipped = append(w.out.Skipped, SkippedWire{Path: p, Kind: kind, Size: size, Why: why})
	w.stamp = append(w.stamp, stampEntry{p, "skipped", why + "\x00" + strconv.FormatInt(size, 10)})
}

// file reads a regular file of at most MaxFile bytes whole: its size is
// counted against the tree's cap before it is opened, the open file must
// be the one the Lstat described, and it is read through a LimitReader,
// so a file that grows is never read past what was counted.
func (w *walker) file(d *os.Root, n, p string, info fs.FileInfo) error {
	size := info.Size()
	if w.bytes+size > MaxTree {
		return w.tooLarge("over " + strconv.Itoa(MaxTree>>20) + " MiB")
	}
	w.bytes += size
	if w.mode == walkCount {
		w.out.Files = append(w.out.Files, FileWire{Path: p, Size: size})
		return nil
	}
	f, err := d.OpenFile(n, os.O_RDONLY|syscallNonblock, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return errChanged
	}
	if err != nil {
		return w.unreadable(p, err)
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !sameStat(info, st) || !st.Mode().IsRegular() {
		return errChanged
	}
	if w.mode == walkStat {
		// Opened, so a file the tree cannot read (permission) fails the
		// stamp as it fails the tree, and never read.
		w.out.Files = append(w.out.Files, FileWire{Path: p, Size: size})
		w.stamp = append(w.stamp, stampEntry{p, "file", statStamp(info)})
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, size+1))
	if err != nil {
		return w.unreadable(p, err)
	}
	if int64(len(data)) != size {
		return errChanged // it grew or shrank while it was read
	}
	sum := sha256.Sum256(data)
	h := hex.EncodeToString(sum[:])
	if w.mode != walkRead {
		data = nil // the stamp keeps the hash, not the bytes
	}
	w.out.Files = append(w.out.Files, FileWire{Path: p, Size: size, SHA256: h, Data: data, MTime: st.ModTime().UnixNano()})
	if w.imp != nil {
		// An import's stamp is its metadata's, as its stamp check counts
		// it (the Lstat's, which the open file matched: sameStat).
		w.stamp = append(w.stamp, stampEntry{p, "file", statStamp(info)})
	} else {
		w.stamp = append(w.stamp, stampEntry{p, "file", h})
	}
	return nil
}

// sameStat reports whether b describes the entry a did: one device and
// inode, and one size and change time, so an entry removed and made again
// under a reused inode between an Lstat and its open is not taken for
// the one described.
func sameStat(a, b os.FileInfo) bool {
	if !os.SameFile(a, b) || a.Size() != b.Size() {
		return false
	}
	ca, ok := ctime(a)
	cb, okb := ctime(b)
	return !ok || !okb || ca == cb
}

// sum is the stamp: a SHA-256 over every listed entry in path order (its
// path, kind and what counts for it), so a write back of the same bytes
// is no change.
func (w *walker) sum() string {
	slices.SortFunc(w.stamp, func(a, b stampEntry) int { return strings.Compare(a.path, b.path) })
	h := sha256.New()
	for _, e := range w.stamp {
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\x00", e.path, e.kind, e.extra)
	}
	return hex.EncodeToString(h.Sum(nil))
}
