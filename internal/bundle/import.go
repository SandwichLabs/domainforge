package bundle

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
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
// invalid bytes reach the page) and cut at 120 bytes (textsafe.Echo).
func shown(name string) string { return textsafe.Echo(name, 120) }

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
	vouched, err := sc.vouched(a.Wrapper)
	if err != nil {
		return nil, err
	}
	keep, err := sc.pick(a, vouched)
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
		if e.sha != "" {
			if h := sha256.Sum256(data); hex.EncodeToString(h[:]) != e.sha {
				a.Skipped = append(a.Skipped, Skipped{Path: e.f.Name, Why: "outside the project layout, and not the bytes " + gen.ManifestFile + " lists for it"})
				continue
			}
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
	sha  string // a file outside the layout gen/.manifest vouches for: its hash there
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
			return nil, refuse(CodeBadName, "entry "+shown(f.Name)+" "+msg, "")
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

// vouched reads the archive's own gen/.manifest (vetted by gen, as a
// clone's is: every path one a target could write, never a model file)
// and returns the files it lists outside the layout, with their hashes.
func (sc *scanned) vouched(wrapper string) (map[string]string, error) {
	out := map[string]string{}
	want := path.Join(wrapper, gen.ManifestFile)
	for _, e := range sc.es {
		if e.dir || e.junk != "" || e.name != want {
			continue
		}
		data, err := readEntry(e.f)
		if err != nil {
			return nil, err
		}
		if m := gen.ReadManifest(model.MapFS(map[string][]byte{gen.ManifestFile: data})); m != nil {
			for _, me := range m.Files {
				if !InLayout(me.Path) {
					out[me.Path] = me.SHA256
				}
			}
		}
	}
	return out, nil
}

// pick chooses the files to import (without the wrapper) and records the
// entries left out in a.Skipped.
func (sc *scanned) pick(a *Archive, vouched map[string]string) ([]entry, error) {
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
		case !InLayout(p) && vouched[p] == "" && badShard(p):
			a.Skipped = append(a.Skipped, Skipped{Path: e.name, Why: "not a shard name (lower-case letters, digits and hyphens before .yaml, at most 64): validate reports it as " + model.CodeLayoutBadName + " and does not read it; rename it"})
		case !InLayout(p) && vouched[p] == "":
			a.Skipped = append(a.Skipped, Skipped{Path: e.name, Why: "not part of a DomainForge project (" + model.ProjectFile + ", " + model.GlossaryFile + ", " + model.RequirementsFile + ", contexts/, gen/, or a generated file " + gen.ManifestFile + " lists)"})
		case strings.Count(p, "/") > MaxDepth:
			return nil, refuse(CodeTooLarge, fmt.Sprintf("entry %s is nested over %d directories deep", shown(e.name), MaxDepth), "")
		default:
			if msg := ProjectName(p); msg != "" {
				return nil, refuse(CodeBadName, "entry "+shown(e.name)+" "+msg, "a project file's name is printable ASCII, as DomainForge writes them")
			}
			ke := entry{f: e.f, name: p}
			if !InLayout(p) {
				ke.sha = vouched[p]
			}
			keep = append(keep, ke)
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
	names := make([]string, len(keep))
	for i, e := range keep {
		names[i] = e.name
	}
	if x, y := spellings(names); x != "" {
		return nil, refuse(CodeDuplicate, "directories "+shown(x)+" and "+shown(y)+" are one directory ignoring case", "")
	}
	if n := len(keep) + len(implied); n > MaxEntries {
		return nil, refuse(CodeTooLarge, fmt.Sprintf("the project would have %d files and directories, over %d", n, MaxEntries), "")
	}
	return keep, nil
}

// badShard reports a file directly in glossary/ or requirements/ that
// ends in .yaml or .yml in any case but is not a shard's name (the files
// validate reports as model.layout_bad_name); a name starting with . is
// not one (model.layout_ignored).
func badShard(p string) bool {
	dir, file := path.Split(p)
	if dir != model.GlossaryDir+"/" && dir != model.RequirementsDir+"/" || strings.HasPrefix(file, ".") {
		return false
	}
	low := strings.ToLower(file)
	return strings.HasSuffix(low, ".yaml") || strings.HasSuffix(low, ".yml")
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

// badName says what is wrong with an entry's name, or "": the common
// path rules (model.CleanRelPath; a directory entry's trailing / allowed),
// and at most MaxDepth directories under a wrapper.
func badName(name string) string {
	f := model.CleanRelPath(name, true).First()
	if f != model.PathOK && !f.Segment() {
		return pathMessage(f)
	}
	if segs := strings.Split(strings.TrimSuffix(name, "/"), "/"); len(segs) > MaxDepth+2 { // a wrapper and the file itself
		return fmt.Sprintf("is nested over %d directories deep", MaxDepth)
	}
	return pathMessage(f)
}

// pathMessage is a CleanRelPath fault as an import or export message
// says it ("" for none).
func pathMessage(f model.PathFault) string {
	switch f {
	case model.PathEmpty:
		return "has an empty name"
	case model.PathTooLong:
		return fmt.Sprintf("has a name over %d bytes", MaxPath)
	case model.PathNotUTF8:
		return "has a name that is not UTF-8"
	case model.PathBackslash:
		return "has a backslash in its name"
	case model.PathAbsolute:
		return "is an absolute path"
	case model.PathControl:
		return "has a control character in its name"
	case model.PathEmptySegment:
		return "has an empty path segment"
	case model.PathDot:
		return "has a . path segment"
	case model.PathDotDot:
		return "has a .. path segment"
	case model.PathDrive:
		return "has a drive letter"
	}
	return ""
}

// countEntries counts the central directory's records itself, stopping
// past MaxEntries: zip.NewReader builds a record for every header it
// finds (whatever the end record declares) before it can be asked. It
// finds the directory exactly as archive/zip's readDirectoryEnd does (the
// end record in the last 1 KiB, then 65 KiB; the zip64 locator only when
// the end record has a sentinel and the locator names disk 0 of 1; the
// same base offset), reads the headers as its reader does (each one whole,
// until one is not a header), and refuses an archive whose headers do not
// fill exactly the size and count its end record states: then the reader
// sees the very headers counted here.
func countEntries(data []byte) error {
	records, dirSize, dirOffset, dirEnd, err := directoryEnd(data)
	if err != nil {
		return err
	}
	if records > MaxEntries {
		return refuse(CodeTooLarge, fmt.Sprintf("the archive declares %d entries, over %d", records, MaxEntries), "")
	}
	const maxInt64 = 1<<63 - 1
	size := int64(len(data))
	if dirSize > maxInt64 || dirOffset > maxInt64 || dirSize > uint64(dirEnd) {
		return notZip("the central directory is not where the end record says")
	}
	start := dirEnd - int64(dirSize) // the base offset plus the directory's offset
	if start >= size {
		return notZip("the central directory is not where the end record says")
	}
	if base := start - int64(dirOffset); base > 0 && headerLen(data, int64(dirOffset)) > 0 {
		start = int64(dirOffset) // archive/zip's fallback to a base offset of 0
	}
	count, at := uint64(0), start
	for n := headerLen(data, at); n > 0; n = headerLen(data, at) {
		if count++; count > MaxEntries {
			return refuse(CodeTooLarge, fmt.Sprintf("the archive has over %d entries", MaxEntries), "")
		}
		at += n
	}
	if count != records || uint64(at-start) != dirSize {
		return notZip(fmt.Sprintf("its central directory holds %d entries in %d bytes, but its end record says %d in %d", count, at-start, records, dirSize))
	}
	return nil
}

func notZip(why string) error {
	return refuse(CodeNotZip, "this is not a zip archive: "+why, notZipHint)
}

// directoryEnd reads the end of central directory record as
// archive/zip's readDirectoryEnd does: the record in the last 1 KiB, then
// 65 KiB; the zip64 record only when the classic one has a sentinel and
// the locator names disk 0 of 1 disk. It returns the entry count, the
// directory's size and offset, and where the record (or the zip64 one)
// starts.
func directoryEnd(data []byte) (records, dirSize, dirOffset uint64, dirEnd int64, err error) {
	le := binary.LittleEndian
	size := int64(len(data))
	const loc64Len, end64Len = 20, 56
	end := int64(-1)
	for i, bLen := range []int64{1024, 65 * 1024} {
		bLen = min(bLen, size)
		if p := findEnd(data[size-bLen:]); p >= 0 {
			end = size - bLen + p
			break
		}
		if i == 1 || bLen == size {
			return 0, 0, 0, 0, notZip("no end of central directory record")
		}
	}
	b := data[end+4:]
	records, dirSize, dirOffset = uint64(le.Uint16(b[6:])), uint64(le.Uint32(b[8:])), uint64(le.Uint32(b[12:]))
	if int(le.Uint16(b[16:])) > len(b)-18 {
		return 0, 0, 0, 0, notZip("an invalid comment length")
	}
	dirEnd = end
	if records != 0xffff && dirSize != 0xffffffff && dirOffset != 0xffffffff {
		return records, dirSize, dirOffset, dirEnd, nil
	}
	loc := end - loc64Len
	if loc < 0 || !bytes.Equal(data[loc:loc+4], []byte("PK\x06\x07")) || le.Uint32(data[loc+4:]) != 0 || le.Uint32(data[loc+16:]) != 1 {
		return records, dirSize, dirOffset, dirEnd, nil // not a zip64 file: the classic record's values
	}
	p := le.Uint64(data[loc+8:])
	if p > uint64(size) || uint64(size)-p < end64Len || !bytes.Equal(data[p:p+4], []byte("PK\x06\x06")) {
		return 0, 0, 0, 0, notZip("a broken zip64 end record")
	}
	return le.Uint64(data[p+32:]), le.Uint64(data[p+40:]), le.Uint64(data[p+48:]), int64(p), nil
}

// headerLen is the length of the whole central directory header at off,
// or 0 when there is none (as readDirectoryHeader: whole, or not one).
func headerLen(data []byte, off int64) int64 {
	const hdrLen = 46
	le := binary.LittleEndian
	size := int64(len(data))
	if off < 0 || off > size || size-off < hdrLen || !bytes.Equal(data[off:off+4], []byte("PK\x01\x02")) {
		return 0
	}
	n := hdrLen + int64(le.Uint16(data[off+28:])) + int64(le.Uint16(data[off+30:])) + int64(le.Uint16(data[off+32:]))
	if size-off < n {
		return 0
	}
	return n
}

// findEnd is archive/zip's findSignatureInBlock: the last end record in b
// whose comment fits, else -1.
func findEnd(b []byte) int64 {
	for i := len(b) - 22; i >= 0; i-- {
		if b[i] == 'P' && b[i+1] == 'K' && b[i+2] == 0x05 && b[i+3] == 0x06 {
			if n := int(b[i+20]) | int(b[i+21])<<8; n+22+i > len(b) {
				return -1 // a truncated comment
			}
			return int64(i)
		}
	}
	return -1
}

// Write writes the archive's files into dst, each created exclusively
// (WriteNew: nothing there is ever replaced), in path order. It is all or
// nothing: on any failure it removes every file it created and the
// directories it made, and returns bundle.write_failed (exit 4).
func Write(dst core.Files, a *Archive) error {
	var made []string
	// domainforge.yaml last: a project directory without it is not a
	// project (the playground's picker leaves it out).
	files := slices.Clone(a.Files)
	slices.SortStableFunc(files, func(x, y File) int {
		return boolCmp(x.Path == model.ProjectFile, y.Path == model.ProjectFile)
	})
	for _, f := range files {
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

func boolCmp(x, y bool) int {
	switch {
	case x == y:
		return 0
	case x:
		return 1
	}
	return -1
}

// removeDirs removes the now empty directories above the paths, deepest
// first (model.RemoveEmptyDirs: a link, or one that is not empty or not
// there, stays); best effort, after a failed write.
func removeDirs(dst core.Files, paths []string) {
	_, _ = model.RemoveEmptyDirs(dst, model.ParentDirs(paths, "."))
}
