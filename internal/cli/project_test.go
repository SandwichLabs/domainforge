//go:build !js

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/assets"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// exampleDir is resolved at package init, before any test changes directory.
var exampleDir = func() string {
	d, err := filepath.Abs(filepath.Join("..", "..", "examples", "checkout"))
	if err != nil {
		panic(err)
	}
	return d
}()

// seededIDs mints deterministic ULIDs. Give every command of one test the
// same source, or two runs mint the same identities.
func seededIDs(seed byte) model.IDs {
	return model.NewULIDs(func() time.Time { return time.UnixMilli(1_790_000_000_000) }, rand.NewChaCha8([32]byte{seed}))
}

// knownTerms is a schema database that has every term, so the example's
// mappings check out.
type knownTerms struct{ fixtureSearcher }

func (knownTerms) Lookup(_ context.Context, ids []string) (core.TermSet, error) {
	out := core.TermSet{Version: "30.1", Found: map[string]bool{}}
	for _, id := range ids {
		out.Found[id] = true
	}
	return out, nil
}

func (knownTerms) Show(_ context.Context, id string) (core.SchemaTerm, error) {
	return core.SchemaTerm{TermRef: core.TermRef{ID: id}}, nil
}

// copyExample copies examples/checkout (without model.yaml) to a new
// directory.
func copyExample(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	require.NoError(t, fs.WalkDir(os.DirFS(exampleDir), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == "model.yaml" {
			return err
		}
		data, err := os.ReadFile(filepath.Join(exampleDir, p))
		if err != nil {
			return err
		}
		require.NoError(t, os.MkdirAll(filepath.Join(dst, filepath.Dir(p)), 0o755))
		return os.WriteFile(filepath.Join(dst, p), data, 0o644)
	}))
	return dst
}

// project runs commands against a project directory on disk.
type project struct {
	t      *testing.T
	dir    string
	schema core.SchemaDB
	ids    model.IDs
	stdin  string
}

func newProject(t *testing.T, dir string) *project {
	return &project{t: t, dir: dir, ids: seededIDs(7)}
}

func (p *project) run(args ...string) result {
	p.t.Helper()
	schema := p.schema
	return runWith(p.t, Options{
		Seams:     SchemaOnly(func(Env) core.SchemaDB { return schema }),
		OpenFiles: func(dir string) (core.Files, error) { return store.Open(dir) },
		IDs:       p.ids,
		Stdin:     strings.NewReader(p.stdin),
	}, append(args, "--project", p.dir)...)
}

// envelope decodes a --json result.
func envelope(t *testing.T, r result) (env struct {
	OK       bool               `json:"ok"`
	Data     json.RawMessage    `json:"data"`
	Problems []contract.Problem `json:"problems"`
	Next     []string           `json:"next"`
}) {
	t.Helper()
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &env), r.stdout)
	return env
}

func compact(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var b bytes.Buffer
	require.NoError(t, json.Compact(&b, raw))
	return b.String()
}

func problemCodes(ps []contract.Problem) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.Code)
	}
	return out
}

func writeFile(t *testing.T, path, content string) string {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
	return path
}

