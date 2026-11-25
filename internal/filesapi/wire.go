// Package filesapi is the playground's files API (docs/playground.md,
// Disk projects; docs/contract.md, Files API): Handler serves the project
// directories domainforge serve --project names, and store.HTTPBackend is
// the engine's client of it. This file is the wire, plain Go (the
// browser build's HTTPBackend imports it); the handler and its walk are
// native (os.Root). It never imports store or bundle (bundle imports
// store, which imports this package).
//
// The reads are GET /, tree (conditional) and stamp; the writes are
// begin, write, rename, remove and end, under a write lease per project
// (docs/specs/DiskProjects.tla models them).
package filesapi

import (
	"regexp"
	"strings"
	"time"
)

// Paths under the API's base (/api/files); {id} is a project's id.
const (
	PathList   = "/"
	PathTree   = "/{id}/tree"
	PathStamp  = "/{id}/stamp"
	PathSizes  = "/{id}/sizes"
	PathBegin  = "/{id}/begin"
	PathWrite  = "/{id}/write"
	PathRename = "/{id}/rename"
	PathRemove = "/{id}/remove"
	PathEnd    = "/{id}/end"
	// PathImport and PathImportStamp read an import of a served project,
	// named by its entry's path (?path=, as domainforge.yaml writes it):
	// its model files' tree and its stamp (slice C; read-only, never
	// under a lease).
	PathImport      = "/{id}/import"
	PathImportStamp = "/{id}/import/stamp"
)

// ImportQuery is the query parameter naming an import's path.
const ImportQuery = "path"

// ImportScope are the names an import's tree walks at its root: what
// model.Load reads (domainforge.yaml, the glossary and requirements as a
// file or shards, contexts/), nothing else of the imported directory
// (docs/project-federation.md, Who allows the read, step 5).
var ImportScope = map[string]bool{
	"domainforge.yaml": true, "glossary.yaml": true, "glossary": true,
	"requirements.yaml": true, "requirements": true, "contexts": true,
}

// Headers.
const (
	// ExitHeader carries the exit code, as the schema API's does.
	ExitHeader = "X-Domainforge-Exit"
	// TokenHeader carries the launch's token on every call.
	TokenHeader = "X-Domainforge-Token"
	// LeaseHeader carries the write lease on a tree or stamp its own
	// command asks for: a command never waits for its own lease.
	LeaseHeader = "X-Domainforge-Lease"
)

// Problem codes the files API emits (contract.md, Files API).
const (
	CodeUnauthorized = "files.unauthorized" // no token, or not this launch's (exit 2, HTTP 401)
	CodeNotFound     = "files.not_found"    // no served project has that id (exit 3)
	CodeUnavailable  = "files.unavailable"  // serve did not answer in time, or not with an envelope; or its generic answer to a bug (exit 4)
	CodeBadPath      = "files.bad_path"     // not a clean relative path, or not one this call may name (exit 2)
	CodeTooLarge     = "files.too_large"    // a write's body, or a lease's writes, over its cap (exit 2, HTTP 413)
	CodeLink         = "files.link"         // a write at, or a path through, a symbolic link (exit 5)
	CodeChanged      = "files.changed"      // a precondition failed: the disk is not what the command read (exit 5)
	CodeBusy         = "files.busy"         // another command holds the project's write lease (exit 5)
	CodeLeaseLost    = "files.lease_lost"   // the call's lease is not the project's live one (exit 5)
)

