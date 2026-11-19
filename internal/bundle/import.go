package bundle

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// File is one file an import writes.
type File struct {
	Path string `json:"path"`
	Data []byte `json:"-"`
}

// Skipped is an entry an import leaves out, and why.
type Skipped struct {
	Path string `json:"path"`
	Why  string `json:"why"`
}

// Archive is a zip read and checked: the files to write (project-relative
// slash paths, in path order) and the entries left out.
type Archive struct {
	Files   []File    `json:"files"`
	Skipped []Skipped `json:"skipped"`
	// Wrapper is the single folder at the top the files were in, stripped
	// ("" when there was none).
	Wrapper string `json:"wrapper"`
}

func refuse(code, msg, hint string) *contract.Error {
	return contract.Fail(contract.ExitUsage, code, msg, hint)
}

// shown quotes an entry's name for a message: escaped (no control or
// invalid bytes reach the page) and cut.
func shown(name string) string {
	if len(name) > 120 {
		name = name[:120] + "…"
	}
	return strconv.QuoteToGraphic(name)
}

const notZipHint = "import a .zip made by Export .zip (or zip -r), or a single .yaml or .json apply document"

// Read checks a zip archive and reads the files a DomainForge project
// keeps from it, all before anything is written. Refused (a
// *contract.Error, exit 2): over MaxArchive bytes, more than MaxEntries
// entries (counted from the central directory before the reader builds
// its list), an entry whose declared or actual size is over MaxEntry or
// all of them over MaxTotal; a name that is not UTF-8, has a control
// character or a backslash, is absolute, has a drive letter or an empty,
// . or .. segment, or is over MaxPath bytes or MaxDepth directories deep;
// two entries naming one path ignoring case, or a file that is also a
// directory; a link, device or other non-regular entry, an encrypted one,
// or one compressed other than stored or deflated; no domainforge.yaml.
// Left out and reported (Skipped): macOS metadata (__MACOSX/, .DS_Store),
// temporary files, anything outside the project layout (InLayout), and
// directory entries no imported file is under (directories are never
// made on their own). A single folder at the top holding domainforge.yaml
// is a wrapper and is stripped. Only the files kept are decompressed,
// each through a LimitReader.
func Read(data []byte) (*Archive, error) {
	if len(data) > MaxArchive {
		return nil, refuse(CodeTooLarge, fmt.Sprintf("the archive is %d bytes, over %d MiB", len(data), MaxArchive>>20), "")
	}
	if err := countEntries(data); err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) { // the checks below are the authority on names
		return nil, refuse(CodeNotZip, "this is not a zip archive this reader takes: "+err.Error(), notZipHint)
	}
	if len(zr.File) > MaxEntries {
		return nil, refuse(CodeTooLarge, fmt.Sprintf("the archive has %d entries, over %d", len(zr.File), MaxEntries), "")
	}
	sc, err := scan(zr)
	if err != nil {
		return nil, err
	}
	if err := sc.conflicts(); err != nil {
		return nil, err
	}
	a := &Archive{Files: []File{}, Skipped: []Skipped{}, Wrapper: sc.wrapper()}
	if !sc.exact[path.Join(a.Wrapper, model.ProjectFile)] {
		return nil, refuse(CodeNotProject, "the archive has no "+model.ProjectFile+" at its top (or in one folder at its top), so it is not a DomainForge project",
			"export a project with Export .zip, or zip the folder that holds "+model.ProjectFile)
	}
	keep, err := sc.pick(a)
	if err != nil {
		return nil, err
	}
	var read uint64
	for _, e := range keep {
		data, err := readEntry(e.f)
		if err != nil {
			return nil, err
		}
		if read += uint64(len(data)); read > MaxTotal {
			return nil, refuse(CodeTooLarge, fmt.Sprintf("the archive's entries are over %d MiB uncompressed", MaxTotal>>20), "")
		}
		a.Files = append(a.Files, File{Path: e.name, Data: data})
	}
	slices.SortFunc(a.Files, func(x, y File) int { return strings.Compare(x.Path, y.Path) })
	slices.SortFunc(a.Skipped, func(x, y Skipped) int { return strings.Compare(x.Path, y.Path) })
	return a, nil
}

// entry is one archive entry as scan saw it.
type entry struct {
	f    *zip.File
	name string // without a directory's trailing slash
	dir  bool
	junk string // why it is left out before the wrapper is found
}

