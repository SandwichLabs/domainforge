//go:build !js

package filesapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/apiguard"
	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Imports over the files API (slice C; docs/playground.md, Disk projects,
// and docs/project-federation.md, Who allows the read). A page names an
// import only by its entry's path, as the project's domainforge.yaml
// writes it; serve resolves it relative to the served project's directory
// with the native opener (store.Imports, over the serving user's
// import_roots), so only import_roots grants a read, as natively. The
// import is walked under the project tree's rules (no link followed, dot
// entries and node_modules listed and never read, the caps, a stamp),
// only what model.Load reads (ImportScope), read-only: never under a
// lease, never written.

// ImportOpener opens an import's directory for a walk: store.Imports'
// OpenRoot (filesapi never imports store, which imports it). It refuses a
// path outside import_roots (import.not_allowed, before anything at the
// path is touched), one through a link (import.not_allowed) and a missing
// directory (import.not_found), as a *contract.Error.
type ImportOpener interface {
	OpenRoot(projectDir, path string) (*os.Root, error)
}

// HandlerWithImports is Handler with imports answered through im (nil:
// none allowed, as with no import_roots).
func HandlerWithImports(projects []*Project, token string, log *slog.Logger, im ImportOpener) (http.Handler, error) {
	h, hh, err := newHandler(projects, token, log)
	if err != nil {
		return nil, err
	}
	h.imports = im
	return hh, nil
}

// importPath is the request's import path: exactly one ?path=, of an
// entry's shape (else import.not_allowed, as the native opener words it).
func importPath(r *http.Request) (string, error) {
	vs := r.URL.Query()[ImportQuery]
	if len(vs) != 1 {
		return "", apiguard.BadRequest("an import call names one import path (?path=)")
	}
	p := vs[0]
	if model.ImportPathFault(p) != "" {
		// Not echoed: an entry of no such shape is never opened (core
		// checks it first), so only a request of its own sends one.
		return "", contract.Fail(contract.ExitUsage, model.CodeImportNotAllowed,
			"an import path is a relative path of .. segments then names", "")
	}
	return p, nil
}

func notAllowed(path, why string) error {
	return contract.Fail(contract.ExitUsage, model.CodeImportNotAllowed,
		"import path "+path+" "+why, "domainforge config set import_roots <directory holding the projects>")
}

// openImport runs the checks for one import call: the project served and
// on disk, its domainforge.yaml setting no user-only key (natively that is
// a config error for every command), then the opener's.
func (h *handler) openImport(r *http.Request) (*Project, string, *os.Root, error) {
	p, err := h.project(r)
	if err != nil {
		return nil, "", nil, err
	}
	ip, err := importPath(r)
	if err != nil {
		return nil, "", nil, err
	}
	p.mu.Lock()
	missing := p.missing()
	userOnly := ""
	if !missing {
		userOnly = p.userOnlyKey()
	}
	p.mu.Unlock()
	switch {
	case missing:
		return nil, "", nil, gone(p.Name())
	case userOnly != "":
		return nil, "", nil, contract.Fail(contract.ExitUsage, config.CodeInvalid,
			userOnly+" cannot be set in a project file ("+model.ProjectFile+"); set it in your user config or as "+config.EnvVar(userOnly),
			"domainforge config path")
	case h.imports == nil:
		return nil, "", nil, notAllowed(ip, "is outside the directories import_roots allows")
	}
	root, err := h.imports.OpenRoot(p.Dir, ip)
	if err != nil {
		return nil, "", nil, err
	}
	return p, ip, root, nil
}

// userOnlyKey is the first of config.UserOnlyKeys the project's
// domainforge.yaml sets ("" none, or a file that does not read: its Load
// says why).
func (p *Project) userOnlyKey() string {
	info, err := p.root.Lstat(model.ProjectFile)
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxFile {
		return ""
	}
	f, err := p.root.OpenFile(model.ProjectFile, os.O_RDONLY|syscallNonblock, 0)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, MaxFile))
	if err != nil {
		return ""
	}
	var doc map[string]any
	if yaml.Unmarshal(data, &doc) != nil {
		return ""
	}
	for _, k := range config.UserOnlyKeys {
		var v any = doc
		for _, part := range strings.Split(k, ".") {
			m, ok := v.(map[string]any)
			if !ok {
				v = nil
				break
			}
			v = m[part]
		}
		if v != nil {
			return k
		}
	}
	return ""
}

