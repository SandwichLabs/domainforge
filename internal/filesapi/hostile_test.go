//go:build !js

package filesapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// gen/.manifest is read only as a regular file: a directory or a FIFO
// there is a dot entry like any other, never walked or opened.
func TestTree_ManifestOnlyAsAFile(t *testing.T) {
	t.Run("a directory", func(t *testing.T) {
		dir := project(t)
		write(t, dir, "gen/.manifest/files.yaml", sentinel)
		s := serve(t, filesapi.Roots{}, dir)
		r := s.get(t, "/"+s.projects[0].ID+"/tree", nil)
		tr := r.tree(t)
		assert.False(t, leaks(r.body), "nothing under a dot directory is read")
		assert.ElementsMatch(t, []string{"domainforge.yaml", "contexts/ordering/context.yaml"}, filePaths(tr))
		assert.Equal(t, map[string]string{"gen/.manifest": "dir:dot directory"}, skippedPaths(tr))
		assert.NotContains(t, tr.Dirs, "gen/.manifest")
	})
	t.Run("a FIFO", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("no FIFOs")
		}
		dir := project(t)
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "gen"), 0o755))
		require.NoError(t, mkfifo(filepath.Join(dir, "gen/.manifest")))
		s := serve(t, filesapi.Roots{}, dir)
		tr := s.get(t, "/"+s.projects[0].ID+"/tree", nil).tree(t)
		assert.Equal(t, map[string]string{"gen/.manifest": "other:not a regular file"}, skippedPaths(tr))
	})
}

// swapper swaps one entry once, between its Lstat and its open, and
// counts the walks that reached it.
type swapper struct {
	mu    sync.Mutex
	at    string
	swap  func() error
	calls int
	err   error
	every bool // swap at every visit, not the first only
}

func (s *swapper) hook(rel string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if rel != s.at {
		return
	}
	s.calls++
	if s.calls == 1 || s.every {
		if err := s.swap(); err != nil && s.err == nil {
			s.err = err
		}
	}
}

// An entry swapped between its Lstat and its open (a file for a link to
// a sibling .env, a directory for a link to a dot directory, a file for a
// FIFO) is never read: the open one is not the one the Lstat described,
// so the walk starts again and lists what is there now; one that keeps
// changing is project.unreadable after three walks.
func TestTree_SwappedAfterLstat(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links and FIFOs")
	}
	const file = "contexts/ordering/context.yaml"
	secret := "T=" + sentinel + "\n"
	same := strings.Repeat("#", len(secret)-1) + "\n" // the secret's size, so only the identity check tells them apart
	setup := func(t *testing.T) string {
		dir := project(t)
		write(t, dir, file, same)
		write(t, dir, "contexts/ordering/.env", secret)
		write(t, dir, "contexts/.vault/context.yaml", sentinel)
		return dir
	}
	keep := t.TempDir() // hard links that keep a replaced file's inode alive, so a new one never reuses it
	n := 0
	cases := []struct {
		name  string
		at    string
		swap  func(dir string) error
		every bool
		check func(t *testing.T, r reply)
	}{
		{"a file for a link to a sibling .env", file, func(dir string) error {
			p := filepath.Join(dir, file)
			if err := os.Remove(p); err != nil {
				return err
			}
			return os.Symlink(".env", p)
		}, false, func(t *testing.T, r reply) {
			tr := r.tree(t)
			assert.Equal(t, []filesapi.LinkWire{{Path: file, Target: ".env"}}, tr.Links)
			assert.NotContains(t, filePaths(tr), file)
		}},
		{"a directory for a link to a dot directory", "contexts/ordering", func(dir string) error {
			p := filepath.Join(dir, "contexts/ordering")
			if err := os.RemoveAll(p); err != nil {
				return err
			}
			return os.Symlink(".vault", p)
		}, false, func(t *testing.T, r reply) {
			tr := r.tree(t)
			assert.Equal(t, []filesapi.LinkWire{{Path: "contexts/ordering", Target: ".vault"}}, tr.Links)
			assert.Equal(t, []string{"domainforge.yaml"}, filePaths(tr))
		}},
		{"a file for a FIFO", file, func(dir string) error {
			p := filepath.Join(dir, file)
			if err := os.Remove(p); err != nil {
				return err
			}
			return mkfifo(p)
		}, false, func(t *testing.T, r reply) {
			tr := r.tree(t)
			assert.Equal(t, "other:not a regular file", skippedPaths(tr)[file])
			assert.NotContains(t, filePaths(tr), file)
		}},
		{"a file that keeps changing", file, func(dir string) error {
			p := filepath.Join(dir, file)
			n++
			if err := os.Link(p, filepath.Join(keep, "kept"+itoa(n))); err != nil {
				return err
			}
			if err := os.Remove(p); err != nil {
				return err
			}
			return os.WriteFile(p, []byte(same), 0o644)
		}, true, func(t *testing.T, r reply) {
			assert.Equal(t, http.StatusServiceUnavailable, r.status, r.body)
			assert.Equal(t, "project.unreadable", r.code())
			assert.Contains(t, r.env.Problems[0].Message, "kept changing")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := setup(t)
			s := serve(t, filesapi.Roots{}, dir)
			sw := &swapper{at: c.at, swap: func() error { return c.swap(dir) }, every: c.every}
			filesapi.SetAfterLstat(s.projects[0], sw.hook)
			r := s.get(t, "/"+s.projects[0].ID+"/tree", nil)
			require.NoError(t, sw.err)
			assert.False(t, leaks(r.body), "a swapped entry is never read: %s", r.body)
			if c.every {
				assert.Equal(t, 3, sw.calls, "three walks, each refused")
			} else {
				assert.Equal(t, 2, sw.calls, "the walk started again once")
			}
			c.check(t, r)
		})
	}
}