// Caps (docs/playground.md, Guards). Over the entry, depth or tree cap is
// project.too_large; a file over MaxFile is skipped, not a refusal.
const (
	MaxEntries = 10000    // files, directories, links and skipped names together
	MaxDepth   = 32       // directories along a path
	MaxFile    = 16 << 20 // bytes of one file read (bundle.MaxEntry)
	MaxTree    = 64 << 20 // bytes of every file read, together
	MaxBody    = 64 << 10 // bytes of any request body but a write's
	// MaxWriteBody is a write's body: a file of MaxFile bytes as base64,
	// with its envelope.
	MaxWriteBody = 24 << 20
	// MaxPath is the bytes of a path a write call names.
	MaxPath = 4096
	// MaxLeaseCreates and MaxLeaseBytes bound what one lease writes: the
	// files it creates and their bytes together (files.too_large).
	MaxLeaseCreates = MaxEntries
	MaxLeaseBytes   = MaxTree
	MaxConcurrent   = 16  // requests in flight; more is 503 api.busy
	MaxStamp        = 128 // bytes of a stamp
	// MaxResponse is what a client reads of one response: a 64 MiB tree
	// as base64 with its envelope.
	MaxResponse = 96 << 20
	// MaxNames is the bytes every listed path and link target may take in
	// a tree's reply, JSON-encoded (quotes and escapes counted): over it
	// is project.too_large, so a legal tree's reply always fits
	// MaxResponse (base64 of MaxTree, MaxEntries entries of at most
	// EntryOverhead bytes besides their names, and EnvelopeSlack).
	MaxNames = 8 << 20
	// EntryOverhead bounds what one entry adds to a reply besides its
	// path, a link's target and a file's base64: its keys, a file's size,
	// hash and time, base64's padding, the commas (TestReplyBudget).
	EntryOverhead = 192
	// EnvelopeSlack bounds the reply's envelope and the tree's fixed
	// fields (its name, the stamp).
	EnvelopeSlack = 64 << 10
)

// Deadlines: a walk of the whole tree (tree, stamp, begin) and any other
// call. A tree's reply is written under a deadline of its own, after the
// walk's.
const (
	WalkTimeout      = 30 * time.Second
	CallTimeout      = 10 * time.Second
	TreeWriteTimeout = 30 * time.Second
	// LeaseTTL is a write lease's life, renewed by each call carrying it.
	LeaseTTL = 30 * time.Second
	// LeaseWait is how long a tree or stamp waits for another command's
	// lease before it is files.busy.
	LeaseWait = 10 * time.Second
	// ClientSlack is what a client adds to a call's deadline for the trip.
	ClientSlack = 5 * time.Second
)

// IDLen is the length of a project's id: the first 16 hex digits of the
// SHA-256 of its real path.
const IDLen = 16

var idPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// ValidID reports whether id is a project id's shape.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// Project statuses in the list.
const (
	StatusOK         = "ok"
	StatusIncomplete = "incomplete" // no domainforge.yaml: it does not open
	StatusMissing    = "missing"    // the directory no longer opens
)

// ListOut is GET /'s data.
type ListOut struct {
	Projects []ProjectWire `json:"projects"`
}

// ProjectWire is one served project: never a path.
type ProjectWire struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Files  int    `json:"files"` // the files a tree would read
	Bytes  int64  `json:"bytes"` // their bytes together
}

// Skipped entries' kinds on the wire.
const (
	KindFile  = "file"
	KindDir   = "dir"
	KindOther = "other"
)

// TreeOut is GET /{id}/tree's data. Name is the project's name (its
// domainforge.yaml's, else the directory's base name), so a message the
// engine words can name it, never a path.
type TreeOut struct {
	Name            string        `json:"name"`
	Files           []FileWire    `json:"files"`
	Dirs            []string      `json:"dirs"`
	Links           []LinkWire    `json:"links"`
	Skipped         []SkippedWire `json:"skipped"`
	CaseInsensitive bool          `json:"case_insensitive"`
	Stamp           string        `json:"stamp"`
}

// FileWire is a file read whole; Data is base64 on the wire.
type FileWire struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Data   []byte `json:"data"`
	// MTime is the file's modification time, Unix nanoseconds: shown
	// (project show's generation time), never in the stamp.
	MTime int64 `json:"mtime_ns"`
}

// LinkWire is a symbolic link, never read or followed.
type LinkWire struct {
	Path   string `json:"path"`
	Target string `json:"target"`
}

// SkippedWire is an entry listed and never read.
type SkippedWire struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
	Size int64  `json:"size"`
	Why  string `json:"why"`
}

