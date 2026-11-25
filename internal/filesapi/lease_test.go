//go:build !js

package filesapi_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/filesapi"
)

func (s *served) post(t *testing.T, call string, body any) reply {
	t.Helper()
	b, err := json.Marshal(body)
	require.NoError(t, err)
	return s.postRaw(t, call, b)
}

func (s *served) postRaw(t *testing.T, call string, b []byte) reply {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, s.srv.URL+"/api/files/"+s.projects[0].ID+"/"+call, bytes.NewReader(b))
	require.NoError(t, err)
	req.Header.Set(filesapi.TokenHeader, s.token)
	req.Header.Set("Content-Type", "application/json")
	return do(t, req)
}

func (r reply) data(t *testing.T, out any) {
	t.Helper()
	require.True(t, r.env.OK, r.body)
	require.NoError(t, json.Unmarshal(*r.env.Data, out))
}

func sum(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// begin begins a lease on the tree as it is now.
func (s *served) begin(t *testing.T) string {
	t.Helper()
	var st filesapi.StampOut
	s.get(t, "/"+s.projects[0].ID+"/stamp", nil).data(t, &st)
	var out filesapi.BeginOut
	s.post(t, "begin", filesapi.BeginIn(st)).data(t, &out)
	require.NotEmpty(t, out.Lease)
	return out.Lease
}

const tmpCtx = "contexts/ordering/.context.yaml.0123456789abcdef.tmp"
const ctxFile = "contexts/ordering/context.yaml"

func read(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	require.NoError(t, err)
	return string(b)
}

// The write calls end to end: begin, an exclusive write of a temp file,
// its rename over the target with both preconditions (the target's mode
// kept), a remove, end; and each refusal, checked against the disk.
func TestLease_Calls(t *testing.T) {
	dir := project(t)
	require.NoError(t, os.Chmod(filepath.Join(dir, ctxFile), 0o600))
	s := serve(t, filesapi.Roots{}, dir)
	lease := s.begin(t)

	r := s.post(t, "begin", filesapi.BeginIn{Stamp: "x"})
	assert.Equal(t, filesapi.CodeBusy, r.code(), "one lease per project")
	assert.Equal(t, 409, r.status)

	var w filesapi.WriteOut
	s.post(t, "write", filesapi.WriteIn{Path: tmpCtx, Data: []byte("name: Sales\n"), Lease: lease}).data(t, &w)
	assert.Equal(t, sum("name: Sales\n"), w.SHA256)
	assert.Equal(t, filesapi.CodeChanged, s.post(t, "write", filesapi.WriteIn{Path: tmpCtx, Data: []byte("x"), Lease: lease}).code(), "exclusive")
	assert.Equal(t, filesapi.CodeBadPath, s.post(t, "write", filesapi.WriteIn{Path: ctxFile, Data: []byte("x"), Lease: lease}).code(), "a write makes temp files only")
	assert.Equal(t, filesapi.CodeLeaseLost, s.post(t, "write", filesapi.WriteIn{Path: tmpCtx, Lease: "nope"}).code())

	rn := func(in filesapi.RenameIn) reply { in.Lease = lease; return s.post(t, "rename", in) }
	assert.Equal(t, filesapi.CodeChanged, rn(filesapi.RenameIn{From: tmpCtx, To: ctxFile, IfMatch: w.SHA256, ToIfMatch: sum("other")}).code(), "the target is not what was read")
	assert.Equal(t, filesapi.CodeChanged, rn(filesapi.RenameIn{From: tmpCtx, To: ctxFile, IfMatch: w.SHA256, ToIfAbsent: true}).code(), "the target is there")
	assert.Equal(t, filesapi.CodeChanged, rn(filesapi.RenameIn{From: tmpCtx, To: ctxFile, IfMatch: sum("x"), ToIfMatch: sum("name: Ordering\n")}).code(), "the source is not what this lease wrote")
	other := "contexts/ordering/.context.yaml.fedcba9876543210.tmp"
	write(t, dir, other, "planted")
	assert.Equal(t, filesapi.CodeBadPath, rn(filesapi.RenameIn{From: other, To: ctxFile, IfMatch: sum("planted"), ToIfMatch: sum("name: Ordering\n")}).code(), "a temp another writer made")
	assert.Equal(t, "api.bad_request", rn(filesapi.RenameIn{From: tmpCtx, To: ctxFile, IfMatch: w.SHA256}).code(), "no target precondition")
	var out filesapi.RenameOut
	rn(filesapi.RenameIn{From: tmpCtx, To: ctxFile, IfMatch: w.SHA256, ToIfMatch: sum("name: Ordering\n")}).data(t, &out)
	assert.Equal(t, ctxFile, out.Path)
	assert.Equal(t, "name: Sales\n", read(t, dir, ctxFile))
	info, err := os.Stat(filepath.Join(dir, ctxFile))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the target's mode is kept")
	assert.Equal(t, filesapi.CodeBadPath, rn(filesapi.RenameIn{From: tmpCtx, To: ctxFile, IfMatch: w.SHA256, ToIfMatch: sum("name: Sales\n")}).code(), "renamed: no longer this lease's temp")

	rm := func(in filesapi.RemoveIn) reply { in.Lease = lease; return s.post(t, "remove", in) }
	assert.Equal(t, filesapi.CodeChanged, rm(filesapi.RemoveIn{Path: ctxFile, IfMatch: sum("name: Ordering\n")}).code())
	assert.Equal(t, filesapi.CodeChanged, rm(filesapi.RemoveIn{Path: "contexts/ordering", Dir: true}).code(), "not empty")
	assert.Equal(t, filesapi.CodeBadPath, rm(filesapi.RemoveIn{Path: other, IfMatch: sum("planted")}).code(), "never another writer's temp")
	assert.True(t, rm(filesapi.RemoveIn{Path: ctxFile, IfMatch: sum("name: Sales\n")}).env.OK)
	assert.True(t, rm(filesapi.RemoveIn{Path: "contexts/empty", Dir: true}).env.OK)
	assert.Equal(t, filesapi.CodeChanged, rm(filesapi.RemoveIn{Path: "contexts/empty", Dir: true}).code(), "gone")

	assert.True(t, s.post(t, "end", filesapi.EndIn{Lease: lease}).env.OK)
	assert.True(t, s.post(t, "end", filesapi.EndIn{Lease: lease}).env.OK, "end is idempotent")
	assert.Equal(t, filesapi.CodeLeaseLost, s.post(t, "write", filesapi.WriteIn{Path: tmpCtx, Lease: lease}).code(), "an ended lease")
	assert.Equal(t, "planted", read(t, dir, other), "another writer's temp is never removed")
	assert.False(t, filesapi.HasLease(s.projects[0]))
}

// begin verifies the whole tree: a stamp that is not the disk's is
// files.changed, and no lease is taken.
func TestLease_BeginChecksTheTree(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	var st filesapi.StampOut
	s.get(t, "/"+s.projects[0].ID+"/stamp", nil).data(t, &st)
	write(t, dir, "contexts/ordering/context.yaml", "name: Changed\n")
	r := s.post(t, "begin", filesapi.BeginIn(st))
	assert.Equal(t, filesapi.CodeChanged, r.code())
	assert.Equal(t, 409, r.status)
	assert.False(t, filesapi.HasLease(s.projects[0]))
	assert.NotContains(t, r.body, dir)
}

// A tree or a stamp waits while another command holds the lease (never a
// torn read), and is files.busy after the wait; the lease's own command
// reads without waiting (LeaseHeader); end lets a waiting tree go.
func TestLease_ReadsWait(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	p := s.projects[0]
	filesapi.SetLease(p, 0, 200*time.Millisecond)
	lease := s.begin(t)
	id := "/" + p.ID
	assert.Equal(t, filesapi.CodeBusy, s.get(t, id+"/tree", nil).code())
	assert.Equal(t, filesapi.CodeBusy, s.get(t, id+"/stamp", nil).code())
	assert.True(t, s.get(t, id+"/tree", map[string]string{filesapi.LeaseHeader: lease}).env.OK, "its own lease")
	assert.Equal(t, filesapi.CodeBusy, s.get(t, id+"/tree", map[string]string{filesapi.LeaseHeader: "other"}).code())
	assert.True(t, s.get(t, "/", nil).env.OK, "the list never waits")

	filesapi.SetLease(p, 0, 10*time.Second)
	got := make(chan reply, 1)
	go func() { got <- s.get(t, id+"/tree", nil) }()
	select {
	case r := <-got:
		t.Fatalf("a tree did not wait for the lease: %s", r.body)
	case <-time.After(50 * time.Millisecond):
	}
	assert.True(t, s.post(t, "end", filesapi.EndIn{Lease: lease}).env.OK)
	assert.True(t, (<-got).env.OK, "end lets it go")
}

// A lease that runs out: the server removes the temp files it wrote that
// still hold its bytes and the directories it made that are left empty,
// nothing else (a temp an outside writer changed stays), and the next
// begin goes.
func TestLease_Expiry(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	p := s.projects[0]
	lease := s.begin(t)
	mine := "contexts/billing/objects/.invoice.yaml.0123456789abcdef.tmp"
	changedTemp := "contexts/ordering/.context.yaml.0123456789abcdef.tmp"
	for _, path := range []string{mine, changedTemp} {
		require.True(t, s.post(t, "write", filesapi.WriteIn{Path: path, Data: []byte("x"), Lease: lease}).env.OK)
	}
	write(t, dir, changedTemp, "changed by another writer")
	require.True(t, filesapi.ExpireLease(p))
	assert.NoFileExists(t, filepath.Join(dir, mine))
	assert.NoDirExists(t, filepath.Join(dir, "contexts/billing"), "the directories it made, left empty")
	assert.Equal(t, "changed by another writer", read(t, dir, changedTemp))
	assert.FileExists(t, filepath.Join(dir, ctxFile))
	assert.Equal(t, filesapi.CodeLeaseLost, s.post(t, "write", filesapi.WriteIn{Path: mine, Lease: lease}).code())
	assert.True(t, s.post(t, "end", filesapi.EndIn{Lease: lease}).env.OK, "ending an expired lease is no error")
	s.begin(t)
}

// The TTL's timer expires a lease no call renews, with nobody asking.
func TestLease_ExpiryTimer(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	p := s.projects[0]
	filesapi.SetLease(p, 100*time.Millisecond, 0)
	lease := s.begin(t)
	require.True(t, s.post(t, "write", filesapi.WriteIn{Path: tmpCtx, Data: []byte("x"), Lease: lease}).env.OK)
	require.Eventually(t, func() bool {
		_, err := os.Lstat(filepath.Join(dir, tmpCtx))
		return os.IsNotExist(err) && !filesapi.HasLease(p)
	}, 10*time.Second, 5*time.Millisecond)
}

// Links are refused at every write path and along it: a linked parent
// directory, a link at the target, a link at the temp's name.
func TestLease_Links(t *testing.T) {
	dir := project(t)
	outside := t.TempDir()
	write(t, outside, "x.yaml", "outside")
	require.NoError(t, os.Symlink(outside, filepath.Join(dir, "contexts/linked")))
	require.NoError(t, os.Symlink(filepath.Join(outside, "x.yaml"), filepath.Join(dir, "contexts/ordering/link.yaml")))
	s := serve(t, filesapi.Roots{}, dir)
	lease := s.begin(t)
	cases := []struct {
		name string
		call string
		body any
	}{
		{"a write under a linked directory", "write", filesapi.WriteIn{Path: "contexts/linked/.x.yaml.0123456789abcdef.tmp", Data: []byte("x"), Lease: lease}},
		{"a write making a directory under a link", "write", filesapi.WriteIn{Path: "contexts/linked/deep/.x.yaml.0123456789abcdef.tmp", Data: []byte("x"), Lease: lease}},
		{"a remove through a link", "remove", filesapi.RemoveIn{Path: "contexts/linked/x.yaml", IfMatch: sum("outside"), Lease: lease}},
		{"a remove of a link", "remove", filesapi.RemoveIn{Path: "contexts/ordering/link.yaml", IfMatch: sum("outside"), Lease: lease}},
		{"a remove of a linked directory", "remove", filesapi.RemoveIn{Path: "contexts/linked", Dir: true, Lease: lease}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := s.post(t, c.call, c.body)
			assert.Equal(t, filesapi.CodeLink, r.code(), r.body)
			assert.NotContains(t, r.body, outside)
		})
	}
	t.Run("a rename over a link", func(t *testing.T) {
		tmp := "contexts/ordering/.link.yaml.0123456789abcdef.tmp"
		require.True(t, s.post(t, "write", filesapi.WriteIn{Path: tmp, Data: []byte("x"), Lease: lease}).env.OK)
		r := s.post(t, "rename", filesapi.RenameIn{From: tmp, To: "contexts/ordering/link.yaml", IfMatch: sum("x"), ToIfMatch: sum("outside"), Lease: lease})
		assert.Equal(t, filesapi.CodeLink, r.code(), r.body)
	})
	t.Run("a link planted at a temp's name after its write", func(t *testing.T) {
		tmp := "contexts/ordering/.context.yaml.1111111111111111.tmp"
		require.True(t, s.post(t, "write", filesapi.WriteIn{Path: tmp, Data: []byte("x"), Lease: lease}).env.OK)
		require.NoError(t, os.Remove(filepath.Join(dir, tmp)))
		require.NoError(t, os.Symlink(filepath.Join(outside, "x.yaml"), filepath.Join(dir, tmp)))
		r := s.post(t, "rename", filesapi.RenameIn{From: tmp, To: ctxFile, IfMatch: sum("x"), ToIfMatch: sum("name: Ordering\n"), Lease: lease})
		assert.Equal(t, filesapi.CodeLink, r.code(), r.body)
		assert.Equal(t, "name: Ordering\n", read(t, dir, ctxFile))
	})
	assert.Equal(t, "outside", read(t, outside, "x.yaml"), "nothing written through a link")
	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	assert.Len(t, entries, 1, "nothing made outside the project")
}

