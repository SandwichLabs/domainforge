//go:build !js

package filesapi

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// CodeBadProject and CodeRemoteFiles are serve's refusals of --project
// (contract.md, Problems: serve).
const (
	CodeBadProject  = "serve.bad_project"
	CodeRemoteFiles = "serve.remote_files"
)

// RemoteFiles refuses --project with --allow-remote (exit 2).
func RemoteFiles() error {
	return contract.Fail(contract.ExitUsage, CodeRemoteFiles,
		"--project serves files on loopback only, so it cannot be used with --allow-remote",
		"domainforge serve --project DIR (without --allow-remote)")
}

func badProject(dir, why string) error {
	return contract.Fail(contract.ExitUsage, CodeBadProject, "--project "+dir+" "+why,
		"name each project directory once, none inside another, never / or your home directory or one that holds it")
}

// Prober says whether a project's filesystem folds case (ProbeFold, or a
// test's fake).
type Prober func(root *os.Root) bool

// Roots are what OpenProjects needs besides the directories: the home
// directory to refuse ("" when there is none) and the case probe (nil:
// ProbeFold).
type Roots struct {
	Home  string
	Probe Prober
	// Respell, when set (tests only), runs after each rename with the
	// target's path: a test's stand-in, on a disk that does not fold case,
	// for one that leaves the target under another spelling (it renames
	// the file to that spelling), so the answer's read-back is tested.
	Respell func(root *os.Root, to string)
	// LeaseTTL, when set (tests only), stands in for LeaseTTL.
	LeaseTTL time.Duration
	// realPath resolves a directory (nil: realPath); a test's stands in
	// for a disk where two spellings of one directory both resolve.
	realPath func(string) string
}

// OpenProjects resolves each directory once (its real path), refuses what
// serve must not serve (not a directory, the same one twice, one inside
// another, /, the home directory and any directory around it), opens each
// as an os.Root and probes whether it folds case. Directories are
// compared by os.SameFile, never by their spelling, so two spellings of
// one directory on a disk that folds case are one. The id is the first 16
// hex digits of the SHA-256 of the real path; two with one id are refused.
func OpenProjects(dirs []string, o Roots) ([]*Project, error) {
	probe := o.Probe
	if probe == nil {
		probe = ProbeFold
	}
	resolve := o.realPath
	if resolve == nil {
		resolve = realPath
	}
	var home os.FileInfo
	homeDir := ""
	if o.Home != "" {
		homeDir = resolve(o.Home)
		home, _ = os.Stat(homeDir)
	}
	var out []*Project
	fail := func(d, why string) ([]*Project, error) {
		for _, p := range out {
			_ = p.Close()
		}
		return nil, badProject(d, why)
	}
	for _, d := range dirs {
		real := resolve(d)
		info, err := os.Stat(real)
		switch {
		case err != nil:
			return fail(d, "does not exist or cannot be read")
		case !info.IsDir():
			return fail(d, "is not a directory")
		case real == filepath.VolumeName(real)+string(filepath.Separator) || isFSRoot(real, info):
			return fail(d, "is the root of the filesystem")
		case home != nil && os.SameFile(info, home):
			return fail(d, "is your home directory")
		case home != nil && under(homeDir, info):
			return fail(d, "holds your home directory")
		}
		sum := sha256.Sum256([]byte(real))
		id := hex.EncodeToString(sum[:])[:IDLen]
		for _, p := range out {
			switch {
			case os.SameFile(info, p.info), p.ID == id:
				return fail(d, "is named twice")
			case under(real, p.info), under(p.Dir, info):
				return fail(d, "overlaps another --project (one is inside the other)")
			}
		}
		root, err := os.OpenRoot(real)
		if err != nil {
			return fail(d, "does not open as a directory")
		}
		p := &Project{ID: id, Dir: real, Base: filepath.Base(real), root: root, info: info, afterRename: o.Respell,
			leaseTTL: o.LeaseTTL}
		p.Fold = probe(root)
		out = append(out, p)
	}
	return out, nil
}

// under reports whether a directory strictly above dir (a real path) is
// the directory parent describes: compared by os.SameFile, so a spelling
// of parent that differs in case (a folding disk) is still above it.
func under(dir string, parent os.FileInfo) bool {
	for d := filepath.Dir(dir); ; d = filepath.Dir(d) {
		if st, err := os.Stat(d); err == nil && os.SameFile(st, parent) {
			return true
		}
		if up := filepath.Dir(d); up == d {
			return false
		}
	}
}

// isFSRoot reports whether info is the directory at the top of real's
// path: / under another spelling.
func isFSRoot(real string, info os.FileInfo) bool {
	top := filepath.VolumeName(real) + string(filepath.Separator)
	st, err := os.Stat(top)
	return err == nil && os.SameFile(st, info)
}

// realPath is dir absolute, clean and with links resolved, or as given
// (absolute, cleaned) when it does not resolve.
func realPath(dir string) string {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return filepath.Clean(dir)
	}
	if c, err := filepath.EvalSymlinks(abs); err == nil {
		return c
	}
	return abs
}

// probeName is the case probe's file: a temp file's name (the tree leaves
// it out, as another writer's write in flight), whose letters flip case.
func probeName() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return ".domainforge-case-probe." + hex.EncodeToString(b[:]) + ".tmp"
}

// ProbeFold reports whether root's filesystem folds case: an exclusive
// create of a temp-named probe file, an Lstat of its upper-case spelling
// (the same file: it folds), then its removal. A directory it cannot write
// to is told by domainforge.yaml and its upper-case spelling instead, and
// without one it is taken not to fold.
func ProbeFold(root *os.Root) bool {
	name := probeName()
	if f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err == nil {
		_ = f.Close()
		defer func() { _ = root.Remove(name) }()
		return sameEntry(root, name, strings.ToUpper(name))
	}
	return sameEntry(root, "domainforge.yaml", "DOMAINFORGE.YAML")
}

// sameEntry: a and b are one entry of root.
func sameEntry(root *os.Root, a, b string) bool {
	ia, err := root.Lstat(a)
	if err != nil {
		return false
	}
	ib, err := root.Lstat(b)
	return err == nil && os.SameFile(ia, ib)
}

// NewToken mints a launch's token: 32 random bytes, base64url without
// padding (the URL's fragment, #t=<token>, and the header's value).
func NewToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b[:]), nil
}
