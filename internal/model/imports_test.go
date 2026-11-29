package model

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// rltoFiles is a small project to import: a value object (embedding
// another), an aggregate with an identity, a term and a requirement.
func rltoFiles() map[string]string {
	return map[string]string{
		"domainforge.yaml":              "project: {name: RLTO, namespace: gov.chicago.rlto}\n",
		"glossary.yaml":                 "terms:\n  - name: Tenant\n    definition: one who rents\n    synonyms: [Lessee]\n    forbidden: [Unit]\n",
		"requirements.yaml":             "requirements:\n  - id: REQ-001\n    title: Rent is paid\n    external_id: MCC 5-12-030\n    sources:\n      - ref: RLTO\n        path: src/rent.go\n",
		"contexts/leasing/context.yaml": "name: Leasing\n",
		"contexts/leasing/objects/money.yaml": "name: Money\nkind: value_object\nrequirements: [REQ-001]\n" +
			"fields:\n  - name: amount\n    type: integer\n    required: true\n  - name: currency\n    type: Currency\n    required: true\n" +
			"    sources:\n      - url: https://example.org/x?token=abc\n",
		"contexts/leasing/objects/currency.yaml":         "name: Currency\nkind: value_object\nfields:\n  - name: code\n    type: string\n    required: true\n",
		"contexts/leasing/objects/rental-agreement.yaml": "name: RentalAgreement\nkind: aggregate\nfields:\n  - name: id\n    type: uuid\n    identity: true\n",
		"contexts/leasing/objects/landlord-account.yaml": "name: LandlordAccount\nkind: entity\naggregate: RentalAgreement\n",
		"contexts/leasing/objects/hud-linked.yaml":       "name: HudLinked\nkind: value_object\nfields:\n  - name: x\n    type: HUD:Grants.Grant\n",
		"contexts/leasing/objects/broken.yaml":           "name: Broken\nkind: value_object\nfields:\n  - name: x\n    type: Nowhere\n",
	}
}

func loadMem(t *testing.T, files map[string]string) *Project {
	t.Helper()
	p, err := Load(modeltest.NewMemFS(files))
	require.NoError(t, err)
	return p
}

// condo imports RLTO (loaded) with the fields given.
func condo(t *testing.T, fields string) (*Project, *Import) {
	t.Helper()
	p := loadMem(t, map[string]string{
		"domainforge.yaml":                 "project: {name: Condo, namespace: gov.chicago.condo}\nimports:\n  - name: RLTO\n    path: ../rlto\n    namespace: gov.chicago.rlto\n",
		"contexts/units/context.yaml":      "name: Units\n",
		"contexts/units/objects/unit.yaml": "name: Unit\nkind: aggregate\nfields:\n" + fields,
	})
	require.Len(t, p.Imports, 1)
	imp := p.Imports[0]
	imp.Project = loadMem(t, rltoFiles())
	imp.Fingerprint = ImportFingerprint(imp.Project)
	imp.Tried = true
	return p, imp
}

func problemsWith(probs []contract.Problem, code string) []contract.Problem {
	var out []contract.Problem
	for _, p := range probs {
		if p.Code == code {
			out = append(out, p)
		}
	}
	return out
}

func TestParseType_Imported(t *testing.T) {
	for _, tc := range []struct {
		in, target string
		ref, list  bool
		bad        bool
	}{
		{in: "RLTO:Leasing.Money", target: "RLTO:Leasing.Money"},
		{in: "ref RLTO:Leasing.RentalAgreement", target: "RLTO:Leasing.RentalAgreement", ref: true},
		{in: "list RLTO:Leasing.Money", target: "RLTO:Leasing.Money", list: true},
		{in: "list ref RLTO:Leasing.Money", target: "RLTO:Leasing.Money", ref: true, list: true},
		{in: "RLTO:Money", bad: true}, // an imported object is always Context.Object
		{in: "RLTO:A.B.C", bad: true},
		{in: "1X:A.B", bad: true},
		{in: ":A.B", bad: true},
		{in: "RLTO:", bad: true},
		{in: "A:B:C.D", bad: true},
	} {
		ft, err := ParseType(tc.in)
		if tc.bad {
			assert.Error(t, err, tc.in)
			continue
		}
		require.NoError(t, err, tc.in)
		assert.Equal(t, tc.target, ft.Target(), tc.in)
		assert.Equal(t, "RLTO", ft.Import)
		assert.Equal(t, tc.ref, ft.Ref)
		assert.Equal(t, tc.list, ft.List)
		assert.Equal(t, tc.in, ft.String(), "round trip")
	}
}