// scanned is every entry, checked, with the names it uses.
type scanned struct {
	es    []entry
	files map[string]string // lower-cased name -> name
	dirs  map[string]string
	exact map[string]bool // the files' names as they are
}

// scan checks every entry's name, kind and declared size, and that no
// two name one path (ignoring case); it decompresses nothing.
func scan(zr *zip.Reader) (*scanned, error) {
	sc := &scanned{files: map[string]string{}, dirs: map[string]string{}, exact: map[string]bool{}}
	var total uint64
	for _, f := range zr.File {
		if msg := badName(f.Name); msg != "" {
			return nil, refuse(CodeBadPath, "entry "+shown(f.Name)+" "+msg, "")
		}
		dir := strings.HasSuffix(f.Name, "/")
		name := strings.TrimSuffix(f.Name, "/")
		if err := checkEntry(f, name, dir); err != nil {
			return nil, err
		}
		if total += f.UncompressedSize64; total > MaxTotal {
			return nil, refuse(CodeTooLarge, fmt.Sprintf("the archive's entries are over %d MiB uncompressed", MaxTotal>>20), "")
		}
		key := strings.ToLower(name)
		if prev, ok := sc.files[key]; ok {
			return nil, refuse(CodeDuplicate, "entries "+shown(prev)+" and "+shown(name)+" name the same file (ignoring case)", "")
		}
		if prev, ok := sc.dirs[key]; ok && dir {
			return nil, refuse(CodeDuplicate, "entries "+shown(prev+"/")+" and "+shown(name+"/")+" name the same directory (ignoring case)", "")
		}
		if dir {
			sc.dirs[key] = name
		} else {
			sc.files[key] = name
			sc.exact[name] = true
		}
		e := entry{f: f, name: name, dir: dir}
		if first, _, _ := strings.Cut(name, "/"); first == "__MACOSX" || path.Base(name) == ".DS_Store" {
			e.junk = "macOS metadata"
		}
		sc.es = append(sc.es, e)
	}
	return sc, nil
}

// checkEntry refuses an entry that is not a plain stored or deflated
// file or directory within the size cap.
func checkEntry(f *zip.File, name string, dir bool) error {
	mode := f.Mode()
	switch {
	case f.Flags&0x1 != 0:
		return refuse(CodeBadEntry, "entry "+shown(name)+" is encrypted", "")
	case mode&fs.ModeSymlink != 0:
		return refuse(CodeBadEntry, "entry "+shown(name)+" is a symbolic link; an import takes regular files only", "")
	case dir && !mode.IsDir(), !dir && !mode.IsRegular():
		return refuse(CodeBadEntry, "entry "+shown(name)+" is not a regular file or directory ("+mode.Type().String()+")", "")
	case dir && f.UncompressedSize64 > 0:
		return refuse(CodeBadEntry, "directory entry "+shown(name)+" has content", "")
	case f.Method != zip.Store && f.Method != zip.Deflate:
		return refuse(CodeBadEntry, fmt.Sprintf("entry %s is compressed with method %d; only stored and deflated entries are read", shown(name), f.Method), "")
	case f.UncompressedSize64 > MaxEntry:
		return refuse(CodeTooLarge, fmt.Sprintf("entry %s is %d bytes uncompressed, over %d MiB", shown(name), f.UncompressedSize64, MaxEntry>>20), "")
	}
	return nil
}

// conflicts refuses a file that is also a directory (a/b and a/b/c, or a
// directory entry a/b/), ignoring case.
func (sc *scanned) conflicts() error {
	for key, name := range sc.files {
		for d := path.Dir(key); d != "."; d = path.Dir(d) {
			if other, ok := sc.files[d]; ok {
				return refuse(CodeDuplicate, "entry "+shown(other)+" is a file, and "+shown(name)+" puts a file under it", "")
			}
		}
		if other, ok := sc.dirs[key]; ok {
			return refuse(CodeDuplicate, "entry "+shown(name)+" is a file, and "+shown(other+"/")+" a directory of the same name", "")
		}
	}
	return nil
}