// Paths a write call never names: not clean, too deep, in a dot directory
// (.git) or node_modules, a dot file but gen/.manifest.
func TestLease_Paths(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	lease := s.begin(t)
	deep := strings.Repeat("d/", filesapi.MaxDepth)
	for _, p := range []string{"../.x.0123456789abcdef.tmp", "/abs/.x.0123456789abcdef.tmp", ".git/hooks/.pre-commit.0123456789abcdef.tmp",
		"a/.github/.x.0123456789abcdef.tmp", "node_modules/.x.0123456789abcdef.tmp", "a\\b/.x.0123456789abcdef.tmp",
		deep + "e/.x.0123456789abcdef.tmp", strings.Repeat("a", filesapi.MaxPath) + "/.x.0123456789abcdef.tmp", "a/./.x.0123456789abcdef.tmp"} {
		r := s.post(t, "write", filesapi.WriteIn{Path: p, Data: []byte("x"), Lease: lease})
		assert.Equal(t, filesapi.CodeBadPath, r.code(), "%.80s: %s", p, r.body)
	}
	assert.True(t, s.post(t, "write", filesapi.WriteIn{Path: deep + ".x.0123456789abcdef.tmp", Data: []byte("x"), Lease: lease}).env.OK, "at the depth limit")
	assert.True(t, s.post(t, "rename", filesapi.RenameIn{From: deep + ".x.0123456789abcdef.tmp", To: deep + "x", IfMatch: sum("x"), ToIfAbsent: true, Lease: lease}).env.OK)
	tmp := "gen/..manifest.0123456789abcdef.tmp"
	require.True(t, s.post(t, "write", filesapi.WriteIn{Path: tmp, Data: []byte("{}"), Lease: lease}).env.OK)
	assert.True(t, s.post(t, "rename", filesapi.RenameIn{From: tmp, To: "gen/.manifest", IfMatch: sum("{}"), ToIfAbsent: true, Lease: lease}).env.OK, "gen/.manifest is written")
	tmp = "gen/..env.0123456789abcdef.tmp"
	require.True(t, s.post(t, "write", filesapi.WriteIn{Path: tmp, Data: []byte("x"), Lease: lease}).env.OK)
	assert.Equal(t, filesapi.CodeBadPath, s.post(t, "rename", filesapi.RenameIn{From: tmp, To: "gen/.env", IfMatch: sum("x"), ToIfAbsent: true, Lease: lease}).code(), "a dot file is never a target")
	s.post(t, "end", filesapi.EndIn{Lease: lease})
	tr := s.get(t, "/"+s.projects[0].ID+"/tree", nil).tree(t)
	assert.Contains(t, filePaths(tr), deep+"x", "the tree at the depth limit loads")
}