func TestImportPathFault(t *testing.T) {
	for _, ok := range []string{"..", "../rlto", "../../title-5/rlto", "vendor/rlto", "../a.b"} {
		assert.Empty(t, ImportPathFault(ok), ok)
	}
	for _, bad := range []string{
		"", ".", "/abs", "C:/x", "../c:x", "a/../b", "a//b", "./a", "a/./b", `a\b`, "../con", "../NUL.txt", "../Aux",
		"../com1", "../lpt9.x", "../dir.", "../dir ", "a/b\x00", "a\u202eb", strings.Repeat("a/", 600),
	} {
		assert.NotEmpty(t, ImportPathFault(bad), "%q", bad)
	}
	for _, s := range modeltest.HostileNames() {
		_ = ImportPathFault(s) // never panics
	}
}

func TestImportEntry_Structural(t *testing.T) {
	entry := func(name, path, ns, pin string) string {
		s := "  - name: " + name + "\n    path: " + path + "\n    namespace: " + ns + "\n"
		if pin != "" {
			s += "    pin: " + pin + "\n"
		}
		return s
	}
	cases := map[string]string{
		"model.bad_name":             entry("1bad", "../x", "a.b", ""),
		"model.reserved_name":        entry("Rule", "../x", "a.b", ""),
		"model.duplicate_name":       entry("A", "../x", "a.b", "") + entry("a", "../y", "c.d", ""),
		"model.invalid":              entry("A", "/abs", "a.b", ""),
		"model.invalid (ns)":         entry("A", "../x", "nodots", ""),
		"model.invalid (pin)":        entry("A", "../x", "a.b", "sha256:XYZ"),
		"model.too_large":            strings.Repeat(entry("A", "../x", "a.b", ""), MaxImports+1),
		"model.reserved_name (http)": entry("HTTPS", "../x", "a.b", ""),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			p := loadMem(t, map[string]string{"domainforge.yaml": "project: {name: X, namespace: x.y}\nimports:\n" + body})
			probs := BlockingProblems(p)
			want, _, _ := strings.Cut(name, " ")
			assert.Contains(t, contracttest.CodesOf(probs), want)
			assert.True(t, BlocksWrite(probs))
		})
	}
	for _, r := range []string{"df", "rule", "flow", "machine", "schema", "term", "req", "object", "context", "import", "http", "https", "urn", "file"} {
		assert.True(t, IsReservedImportName(strings.ToUpper(r)), r)
	}
}

func TestImportFingerprint(t *testing.T) {
	files := rltoFiles()
	a := ImportFingerprint(loadMem(t, files))
	assert.True(t, IsPin(a), a)
	assert.Equal(t, a, ImportFingerprint(loadMem(t, rltoFiles())), "stable")

	// The import's own imports:, gen: and tool config are not in it.
	other := rltoFiles()
	other["domainforge.yaml"] = "project: {name: RLTO, namespace: gov.chicago.rlto}\ngen:\n  openapi:\n    settings: {ids: ulid}\nimports:\n  - {name: HUD, path: ../hud, namespace: gov.hud}\noutput: json\n"
	assert.Equal(t, a, ImportFingerprint(loadMem(t, other)))

	// A model file or a model section is.
	for _, change := range []func(map[string]string){
		func(f map[string]string) { f["glossary.yaml"] += "  - name: Landlord\n" },
		func(f map[string]string) {
			f["domainforge.yaml"] = "project: {name: RLTO, namespace: gov.chicago.rlto}\nsources: {base: ..}\n"
		},
		func(f map[string]string) { f["contexts/leasing/objects/extra.yaml"] = "name: Extra\nkind: event\n" },
	} {
		f := rltoFiles()
		change(f)
		assert.NotEqual(t, a, ImportFingerprint(loadMem(t, f)))
	}
}

