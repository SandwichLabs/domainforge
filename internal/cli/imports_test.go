//go:build !js

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// Federation (docs/project-format.md, Federation: imports), end to end:
// two projects side by side under one import root.

type fedRoot struct {
	t          *testing.T
	root       string
	condo      string
	rlto       string
	importRoot []string // what the opener allows; nil: what config says
	ids        model.IDs
}

func newFed(t *testing.T) *fedRoot {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	f := &fedRoot{t: t, root: root, condo: filepath.Join(root, "condo"), rlto: filepath.Join(root, "rlto"), importRoot: []string{root}, ids: seededIDs(3)}
	for _, d := range []string{f.condo, f.rlto} {
		require.NoError(t, os.MkdirAll(d, 0o755))
	}
	for _, args := range [][]string{
		{"init", "RLTO", "--namespace", "gov.chicago.rlto"},
		{"context", "add", "Leasing"},
		{"object", "add", "Leasing.Money", "--kind", "value_object"},
		{"object", "field", "add", "Leasing.Money", "amount", "integer", "--required"},
		{"object", "field", "add", "Leasing.Money", "currency", "string", "--required"},
		{"object", "add", "Leasing.RentalAgreement", "--kind", "aggregate"},
		{"object", "field", "add", "Leasing.RentalAgreement", "id", "uuid", "--identity"},
		{"term", "add", "Tenant", "--definition", "One who rents."},
		{"req", "add", "--title", "Rent is paid"},
	} {
		f.mustIn(f.rlto, args...)
	}
	for _, args := range [][]string{
		{"init", "Condo", "--namespace", "gov.chicago.condo"},
		{"context", "add", "Units"},
		{"object", "add", "Units.Unit", "--kind", "aggregate"},
		{"object", "field", "add", "Units.Unit", "id", "uuid", "--identity"},
		{"import", "add", "RLTO", "--path", "../rlto", "--namespace", "gov.chicago.rlto"},
	} {
		f.mustIn(f.condo, args...)
	}
	return f
}

func (f *fedRoot) opts(dir string) Options {
	roots := f.importRoot
	return Options{
		OpenFiles: func(d string) (core.Files, error) { return store.Open(d) },
		Imports: func(cfg []string) core.ImportOpener {
			if roots == nil {
				return store.NewImports(cfg)
			}
			return store.NewImports(roots)
		},
		IDs:     f.ids,
		WorkDir: dir,
	}
}

func (f *fedRoot) in(dir string, args ...string) result {
	f.t.Helper()
	return runWith(f.t, f.opts(dir), args...)
}

func (f *fedRoot) mustIn(dir string, args ...string) result {
	f.t.Helper()
	r := f.in(dir, args...)
	require.Equal(f.t, contract.ExitOK, r.code, "%v: %s %s", args, r.stdout, r.stderr)
	return r
}

func fedEnvelope(t *testing.T, out string) (ok bool, codes []string, data map[string]any) {
	t.Helper()
	var env struct {
		OK       bool
		Data     map[string]any
		Problems []contract.Problem
	}
	require.NoError(t, json.Unmarshal([]byte(out), &env), out)
	for _, p := range env.Problems {
		codes = append(codes, p.Code)
	}
	return env.OK, codes, env.Data
}