// importErr words a walk's refusal of an import as the import's: over a
// cap import.too_large, a file that cannot be read import.unreadable;
// the path as the entry writes it, never the server's.
func importErr(path string, err error) error {
	probs := contract.ProblemsOf(err)
	if len(probs) == 0 {
		return err
	}
	pr := probs[0]
	switch pr.Code {
	case "project.too_large":
		return contract.Fail(contract.ExitUsage, model.CodeImportTooLarge,
			"import path "+path+" is over the playground's caps for one tree: "+afterColon(pr.Message), pr.Hint)
	case model.CodeUnreadable:
		return contract.Fail(contract.ExitUnavailable, model.CodeImportUnreadable,
			"import path "+path+" does not read: "+afterColon(pr.Message), "")
	}
	return err
}

// afterColon is a walk message's reason, after its "project NAME …:".
func afterColon(msg string) string {
	if _, why, ok := strings.Cut(msg, ": "); ok {
		return why
	}
	return msg
}

// importTree is GET /{id}/import?path=P: the import's model files' tree.
// It takes the encode slot as a tree does (a tree's bytes are large), and
// neither the project's mutex nor its lease: an import is never written.
func (h *handler) importTree(w http.ResponseWriter, r *http.Request) {
	_, ip, root, err := h.openImport(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	defer func() { _ = root.Close() }()
	ctx := r.Context()
	h.waiting.Add(1)
	select {
	case h.encode <- struct{}{}:
		h.waiting.Add(-1)
	case <-ctx.Done():
		h.waiting.Add(-1)
		h.fail(w, apiguard.Busy("the files API"))
		return
	}
	t, err := walkImport(ctx, root, ip, walkRead)
	if err != nil {
		<-h.encode
		h.fail(w, err)
		return
	}
	t.CaseInsensitive = sameEntry(root, model.ProjectFile, strings.ToUpper(model.ProjectFile))
	exit, status, b := encodeEnvelope(h.log, contract.Success(t, nil, nil), nil)
	t = TreeOut{}
	<-h.encode
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(TreeWriteTimeout))
	send(w, exit, status, b)
}

// importStamp is GET /{id}/import/stamp?path=P: the import's stamp, so
// the page sees an outside edit to it (Changes on disk).
func (h *handler) importStamp(w http.ResponseWriter, r *http.Request) {
	_, ip, root, err := h.openImport(r)
	if err != nil {
		h.fail(w, err)
		return
	}
	defer func() { _ = root.Close() }()
	t, err := walkImport(r.Context(), root, ip, walkHash)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeEnvelope(w, h.log, contract.Success(StampOut{Stamp: t.Stamp}, nil, nil), nil)
}

// walkImport walks an import's model files (ImportScope), named by its
// path for messages.
func walkImport(ctx context.Context, root *os.Root, path string, mode walkMode) (TreeOut, error) {
	t, err := walkOnly(ctx, root, path, mode, nil, ImportScope)
	if err != nil {
		return TreeOut{}, importErr(path, err)
	}
	if t.Files == nil {
		t.Files = []FileWire{}
	}
	if t.Dirs == nil {
		t.Dirs = []string{}
	}
	if t.Links == nil {
		t.Links = []LinkWire{}
	}
	if t.Skipped == nil {
		t.Skipped = []SkippedWire{}
	}
	return t, nil
}
