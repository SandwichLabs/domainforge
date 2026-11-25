//go:build !js

package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cli"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// wreq is a writable tab's request.
func (d *diskFixture) wreq(stdin string, words ...string) Request {
	r := d.req(words...)
	r.Writable, r.Stdin = true, stdin
	return r
}

// noTemps asserts no temp file is anywhere under root.
func noTemps(t *testing.T, root string) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		require.NoError(t, err)
		assert.False(t, filesapi.IsTemp(filepath.ToSlash(p)), "a temp file is left: %s", p)
		return nil
	}))
}

func temps(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		if err == nil && filesapi.IsTemp(filepath.ToSlash(p)) {
			out = append(out, p)
		}
		return nil
	}))
	return out
}

func conflictOf(t *testing.T, res Reply) contract.Problem {
	t.Helper()
	require.Equal(t, contract.ExitConflict, res["exit"], res["stdout"], res["stderr"])
	ps := envelope(t, res).Problems
	require.NotEmpty(t, ps)
	assert.Equal(t, model.CodeConflict, ps[0].Code, res["stdout"])
	return ps[0]
}

// An external writer (the CLI, an editor) acts just before one of the
// command's calls reaches the server: it changes, creates or removes the
// target. Each is a model.conflict (exit 5) naming the file, the outside
// write is never lost, no temp file stays, and the command run again
// succeeds (nothing half applied that its begin misreads).
func TestDisk_ExternalWriterBeforeEachCall(t *testing.T) {
	const ordering = "contexts/ordering/context.yaml"
	const billing = "contexts/billing/context.yaml"
	edit := []string{"context", "edit", "Ordering", "--description", "Edited here.", "--json"}
	add := []string{"context", "add", "Billing", "--json"}
	rmBilling := []string{"rm", "Billing", "--yes", "--json"}
	cases := []struct {
		name   string
		setup  [][]string // run first, through the bridge
		words  []string
		at     string // the call the writer acts before
		file   string
		act    string // change, create, remove
		msg    string
		expect string // what the file holds after: "outside", or "" (gone)
	}{
		{"change before begin", nil, edit, "begin", ordering, "change", "changed on disk", "outside"},
		{"change before the write", nil, edit, "write", ordering, "change", "changed on disk", "outside"},
		{"change before the rename", nil, edit, "rename", ordering, "change", "changed on disk", "outside"},
		{"remove before the rename", nil, edit, "rename", ordering, "remove", "changed on disk", ""},
		{"create before the write", nil, add, "write", billing, "create", "changed on disk", "outside"},
		{"create before the rename", nil, add, "rename", billing, "create", "changed on disk", "outside"},
		{"change before the remove", [][]string{add}, rmBilling, "remove", billing, "change", "changed on disk", "outside"},
		{"remove before the remove", [][]string{add}, rmBilling, "remove", billing, "remove", "changed on disk", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := newDisk(t)
			b := diskBridge()
			for _, s := range c.setup {
				require.Equal(t, 0, b.Run(d.wreq("", s...))["exit"])
			}
			p := filepath.Join(d.dir, filepath.FromSlash(c.file))
			outside := "name: Outside\n# written by another program\n"
			if old, err := os.ReadFile(p); err == nil {
				outside = string(old) + "# written by another program\n" // still a valid context
			}
			var once sync.Once
			d.setBefore(func(call string, _ *http.Request) {
				if call != c.at {
					return
				}
				once.Do(func() {
					switch c.act {
					case "change", "create": // off the test goroutine: assert, never require
						assert.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
						assert.NoError(t, os.WriteFile(p, []byte(outside), 0o644))
					case "remove":
						assert.NoError(t, os.Remove(p))
					}
				})
			})
			res := b.Run(d.wreq("", c.words...))
			d.setBefore(nil)
			pr := conflictOf(t, res)
			assert.Contains(t, pr.Message, c.msg)
			if c.at != "begin" {
				assert.Equal(t, c.file, pr.Location, "the conflict names the file")
			}
			got, err := os.ReadFile(p)
			if c.expect == "" {
				assert.ErrorIs(t, err, os.ErrNotExist)
			} else {
				require.NoError(t, err)
				assert.Equal(t, outside, string(got), "the outside write is never lost")
			}
			noTemps(t, d.dir)
			assert.NotContains(t, res["stdout"], d.dir)

			// Run again: it loads what is there now and its begin agrees.
			if c.expect == "outside" && c.file == billing && c.words[0] == "context" {
				require.NoError(t, os.Remove(p)) // the outside file is not a context the model knows
			}
			again := b.Run(d.wreq("", c.words...))
			if c.expect == "" {
				return // the outside writer removed it: the model is what that left
			}
			assert.Equal(t, 0, again["exit"], again["stdout"], again["stderr"])
			noTemps(t, d.dir)
		})
	}
}