func TestImports_ResolveAndValidate(t *testing.T) {
	p, imp := condo(t, "  - {name: rent, type: 'RLTO:Leasing.Money', required: true}\n"+
		"  - {name: lease, type: 'ref RLTO:Leasing.RentalAgreement'}\n"+
		"  - {name: acct, type: 'RLTO:Leasing.LandlordAccount'}\n"+
		"  - {name: nope, type: 'RLTO:Leasing.Nope'}\n"+
		"  - {name: other, type: 'HUD:Grants.Grant'}\n"+
		"  - {name: hud, type: 'RLTO:Leasing.HudLinked'}\n"+
		"  - {name: broke, type: 'RLTO:Leasing.Broken'}\n")
	r := Resolve(p)
	unit := p.Contexts[0].Objects[0]
	money := r.Object(unit, "RLTO:Leasing.Money")
	require.NotNil(t, money)
	assert.Same(t, imp, r.ImportOf(money))
	assert.Equal(t, "RLTO:Leasing.Money", r.ExprName(money))
	assert.Equal(t, "RLTO:Leasing.Money", r.QualifiedName(p.Contexts[0], money))
	// Inside its own project, names resolve there (Currency is RLTO's).
	cur := r.Object(money, "Currency")
	require.NotNil(t, cur)
	assert.Same(t, imp, r.ImportOf(cur))
	assert.True(t, strings.HasPrefix(r.ObjectURIOf(money), "df://gov.chicago.rlto/leasing/Money"), r.ObjectURIOf(money))
	hud, broken := r.Object(unit, "RLTO:Leasing.HudLinked"), r.Object(unit, "RLTO:Leasing.Broken")
	assert.ElementsMatch(t, []*Object{money, cur, hud, broken}, EmbeddedImports(p, r), "value objects only: the entity is not inlined")

	probs := Validate(context.Background(), p, Options{})
	assert.Len(t, problemsWith(probs, CodeImportNotImportable), 1, "an entity is not embedded: %v", probs)
	assert.Len(t, problemsWith(probs, CodeUnknownType), 1, "Nope")
	assert.Len(t, problemsWith(probs, CodeImportUnknown), 1, "HUD is not declared")
	tr := problemsWith(probs, CodeImportTransitive)
	require.Len(t, tr, 1)
	assert.Equal(t, contract.SeverityError, tr[0].Severity, "needed by the closure: an error")
	assert.Len(t, problemsWith(probs, CodeImportBroken), 1, "Broken's field resolves nowhere")
	assert.Len(t, problemsWith(probs, CodeSourceURLToken), 1, "an inlined source's credential-like URL is warned of here")
	assert.False(t, BlocksWrite(probs), "all semantic")
}

func TestImports_GlossaryAndColonTerms(t *testing.T) {
	p, _ := condo(t, "  - {name: id, type: uuid, identity: true}\n")
	p.Contexts[0].Objects[0].Name = "Tenant" // an aggregate named like the imported term
	p.Glossary = []*Term{{Name: "RLTO:Lessee"}, {Name: "Other:Thing"}}
	p.Contexts[0].Objects = append(p.Contexts[0].Objects, &Object{Name: "Unit", Kind: KindValueObject})
	probs := Validate(context.Background(), p, Options{})
	assert.Empty(t, problemsWith(probs, CodeMissingTerm), "an imported term satisfies missing_term")
	assert.Empty(t, problemsWith(probs, CodeForbiddenSynonym), "an imported term's forbidden words are not applied here")
	colon := problemsWith(probs, CodeReservedColon)
	require.Len(t, colon, 2)
	sev := map[string]contract.Severity{}
	for _, c := range colon {
		sev[c.Message[strings.Index(c.Message, `"`)+1:strings.Index(c.Message, `"`)+5]] = c.Severity
	}
	assert.Equal(t, contract.SeverityError, sev["RLTO"])
	assert.Equal(t, contract.SeverityWarning, sev["Othe"])
	assert.False(t, BlocksWrite(probs), "semantic: writes go ahead")
}

func TestImports_RequirementLinks(t *testing.T) {
	p, _ := condo(t, "  - {name: id, type: uuid, identity: true}\n")
	unit := p.Contexts[0].Objects[0]
	unit.Requirements = []string{"RLTO:REQ-001", "RLTO:REQ-009", "HUD:REQ-001", "RLTO:Tenant"}
	probs := Validate(context.Background(), p, Options{})
	assert.Len(t, problemsWith(probs, CodeReqUnknown), 1, "REQ-009")
	assert.Len(t, problemsWith(probs, CodeImportUnknown), 1, "HUD")
	assert.Len(t, problemsWith(probs, CodeImportNotImportable), 1, "a term is no requirement")
	assert.NotNil(t, Resolve(p).Requirement("RLTO:REQ-001"))
}

func TestImports_NotImportablePositions(t *testing.T) {
	p, _ := condo(t, "  - {name: id, type: uuid, identity: true}\n")
	c := p.Contexts[0]
	c.Relations = []*Relation{{To: "RLTO:Leasing", Kind: "conformist"}}
	c.Objects = append(c.Objects, &Object{Name: "Line", Kind: KindEntity, Aggregate: "RLTO:Leasing.RentalAgreement"})
	probs := Validate(context.Background(), p, Options{})
	assert.Len(t, problemsWith(probs, CodeImportNotImportable), 2, "%v", contracttest.CodesOf(probs))
}