func TestProject_Golden(t *testing.T) {
	const newObject = `
contexts:
  - name: Payments
    objects:
      - name: Refund
        kind: value_object
        fields:
          - {name: amount, type: Ordering.Money, required: true}
`
	cases := []struct {
		name     string
		setup    func(t *testing.T) *project
		args     []string
		wantCode int
	}{
		{"init.json", func(t *testing.T) *project { return newProject(t, t.TempDir()) },
			[]string{"init", "Checkout", "--json"}, contract.ExitOK},
		{"init_dry_run.txt", func(t *testing.T) *project { return newProject(t, t.TempDir()) },
			[]string{"init", "Checkout", "--namespace", "com.example.shop", "--schemaorg-version", "29.0", "--dry-run"}, contract.ExitOK},
		{"init_exists.json", func(t *testing.T) *project { return newProject(t, copyExample(t)) },
			[]string{"init", "Checkout", "--json"}, contract.ExitConflict},
		{"init_conflict.json", func(t *testing.T) *project {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "glossary.yaml"), "terms:\n  - name: Order\n")
			return newProject(t, dir)
		}, []string{"init", "Checkout", "--json"}, contract.ExitConflict},
		{"init_bad_template.json", func(t *testing.T) *project { return newProject(t, t.TempDir()) },
			[]string{"init", "Checkout", "--template", "ddd", "--json"}, contract.ExitUsage},
		{"init_template_booking.txt", func(t *testing.T) *project { return newProject(t, t.TempDir()) },
			[]string{"init", "Rooms", "--template", "booking", "--dry-run"}, contract.ExitOK},
		{"show.txt", func(t *testing.T) *project { return newProject(t, fixedManifestTime(t, copyExample(t))) },
			[]string{"project", "show"}, contract.ExitOK},
		{"edit_namespace_dry_run.txt", func(t *testing.T) *project { return newProject(t, copyExample(t)) },
			[]string{"project", "edit", "--namespace", "org.acme.shop", "--dry-run"}, contract.ExitOK},
		{"edit_nothing.json", func(t *testing.T) *project { return newProject(t, copyExample(t)) },
			[]string{"project", "edit", "--json"}, contract.ExitUsage},
		{"list_unavailable.json", func(t *testing.T) *project { return newProject(t, copyExample(t)) },
			[]string{"project", "list", "--json"}, contract.ExitUnavailable},
		{"validate.json", func(t *testing.T) *project { return newProject(t, copyExample(t)) },
			[]string{"validate", "--json"}, contract.ExitOK},
		{"validate.txt", func(t *testing.T) *project {
			p := newProject(t, copyExample(t))
			p.schema = knownTerms{}
			return p
		}, []string{"validate"}, contract.ExitOK},
		{"validate_errors.json", func(t *testing.T) *project {
			p := newProject(t, copyExample(t))
			p.schema = fixtureSearcher{} // knows no terms
			return p
		}, []string{"validate", "--json"}, contract.ExitInvalid},
		{"validate_no_project.json", func(t *testing.T) *project { return newProject(t, t.TempDir()) },
			[]string{"validate", "--json"}, contract.ExitNotFound},
		{"export.yaml", func(t *testing.T) *project { return newProject(t, copyExample(t)) },
			[]string{"export"}, contract.ExitOK},
		{"export.json", func(t *testing.T) *project { return newProject(t, copyExample(t)) },
			[]string{"export", "--json"}, contract.ExitOK},
		{"apply_dry_run.txt", func(t *testing.T) *project {
			p := newProject(t, copyExample(t))
			p.stdin = newObject
			return p
		}, []string{"apply", "-f", "-", "--dry-run"}, contract.ExitOK},
		{"apply.json", func(t *testing.T) *project {
			p := newProject(t, copyExample(t))
			p.stdin = newObject
			return p
		}, []string{"apply", "-f", "-", "--json"}, contract.ExitOK},
		{"apply_not_in_document.json", func(t *testing.T) *project {
			p := newProject(t, copyExample(t))
			p.stdin = "contexts:\n  - name: Ordering\n    objects:\n      - name: Order\n"
			return p
		}, []string{"apply", "-f", "-", "--json"}, contract.ExitOK},
		{"apply_invalid.json", func(t *testing.T) *project {
			p := newProject(t, copyExample(t))
			p.stdin = "contexts:\n  - name: Ordering\n    objects:\n      - {name: Order, kind: aggregat}\n"
			return p
		}, []string{"apply", "-f", "-", "--json"}, contract.ExitInvalid},
		{"apply_semantic_error.json", func(t *testing.T) *project {
			p := newProject(t, copyExample(t))
			p.stdin = "contexts:\n  - name: Ordering\n    objects:\n      - {name: Refund, kind: value_object, fields: [{name: total, type: Monee}]}\n"
			return p
		}, []string{"apply", "-f", "-", "--json"}, contract.ExitOK},
		{"init_stray_files.json", func(t *testing.T) *project {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, "contexts", "sales", "context.yaml"), "name: Sales\n")
			return newProject(t, dir)
		}, []string{"init", "Checkout", "--json"}, contract.ExitConflict},
		{"apply_parse_error.json", func(t *testing.T) *project {
			p := newProject(t, copyExample(t))
			p.stdin = "contexts:\n  - name: Ordering\n    objets: []\n"
			return p
		}, []string{"apply", "-f", "-", "--json"}, contract.ExitInvalid},
		{"apply_no_document.json", func(t *testing.T) *project { return newProject(t, copyExample(t)) },
			[]string{"apply", "--json"}, contract.ExitUsage},
		{"fmt_dry_run.txt", func(t *testing.T) *project {
			dir := copyExample(t)
			path := filepath.Join(dir, "contexts", "ordering", "objects", "customer.yaml")
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			writeFile(t, path, strings.Replace(string(data), "name: Customer", "name: Client", 1))
			return newProject(t, dir)
		}, []string{"fmt", "--dry-run"}, contract.ExitOK},
		{"fmt.json", func(t *testing.T) *project { return newProject(t, copyExample(t)) },
			[]string{"fmt", "--json"}, contract.ExitOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.setup(t).run(tc.args...)
			assert.Equal(t, tc.wantCode, r.code, "stdout: %s\nstderr: %s", r.stdout, r.stderr)
			golden(t, "project_"+tc.name, r.stdout)
		})
	}
}