// wrapper is the one folder at the top holding domainforge.yaml, or "".
func (sc *scanned) wrapper() string {
	top := ""
	for _, e := range sc.es {
		if e.junk != "" {
			continue
		}
		first, _, nested := strings.Cut(e.name, "/")
		if !nested && !e.dir || top != "" && first != top {
			return "" // a file at the top, or two folders
		}
		top = first
	}
	if top != "" && sc.exact[top+"/"+model.ProjectFile] {
		return top
	}
	return ""
}

// pick chooses the files to import (without the wrapper) and records the
// entries left out in a.Skipped.
func (sc *scanned) pick(a *Archive) ([]entry, error) {
	strip := func(name string) string {
		if a.Wrapper == "" {
			return name
		}
		if name == a.Wrapper {
			return ""
		}
		return strings.TrimPrefix(name, a.Wrapper+"/")
	}
	var keep []entry
	implied := map[string]bool{}
	for _, e := range sc.es {
		p := strip(e.name)
		switch {
		case e.junk != "":
			a.Skipped = append(a.Skipped, Skipped{Path: e.name, Why: e.junk})
		case e.dir || p == "":
			// Directories come with their files; an empty one is reported below.
		case IsTemp(p):
			a.Skipped = append(a.Skipped, Skipped{Path: e.name, Why: "a temporary file an interrupted write left"})
		case !InLayout(p):
			a.Skipped = append(a.Skipped, Skipped{Path: e.name, Why: "not part of a DomainForge project (" + model.ProjectFile + ", " + model.GlossaryFile + ", " + model.RequirementsFile + ", contexts/, gen/)"})
		case strings.Count(p, "/") > MaxDepth:
			return nil, refuse(CodeTooLarge, fmt.Sprintf("entry %s is nested over %d directories deep", shown(e.name), MaxDepth), "")
		default:
			keep = append(keep, entry{f: e.f, name: p})
			for d := path.Dir(p); d != "."; d = path.Dir(d) {
				implied[strings.ToLower(d)] = true
			}
		}
	}
	for _, e := range sc.es {
		if p := strip(e.name); e.dir && e.junk == "" && p != "" && !implied[strings.ToLower(p)] {
			a.Skipped = append(a.Skipped, Skipped{Path: e.name + "/", Why: "an empty directory (directories come with their files)"})
		}
	}
	if n := len(keep) + len(implied); n > MaxEntries {
		return nil, refuse(CodeTooLarge, fmt.Sprintf("the project would have %d files and directories, over %d", n, MaxEntries), "")
	}
	return keep, nil
}

// readEntry decompresses one entry through a LimitReader: never more than
// MaxEntry bytes, and exactly as many as it declares.
func readEntry(f *zip.File) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, refuse(CodeNotZip, "entry "+shown(f.Name)+" does not open: "+err.Error(), notZipHint)
	}
	defer func() { _ = rc.Close() }()
	data, err := io.ReadAll(io.LimitReader(rc, MaxEntry+1))
	switch {
	case len(data) > MaxEntry:
		return nil, refuse(CodeTooLarge, fmt.Sprintf("entry %s is over %d MiB uncompressed", shown(f.Name), MaxEntry>>20), "")
	case err != nil:
		return nil, refuse(CodeNotZip, "entry "+shown(f.Name)+" is corrupt: "+err.Error(), notZipHint)
	case uint64(len(data)) != f.UncompressedSize64:
		return nil, refuse(CodeBadEntry, fmt.Sprintf("entry %s holds %d bytes but declares %d", shown(f.Name), len(data), f.UncompressedSize64), "")
	}
	return data, nil
}

// badName says what is wrong with an entry's name, or "".
func badName(name string) string {
	switch {
	case name == "":
		return "has an empty name"
	case len(name) > MaxPath:
		return fmt.Sprintf("has a name over %d bytes", MaxPath)
	case !utf8.ValidString(name):
		return "has a name that is not UTF-8"
	case strings.ContainsRune(name, '\\'):
		return "has a backslash in its name"
	case strings.HasPrefix(name, "/"):
		return "is an absolute path"
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return "has a control character in its name"
		}
	}
	segs := strings.Split(strings.TrimSuffix(name, "/"), "/")
	if len(segs) > MaxDepth+2 { // a wrapper and the file itself
		return fmt.Sprintf("is nested over %d directories deep", MaxDepth)
	}
	for _, s := range segs {
		switch {
		case s == "":
			return "has an empty path segment"
		case s == "." || s == "..":
			return "has a " + s + " path segment"
		case len(s) >= 2 && s[1] == ':' && (s[0] >= 'a' && s[0] <= 'z' || s[0] >= 'A' && s[0] <= 'Z'):
			return "has a drive letter"
		}
	}
	return ""
}

