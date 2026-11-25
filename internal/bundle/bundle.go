// Package bundle is the playground's zip export and import (docs/playground.md,
// Zip export and import): a project's files as one
// deterministic zip, and a zip read back into a new project under caps
// checked before anything is extracted. It is plain Go over fs.FS and
// core.Files, so it builds for js (cmd/domainforge/main_js.go wires it to
// the worker) and is tested natively.
package bundle

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// Caps on an imported archive. Entries and depth are the browser store's
// (an imported project must open: the store counts the directories a file
// implies as entries too), the total its byte cap.
const (
	MaxEntries = store.MaxBrowserEntries // entries in the archive, and files plus implied directories imported
	MaxTotal   = store.MaxBrowserBytes   // bytes uncompressed, all entries together
	// MaxEntry is one file of the archive; it equals core.MaxDocumentBytes
	// (an apply document) but is a different limit: an entry is any project
	// or generated file, not a document.
	MaxEntry   = 16 << 20              // bytes uncompressed, one entry
	MaxDepth   = store.MaxBrowserDepth // directories along an imported path
	MaxPath    = gen.MaxPath           // bytes in one entry's name (what file systems take, as for gen's output)
	MaxSegment = gen.MaxSegment        // bytes in one segment of an imported path
	// MaxArchive bounds the archive itself before it is parsed: the
	// entries' bytes (stored, at worst) plus room for their headers.
	MaxArchive = MaxTotal + 16<<20
)

// Problem codes (docs/contract.md, Browser playground).
const (
	CodeNotZip      = "bundle.not_zip"      // not a zip archive, or one this reader refuses (exit 2)
	CodeTooLarge    = "bundle.too_large"    // over a cap (exit 2)
	CodeBadName     = "bundle.bad_name"     // an entry's name is unsafe, or not one a project file can have on every disk (exit 2)
	CodeBadEntry    = "bundle.bad_entry"    // a link, a device, an encrypted entry or an unknown compression (exit 2)
	CodeDuplicate   = "bundle.duplicate"    // two entries name one path, ignoring case, or a file is also a directory (exit 2)
	CodeNotProject  = "bundle.not_project"  // no domainforge.yaml at the top, or in one folder at the top (exit 2)
	CodeWriteFailed = "bundle.write_failed" // a file could not be written; what was written is removed (exit 4)
	CodeExportName  = "bundle.unexportable" // a project file an import would refuse, so it is not exported (exit 2)
)

// temp matches model.WriteTemp's names: .<base>.<16 hex>.tmp.
var temp = regexp.MustCompile(`^\..+\.[0-9a-f]{16}\.tmp$`)

// IsTemp reports whether name (a slash path) is a temporary file an
// interrupted write left.
func IsTemp(name string) bool { return temp.MatchString(path.Base(name)) }

// InLayout reports whether a project-relative slash path is one of a
// DomainForge project's files: domainforge.yaml, the glossary, the
// requirements (and their shards), anything under contexts/ or gen/, never a temporary file.
// Export and import share it, so they cannot drift.
func InLayout(name string) bool {
	if name == "" || IsTemp(name) {
		return false
	}
	switch name {
	case model.ProjectFile, model.GlossaryFile, model.RequirementsFile:
		return true
	}
	if model.IsModelPath(name) { // a shard: glossary/<name>.yaml, requirements/<name>.yaml
		return true
	}
	return strings.HasPrefix(name, model.ContextsDir+"/") || strings.HasPrefix(name, genDir+"/")
}

const genDir = "gen"

// Skipper is an FS that lists entries it never reads: a disk project's dot
// entries, node_modules, oversized and irregular files (store.Browser over
// a disk; docs/playground.md, Disk projects). They are seen, never read.
type Skipper interface {
	Skipped(name string) bool
}

// seen is a skipped entry: its path, whether it is a directory, its size.
type seen struct {
	path string
	dir  bool
	size int64
}

// files lists every regular file under fsys, sorted, and (when fsys is a
// Skipper) the skipped entries apart: never read, a skipped directory
// never walked.
func files(fsys fs.FS) ([]string, []seen, error) {
	var out []string
	var skipped []seen
	sk, _ := fsys.(Skipper)
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p != "." && sk != nil && sk.Skipped(p) {
			e := seen{path: p, dir: d.IsDir()}
			if !e.dir {
				if info, err := d.Info(); err == nil {
					e.size = info.Size()
				}
			}
			skipped = append(skipped, e)
			if e.dir {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() {
			out = append(out, p)
		}
		return nil
	})
	slices.Sort(out)
	slices.SortFunc(skipped, func(a, b seen) int { return strings.Compare(a.path, b.path) })
	return out, skipped, err
}