// fixedManifestTime dates gen/.manifest, so project show's last
// generation is stable.
func fixedManifestTime(t *testing.T, dir string) string {
	t.Helper()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	require.NoError(t, os.Chtimes(filepath.Join(dir, "gen", ".manifest"), at, at))
	return dir
}

// project delete, by directory: a dry run lists the files, a run without
// yes or with the wrong name is refused.
func TestProject_DeleteGolden(t *testing.T) {
	dir := copyExample(t)
	p := newProject(t, dir)
	r := p.run("project", "delete", dir, "--dry-run")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	golden(t, "project_delete_dry_run.txt", r.stdout)
	r = p.run("project", "delete", dir, "--json")
	assert.Equal(t, contract.ExitUsage, r.code)
	assert.Equal(t, []string{core.CodeConfirmRequired}, problemCodes(envelope(t, r).Problems))
	r = p.run("project", "delete", dir, "--yes", "--confirm-name", "checkout", "--json")
	assert.Equal(t, contract.ExitUsage, r.code)
	assert.Equal(t, []string{core.CodeConfirmName}, problemCodes(envelope(t, r).Problems))
	_, err := os.Stat(filepath.Join(dir, "domainforge.yaml"))
	require.NoError(t, err, "nothing was deleted")
	r = p.run("project", "delete", dir, "--yes", "--confirm-name", "Checkout")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, entries, "every file of the example is the project's own")
}

// Dry runs write nothing.
func TestProject_DryRunWritesNothing(t *testing.T) {
	snapshot := func(dir string) map[string]string {
		out := map[string]string{}
		require.NoError(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(p)
			out[p] = string(data)
			return err
		}))
		return out
	}
	model, err := os.ReadFile(filepath.Join(exampleDir, "model.yaml"))
	require.NoError(t, err)

	empty := newProject(t, t.TempDir())
	r := empty.run("init", "Checkout", "--dry-run")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	assert.Empty(t, snapshot(empty.dir))

	for _, args := range [][]string{{"apply", "-f", "-", "--dry-run"}, {"fmt", "--dry-run"}} {
		p := newProject(t, copyExample(t))
		p.stdin = strings.ReplaceAll(string(model), "Customer", "Client")
		before := snapshot(p.dir)
		r := p.run(args...)
		require.Equal(t, contract.ExitOK, r.code, r.stderr)
		assert.Equal(t, before, snapshot(p.dir), "%v", args)
	}
}

