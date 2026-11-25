package bundle

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io/fs"
	"time"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// Epoch is every exported entry's modification time: the zip format's
// first representable day, so the same files always zip to the same bytes.
var Epoch = time.Date(1980, 1, 1, 0, 0, 0, 0, time.UTC)

// Exported is an export: the zip's bytes and the files in it, in order.
type Exported struct {
	Data  []byte
	Files []string
}

// Export zips the project under fsys: its model files, domainforge.yaml
// and everything under gen/ (InLayout), plus the generated files
// gen/.manifest lists elsewhere; with specsOnly, just the files the
// manifest lists and the manifest. Temporary files are never in it. The
// zip is deterministic: entries in path order, no directory entries, the
// project's files at the top (no wrapper folder, so an import of it into
// any project name exports again to the same bytes), deflated, mode 0644,
// modified at Epoch. An entry a Skipper skips (a disk project's .env,
// .github/, node_modules) is never in it. A file an import would refuse (ProjectName, two
// spellings of one directory) fails the export (bundle.unexportable).
func Export(fsys fs.FS, specsOnly bool) (Exported, error) {
	names, _, err := files(fsys) // skipped entries are never exported
	if err != nil {
		return Exported{}, fmt.Errorf("list the project's files: %w", err)
	}
	listed := manifestFiles(fsys)
	var keep []string
	for _, n := range names {
		if IsTemp(n) || specsOnly && !listed[n] || !specsOnly && !InLayout(n) && !listed[n] {
			continue
		}
		// Never a zip an import would refuse.
		if msg := ProjectName(n); msg != "" {
			return Exported{}, contract.Fail(contract.ExitUsage, CodeExportName, "the project file "+shown(n)+" "+msg+", so an import would refuse it; rename it", "")
		}
		keep = append(keep, n)
	}
	if a, b := spellings(keep); a != "" {
		return Exported{}, contract.Fail(contract.ExitUsage, CodeExportName, "the project has directories "+shown(a)+" and "+shown(b)+", one directory on a case-insensitive disk", "")
	}
	var out Exported
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range keep {
		data, err := fs.ReadFile(fsys, n)
		if err != nil {
			return Exported{}, fmt.Errorf("read %s: %w", n, err)
		}
		fh := &zip.FileHeader{Name: n, Method: zip.Deflate, Modified: Epoch}
		fh.SetMode(0o644)
		w, err := zw.CreateHeader(fh)
		if err != nil {
			return Exported{}, fmt.Errorf("zip %s: %w", n, err)
		}
		if _, err := w.Write(data); err != nil {
			return Exported{}, fmt.Errorf("zip %s: %w", n, err)
		}
		out.Files = append(out.Files, n)
	}
	if err := zw.Close(); err != nil {
		return Exported{}, fmt.Errorf("zip: %w", err)
	}
	out.Data = buf.Bytes()
	if out.Files == nil {
		out.Files = []string{}
	}
	return out, nil
}