func TestImports_UnloadedKeepsMetaRefs(t *testing.T) {
	p, imp := condo(t, "  - {name: rent, type: 'RLTO:Leasing.Money'}\n")
	require.NoError(t, AssignIDs(p, testIDs()))
	require.NoError(t, AssignIDs(imp.Project, testIDs()))
	fsys := modeltest.NewMemFS(nil)
	p.Detach()
	_, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	unit := p.Contexts[0].Objects[0]
	uri := unit.Refs["RLTO:Leasing.Money"]
	require.True(t, strings.HasPrefix(uri, "df://gov.chicago.rlto/leasing/Money#"), uri)

	// The same project where the import does not load: the entry stays.
	q, err := Load(fsys)
	require.NoError(t, err)
	require.False(t, q.Imports[0].Loaded())
	probs := Validate(context.Background(), q, Options{})
	assert.Empty(t, problemsWith(probs, CodeUnknownType), "references to an unloaded import are not errors")
	q.Contexts[0].Objects[0].Description = "changed"
	_, err = Save(q, fsys, testIDs())
	require.NoError(t, err)
	r, err := Load(fsys)
	require.NoError(t, err)
	assert.Equal(t, uri, r.Contexts[0].Objects[0].Refs["RLTO:Leasing.Money"], "kept while unloaded")

	// Without the import declared at all, the entry goes.
	r.Imports = nil
	_, err = Save(r, fsys, testIDs())
	require.NoError(t, err)
	s, err := Load(fsys)
	require.NoError(t, err)
	assert.NotContains(t, s.Contexts[0].Objects[0].Refs, "RLTO:Leasing.Money")
	assert.NotContains(t, string(fsys.Files["domainforge.yaml"]), "imports:")
}

func TestImports_StaleNameAfterRenameThere(t *testing.T) {
	p, imp := condo(t, "  - {name: rent, type: 'RLTO:Leasing.Money'}\n")
	require.NoError(t, AssignIDs(imp.Project, testIDs()))
	RefreshURIs(imp.Project)
	fsys := modeltest.NewMemFS(nil)
	p.Detach()
	_, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	q, err := Load(fsys)
	require.NoError(t, err)
	// Renamed in the import (a fresh load of it, as another operation sees it).
	ip := Clone(imp.Project)
	renamed := false
	for _, o := range ip.Contexts[0].Objects {
		if o.Name == "Money" {
			o.Name, renamed = "Amount", true
		}
	}
	require.True(t, renamed)
	q.Imports[0].Project = ip
	probs := Validate(context.Background(), q, Options{})
	assert.NotEmpty(t, problemsWith(probs, CodeStaleName), "%v", contracttest.CodesOf(probs))
	assert.Equal(t, 1, RewriteStaleNames(q))
	assert.Equal(t, "RLTO:Leasing.Amount", q.Contexts[0].Objects[0].Fields[0].Type)
}

func TestImports_DocumentRoundTrip(t *testing.T) {
	p, _ := condo(t, "  - {name: rent, type: 'RLTO:Leasing.Money'}\n")
	doc := Export(p)
	require.Len(t, doc.Imports, 1)
	data, err := EncodeDocument(doc)
	require.NoError(t, err)
	assert.Contains(t, string(data), "imports:\n  - name: RLTO\n    path: ../rlto\n    namespace: gov.chicago.rlto\n")
	back, err := ParseDocument(data)
	require.NoError(t, err)

	fresh := loadMem(t, map[string]string{"domainforge.yaml": "project: {name: Condo, namespace: gov.chicago.condo}\n"})
	res, err := ApplyDocument(fresh, back)
	require.NoError(t, err)
	require.Len(t, fresh.Imports, 1)
	assert.Contains(t, res.Updated, "imports")
	assert.Equal(t, ImportsKey(p), ImportsKey(fresh))

	// Applying it again changes nothing; a list without the import keeps
	// it, with a warning.
	res, err = ApplyDocument(fresh, back)
	require.NoError(t, err)
	assert.NotContains(t, res.Updated, "imports")
	other, err := ParseDocument([]byte("imports:\n  - name: HUD\n    path: ../hud\n    namespace: gov.hud\n"))
	require.NoError(t, err)
	res, err = ApplyDocument(fresh, other)
	require.NoError(t, err)
	assert.Len(t, fresh.Imports, 2)
	assert.Contains(t, contracttest.CodesOf(res.Problems), CodeNotInDocument)

	// A new import without a path is refused.
	bad, err := ParseDocument([]byte("imports:\n  - name: X\n"))
	require.NoError(t, err)
	_, err = ApplyDocument(fresh, bad)
	assert.Error(t, err)
}

func TestRebaseImportPath(t *testing.T) {
	p, imp := condo(t, "")
	_, ok := RebaseImportPath(p, imp, "src/rent.go")
	assert.False(t, ok, "../rlto/src/rent.go needs a ..")
	p.SourceBase = ".."
	got, ok := RebaseImportPath(p, imp, "src/rent.go")
	require.True(t, ok)
	assert.Equal(t, "rlto/src/rent.go", got)
	imp.Project.SourceBase = ".."
	got, ok = RebaseImportPath(p, imp, "rlto/src/rent.go")
	require.True(t, ok)
	assert.Equal(t, "rlto/src/rent.go", got, "the same base")
}
