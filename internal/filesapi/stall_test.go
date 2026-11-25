//go:build !js

package filesapi_test

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/filesapi"
)

// A reader that asks for a big tree and never reads the reply: the encode
// slot is let go once the reply's bytes are built, so another tree, the
// list and a stamp are answered while it stalls (A1's review: it held
// encode through the write).
func TestTree_StalledReaderHoldsNothing(t *testing.T) {
	dir := project(t)
	big := make([]byte, 12<<20)
	for i := range big {
		big[i] = byte('a' + i%26)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "big.txt"), big, 0o644))
	s := serve(t, filesapi.Roots{}, dir)
	id := s.projects[0].ID
	conn, err := net.Dial("tcp", s.srv.Listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	_, err = fmt.Fprintf(conn, "GET /api/files/%s/tree HTTP/1.1\r\nHost: 127.0.0.1\r\n%s: %s\r\n\r\n", id, filesapi.TokenHeader, s.token)
	require.NoError(t, err)
	// Its reply (16 MiB as base64) cannot fit the socket's buffers, so the
	// handler ends in its write with the reader stalled; give it time to
	// get there (a shorter wait only makes the test weaker, never fail).
	time.Sleep(300 * time.Millisecond)
	done := make(chan reply, 3)
	go func() { done <- s.get(t, "/"+id+"/tree", nil) }()
	go func() { done <- s.get(t, "/", nil) }()
	go func() { done <- s.get(t, "/"+id+"/stamp", nil) }()
	for range 3 {
		select {
		case r := <-done:
			assert.True(t, r.env.OK, r.body[:min(len(r.body), 300)])
		case <-time.After(20 * time.Second):
			t.Fatal("a stalled reader blocked the files API")
		}
	}
}

// A file rewritten in place between its Lstat and its open (one inode,
// one size; new bytes and change time): the walk starts again rather than
// take it for the entry it described (A1 compared device, inode and size).
func TestTree_SameInodeRewriteRestarts(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	p := s.projects[0]
	const rewritten = "name: Ordered!\n" // the old one's size
	seen := 0
	filesapi.SetAfterLstat(p, func(rel string) {
		if rel != ctxFile {
			return
		}
		if seen++; seen == 1 {
			time.Sleep(2 * time.Millisecond) // a change time the clock tells apart
			f, err := os.OpenFile(filepath.Join(dir, ctxFile), os.O_WRONLY, 0)
			if !assert.NoError(t, err) { // off the test goroutine: assert, never require
				return
			}
			_, err = f.WriteAt([]byte(rewritten), 0)
			assert.NoError(t, err)
			assert.NoError(t, f.Close())
		}
	})
	tr := s.get(t, "/"+p.ID+"/tree", nil).tree(t)
	assert.Equal(t, 2, seen, "the walk started again")
	for _, f := range tr.Files {
		if f.Path == ctxFile {
			assert.Equal(t, rewritten, string(f.Data))
		}
	}
}
