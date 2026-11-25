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
		"name each project directory once, none inside another, never / or your home directory")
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
}

// OpenProjects resolves each directory once (its real path), refuses what
// serve must not serve (not a directory, the same one twice, one inside
// another, / and the home directory), opens each as an os.Root and probes
// whether it folds case. The id is the first 16 hex digits of the
// SHA-256 of the real path.
func OpenProjects(dirs []string, o Roots) ([]*Project, error) {
	probe := o.Probe
	if probe == nil {
		probe = ProbeFold
	}
	home := ""
	if o.Home != "" {
		home = realPath(o.Home)
	}
	var out []*Project
	closeAll := func() {
		for _, p := range out {
			_ = p.Close()
		}
	}
	for _, d := range dirs {
		real := realPath(d)
		info, err := os.Stat(real)
		switch {
		case err != nil:
			closeAll()
			return nil, badProject(d, "does not exist or cannot be read")
		case !info.IsDir():
			closeAll()
			return nil, badProject(d, "is not a directory")
		case real == filepath.VolumeName(real)+string(filepath.Separator):
			closeAll()
			return nil, badProject(d, "is the root of the filesystem")
		case home != "" && real == home:
			closeAll()
			return nil, badProject(d, "is your home directory")
		}
		for _, p := range out {
			switch {
			case p.Dir == real:
				closeAll()
				return nil, badProject(d, "is named twice")
			case within(real, p.Dir), within(p.Dir, real):
				closeAll()
				return nil, badProject(d, "overlaps another --project (one is inside the other)")
			}
		}
		root, err := os.OpenRoot(real)
		if err != nil {
			closeAll()
			return nil, badProject(d, "does not open as a directory")
		}
		sum := sha256.Sum256([]byte(real))
		p := &Project{ID: hex.EncodeToString(sum[:])[:IDLen], Dir: real, Base: filepath.Base(real), root: root}
		p.Fold = probe(root)
		out = append(out, p)
	}
	return out, nil
}

// within reports whether dir is inside parent (both real and clean).
func within(dir, parent string) bool {
	sep := string(filepath.Separator)
	return strings.HasPrefix(dir, strings.TrimSuffix(parent, sep)+sep)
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