// The same directory under two spellings (a link standing in for a disk
// that folds case, where both resolve as given) is one directory: named
// twice, the home directory, or inside another. A link only stands in for
// the spelling itself, not its parents (a case spelling's parents are the
// same directories; a link's are not), so "a directory around home's
// other spelling" is not modelled here: under() walks the real parents.
func TestOpenProjects_ComparesDirectoriesNotSpellings(t *testing.T) {
	asGiven := filesapi.WithRealPath(filesapi.Roots{}, func(d string) string {
		a, err := filepath.Abs(d)
		require.NoError(t, err)
		return a
	})
	a := project(t)
	other := t.TempDir()
	spelling := filepath.Join(other, "A-again")
	require.NoError(t, os.Symlink(a, spelling))
	home := filepath.Join(t.TempDir(), "home")
	require.NoError(t, os.MkdirAll(filepath.Join(home, "work"), 0o755))
	homeSpelling := filepath.Join(other, "Home")
	require.NoError(t, os.Symlink(home, homeSpelling))
	cases := []struct {
		name string
		home string
		dirs []string
		why  string
	}{
		{"twice", "", []string{a, spelling}, "named twice"},
		{"one inside the other's other spelling", "", []string{a, filepath.Join(spelling, "contexts")}, "overlaps"},
		{"around the other's other spelling", "", []string{filepath.Join(a, "contexts"), spelling}, "overlaps"},
		{"home under another spelling", homeSpelling, []string{home}, "is your home directory"},
		{"around home", home, []string{filepath.Dir(home)}, "holds your home directory"},
		{"inside home is fine", home, []string{filepath.Join(home, "work")}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := asGiven
			o.Home = c.home
			ps, err := filesapi.OpenProjects(c.dirs, o)
			if c.why == "" {
				require.NoError(t, err)
				for _, p := range ps {
					_ = p.Close()
				}
				return
			}
			require.Error(t, err)
			assert.Equal(t, filesapi.CodeBadProject, contract.ProblemsOf(err)[0].Code)
			assert.Contains(t, contract.ProblemsOf(err)[0].Message, c.why)
		})
	}
	t.Run("a real case-folding disk", func(t *testing.T) {
		root, err := os.OpenRoot(a)
		require.NoError(t, err)
		folds := filesapi.ProbeFold(root)
		_ = root.Close()
		if !folds {
			t.Skip("this disk does not fold case")
		}
		_, err = filesapi.OpenProjects([]string{a, strings.ToUpper(a)}, filesapi.Roots{})
		require.Error(t, err)
		assert.Contains(t, contract.ProblemsOf(err)[0].Message, "named twice")
	})
}

// Two projects with one id are refused, never one served for the other.
func TestHandler_RefusesOneIDTwice(t *testing.T) {
	ps, err := filesapi.OpenProjects([]string{project(t)}, filesapi.Roots{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = ps[0].Close() })
	_, err = filesapi.Handler([]*filesapi.Project{ps[0], ps[0]}, "tok", nil)
	require.Error(t, err)
	assert.Equal(t, filesapi.CodeBadProject, contract.ProblemsOf(err)[0].Code)
}