// The lease runs out mid-command (a tab frozen past its TTL): the server
// removes the command's temp file, the command's next call is
// files.lease_lost, reported as model.conflict with its own message; no
// temp file stays, the next Load is a full one (never the kept tree), and
// the next command's begin sees the disk as it is.
func TestDisk_LeaseExpiresMidCommand(t *testing.T) {
	for _, at := range []int{1, 3} { // the first rename, and the third of a context's move
		t.Run("at rename "+strconv.Itoa(at), func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "checkout")
			require.NoError(t, os.CopyFS(dir, os.DirFS("../../examples/checkout")))
			d := serveDiskDirWith(t, dir, filesapi.Roots{LeaseTTL: 2 * time.Second})
			b := diskBridge()
			words := []string{"context", "edit", "Ordering", "--description", "Edited here.", "--json"}
			if at > 1 {
				words = []string{"rename", "Ordering", "Sales", "--json"}
			}
			n := 0
			d.setBefore(func(call string, _ *http.Request) {
				if call != "rename" {
					return
				}
				if n++; n == at {
					// The expiry timer removes the temp the lease wrote.
					assert.Eventually(t, func() bool { return len(temps(t, dir)) == 0 }, 20*time.Second, 10*time.Millisecond)
				}
			})
			res := b.Run(d.wreq("", words...))
			d.setBefore(nil)
			pr := conflictOf(t, res)
			assert.Contains(t, pr.Message, "write lease expired")
			noTemps(t, dir)

			before := len(d.statuses())
			check := b.Run(d.req("validate", "--json"))
			assert.Equal(t, []int{200}, d.statuses()[before:before+1], "a full Load after a write of its own")
			if at == 1 {
				assert.Equal(t, 0, check["exit"], check["stdout"])
				again := b.Run(d.wreq("", words...))
				assert.Equal(t, 0, again["exit"], again["stdout"], again["stderr"])
				got, err := os.ReadFile(filepath.Join(dir, "contexts/ordering/context.yaml"))
				require.NoError(t, err)
				assert.Contains(t, string(got), "Edited here.")
			}
			noTemps(t, dir)
		})
	}
}

