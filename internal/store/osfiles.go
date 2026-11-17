//go:build !js

// Package store reads and writes the YAML project directory (phase 2). For
// now it provides the native implementation of the core.Files seam.
package store

import (
	"fmt"
	"io/fs"
	"os"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// OSFiles is a core.Files rooted at a project directory. os.Root keeps every
// access inside that directory, symlinks included.
type OSFiles struct {
	root *os.Root
	fsys fs.FS
}

var _ core.Files = (*OSFiles)(nil)

// Open roots an OSFiles at dir, which must exist.
func Open(dir string) (*OSFiles, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open project directory: %w", err)
	}
	return &OSFiles{root: r, fsys: r.FS()}, nil
}

// Open implements fs.FS.
func (f *OSFiles) Open(name string) (fs.File, error) { return f.fsys.Open(name) }

// ReadFile implements fs.ReadFileFS.
func (f *OSFiles) ReadFile(name string) ([]byte, error) { return fs.ReadFile(f.fsys, name) }

// WriteFile creates or truncates name.
func (f *OSFiles) WriteFile(name string, data []byte) error {
	return f.root.WriteFile(name, data, 0o644)
}

// Remove deletes name.
func (f *OSFiles) Remove(name string) error { return f.root.Remove(name) }

// Close releases the directory handle.
func (f *OSFiles) Close() error { return f.root.Close() }