// A name that is not valid UTF-8 is listed skipped under a lossless
// escape (never U+FFFD, which could make two names one path), never read
// or walked; when a real name beside it is that escape, it is left out.
func TestTree_NamesNotUTF8(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("a disk that takes any bytes in a name")
	}
	dir := project(t)
	write(t, dir, "contexts/bad\xff.yaml", sentinel)
	write(t, dir, "contexts/d\xfe/context.yaml", sentinel)
	write(t, dir, `contexts/x\xff`, "real")    // a real name that is the escape of x\xff …
	write(t, dir, "contexts/x\xff", sentinel)  // … so this one is left out
	write(t, dir, "contexts/a\\b\xff", "tiny") // its backslash escaped too
	require.NoError(t, os.Symlink("t\xff", filepath.Join(dir, "contexts/l")))
	s := serve(t, filesapi.Roots{}, dir)
	r := s.get(t, "/"+s.projects[0].ID+"/tree", nil)
	tr := r.tree(t)
	assert.True(t, utf8.ValidString(r.body))
	assert.NotContains(t, r.body, `�`)
	assert.False(t, leaks(r.body))
	assert.Equal(t, map[string]string{
		`contexts/bad\xff.yaml`: "file:name not valid UTF-8",
		`contexts/d\xfe`:        "dir:name not valid UTF-8",
		`contexts/a\\b\xff`:     "file:name not valid UTF-8",
	}, skippedPaths(tr))
	assert.ElementsMatch(t, []string{"domainforge.yaml", "contexts/ordering/context.yaml", `contexts/x\xff`}, filePaths(tr))
	assert.Equal(t, []filesapi.LinkWire{{Path: "contexts/l", Target: `t\xff`}}, tr.Links)
	assert.Equal(t, `a\\b\xff\xfe`, filesapi.EscapeName("a\\b\xff\xfe"))
	assert.Equal(t, "plain-ü", filesapi.EscapeName("plain-ü"))
}

// One tree at a time is walked and encoded: a second waits (its walk not
// started) until the first's reply is written, and one whose deadline
// passes while it waits is api.busy.
func TestTree_OneEncodeAtATime(t *testing.T) {
	a, b := project(t), project(t)
	ps, err := filesapi.OpenProjects([]string{a, b}, filesapi.Roots{})
	require.NoError(t, err)
	t.Cleanup(func() {
		for _, p := range ps {
			_ = p.Close()
		}
	})
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	filesapi.SetAfterLstat(ps[0], func(string) {
		once.Do(func() { close(entered); <-release })
	})
	var bWalked atomic.Int32
	filesapi.SetAfterLstat(ps[1], func(string) { bWalked.Add(1) })
	token, err := filesapi.NewToken()
	require.NoError(t, err)
	fh, waiting, err := filesapi.HandlerWaiting(ps, token, nil)
	require.NoError(t, err)
	h := http.StripPrefix("/api/files", fh)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)

	var wg sync.WaitGroup
	results := make([]reply, 2)
	for i := range 2 {
		if i == 1 {
			<-entered // a's walk holds the slot
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/files/"+ps[i].ID+"/tree", nil)
			if err != nil {
				return
			}
			req.Header.Set(filesapi.TokenHeader, token)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return
			}
			defer func() { _ = resp.Body.Close() }()
			body, _ := io.ReadAll(resp.Body)
			results[i] = reply{status: resp.StatusCode, body: string(body)}
		}()
	}
	var freed sync.Once
	free := func() { freed.Do(func() { close(release) }) }
	defer func() { free(); wg.Wait() }() // a failed check never leaves a's walk held
	for end := time.Now().Add(20 * time.Second); waiting() < 1 && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	require.Equal(t, 1, waiting(), "b waits for a")
	assert.Zero(t, bWalked.Load(), "b's walk has not started")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1/api/files/"+ps[1].ID+"/tree", nil)
	req.Header.Set(filesapi.TokenHeader, token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), `"api.busy"`)

	free()
	wg.Wait()
	for _, r := range results {
		assert.Equal(t, http.StatusOK, r.status, "%.300s", r.body)
	}
	assert.NotZero(t, bWalked.Load())
}

// The reply's budget: base64 of the tree cap, every entry's overhead,
// the names' cap and the envelope fit the client's response cap, and the
// widest entry of each kind fits EntryOverhead.
func TestReplyBudget(t *testing.T) {
	assert.LessOrEqual(t, (filesapi.MaxTree+2)/3*4+filesapi.MaxEntries*filesapi.EntryOverhead+filesapi.MaxNames+filesapi.EnvelopeSlack,
		filesapi.MaxResponse)
	for _, e := range []any{
		filesapi.FileWire{Size: filesapi.MaxFile, SHA256: strings.Repeat("f", 64), MTime: -1 << 63},
		filesapi.SkippedWire{Kind: filesapi.KindOther, Size: 1<<63 - 1, Why: filesapi.WhyBadName},
		filesapi.SkippedWire{Kind: filesapi.KindFile, Size: 1<<63 - 1, Why: filesapi.WhyIrregular},
		filesapi.LinkWire{},
	} {
		b, err := json.Marshal(e)
		require.NoError(t, err)
		// Its empty strings are counted with the names; base64's padding
		// adds up to 3 bytes a file, a comma 1.
		assert.LessOrEqual(t, len(b)+3+1, filesapi.EntryOverhead, string(b))
	}
}