// Bombs: a write body over its cap, a file over 16 MiB, and the creates
// one lease may make (10 000; the 10 001st is files.too_large).
func TestLease_Bombs(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	lease := s.begin(t)
	big := bytes.Repeat([]byte("a"), filesapi.MaxWriteBody+1)
	r := s.postRaw(t, "write", big)
	assert.Equal(t, filesapi.CodeTooLarge, r.code())
	assert.Equal(t, http.StatusRequestEntityTooLarge, r.status)
	r = s.post(t, "write", filesapi.WriteIn{Path: tmpCtx, Data: make([]byte, filesapi.MaxFile+1), Lease: lease})
	assert.Equal(t, filesapi.CodeTooLarge, r.code())
	r = s.postRaw(t, "rename", bytes.Repeat([]byte(" "), filesapi.MaxBody+1))
	assert.Equal(t, filesapi.CodeTooLarge, r.code(), "every other body is 64 KiB")

	// The creates, straight into the handler (no sockets: 10 001 calls).
	fh, err := filesapi.Handler(s.projects, s.token, nil)
	require.NoError(t, err)
	h := http.StripPrefix("/api/files", fh)
	call := func(i int) *httptest.ResponseRecorder {
		b, _ := json.Marshal(filesapi.WriteIn{Path: "bomb/.f" + strconv.Itoa(i) + ".0123456789abcdef.tmp", Lease: lease})
		req := httptest.NewRequest(http.MethodPost, "/api/files/"+s.projects[0].ID+"/write", bytes.NewReader(b))
		req.Host = "127.0.0.1"
		req.Header.Set(filesapi.TokenHeader, s.token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	n := 1 // the bomb/ directory is a create
	for i := 0; n < filesapi.MaxLeaseCreates; i++ {
		rec := call(i)
		require.Equal(t, 200, rec.Code, rec.Body.String())
		n++
	}
	rec := call(filesapi.MaxLeaseCreates + 1)
	assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	assert.Contains(t, rec.Body.String(), filesapi.CodeTooLarge)
	require.True(t, s.post(t, "end", filesapi.EndIn{Lease: lease}).env.OK)
	assert.NoDirExists(t, filepath.Join(dir, "bomb"), "end removes what the lease left")
}

// A disk that leaves a rename's target under another spelling (faked on
// Linux: Respell renames it, and the case probe says it folds): the answer
// is the spelling on disk.
func TestLease_RenameAnswersTheSpellingOnDisk(t *testing.T) {
	dir := project(t)
	respell := func(root *os.Root, to string) {
		up := filepath.Dir(to) + "/" + strings.ToUpper(filepath.Base(to))
		require.NoError(t, root.Rename(to, up))
	}
	s := serve(t, filesapi.Roots{Probe: func(*os.Root) bool { return true }, Respell: respell}, dir)
	lease := s.begin(t)
	require.True(t, s.post(t, "write", filesapi.WriteIn{Path: tmpCtx, Data: []byte("x"), Lease: lease}).env.OK)
	var out filesapi.RenameOut
	s.post(t, "rename", filesapi.RenameIn{From: tmpCtx, To: ctxFile, IfMatch: sum("x"), ToIfMatch: sum("name: Ordering\n"), Lease: lease}).data(t, &out)
	assert.Equal(t, "contexts/ordering/CONTEXT.YAML", out.Path)
}

// Two clients racing for one project's lease: exactly one begins.
func TestLease_OneAtATime(t *testing.T) {
	dir := project(t)
	s := serve(t, filesapi.Roots{}, dir)
	var st filesapi.StampOut
	s.get(t, "/"+s.projects[0].ID+"/stamp", nil).data(t, &st)
	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[string]int{}
	for range 8 {
		wg.Go(func() {
			r := s.post(t, "begin", filesapi.BeginIn(st))
			mu.Lock()
			codes[r.code()]++
			mu.Unlock()
		})
	}
	wg.Wait()
	assert.Equal(t, map[string]int{"": 1, filesapi.CodeBusy: 7}, codes)
}