// StampOut is GET /{id}/stamp's data.
// SizesOut is GET /{id}/sizes's data: the files a tree would read and
// their sizes, from a walk that reads nothing (the list's walk), sorted by
// path. The Projects workspace lists a project's files with it, never
// downloading a tree for that.
type SizesOut struct {
	Files []SizeWire `json:"files"`
}

// SizeWire is one file's path and size.
type SizeWire struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type StampOut struct {
	Stamp string `json:"stamp"`
}

// BeginIn is POST /{id}/begin's body: the stamp of the tree the command
// loaded.
type BeginIn struct {
	Stamp string `json:"stamp"`
}

// BeginOut is begin's data: the lease every write call then carries.
type BeginOut struct {
	Lease string `json:"lease"`
	TTLms int64  `json:"ttl_ms"`
}

// WriteIn is POST /{id}/write's body: an exclusive create of a temp file
// (model.WriteTemp's name), its parent directories made.
type WriteIn struct {
	Path  string `json:"path"`
	Data  []byte `json:"data"`
	Lease string `json:"lease"`
}

// WriteOut is write's data: the SHA-256 of what was written.
type WriteOut struct {
	SHA256 string `json:"sha256"`
}

// RenameIn is POST /{id}/rename's body: From a temp file this lease
// wrote, holding IfMatch; To holding ToIfMatch, or absent with
// ToIfAbsent.
type RenameIn struct {
	From       string `json:"from"`
	To         string `json:"to"`
	IfMatch    string `json:"if_match"`
	ToIfMatch  string `json:"to_if_match,omitempty"`
	ToIfAbsent bool   `json:"to_if_absent,omitempty"`
	Lease      string `json:"lease"`
}

// RenameOut is rename's data: the target's path as the disk spells it
// after the rename (a disk that folds case may leave another spelling).
type RenameOut struct {
	Path string `json:"path"`
}

// RemoveIn is POST /{id}/remove's body: a file holding IfMatch, or with
// Dir an empty directory.
type RemoveIn struct {
	Path    string `json:"path"`
	IfMatch string `json:"if_match,omitempty"`
	Dir     bool   `json:"dir,omitempty"`
	Lease   string `json:"lease"`
}

// EndIn is POST /{id}/end's body.
type EndIn struct {
	Lease string `json:"lease"`
}

// Empty is the data of a call that answers success alone.
type Empty struct{}

// TempTarget is the file a temp file's name (.<base>.<16 hex>.tmp) is
// written for, beside it; a name that is not a temp's is itself.
func TempTarget(name string) string {
	dir, base := "", name
	if i := strings.LastIndexByte(name, '/'); i >= 0 {
		dir, base = name[:i+1], name[i+1:]
	}
	if !temp.MatchString(base) {
		return name
	}
	return dir + base[1:len(base)-len(".0123456789abcdef.tmp")]
}

// Why a skipped entry was not read.
const (
	WhyDotFile    = "dot file"
	WhyDotDir     = "dot directory"
	WhyModules    = "node_modules"
	WhyIrregular  = "not a regular file"
	WhyOversized  = "over 16 MiB"
	WhyBadName    = "name not valid UTF-8" // its path is listed escaped (EscapeName)
	ManifestPath  = "gen/.manifest"        // the one dot file read
	gitName       = ".git"
	modulesName   = "node_modules"
	tempPatternRE = `^\..+\.[0-9a-f]{16}\.tmp$`
)

// temp matches model.WriteTemp's names, .<base>.<16 hex>.tmp (bundle.IsTemp's
// pattern: bundle imports store, which imports this package, so it is
// repeated here; a test checks the two agree).
var temp = regexp.MustCompile(tempPatternRE)

// IsTemp reports whether a slash path's base is a temp file's name.
func IsTemp(name string) bool {
	base := name
	for i := len(name) - 1; i >= 0; i-- {
		if name[i] == '/' {
			base = name[i+1:]
			break
		}
	}
	return temp.MatchString(base)
}
