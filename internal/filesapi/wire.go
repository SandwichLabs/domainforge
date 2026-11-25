// Package filesapi is the playground's files API (docs/playground.md,
// Disk projects; docs/contract.md, Files API): Handler serves the project
// directories domainforge serve --project names, and store.HTTPBackend is
// the engine's client of it. This file is the wire, plain Go (the
// browser build's HTTPBackend imports it); the handler and its walk are
// native (os.Root). It never imports store or bundle (bundle imports
// store, which imports this package).
//
// A1 (this slice) is read-only: GET /, tree (conditional) and stamp. The
// write calls (begin, write, rename, remove, end) are A2 and not mounted.
package filesapi

import (
	"regexp"
	"time"
)

// Paths under the API's base (/api/files); {id} is a project's id.
const (
	PathList  = "/"
	PathTree  = "/{id}/tree"
	PathStamp = "/{id}/stamp"
)

// Headers.
const (
	// ExitHeader carries the exit code, as the schema API's does.
	ExitHeader = "X-Domainforge-Exit"
	// TokenHeader carries the launch's token on every call.
	TokenHeader = "X-Domainforge-Token"
)

// Problem codes the files API emits in A1 (contract.md, Files API).
const (
	CodeUnauthorized = "files.unauthorized" // no token, or not this launch's (exit 2, HTTP 401)
	CodeNotFound     = "files.not_found"    // no served project has that id (exit 3)
	CodeUnavailable  = "files.unavailable"  // serve did not answer in time, or not with an envelope; or its generic answer to a bug (exit 4)
)

// Caps (docs/playground.md, Guards). Over the entry, depth or tree cap is
// project.too_large; a file over MaxFile is skipped, not a refusal.
const (
	MaxEntries    = 10000    // files, directories, links and skipped names together
	MaxDepth      = 32       // directories along a path
	MaxFile       = 16 << 20 // bytes of one file read (bundle.MaxEntry)
	MaxTree       = 64 << 20 // bytes of every file read, together
	MaxBody       = 64 << 10 // bytes of any request body but a write's (A2)
	MaxConcurrent = 16       // requests in flight; more is 503 api.busy
	MaxStamp      = 128      // bytes of a stamp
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

// Deadlines: a walk of the whole tree (tree, stamp) and any other call.
const (
	WalkTimeout = 30 * time.Second
	CallTimeout = 10 * time.Second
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
type StampOut struct {
	Stamp string `json:"stamp"`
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