// countEntries counts the central directory's records itself, stopping
// past MaxEntries: zip.NewReader builds a record for every header it
// finds (whatever the end record declares) before it can be asked.
func countEntries(data []byte) error {
	notZip := func(why string) error { return refuse(CodeNotZip, "this is not a zip archive: "+why, notZipHint) }
	const eocdLen = 22
	if len(data) < eocdLen {
		return notZip("too short")
	}
	end := -1
	for i := len(data) - eocdLen; i >= 0 && i >= len(data)-eocdLen-0xffff; i-- {
		if bytes.Equal(data[i:i+4], []byte("PK\x05\x06")) {
			end = i
			break
		}
	}
	if end < 0 {
		return notZip("no end of central directory record")
	}
	le := binary.LittleEndian
	n := uint64(len(data))
	declared := uint64(le.Uint16(data[end+10:]))
	size := uint64(le.Uint32(data[end+12:]))
	offset := uint64(le.Uint32(data[end+16:]))
	dirEnd := uint64(end)
	if loc := end - 20; loc >= 0 && bytes.Equal(data[loc:loc+4], []byte("PK\x06\x07")) {
		at := le.Uint64(data[loc+8:])
		if at > n || n-at < 56 || !bytes.Equal(data[at:at+4], []byte("PK\x06\x06")) {
			return notZip("a broken zip64 end record")
		}
		declared, size, offset = le.Uint64(data[at+32:]), le.Uint64(data[at+40:]), le.Uint64(data[at+48:])
		dirEnd = at
	}
	if declared > MaxEntries {
		return refuse(CodeTooLarge, fmt.Sprintf("the archive declares %d entries, over %d", declared, MaxEntries), "")
	}
	isHeader := func(at uint64) bool {
		return at <= n && n-at >= 46 && bytes.Equal(data[at:at+4], []byte("PK\x01\x02")) // never at+46: it may wrap
	}
	at := offset
	if !isHeader(at) && size <= dirEnd {
		at = dirEnd - size // data before the archive (a self-extractor): the directory ends at the end record
	}
	if declared > 0 && !isHeader(at) {
		return notZip("the central directory is not where the end record says")
	}
	count := 0
	for isHeader(at) {
		if count++; count > MaxEntries {
			return refuse(CodeTooLarge, fmt.Sprintf("the archive has over %d entries", MaxEntries), "")
		}
		at += 46 + uint64(le.Uint16(data[at+28:])) + uint64(le.Uint16(data[at+30:])) + uint64(le.Uint16(data[at+32:]))
	}
	return nil
}

// Write writes the archive's files into dst, each created exclusively
// (WriteNew: nothing there is ever replaced), in path order. It is all or
// nothing: on any failure it removes every file it created and the
// directories it made, and returns import.write_failed (exit 4).
func Write(dst core.Files, a *Archive) error {
	var made []string
	for _, f := range a.Files {
		if err := dst.WriteNew(f.Path, f.Data); err != nil {
			for i := len(made) - 1; i >= 0; i-- {
				_ = dst.Remove(made[i])
			}
			removeDirs(dst, made)
			return &contract.Error{Exit: contract.ExitUnavailable, Err: err, Problems: []contract.Problem{{
				Code: CodeWriteFailed, Severity: contract.SeverityError, Location: f.Path,
				Message: "writing " + shown(f.Path) + " failed (" + err.Error() + "), so nothing was imported",
			}}}
		}
		made = append(made, f.Path)
	}
	return nil
}

// removeDirs removes the now empty directories above the paths, deepest
// first; one that is not empty (or not there) stays.
func removeDirs(dst core.Files, paths []string) {
	seen := map[string]bool{}
	var dirs []string
	for _, p := range paths {
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			if !seen[d] {
				seen[d] = true
				dirs = append(dirs, d)
			}
		}
	}
	slices.SortFunc(dirs, func(x, y string) int { return strings.Count(y, "/") - strings.Count(x, "/") })
	for _, d := range dirs {
		_ = dst.Remove(d)
	}
}