// Phase 2's exit property: export, then apply of its output into a copy of
// the project, changes nothing and reports nothing. Every way of getting the
// document works: text output, the data of --json and of -o yaml.
func TestProject_ExportThenApplyChangesNothing(t *testing.T) {
	src := newProject(t, copyExample(t))
	text := src.run("export")
	require.Equal(t, contract.ExitOK, text.code, text.stderr)
	asJSON := src.run("export", "--json")
	require.Equal(t, contract.ExitOK, asJSON.code)
	asYAML := src.run("export", "-o", "yaml")
	require.Equal(t, contract.ExitOK, asYAML.code)
	var wrapped struct {
		Data any `yaml:"data"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(asYAML.stdout), &wrapped))
	yamlData, err := yaml.Marshal(wrapped.Data)
	require.NoError(t, err)

	for name, doc := range map[string]string{
		"text":      text.stdout,
		"json data": string(envelope(t, asJSON).Data),
		"yaml data": string(yamlData),
	} {
		t.Run(name, func(t *testing.T) {
			dst := newProject(t, copyExample(t))
			dst.schema = knownTerms{}
			path := writeFile(t, filepath.Join(t.TempDir(), "model.yaml"), doc)
			r := dst.run("apply", "-f", path, "--json")
			require.Equal(t, contract.ExitOK, r.code, r.stdout)
			env := envelope(t, r)
			assert.Empty(t, env.Problems)
			assert.JSONEq(t, `{"dry_run": false, "created": [], "updated": [], "files": []}`, string(env.Data))
		})
	}
}

// examples/checkout/model.yaml applied to a new project gives the example
// (identities aside), validates clean, and applying it again is a no-op.
func TestProject_ApplyModelYAMLIntoANewProject(t *testing.T) {
	p := newProject(t, t.TempDir())
	p.schema = knownTerms{}
	r := p.run("init", "Checkout", "--schemaorg-version", "30.1")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	modelYAML := filepath.Join(exampleDir, "model.yaml")
	r = p.run("apply", "-f", modelYAML, "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Empty(t, envelope(t, r).Problems)

	r = p.run("validate", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Empty(t, envelope(t, r).Problems)

	assert.Equal(t, exportWithoutMeta(t, exampleDir), exportWithoutMeta(t, p.dir))

	r = p.run("apply", "-f", modelYAML, "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.JSONEq(t, `{"dry_run": false, "created": [], "updated": [], "files": []}`, string(envelope(t, r).Data))
}

// exportWithoutMeta is a project's model as people write it.
func exportWithoutMeta(t *testing.T, dir string) string {
	t.Helper()
	files, err := store.Open(dir)
	require.NoError(t, err)
	defer func() { _ = files.Close() }()
	p, err := model.Load(files)
	require.NoError(t, err)
	doc := model.Export(p)
	doc.Meta = nil
	for _, t := range doc.Glossary {
		t.Meta = nil
	}
	for _, c := range doc.Contexts {
		c.Meta = nil
		for _, o := range c.Objects {
			o.Meta = nil
			for _, f := range o.Fields {
				f.Meta = nil
			}
			for _, m := range o.Machines {
				m.Meta = nil
				for _, s := range m.States {
					s.Meta = nil
				}
				for _, tr := range m.Transitions {
					tr.Meta = nil
				}
			}
			for _, r := range o.Rules {
				r.Meta = nil
			}
		}
		for _, f := range c.Flows {
			f.Meta = nil
			for _, s := range f.Steps {
				s.Meta = nil
			}
		}
	}
	out, err := model.EncodeDocument(doc)
	require.NoError(t, err)
	return string(out)
}

func TestProject_ApplyReadsFiles(t *testing.T) {
	p := newProject(t, copyExample(t))
	r := p.run("apply", "-f", filepath.Join(t.TempDir(), "missing.yaml"), "--json")
	assert.Equal(t, contract.ExitNotFound, r.code)
	assert.Equal(t, []string{"file.not_found"}, problemCodes(envelope(t, r).Problems))

	path := writeFile(t, filepath.Join(t.TempDir(), "doc.json"), `{"glossary": [{"name": "Refund", "definition": "Money returned."}]}`)
	r = p.run("apply", "--file", path, "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, compact(t, envelope(t, r).Data), `"created":["term Refund"]`)
	data, err := os.ReadFile(filepath.Join(p.dir, "glossary.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "  - name: Refund\n    definition: Money returned.\n")
}

func TestProject_InitMergesToolConfig(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "domainforge.yaml"), "# tool settings\noutput: text\n")
	p := newProject(t, dir)
	r := p.run("init", "Shop", "--namespace", "com.example.shop")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	data, err := os.ReadFile(filepath.Join(dir, "domainforge.yaml"))
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(string(data), "project:\n  name: Shop\n"), string(data))
	assert.Contains(t, string(data), "# tool settings\noutput: text\n", "tool config and its comment are kept")
}

func TestProject_InitRejectsBadInput(t *testing.T) {
	for _, args := range [][]string{
		{"init", "Shop", "--namespace", "shop"},
		{"init", "  "},
		{"init", "Café ☕", "--template", "blank"}, // a namespace cannot be made from it... unless ASCII remains
		{"init", "☕"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			r := newProject(t, t.TempDir()).run(append(args, "--json")...)
			if args[1] == "Café ☕" {
				assert.Equal(t, contract.ExitOK, r.code, r.stdout) // com.example.caf
				return
			}
			assert.Equal(t, contract.ExitUsage, r.code, r.stdout)
		})
	}
}

// fmt after a hand rename rewrites the stale reference and moves the file.
func TestProject_FmtRewritesStaleNames(t *testing.T) {
	dir := copyExample(t)
	path := filepath.Join(dir, "contexts", "ordering", "objects", "customer.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	writeFile(t, path, strings.Replace(string(data), "name: Customer", "name: Client", 1))
	p := newProject(t, dir)

	r := p.run("validate", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, problemCodes(envelope(t, r).Problems), "meta.stale_name")

	r = p.run("fmt", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, compact(t, envelope(t, r).Data), `"renamed":1`)
	order, err := os.ReadFile(filepath.Join(dir, "contexts", "ordering", "objects", "order.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(order), "type: ref Client\n")
	_, err = os.Stat(filepath.Join(dir, "contexts", "ordering", "objects", "client.yaml"))
	require.NoError(t, err)

	r = p.run("fmt", "--json")
	assert.JSONEq(t, `{"dry_run": false, "renamed": 0, "files": []}`, string(envelope(t, r).Data))
}

// Text-mode validate reports problems on stderr with their locations.
func TestProject_ValidateTextShowsLocations(t *testing.T) {
	p := newProject(t, copyExample(t))
	p.schema = fixtureSearcher{}
	r := p.run("validate")
	assert.Equal(t, contract.ExitInvalid, r.code)
	assert.Empty(t, r.stdout)
	assert.Contains(t, r.stderr, "error: schema:Order is not a term in the pinned schema.org release\n  at:  contexts/ordering/objects/order.yaml:1 (Order)\n")
	assert.True(t, bytes.Contains([]byte(r.stderr), []byte("fix: domainforge schema search")))
}

// Schema checks never download a database (S2): with db.url pointing at a
// server and db.auto_pull on, validate and apply (dry run or not) make no
// request, and report the mappings as unchecked.
func TestProject_SchemaChecksNeverDownload(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "no", http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	cfg := writeFile(t, filepath.Join(t.TempDir(), "config.yaml"), "db:\n  url: "+srv.URL+"\n  auto_pull: true\n")

	dir := copyExample(t)
	for i, args := range [][]string{
		{"validate"},
		{"apply", "-f", "-", "--dry-run"},
		{"apply", "-f", "-"},
		{"object", "show", "Ordering.Order"},
		{"schema", "map", "Ordering.OrderPlaced", "schema:Order"},
		{"object", "field", "add", "Ordering.Customer", "phone", "string", "--schema", "telephone"},
	} {
		r := runWith(t, Options{
			Seams: SchemaOnly(func(env Env) core.SchemaDB {
				return assets.New(env.Config, env.Log, assets.Options{Version: "test"}).SchemaDB()
			}),
			OpenFiles: func(dir string) (core.Files, error) { return store.Open(dir) },
			IDs:       seededIDs(byte(5 + i)), // each write mints its own
			Stdin:     strings.NewReader("glossary: [{name: Refund}]\n"),
		}, append(args, "--project", dir, "--config", cfg, "--json")...)
		require.Equal(t, contract.ExitOK, r.code, "%v: %s", args, r.stdout)
		if len(args) < 2 || args[1] != "show" { // show reports only the object's own problems
			assert.Contains(t, problemCodes(envelope(t, r).Problems), "model.schema_unchecked", "%v", args)
		}
	}
	assert.Zero(t, requests.Load(), "validate and apply must not reach the network")
}

func TestProject_FileInput(t *testing.T) {
	p := newProject(t, copyExample(t))

	r := p.run("apply", "-f", t.TempDir(), "--json") // a directory cannot be read
	assert.Equal(t, contract.ExitUnavailable, r.code, r.stdout)
	assert.Equal(t, []string{"file.unreadable"}, problemCodes(envelope(t, r).Problems))

	p.stdin = "glossary: [{name: Refund}]\n"
	r = p.run("apply", "-f", "-", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	assert.Contains(t, compact(t, envelope(t, r).Data), `"created":["term Refund"]`)

	big := filepath.Join(t.TempDir(), "big.yaml")
	require.NoError(t, os.WriteFile(big, bytes.Repeat([]byte("#\n"), core.MaxDocumentBytes/2+1), 0o644))
	r = p.run("apply", "-f", big, "--json")
	assert.Equal(t, contract.ExitUsage, r.code)
	assert.Equal(t, []string{"apply.too_large"}, problemCodes(envelope(t, r).Problems))
}

// Text output escapes control characters in user text.
func TestProject_TextOutputEscapesControlCharacters(t *testing.T) {
	p := newProject(t, copyExample(t))
	p.stdin = `{"glossary": [{"name": "Evil\u001b[31mRed"}]}`
	r := p.run("apply", "-f", "-")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	assert.NotContains(t, r.stdout, "\x1b")
	assert.Contains(t, r.stdout, `+ term Evil\x1b[31mRed`)
}

func TestProject_InitRejectsBadNamesAndVersions(t *testing.T) {
	for _, args := range [][]string{
		{"init", "Two\nLines"},
		{"init", "Bell\a"},
		{"init", "Shop", "--schemaorg-version", "latest"},
	} {
		r := newProject(t, t.TempDir()).run(append(args, "--json")...)
		assert.Equal(t, contract.ExitUsage, r.code, "%q: %s", args, r.stdout)
	}
}

// A duplicate whose write fails after its directory was made removes the
// directories it made (and only those): here the new directory is made
// read-only, so the write fails.
func TestProject_DuplicateFailureRemovesMadeDirectories(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes into a read-only directory")
	}
	src := copyExample(t)
	base := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(base, "kept"), 0o755))
	dest := filepath.Join(base, "kept", "a", "b")
	r := runWith(t, Options{
		OpenFiles: func(dir string) (core.Files, error) { return store.Open(dir) },
		MakeDir: func(dir string) error {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
			return os.Chmod(dir, 0o555)
		},
		IDs: seededIDs(3),
	}, "project", "duplicate", src, dest, "--project", src, "--json")
	require.NotEqual(t, contract.ExitOK, r.code, r.stdout)
	t.Cleanup(func() { _ = os.Chmod(dest, 0o755) })
	_, err := os.Stat(filepath.Join(base, "kept", "a"))
	assert.ErrorIs(t, err, fs.ErrNotExist, "the directories it made are gone")
	_, err = os.Stat(filepath.Join(base, "kept"))
	assert.NoError(t, err, "one that was there stays")
}
