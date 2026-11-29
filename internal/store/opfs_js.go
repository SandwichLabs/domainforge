//go:build js

package store

import (
	"fmt"
	"syscall/js"

	"github.com/SandwichLabs/domainforge/internal/jspromise"
)

// OPFS is the browser's Backend: the worker's dfOPFS object (web/opfs.js),
// whose methods return promises. Each call blocks the calling goroutine
// until the promise settles (jspromise.Await).
type OPFS struct{ v js.Value }

var _ Backend = OPFS{}

// NewOPFS wraps the JavaScript object that implements the backend.
func NewOPFS(v js.Value) OPFS { return OPFS{v: v} }

// Load implements Backend. web/opfs.js resolves {files, dirs}, or
// {error: {code, message}} with code not_found (the project's directory),
// too_large (over the caps) or unreadable, so each keeps its own problem.
func (o OPFS) Load(dir string) (map[string][]byte, []string, error) {
	res, err := jspromise.Await(o.v.Call("load", dir))
	if err != nil {
		return nil, nil, Unreadable(dir, err.Error())
	}
	if e := res.Get("error"); e.Type() == js.TypeObject {
		msg := e.Get("message").String()
		switch e.Get("code").String() {
		case "not_found":
			return nil, nil, NotFound(dir)
		case "too_large":
			return nil, nil, TooLarge(dir, msg)
		default:
			return nil, nil, Unreadable(dir, msg)
		}
	}
	list, dirList := res.Get("files"), res.Get("dirs")
	if n := list.Length() + dirList.Length(); n > MaxBrowserEntries {
		return nil, nil, TooLarge(dir, fmt.Sprintf("%d files and directories, over %d", n, MaxBrowserEntries))
	}
	files := make(map[string][]byte, list.Length())
	total := 0
	for i := range list.Length() {
		e := list.Index(i)
		data := e.Index(1)
		n := data.Get("byteLength").Int()
		if total += n; total > MaxBrowserBytes {
			return nil, nil, TooLarge(dir, fmt.Sprintf("over %d MiB", MaxBrowserBytes>>20))
		}
		b := make([]byte, n)
		js.CopyBytesToGo(b, data)
		files[e.Index(0).String()] = b
	}
	dirs := make([]string, dirList.Length())
	for i := range dirs {
		dirs[i] = dirList.Index(i).String()
	}
	return files, dirs, nil
}

// Write implements Backend.
func (o OPFS) Write(dir, name string, data []byte) error {
	buf := js.Global().Get("Uint8Array").New(len(data))
	js.CopyBytesToJS(buf, data)
	_, err := jspromise.Await(o.v.Call("write", dir, name, buf))
	return err
}

// Rename implements Backend.
func (o OPFS) Rename(dir, oldname, newname string) error {
	_, err := jspromise.Await(o.v.Call("rename", dir, oldname, newname))
	return err
}

// Remove implements Backend.
func (o OPFS) Remove(dir, name string) error {
	_, err := jspromise.Await(o.v.Call("remove", dir, name))
	return err
}