// A tree at every cap (64 MiB of files, 10 000 entries and exactly
// MaxNames of names) is served and loads through store.HTTPBackend, its
// reply under MaxResponse; one more byte of names is project.too_large.
func TestTree_AtTheNameBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("64 MiB")
	}
	if runtime.GOOS == "windows" {
		t.Skip("links")
	}
	dir := project(t)
	// What project() made: domainforge.yaml, contexts, contexts/ordering,
	// its context.yaml, contexts/empty.
	used := 0
	for _, p := range []string{"domainforge.yaml", "contexts", "contexts/ordering", "contexts/ordering/context.yaml", "contexts/empty"} {
		used += filesapi.EncodedLen(p)
	}
	entries := 5
	var have int64
	for _, p := range []string{"domainforge.yaml", "contexts/ordering/context.yaml"} {
		st, err := os.Stat(filepath.Join(dir, p))
		require.NoError(t, err)
		have += st.Size()
	}
	add := func(p string) { used += filesapi.EncodedLen(p); entries++ }
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "gen"), 0o755))
	add("gen")
	for i := range 4 {
		p := "gen/big" + itoa(i)
		f, err := os.Create(filepath.Join(dir, p))
		require.NoError(t, err)
		size := int64(filesapi.MaxFile)
		if i == 3 {
			size -= have // the tree exactly at MaxTree
		}
		require.NoError(t, f.Truncate(size))
		require.NoError(t, f.Close())
		add(p)
	}
	// Short-named empty files up to the entry cap, less the links.
	const maxTarget = 1000 // under macOS's 1024-byte limit on a link's target
	fullLink := func(p string) int { return filesapi.EncodedLen(p) + 2 + 6*maxTarget }
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "f"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "l"), 0o755))
	add("f")
	add("l")
	links := (filesapi.MaxNames-used)/fullLink("l/0000") + 1 // at least as many as the budget takes
	files := 2 + 4
	for i := 0; entries < filesapi.MaxEntries-links; i++ {
		p := "f/" + itoa(i)
		require.NoError(t, os.WriteFile(filepath.Join(dir, p), nil, 0o644))
		add(p)
		files++
	}
	require.Greater(t, filesapi.MaxNames-used, 0)
	link := func(p, target string) {
		require.NoError(t, os.Symlink(target, filepath.Join(dir, p)))
		used += filesapi.EncodedLen(p) + filesapi.EncodedLen(target)
		entries++
	}
	for i := 0; ; i++ {
		p := "l/" + strings.Repeat("0", 4-len(itoa(i))) + itoa(i)
		left := filesapi.MaxNames - used - filesapi.EncodedLen(p)
		if left <= 2+6*maxTarget {
			// The last one fills the budget exactly: '<' is 6 bytes
			// escaped, 'a' one.
			last := filepath.Join(dir, p)
			x, y := (left-2)/6, (left-2)%6
			link(p, strings.Repeat("<", x)+strings.Repeat("a", y))
			require.Equal(t, filesapi.MaxNames, used)
			require.LessOrEqual(t, entries, filesapi.MaxEntries)

			s := serve(t, filesapi.Roots{}, dir)
			r := s.get(t, "/"+s.projects[0].ID+"/tree", nil)
			require.True(t, r.env.OK, "%.300s", r.body)
			assert.LessOrEqual(t, len(r.body), filesapi.MaxResponse)
			hb := &store.HTTPBackend{Base: s.srv.URL + "/api/files", Token: s.token}
			tree, err := hb.LoadTree(store.DiskPrefix + s.projects[0].ID)
			require.NoError(t, err)
			assert.Len(t, tree.Files, files)
			assert.Len(t, tree.Links, i+1)

			// One byte more: one more 'a' in the last target.
			require.NoError(t, os.Remove(last))
			require.NoError(t, os.Symlink(strings.Repeat("<", x)+strings.Repeat("a", y+1), last))
			r = s.get(t, "/"+s.projects[0].ID+"/tree", nil)
			assert.Equal(t, "project.too_large", r.code(), "%.300s", r.body)
			assert.Contains(t, r.env.Problems[0].Message, "of names")
			return
		}
		link(p, strings.Repeat("<", maxTarget))
	}
}
