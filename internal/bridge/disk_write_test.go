//go:build !js

package bridge

import (
	"bytes"
	"context"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/cli"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/filesapi"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// seeded is an IDs source both sides of a twin run share the seed of, so
// they mint the same identities.
func seeded() model.IDs {
	return model.NewULIDs(func() time.Time { return time.UnixMilli(1_790_000_000_000) }, rand.NewChaCha8([32]byte{7}))
}

// twin is the checkout example copied twice: one copy written natively
// (OSFiles), one through a files API (HTTPBackend), with one bridge for
// the page side.
type twin struct {
	native string
	d      *diskFixture
	b      *Bridge
	ids    map[bool]model.IDs
}

func newTwin(t *testing.T) *twin {
	t.Helper()
	base := t.TempDir()
	nd := filepath.Join(base, "native", "checkout")
	hd := filepath.Join(base, "http", "checkout")
	for _, d := range []string{nd, hd} {
		require.NoError(t, os.CopyFS(d, os.DirFS("../../examples/checkout")))
	}
	return &twin{native: nd, d: serveDiskDir(t, hd), b: diskBridge(), ids: map[bool]model.IDs{true: seeded(), false: seeded()}}
}

// run runs one command on one side, a writable tab's request, with the
// options the bridge gives it (the native side's files OSFiles over its
// copy).
func (w *twin) run(t *testing.T, native bool, stdin string, words ...string) (int, string, string) {
	t.Helper()
	req := w.d.req(words...)
	req.Writable, req.Stdin = true, stdin
	st := &runState{ctx: context.Background()}
	defer st.close()
	opts := w.b.options(req, st)
	opts.IDs = w.ids[native]
	if native {
		opts.OpenFiles = func(dir string) (core.Files, error) {
			require.Equal(t, req.Project, dir)
			return store.Open(w.native)
		}
	}
	var out, errb bytes.Buffer
	code := cli.Run(context.Background(), req.Args, &out, &errb, opts)
	return code, out.String(), errb.String()
}

// entry is one entry of a tree on disk: its kind, mode and bytes.
type entry struct {
	mode fs.FileMode
	data string
}

// diskTree is every entry under root but the temp files, which must not
// be there at all (checked).
func diskTree(t *testing.T, root string) map[string]entry {
	t.Helper()
	out := map[string]entry{}
	require.NoError(t, filepath.WalkDir(root, func(p string, de fs.DirEntry, err error) error {
		require.NoError(t, err)
		rel, err := filepath.Rel(root, p)
		require.NoError(t, err)
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		assert.False(t, filesapi.IsTemp(rel), "a temp file is left: %s", rel)
		info, err := de.Info()
		require.NoError(t, err)
		e := entry{mode: info.Mode()}
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			require.NoError(t, err)
			e.data = string(b)
		}
		out[rel] = e
		return nil
	}))
	return out
}

// writeScript is the write operations the twin test runs in order, each
// with its exit on the checkout example: model apply (adding), the edit
// commands, the generic rename (a context's directory moved) and rm, gen
// writing gen/ (and a second gen changing nothing), fmt, and back.
var writeScript = []struct {
	stdin string
	words []string
	exit  int
}{
	{"", []string{"context", "add", "Shipping", "--description", "Moving parcels.", "--json"}, 0},
	{"contexts:\n  - name: Billing\n    description: Invoices and credit notes.\n", []string{"apply", "-f", "-", "--json"}, 0},
	{"", []string{"object", "add", "Billing.Invoice", "--kind", "aggregate", "--json"}, 0},
	{"", []string{"object", "field", "add", "Billing.Invoice", "id", "uuid", "--identity", "--json"}, 0},
	{"", []string{"term", "add", "Parcel", "--definition", "A box on its way.", "--json"}, 0},
	{"", []string{"req", "add", "--title", "Ship it", "--body", "The system shall ship paid orders.", "--json"}, 0},
	{"", []string{"rename", "Ordering", "Sales", "--json"}, 0},
	{"", []string{"context", "edit", "Sales", "--description", "Selling.", "--json"}, 0},
	{"", []string{"gen", "all", "--json"}, 0},
	{"", []string{"gen", "all", "--json"}, 0},
	{"", []string{"rm", "Shipping", "--yes", "--json"}, 0},
	{"", []string{"rm", "Billing.Invoice", "--yes", "--json"}, 0},
	{"", []string{"fmt", "--json"}, 0},
	{"", []string{"rename", "Sales", "Ordering", "--json"}, 0},
	{"", []string{"gen", "all", "--json"}, 0},
	{"", []string{"validate", "--json"}, 0},
}

// The same write commands, natively (OSFiles) and through the files API
// (HTTPBackend and filesapi) on twin copies: byte-equal output, the exit
// each is known to have, byte-equal trees (modes too) after each, no temp
// file left, and the writes really went through the write calls.
func TestDisk_WriteParity(t *testing.T) {
	w := newTwin(t)
	for i, step := range writeScript {
		name := strings.Join(step.words, " ")
		nc, nout, nerr := w.run(t, true, step.stdin, step.words...)
		before := w.d.nCalls()
		hc, hout, herr := w.run(t, false, step.stdin, step.words...)
		calls := w.d.callsSince(before)
		t.Logf("%d %s: %v", i, name, calls)
		require.Equal(t, step.exit, nc, "%d %s: native: %s%s", i, name, nout, nerr)
		assert.Equal(t, nc, hc, "%d %s: exit", i, name)
		assert.Equal(t, nout, hout, "%d %s: stdout", i, name)
		assert.Equal(t, nerr, herr, "%d %s: stderr", i, name)
		assert.Equal(t, diskTree(t, w.native), diskTree(t, w.d.dir), "%d %s: the trees", i, name)
		assert.NotContains(t, hout+herr, w.d.dir, "no server path")
		require.NotEmpty(t, calls)
		assert.Equal(t, "tree", calls[0], "%d %s: %v", i, name, calls)
		if len(calls) > 1 {
			assert.Equal(t, "begin", calls[1], "%d %s: the first write begins the lease: %v", i, name, calls)
			assert.Equal(t, "end", calls[len(calls)-1], "%d %s: the lease ends with the command: %v", i, name, calls)
		}
	}
}
