package model

import (
	"bytes"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"
)

// mapFS is a read-only file system in memory: file names (slash-separated,
// fs.ValidPath) to their bytes. Directories are implied by the names under
// them and list their entries sorted by name, as fs.ReadDir does; a name
// that is a file stays one even when other names are under it. Simulate
// loads a planned result from one; production code must not depend on
// testing/fstest.
type mapFS map[string][]byte

// MapFS is files (names as fs.ValidPath has them, to their bytes) as a
// read-only fs.FS: directories implied, listed sorted.
func MapFS(files map[string][]byte) fs.FS { return mapFS(files) }

func (m mapFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		// As fstest.MapFS: no such name can be in the map.
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	if data, ok := m[name]; ok {
		return &mapFile{info: mapInfo{name: path.Base(name), size: int64(len(data))}, r: bytes.NewReader(data)}, nil
	}
	prefix := name + "/"
	if name == "." {
		prefix = ""
	}
	dirs := map[string]bool{} // entry name: whether it is a directory
	for p := range m {
		rest, ok := strings.CutPrefix(p, prefix)
		if !ok || rest == "" {
			continue
		}
		first, _, sub := strings.Cut(rest, "/")
		_, isFile := m[prefix+first]
		// A name that is a file and also prefixes others lists as the file
		// (it opens as one), as fstest.MapFS lists it.
		dirs[first] = (dirs[first] || sub) && !isFile
	}
	if len(dirs) == 0 && name != "." {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	entries := make([]fs.DirEntry, 0, len(dirs))
	for n, isDir := range dirs {
		info := mapInfo{name: n, dir: isDir}
		if !isDir {
			info.size = int64(len(m[prefix+n]))
		}
		entries = append(entries, fs.FileInfoToDirEntry(info))
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return &mapDir{info: mapInfo{name: path.Base(name), dir: true}, entries: entries}, nil
}

type mapInfo struct {
	name string
	size int64
	dir  bool
}

func (i mapInfo) Name() string { return i.name }
func (i mapInfo) Size() int64  { return i.size }
func (i mapInfo) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o555
	}
	return 0o444
}
func (i mapInfo) ModTime() time.Time { return time.Time{} }
func (i mapInfo) IsDir() bool        { return i.dir }
func (i mapInfo) Sys() any           { return nil }

type mapFile struct {
	info mapInfo
	r    *bytes.Reader
}

func (f *mapFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *mapFile) Read(b []byte) (int, error) { return f.r.Read(b) }
func (f *mapFile) Close() error               { return nil }

type mapDir struct {
	info    mapInfo
	entries []fs.DirEntry
	off     int
}

func (d *mapDir) Stat() (fs.FileInfo, error) { return d.info, nil }
func (d *mapDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.info.name, Err: fs.ErrInvalid}
}
func (d *mapDir) Close() error { return nil }

// ReadDir follows fs.ReadDirFile: n <= 0 returns the rest, n > 0 at most n
// entries and io.EOF at the end.
func (d *mapDir) ReadDir(n int) ([]fs.DirEntry, error) {
	rest := d.entries[d.off:]
	if n <= 0 {
		d.off = len(d.entries)
		return slices.Clone(rest), nil
	}
	if len(rest) == 0 {
		return nil, io.EOF
	}
	n = min(n, len(rest))
	d.off += n
	return slices.Clone(rest[:n]), nil
}