// Fingerprint is a hash of every file under fsys but the temporary ones
// (path, size and bytes, in path order): the playground's stamp of what a
// dry run saw, which the write after it must still find (gen.changed_since_dry_run).
// A skipped entry (a Skipper's) counts by its path and size, a skipped
// directory by its path alone, as the disk's stamp counts them: never read.
func Fingerprint(fsys fs.FS) (string, error) {
	names, skipped, err := files(fsys)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	for _, e := range skipped {
		h.Write([]byte("skipped\x00" + e.path + "\x00"))
		if !e.dir {
			h.Write([]byte(strconv.FormatInt(e.size, 10)))
		}
		h.Write([]byte{0})
	}
	for _, n := range names {
		if IsTemp(n) {
			continue
		}
		data, err := fs.ReadFile(fsys, n)
		if err != nil {
			return "", err
		}
		h.Write([]byte(n))
		h.Write([]byte{0})
		h.Write([]byte(strconv.Itoa(len(data))))
		h.Write([]byte{0})
		h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// manifestFiles are the files gen/.manifest lists (vetted by
// gen.ReadManifest: never outside the project) and the manifest itself.
func manifestFiles(fsys fs.FS) map[string]bool {
	out := map[string]bool{}
	if m := gen.ReadManifest(fsys); m != nil {
		for _, e := range m.Files {
			out[e.Path] = true
		}
	}
	if _, err := fs.Stat(fsys, gen.ManifestFile); err == nil {
		out[gen.ManifestFile] = true
	}
	return out
}

// reserved are Windows' device names: a file named one (with any
// extension) cannot be made there.
var reserved = map[string]bool{"con": true, "prn": true, "aux": true, "nul": true,
	"com1": true, "com2": true, "com3": true, "com4": true, "com5": true, "com6": true, "com7": true, "com8": true, "com9": true,
	"lpt1": true, "lpt2": true, "lpt3": true, "lpt4": true, "lpt5": true, "lpt6": true, "lpt7": true, "lpt8": true, "lpt9": true}

// ProjectName says what keeps a project-relative path from being a file a
// DomainForge project has on every disk ("" when nothing does): printable
// ASCII only (DomainForge's own paths are: model files are kebab-case,
// generated ones come from ASCII identifiers), segments of at most
// MaxSegment bytes, no ':' and no segment ending in a dot or a space, no
// Windows device name (CON, PRN, AUX, NUL, COM1-9, LPT1-9, with any
// extension), and the common path rules (model.CleanRelPath, as badName:
// no backslash, no empty, . or .. segment, at most MaxPath bytes). Export
// and import both apply it, so every export imports.
func ProjectName(p string) string {
	for i := 0; i < len(p); i++ {
		if c := p[i]; c < 0x20 || c > 0x7e {
			return "has a character other than printable ASCII in its name"
		}
	}
	if strings.ContainsRune(p, ':') {
		return "has a ':' in its name"
	}
	for _, seg := range strings.Split(p, "/") {
		switch {
		case len(seg) > MaxSegment:
			return fmt.Sprintf("has a name segment over %d bytes", MaxSegment)
		case strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, " "):
			return "has a name segment ending in a dot or a space"
		}
		base, _, _ := strings.Cut(strings.ToLower(seg), ".")
		if reserved[strings.TrimRight(base, " ")] {
			return "has a name segment that is a Windows device name (" + seg + ")"
		}
	}
	// And the rules every entry name has (badName's), so a file an import
	// refuses never exports.
	return pathMessage(model.CleanRelPath(p, false).First())
}

// spellings refuses two spellings of one directory, ignoring case
// (contexts/Ordering/a and contexts/ordering/b): on a case-insensitive
// disk they are one directory. It returns the two, or "".
func spellings(paths []string) (string, string) {
	seen := map[string]string{}
	for _, p := range paths {
		for d := path.Dir(p); d != "."; d = path.Dir(d) {
			k := strings.ToLower(d)
			if prev, ok := seen[k]; ok && prev != d {
				return prev, d
			}
			seen[k] = d
		}
	}
	return "", ""
}
