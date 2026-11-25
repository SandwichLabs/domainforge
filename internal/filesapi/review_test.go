//go:build !js

package filesapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/filesapi"
)

// postLease is post with the lease in LeaseHeader, as HTTPBackend sends it.
func (s *served) postLease(t *testing.T, call, lease string, body any) reply {
	t.Helper()
	b, err := json.Marshal(body)
	require.NoError(t, err)
	req, err := http.NewRequest(http.MethodPost, s.srv.URL+"/api/files/"+s.projects[0].ID+"/"+call, bytes.NewReader(b))
	require.NoError(t, err)
	req.Header.Set(filesapi.TokenHeader, s.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(filesapi.LeaseHeader, lease)
	return do(t, req)
}

// Readers waiting on a lease hold no request slot: with more of them
// waiting than there are slots, the holder's write, rename and end all go
// (before, every slot was a waiter's and the holder got api.busy part
// way through its command), and then the waiters are answered.
func TestLease_WaitingReadersNeverStarveTheHolder(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	p := s.projects[0]
	lease := s.begin(t)
	const readers = filesapi.MaxConcurrent + 4
	var wg sync.WaitGroup
	results := make(chan reply, readers)
	for i := range readers {
		wg.Go(func() {
			call := "/tree"
			if i%2 == 0 {
				call = "/stamp"
			}
			results <- s.get(t, "/"+p.ID+call, nil)
		})
	}
	require.Eventually(t, func() bool { return filesapi.LeaseWaiters(p) == readers }, 10*time.Second, time.Millisecond)

	require.True(t, s.postLease(t, "write", lease, filesapi.WriteIn{Path: tmpCtx, Data: []byte("name: Sales\n"), Lease: lease}).env.OK)
	r := s.postLease(t, "rename", lease, filesapi.RenameIn{From: tmpCtx, To: ctxFile, IfMatch: sum("name: Sales\n"), ToIfMatch: sum("name: Ordering\n"), Lease: lease})
	require.True(t, r.env.OK, r.body)
	require.True(t, s.postLease(t, "end", lease, filesapi.EndIn{Lease: lease}).env.OK)
	wg.Wait()
	close(results)
	for r := range results {
		assert.True(t, r.env.OK, r.body)
	}
	assert.Equal(t, "name: Sales\n", read(t, dir, ctxFile))
}

// A lease is not orphaned at begin: when the client is gone by the time
// the lease is minted (its context cancelled during the walk's last
// entry), the lease goes at once and the next begin is not files.busy.
func TestLease_BeginWithTheClientGone(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	p := s.projects[0]
	var st filesapi.StampOut
	s.get(t, "/"+p.ID+"/stamp", nil).data(t, &st)

	fh, err := filesapi.Handler(s.projects, s.token, nil)
	require.NoError(t, err)
	h := http.StripPrefix("/api/files", fh)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	filesapi.SetAfterLstat(p, func(rel string) {
		if rel == "domainforge.yaml" { // the walk's last entry: it finishes, then mints
			cancel()
		}
	})
	b, err := json.Marshal(filesapi.BeginIn(st))
	require.NoError(t, err)
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/files/"+p.ID+"/begin", bytes.NewReader(b))
	req.Host = "127.0.0.1"
	req.Header.Set(filesapi.TokenHeader, s.token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	filesapi.SetAfterLstat(p, nil)

	assert.NotEqual(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.False(t, filesapi.HasLease(p), "no lease nobody can end")
	s.begin(t)
}