// Two tabs (two bridges, each its own session), standing in for two
// browsers, add terms to one glossary at once: each command succeeds or is
// a conflict (files.busy at begin, files.changed), and no success is ever
// lost.
func TestDisk_TwoTabsRace(t *testing.T) {
	d := newDisk(t)
	tabs := []*Bridge{diskBridge(), diskBridge()}
	const each = 6
	var mu sync.Mutex
	won := map[string]bool{}
	conflicts := 0
	var wg sync.WaitGroup
	for ti, b := range tabs {
		wg.Go(func() {
			for i := range each {
				name := "T" + strconv.Itoa(ti) + "x" + strconv.Itoa(i)
				res := b.Run(d.wreq("", "term", "add", name, "--definition", "A term.", "--json"))
				mu.Lock()
				switch res["exit"] {
				case 0:
					won[name] = true
				case contract.ExitConflict:
					conflicts++
					assert.Equal(t, model.CodeConflict, envelope(t, res).Problems[0].Code)
				default:
					t.Errorf("%s: exit %v: %v %v", name, res["exit"], res["stdout"], res["stderr"])
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	require.NotEmpty(t, won)
	res := diskBridge().Run(d.req("term", "list", "--json"))
	require.Equal(t, 0, res["exit"])
	out, _ := res["stdout"].(string)
	for _, ti := range []string{"0", "1"} {
		for i := range each {
			name := "T" + ti + "x" + strconv.Itoa(i)
			assert.Equal(t, won[name], strings.Contains(out, `"`+name+`"`), "%s: a success is listed, a conflict is not", name)
		}
	}
	noTemps(t, d.dir)
	t.Logf("%d won, %d conflicts", len(won), conflicts)
}

// The server dies mid-command (its handler aborted before a rename, the
// listener closed): the command is files.unavailable (exit 4, never 70);
// a new server on the same directory serves a tree that loads, which
// leaves out the dead server's temp file (as a native crash's leftover),
// and the command run again finishes the job.
func TestDisk_ServerKilledMidApply(t *testing.T) {
	d := newDisk(t)
	b := diskBridge()
	require.Equal(t, 0, b.Run(d.wreq("", "context", "add", "Billing", "--json"))["exit"])
	require.Equal(t, 0, b.Run(d.wreq("", "object", "add", "Billing.Invoice", "--kind", "aggregate", "--json"))["exit"])
	n := 0
	d.setBefore(func(call string, _ *http.Request) {
		if call == "rename" {
			if n++; n == 2 {
				d.srv.Listener.Close()
				panic(http.ErrAbortHandler) // the server goes before it renames
			}
		}
	})
	res := b.Run(d.wreq("", "gen", "all", "--json"))
	assert.Equal(t, contract.ExitUnavailable, res["exit"], res["stdout"], res["stderr"])
	assert.Equal(t, filesapi.CodeUnavailable, envelope(t, res).Problems[0].Code)
	left := temps(t, d.dir)
	assert.Len(t, left, 1, "the dead server's temp file stays on disk")

	d2 := serveDiskDir(t, d.dir)
	check := b.Run(d2.req("validate", "--json"))
	assert.Equal(t, 0, check["exit"], check["stdout"])
	again := b.Run(d2.wreq("", "gen", "all", "--json"))
	require.Equal(t, 0, again["exit"], again["stdout"], again["stderr"])
	assert.Equal(t, left, temps(t, d.dir), "only the leftover, never one of this run's")
	diff := b.Run(d2.wreq("", "gen", "diff", "--json"))
	assert.Equal(t, 0, diff["exit"])
	assert.Contains(t, diff["stdout"], `"up_to_date": true`, "every file is the one gen writes")
}

// The command is cancelled while its rename is in flight: the server sees
// the call's context gone and does not rename late, the bridge ends the
// lease on a context of its own (so no files.busy for the next command),
// the server removes the temp file, and the next command writes.
func TestDisk_CancelMidWrite(t *testing.T) {
	d := newDisk(t)
	b := diskBridge()
	d.setBefore(func(call string, r *http.Request) {
		if call == "rename" {
			body, _ := io.ReadAll(r.Body) // read, so the server sees the client go
			r.Body = io.NopCloser(bytes.NewReader(body))
			b.Cancel(9)
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
				t.Error("the server never saw the client go")
			}
		}
	})
	req := d.wreq("", "context", "edit", "Ordering", "--description", "Edited here.", "--json")
	req.ID = 9
	res := b.Run(req)
	d.setBefore(nil)
	assert.Equal(t, contract.ExitUnavailable, res["exit"])
	assert.Equal(t, contract.CodeCancelled, envelope(t, res).Problems[0].Code)
	require.Eventually(t, func() bool { return len(temps(t, d.dir)) == 0 }, 10*time.Second, 10*time.Millisecond)
	got, err := os.ReadFile(filepath.Join(d.dir, "contexts/ordering/context.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(got), "Edited here.", "never renamed late")
	req.ID = 10
	again := b.Run(req)
	assert.Equal(t, 0, again["exit"], again["stdout"], again["stderr"])
}

// Round trips on a disk project: a dry run is the real run (the same
// output but dry_run, nothing sent but the tree), a second run changes
// nothing and sends no write, export then apply is a no-op, and a write
// guarded by a dry run's stamp refuses when the disk changed since.
func TestDisk_RoundTrips(t *testing.T) {
	w := newTwin(t)
	d, b := w.d, w.b
	doc := "contexts:\n  - name: Billing\n    description: Invoices.\n"
	run := func(stdin string, ids model.IDs, words ...string) (int, string) {
		req := d.wreq(stdin, words...)
		st := &runState{ctx: context.Background()}
		defer st.close()
		opts := b.options(req, st)
		opts.IDs = ids
		var out, errb bytes.Buffer
		code := cli.Run(context.Background(), req.Args, &out, &errb, opts)
		return code, out.String() + errb.String()
	}

	before := diskTree(t, d.dir)
	n := d.nCalls()
	dc, dry := run(doc, seeded(), "apply", "-f", "-", "--dry-run", "--json")
	require.Equal(t, 0, dc, dry)
	assert.Equal(t, []string{"tree"}, d.callsSince(n), "a dry run sends no write")
	assert.Equal(t, before, diskTree(t, d.dir))
	rc, real := run(doc, seeded(), "apply", "-f", "-", "--json")
	require.Equal(t, 0, rc, real)
	assert.Equal(t, changesOf(t, dry), changesOf(t, real), "the dry run is the run")

	after := diskTree(t, d.dir)
	n = d.nCalls()
	sc, second := run(doc, seeded(), "apply", "-f", "-", "--json")
	require.Equal(t, 0, sc, second)
	assert.Equal(t, []string{"tree"}, d.callsSince(n), "a second run writes nothing")
	assert.Equal(t, after, diskTree(t, d.dir))

	ec, exported := run("", seeded(), "export")
	require.Equal(t, 0, ec, exported)
	n = d.nCalls()
	ac, applied := run(exported, seeded(), "apply", "-f", "-", "--json")
	require.Equal(t, 0, ac, applied)
	assert.Equal(t, []string{"tree"}, d.callsSince(n), "export then apply writes nothing")
	assert.Equal(t, after, diskTree(t, d.dir))

	// A write guarded by its dry run's stamp.
	dreq := d.wreq("", "gen", "all", "--dry-run", "--json")
	dreq.Stamp = true
	dres := b.Run(dreq)
	require.Equal(t, 0, dres["exit"])
	stamp, _ := dres["stamp"].(string)
	require.NotEmpty(t, stamp)
	p := filepath.Join(d.dir, "contexts/payments/context.yaml")
	data, err := os.ReadFile(p)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(p, append(data, []byte("# a comment from outside\n")...), 0o644))
	g := d.wreq("", "gen", "all", "--json")
	g.Guard = stamp
	n = d.nCalls()
	gres := b.Run(g)
	assert.Equal(t, contract.ExitConflict, gres["exit"], gres["stdout"])
	assert.Equal(t, []string{"tree"}, d.callsSince(n), "a stale dry run writes nothing")
	require.NoError(t, os.WriteFile(p, data, 0o644))
	g.Guard = stamp
	assert.Equal(t, 0, b.Run(g)["exit"], "the disk as the dry run saw it again: the write goes")
	_ = store.DiskPrefix
}

// changesOf is an apply's created and updated elements and its files'
// ops, paths and line counts (a dry run adds the diffs).
func changesOf(t *testing.T, out string) any {
	t.Helper()
	var env struct {
		Data struct {
			Created, Updated []string
			Files            []struct {
				Op, Path       string
				Added, Removed int
			}
		}
	}
	require.NoError(t, json.Unmarshal([]byte(out), &env), out)
	require.NotEmpty(t, env.Data.Files)
	return env.Data
}