func TestImports_EndToEnd(t *testing.T) {
	f := newFed(t)
	f.mustIn(f.condo, "object", "field", "add", "Units.Unit", "rent", "RLTO:Leasing.Money", "--required")
	f.mustIn(f.condo, "object", "field", "add", "Units.Unit", "lease", "ref RLTO:Leasing.RentalAgreement")
	f.mustIn(f.condo, "req", "link", "RLTO:REQ-001", "Units.Unit")
	r := f.in(f.condo, "validate", "--json")
	ok, codes, _ := fedEnvelope(t, r.stdout)
	assert.True(t, ok, r.stdout)
	assert.NotContains(t, codes, "model.unknown_type")

	unit, err := os.ReadFile(filepath.Join(f.condo, "contexts", "units", "objects", "unit.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(unit), "RLTO:Leasing.Money: df://gov.chicago.rlto/leasing/Money#")
	assert.Contains(t, string(unit), "RLTO:REQ-001: df://gov.chicago.rlto/requirements/REQ-001")

	// Read-only: the read commands show an imported element, every write
	// refuses it, and nothing of the import is written.
	before := snapshotDir(t, f.rlto)
	show := f.in(f.condo, "object", "show", "RLTO:Leasing.Money", "--json")
	_, _, data := fedEnvelope(t, show.stdout)
	assert.Equal(t, "RLTO", data["import"])
	assert.Equal(t, contract.ExitOK, f.in(f.condo, "term", "show", "RLTO:Tenant").code)
	assert.Equal(t, contract.ExitOK, f.in(f.condo, "req", "show", "RLTO:REQ-001").code)
	for _, args := range [][]string{
		{"rm", "RLTO:Leasing.Money", "--yes"},
		{"rename", "RLTO:Leasing.Money", "Cash"},
		{"object", "edit", "RLTO:Leasing.Money", "--description", "x"},
		{"object", "field", "add", "RLTO:Leasing.Money", "x", "string"},
		{"term", "edit", "RLTO:Tenant", "--definition", "x"},
		{"source", "add", "RLTO:Leasing.Money", "--source", "{ref: x}"},
	} {
		r := f.in(f.condo, append(args, "--json")...)
		assert.Equal(t, contract.ExitUsage, r.code, "%v: %s", args, r.stdout)
		_, codes, _ := fedEnvelope(t, r.stdout)
		assert.Contains(t, codes, "import.read_only", args)
	}
	assert.Equal(t, before, snapshotDir(t, f.rlto), "no command writes an import")

	// The imported project's export, for an agent.
	exp := f.in(f.condo, "export", "--import", "RLTO")
	require.Equal(t, contract.ExitOK, exp.code, exp.stderr)
	assert.Contains(t, exp.stdout, "namespace: gov.chicago.rlto")

	// Generation inlines the value object with this project's settings.
	f.mustIn(f.condo, "import", "pin", "RLTO")
	f.mustIn(f.condo, "gen", "all")
	js, err := os.ReadFile(filepath.Join(f.condo, "gen", "schemas", "Unit.json"))
	require.NoError(t, err)
	assert.Contains(t, string(js), `"$ref": "#/$defs/RLTOMoney"`)
	assert.Contains(t, string(js), `"x-domainforge-import"`)
	assert.Contains(t, string(js), `"x-domainforge-ref": "RLTO:Leasing.RentalAgreement"`)
	oa, err := os.ReadFile(filepath.Join(f.condo, "gen", "openapi.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(oa), "    RLTOMoney:\n")
	mf, err := os.ReadFile(filepath.Join(f.condo, "gen", ".manifest"))
	require.NoError(t, err)
	assert.Contains(t, string(mf), `"imports": [`)
	check := f.in(f.condo, "gen", "diff", "--check")
	assert.Equal(t, contract.ExitOK, check.code, "a second run changes nothing: %s", check.stderr)

	// A change upstream: validate warns, --check (--strict, its old name)
	// and gen refuse.
	f.mustIn(f.rlto, "object", "field", "add", "Leasing.Money", "note", "string")
	r = f.in(f.condo, "validate", "--json")
	_, codes, _ = fedEnvelope(t, r.stdout)
	assert.Contains(t, codes, "import.changed")
	assert.Equal(t, contract.ExitOK, r.code)
	assert.Equal(t, contract.ExitInvalid, f.in(f.condo, "validate", "--strict").code)
	v := f.in(f.condo, "validate", "--check", "--json")
	assert.Equal(t, contract.ExitInvalid, v.code)
	_, codes, _ = fedEnvelope(t, v.stdout)
	assert.Contains(t, codes, "import.changed", "the gate makes a stale pin an error")
	g := f.in(f.condo, "gen", "diff", "--check", "--json")
	assert.Equal(t, contract.ExitInvalid, g.code)
	_, codes, _ = fedEnvelope(t, g.stdout)
	assert.Equal(t, []string{"gen.blocked"}, codes, "no file is called out of date for an import's change")
	assert.Equal(t, contract.ExitInvalid, f.in(f.condo, "gen", "all").code)
	f.mustIn(f.condo, "import", "pin", "--all")
	f.mustIn(f.condo, "gen", "all")

	// import rm lists what still names it, and needs --yes.
	rm := f.in(f.condo, "import", "rm", "RLTO", "--json")
	assert.Equal(t, contract.ExitUsage, rm.code)
	assert.Contains(t, rm.stdout, "confirm.required")
	assert.Contains(t, rm.stdout, "Units.Unit.rent")
	rm = f.in(f.condo, "import", "rm", "RLTO", "--yes", "--json")
	require.Equal(t, contract.ExitOK, rm.code, rm.stdout)
	_, _, data = fedEnvelope(t, rm.stdout)
	assert.NotEmpty(t, data["also_refs"])
	r = f.in(f.condo, "validate", "--json")
	_, codes, _ = fedEnvelope(t, r.stdout)
	assert.Contains(t, codes, "import.unknown")
}

// Outside import_roots nothing is read; references are not errors one by
// one, writes of new qualified names are refused, and meta.refs stay.
func TestImports_NotAllowedAndUnloaded(t *testing.T) {
	f := newFed(t)
	f.mustIn(f.condo, "object", "field", "add", "Units.Unit", "rent", "RLTO:Leasing.Money")
	unit := filepath.Join(f.condo, "contexts", "units", "objects", "unit.yaml")
	was, err := os.ReadFile(unit)
	require.NoError(t, err)

	f.importRoot = []string{filepath.Join(f.root, "elsewhere")}
	r := f.in(f.condo, "validate", "--json")
	assert.Equal(t, contract.ExitInvalid, r.code)
	_, codes, _ := fedEnvelope(t, r.stdout)
	assert.Equal(t, 1, strings.Count(strings.Join(codes, " "), "import.not_allowed"))
	assert.NotContains(t, codes, "model.unknown_type")

	w := f.in(f.condo, "object", "field", "add", "Units.Unit", "other", "RLTO:Leasing.RentalAgreement", "--json")
	assert.Equal(t, contract.ExitNotFound, w.code, w.stdout)
	_, codes, _ = fedEnvelope(t, w.stdout)
	assert.Contains(t, codes, "import.unavailable")
	w = f.in(f.condo, "object", "field", "add", "Units.Unit", "other", "HUD:Grants.Grant", "--json")
	assert.Equal(t, contract.ExitNotFound, w.code)
	_, codes, _ = fedEnvelope(t, w.stdout)
	assert.Contains(t, codes, "import.unknown")

	// An unrelated edit keeps the imported reference's identity.
	f.mustIn(f.condo, "object", "edit", "Units.Unit", "--description", "A home.")
	now, err := os.ReadFile(unit)
	require.NoError(t, err)
	refLine := func(b []byte) string {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.Contains(l, "RLTO:Leasing.Money:") {
				return l
			}
		}
		return ""
	}
	assert.NotEmpty(t, refLine(was))
	assert.Equal(t, refLine(was), refLine(now))
	assert.Equal(t, contract.ExitInvalid, f.in(f.condo, "gen", "all").code, "gen refuses")

	// Reading an imported element fails with the import's problem.
	s := f.in(f.condo, "object", "show", "RLTO:Leasing.Money", "--json")
	assert.Equal(t, contract.ExitNotFound, s.code)
	assert.Contains(t, s.stdout, "import.not_allowed")
}

// The roots come from the user's config (user-only: a project file that
// sets them is a config error).
func TestImports_RootsFromConfig(t *testing.T) {
	f := newFed(t)
	f.mustIn(f.condo, "object", "field", "add", "Units.Unit", "rent", "RLTO:Leasing.Money")
	f.importRoot = nil
	cfg := filepath.Join(f.root, "config.yaml")
	require.NoError(t, os.WriteFile(cfg, []byte("import_roots: "+filepath.Join(f.root, "nowhere")+"\n"), 0o644))
	r := f.in(f.condo, "validate", "--config", cfg, "--json")
	assert.Contains(t, r.stdout, "import.not_allowed")
	require.NoError(t, os.WriteFile(cfg, []byte("import_roots: "+f.root+"\n"), 0o644))
	r = f.in(f.condo, "validate", "--config", cfg, "--json")
	assert.NotContains(t, r.stdout, "import.not_allowed")
	assert.Equal(t, contract.ExitOK, r.code, r.stdout)

	pf := filepath.Join(f.condo, "domainforge.yaml")
	data, err := os.ReadFile(pf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(pf, append(data, []byte("import_roots: /\n")...), 0o644))
	r = f.in(f.condo, "validate", "--config", cfg)
	assert.Equal(t, contract.ExitUsage, r.code)
	assert.Contains(t, r.stderr, "import_roots cannot be set in a project file")
}

// A self-import, a namespace that is not the directory's, and two imports
// of one project are refused at load.
func TestImports_LoadChecks(t *testing.T) {
	f := newFed(t)
	for _, tc := range []struct{ args []string }{
		{[]string{"import", "add", "Self", "--path", "../condo", "--namespace", "gov.chicago.self"}},
		{[]string{"import", "add", "Wrong", "--path", "../rlto", "--namespace", "gov.other"}},
		{[]string{"import", "add", "Again", "--path", "../rlto", "--namespace", "gov.chicago.rlto"}},
	} {
		f.mustIn(f.condo, tc.args...)
	}
	l := f.in(f.condo, "import", "list", "--json")
	for _, c := range []string{"import.self", "import.namespace_mismatch", "import.duplicate"} {
		assert.Contains(t, l.stdout, `"state": "`+c+`"`)
	}
	assert.Contains(t, l.stdout, `"state": "loaded"`)
	// validate loads only the imports the model names: none here.
	r := f.in(f.condo, "validate", "--json")
	_, codes, _ := fedEnvelope(t, r.stdout)
	assert.NotContains(t, codes, "import.self")
}

// export -> init -> apply reproduces the imports; CLI and MCP agree.
func TestImports_RoundTripAndParity(t *testing.T) {
	f := newFed(t)
	f.mustIn(f.condo, "object", "field", "add", "Units.Unit", "rent", "RLTO:Leasing.Money")
	doc := f.mustIn(f.condo, "export").stdout
	assert.Contains(t, doc, "imports:\n  - name: RLTO\n")
	fresh := filepath.Join(f.root, "fresh")
	require.NoError(t, os.MkdirAll(fresh, 0o755))
	f.mustIn(fresh, "init", "Condo", "--namespace", "gov.chicago.condo")
	o := f.opts(fresh)
	o.Stdin = strings.NewReader(doc)
	r := runWith(t, o, "apply", "-f", "-")
	require.Equal(t, contract.ExitOK, r.code, r.stderr)
	o.Stdin = strings.NewReader(doc)
	r = runWith(t, o, "apply", "-f", "-", "--check-unchanged")
	assert.Equal(t, contract.ExitOK, r.code, "a second apply changes nothing: %s", r.stderr)
	yaml, err := os.ReadFile(filepath.Join(fresh, "domainforge.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(yaml), "imports:\n  - name: RLTO\n    path: ../rlto\n")

	for _, tc := range []struct {
		name   string
		cli    []string
		tool   string
		toolIn map[string]any
	}{
		{"model_get import", []string{"export", "--import", "RLTO"}, "model_get", map[string]any{"import": "RLTO"}},
		{"model_rm imported", []string{"rm", "RLTO:Leasing.Money", "--yes"}, "model_rm", map[string]any{"ref": "RLTO:Leasing.Money", "yes": true}},
		{"validate", []string{"validate"}, "validate", map[string]any{}},
		{"model_apply imports", []string{"apply", "-f", "-", "--dry-run"}, "model_apply", map[string]any{"document": "imports:\n  - {name: HUD, path: ../hud, namespace: gov.hud}\n", "dry_run": true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := f.opts(f.condo)
			o.IDs = seededIDs(9)
			o.Stdin = strings.NewReader("imports:\n  - {name: HUD, path: ../hud, namespace: gov.hud}\n")
			cli := runWith(t, o, append(tc.cli, "--json")...)
			res := callTool(t, core.Deps{
				Build: testBuild, Log: discard(), IDs: seededIDs(9), ProjectDir: f.condo,
				Imports: store.NewImports(f.importRoot),
				Files:   func() (core.Files, error) { return store.Open(f.condo) },
			}, tc.tool, tc.toolIn)
			got, err := json.Marshal(res.StructuredContent)
			require.NoError(t, err)
			assert.JSONEq(t, cli.stdout, string(got))
		})
	}
}

// snapshotDir is every file under dir with its bytes.
func snapshotDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	}))
	return out
}

// Right after import add (nothing names it yet), the read commands load
// it, and the writes refuse its elements before anything is read.
func TestImports_ReadsBeforeAnythingNamesIt(t *testing.T) {
	f := newFed(t)
	assert.Equal(t, contract.ExitOK, f.in(f.condo, "object", "show", "RLTO:Leasing.Money").code)
	assert.Equal(t, contract.ExitOK, f.in(f.condo, "context", "show", "RLTO:Leasing").code)
	r := f.in(f.condo, "rm", "RLTO:Leasing.Money", "--yes", "--json")
	assert.Equal(t, contract.ExitUsage, r.code, r.stdout)
	assert.Contains(t, r.stdout, "import.read_only")
	f.importRoot = []string{filepath.Join(f.root, "elsewhere")}
	r = f.in(f.condo, "rm", "RLTO:Leasing.Money", "--yes", "--json")
	assert.Equal(t, contract.ExitUsage, r.code, "refused as read-only whether or not it loads: %s", r.stdout)
}

// A qualified name where an import may not stand: the commands refuse to
// write one; one written by hand is reported, never resolved, and nothing
// exits 70 on it (validate, gen, simulate).
func TestImports_MisplacedNames(t *testing.T) {
	f := newFed(t)
	for _, args := range [][]string{
		{"object", "add", "Units.Line", "--kind", "entity", "--aggregate", "RLTO:Leasing.RentalAgreement"},
		{"context", "relate", "Units", "RLTO:Leasing", "--kind", "conformist"},
	} {
		r := f.in(f.condo, append(args, "--json")...)
		assert.Equal(t, contract.ExitUsage, r.code, "%v: %s", args, r.stdout)
	}
	unit := filepath.Join(f.condo, "contexts", "units", "objects", "unit.yaml")
	data, err := os.ReadFile(unit)
	require.NoError(t, err)
	hand := strings.Replace(string(data), "meta:", "machines:\n  - name: lifecycle\n    field: status\n    states:\n      - {name: Open, initial: true}\n      - {name: Closed, terminal: true}\n"+
		"    transitions:\n      - {from: Open, to: Closed, event: 'RLTO:Leasing.Money', guard: event.amount > 0}\nmeta:", 1)
	hand = strings.Replace(hand, "fields:\n", "fields:\n  - {name: status, type: string}\n", 1)
	require.NoError(t, os.WriteFile(unit, []byte(hand), 0o644))
	r := f.in(f.condo, "validate", "--json")
	_, codes, _ := fedEnvelope(t, r.stdout)
	assert.Contains(t, codes, "import.not_importable", r.stdout)
	for _, args := range [][]string{
		{"gen", "diff"}, {"machine", "simulate", "Units.Unit#lifecycle", "--event", `RLTO:Leasing.Money={"amount": 1}`}, {"fmt", "--dry-run"},
	} {
		r := f.in(f.condo, append(args, "--json")...)
		assert.NotEqual(t, contract.ExitInternal, r.code, "%v: %s %s", args, r.stdout, r.stderr)
	}
}

// Sources of inlined elements are rebased to this project's source base;
// a line of an inlined schema traces to its import; rule test binds a
// payload to an embedded imported object.
func TestImports_SourcesTraceAndRuleTest(t *testing.T) {
	f := newFed(t)
	f.mustIn(f.rlto, "source", "add", "REQ-001", "--source", "{ref: MCC 5-12-030, path: src/rent.go}")
	f.mustIn(f.rlto, "req", "link", "REQ-001", "Leasing.Money")
	pf := filepath.Join(f.condo, "domainforge.yaml")
	data, err := os.ReadFile(pf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(pf, append(data, []byte("sources: {base: ..}\n")...), 0o644))
	f.mustIn(f.condo, "object", "field", "add", "Units.Unit", "rent", "RLTO:Leasing.Money", "--required")
	f.mustIn(f.condo, "gen", "set", "jsonschema", "source_keys", "ref,path")
	f.mustIn(f.condo, "rule", "add", "Units.Unit", "--expression", "rent.amount > 0", "--message", "rent is paid")
	f.mustIn(f.condo, "gen", "all")
	js, err := os.ReadFile(filepath.Join(f.condo, "gen", "schemas", "Unit.json"))
	require.NoError(t, err)
	assert.Contains(t, string(js), `"path": "rlto/src/rent.go"`, "rebased from rlto's base to condo's (..)")
	assert.Contains(t, string(js), `"id": "RLTO:REQ-001"`)

	tr := f.in(f.condo, "gen", "trace", "gen/schemas/Unit.json#/$defs/RLTOMoney/properties/amount", "--json")
	require.Equal(t, contract.ExitOK, tr.code, tr.stdout)
	assert.Contains(t, tr.stdout, "import RLTO: field Leasing.Money.amount")
	assert.Contains(t, tr.stdout, "df://gov.chicago.rlto/leasing/Money/amount")

	ok := f.in(f.condo, "rule", "test", "R-001", "--payload", `{"rent": {"amount": 5, "currency": "EUR"}}`, "--expect", "pass")
	assert.Equal(t, contract.ExitOK, ok.code, ok.stdout+ok.stderr)
	bad := f.in(f.condo, "rule", "test", "R-001", "--payload", `{"rent": {"amount": 0, "currency": "EUR"}}`, "--expect", "pass")
	assert.Equal(t, contract.ExitInvalid, bad.code)
}

// The reviewer's repro: an imported requirement's credential-like URL that
// generation publishes (linked from an inlined object, or by a local
// Import:REQ link) is warned of here.
func TestImports_URLTokenInImportedRequirements(t *testing.T) {
	f := newFed(t)
	f.mustIn(f.rlto, "source", "add", "REQ-001", "--source", "{ref: MCC, url: 'https://example.org/mcc?access_token=s3cret'}")
	f.mustIn(f.rlto, "req", "link", "REQ-001", "Leasing.Money")
	f.mustIn(f.condo, "object", "field", "add", "Units.Unit", "rent", "RLTO:Leasing.Money")
	r := f.in(f.condo, "validate", "--json")
	_, codes, _ := fedEnvelope(t, r.stdout)
	assert.Equal(t, 1, strings.Count(strings.Join(codes, " "), "source.url_token"), "via the inlined object: %s", r.stdout)
	f.mustIn(f.condo, "req", "link", "RLTO:REQ-001", "Units.Unit")
	r = f.in(f.condo, "validate", "--json")
	_, codes, _ = fedEnvelope(t, r.stdout)
	assert.Equal(t, 2, strings.Count(strings.Join(codes, " "), "source.url_token"), "and via the local link: %s", r.stdout)
	f.mustIn(f.condo, "gen", "openapi")
	oa, err := os.ReadFile(filepath.Join(f.condo, "gen", "openapi.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(oa), "access_token=s3cret", "what the warning is about is published")
}

// A stale pin and a local error together: gen diff --check reports
// gen.blocked alone.
func TestImports_CheckBlockedByAnyImportProblem(t *testing.T) {
	f := newFed(t)
	f.mustIn(f.condo, "object", "field", "add", "Units.Unit", "rent", "RLTO:Leasing.Money")
	f.mustIn(f.condo, "import", "pin", "RLTO")
	f.mustIn(f.condo, "gen", "all")
	f.mustIn(f.condo, "object", "field", "add", "Units.Unit", "broken", "Nowhere") // a local error, reported first
	f.mustIn(f.rlto, "object", "field", "add", "Leasing.Money", "note", "string")  // the pin goes stale
	g := f.in(f.condo, "gen", "diff", "--check", "--json")
	assert.Equal(t, contract.ExitInvalid, g.code)
	_, codes, _ := fedEnvelope(t, g.stdout)
	assert.Equal(t, []string{"gen.blocked"}, codes, g.stdout)
	assert.Contains(t, g.stdout, "import.changed"[len("import."):], "the import's problem is named")
}

// No command creates a term named like an import's (Lib:Foo), nor renames
// one to it; a hand-written one is still the local term when the import
// does not hold the name, so it can be renamed away.
func TestImports_TermsNamedLikeAnImport(t *testing.T) {
	f := newFed(t)
	for _, args := range [][]string{
		{"term", "add", "RLTO:Landlord"},
		{"term", "add", "rlto:Landlord"},
		{"term", "rename", "Unit", "RLTO:Unit"},
	} {
		if args[1] == "rename" {
			f.mustIn(f.condo, "term", "add", "Unit")
		}
		r := f.in(f.condo, append(args, "--json")...)
		assert.Equal(t, contract.ExitUsage, r.code, "%v: %s", args, r.stdout)
		assert.Contains(t, r.stdout, "term.reserved_colon", args)
	}
	f.mustIn(f.condo, "term", "add", "Other:Thing") // not an import's name: fine

	g := filepath.Join(f.condo, "glossary.yaml")
	data, err := os.ReadFile(g)
	require.NoError(t, err)
	hand := strings.Replace(string(data), "terms:\n", "terms:\n  - name: 'RLTO:Landlord'\n  - name: 'RLTO:Tenant'\n", 1)
	require.NoError(t, os.WriteFile(g, []byte(hand), 0o644))
	f.mustIn(f.condo, "object", "field", "add", "Units.Unit", "rent", "RLTO:Leasing.Money") // RLTO now loads with every command
	r := f.in(f.condo, "rename", "RLTO:Landlord", "Landlord", "--json")
	assert.Equal(t, contract.ExitOK, r.code, "the import holds no Landlord: the local term: %s", r.stdout)
	r = f.in(f.condo, "rename", "RLTO:Tenant", "Renter", "--json")
	assert.Equal(t, contract.ExitUsage, r.code, r.stdout)
	assert.Contains(t, r.stdout, "model.ambiguous", "the import holds Tenant too")
	r = f.in(f.condo, "term", "show", "RLTO:Tenant", "--json")
	assert.Equal(t, contract.ExitUsage, r.code, r.stdout)
}

// The import commands and model_apply/model_get agree: the same entry,
// the same pin, the same document.
func TestImports_CommandsAndModelApplyAgree(t *testing.T) {
	a, b := newFed(t), newFed(t)
	a.mustIn(a.condo, "import", "pin", "RLTO")
	pinned, err := os.ReadFile(filepath.Join(a.condo, "domainforge.yaml"))
	require.NoError(t, err)
	pin := pinned[strings.Index(string(pinned), "sha256:"):]
	pin = pin[:strings.IndexByte(string(pin), '\n')]
	doc := "imports:\n  - {name: RLTO, pin: '" + string(pin) + "'}\n"
	res := callTool(t, core.Deps{Build: testBuild, Log: discard(), IDs: seededIDs(9), ProjectDir: b.condo,
		Imports: store.NewImports(b.importRoot), Files: func() (core.Files, error) { return store.Open(b.condo) }},
		"model_apply", map[string]any{"document": doc})
	require.False(t, res.IsError)
	got, err := os.ReadFile(filepath.Join(b.condo, "domainforge.yaml"))
	require.NoError(t, err)
	strip := func(b []byte) string { // the projects' own identities differ
		return string(b[strings.Index(string(b), "imports:"):])
	}
	assert.Equal(t, strip(pinned), strip(got))

	cli := a.mustIn(a.condo, "export", "--import", "RLTO", "--json").stdout
	mres := callTool(t, core.Deps{Build: testBuild, Log: discard(), ProjectDir: a.condo,
		Imports: store.NewImports(a.importRoot), Files: func() (core.Files, error) { return store.Open(a.condo) }},
		"model_get", map[string]any{"import": "RLTO"})
	m, err := json.Marshal(mres.StructuredContent)
	require.NoError(t, err)
	assert.JSONEq(t, cli, string(m))

	a.mustIn(a.condo, "import", "rm", "RLTO")
	mres = callTool(t, core.Deps{Build: testBuild, Log: discard(), ProjectDir: a.condo,
		Imports: store.NewImports(a.importRoot), Files: func() (core.Files, error) { return store.Open(a.condo) }},
		"model_get", map[string]any{})
	m, err = json.Marshal(mres.StructuredContent)
	require.NoError(t, err)
	assert.NotContains(t, string(m), `"imports"`)
}

// import list says each import's status for the front ends, and the
// imported names the project writes, by the local element that writes
// each (the TUI's and the playground's imports view).
func TestImports_ListStatusAndUses(t *testing.T) {
	f := newFed(t)
	f.mustIn(f.condo, "object", "field", "add", "Units.Unit", "rent", "RLTO:Leasing.Money")
	f.mustIn(f.condo, "object", "field", "add", "Units.Unit", "lease", "ref RLTO:Leasing.RentalAgreement")
	f.mustIn(f.condo, "req", "link", "RLTO:REQ-001", "Units.Unit")
	f.mustIn(f.condo, "import", "add", "Far", "--path", "../../far", "--namespace", "gov.far")
	f.mustIn(f.condo, "import", "add", "Gone", "--path", "../gone", "--namespace", "gov.gone")
	l := f.in(f.condo, "import", "list", "--json")
	require.Equal(t, contract.ExitOK, l.code, l.stderr)
	var env struct {
		Data core.ImportListOut `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(l.stdout), &env))
	status := map[string]string{}
	for _, v := range env.Data.Imports {
		status[v.Name] = v.Status
	}
	assert.Equal(t, map[string]string{"RLTO": core.ImportOK, "Far": core.ImportNotAllowed, "Gone": core.ImportMissing}, status)
	rlto := env.Data.Imports[0]
	var uses []string
	for _, u := range rlto.Uses {
		uses = append(uses, u.As+" "+u.Name+" by "+u.By.Label)
	}
	assert.Equal(t, []string{
		"embedded RLTO:Leasing.Money by field Units.Unit.rent",
		"ref RLTO:Leasing.RentalAgreement by field Units.Unit.lease",
		"requirement RLTO:REQ-001 by object Units.Unit -> RLTO:REQ-001",
	}, uses)
	assert.Empty(t, env.Data.Imports[1].Uses)
	assert.NotNil(t, env.Data.Imports[1].Uses, "uses is [] when nothing names the import")
	assert.NotContains(t, l.stdout, f.root, "no resolved path is shown, only the entry's")
	// A loaded import's glossary, for the front ends' glossaries; none
	// for one that does not load.
	assert.Equal(t, []core.ImportTerm{{Name: "Tenant", Qualified: "RLTO:Tenant", Definition: "One who rents.", Synonyms: []string{}}}, rlto.Terms)
	assert.Equal(t, 1, rlto.TermCount)
	assert.NotNil(t, env.Data.Imports[1].Terms)
	assert.Empty(t, env.Data.Imports[1].Terms)
}
