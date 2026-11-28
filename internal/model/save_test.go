package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

var _ FS = (*modeltest.MemFS)(nil)

func problemCode(t *testing.T, err error) string {
	t.Helper()
	require.Error(t, err)
	var ce *contract.Error
	require.ErrorAs(t, err, &ce, "untyped error: %v", err)
	require.NotEmpty(t, ce.Problems)
	return ce.Problems[0].Code
}

// Text a literal block cannot hold (a leading tab, carriage returns,
// Unicode line breaks) is written double-quoted and reads back unchanged.
func TestSave_RoundTripsHostileText(t *testing.T) {
	hostile := []string{
		"\tcode\nmore",
		" leading space\nsecond",
		"\ttab only",
		"crlf\r\nline",
		"lone\rcarriage",
		"next\u0085line",
		"line\u2028separator",
		"para\u2029separator",
		"bom\ufeffinside",
		"trailing \nspaces  \n",
		"\n\nleading newlines",
		"ends with newline\n",
		"nul\x00byte",
		"yes", "No", "ON", "y",
		"- dash", "? question", "*star", "&amp", "!bang", "%percent", "@at", "`tick",
		"key: value", "# hash", "[flow]", "{map}", "'single'", "\"double\"",
	}
	fsys := withProject(map[string]string{})
	p, err := Load(fsys)
	require.NoError(t, err)
	for i, h := range hostile {
		p.Requirements = append(p.Requirements, &Requirement{
			ID: fmt.Sprintf("REQ-%03d", i+1), Title: h, Status: "draft", Body: h, Acceptance: []string{h},
		})
	}
	_, err = Save(p, fsys, testIDs())
	require.NoError(t, err)
	again, err := Load(fsys)
	require.NoError(t, err, string(fsys.Files[RequirementsFile]))
	for i, h := range hostile {
		assert.Equal(t, h, again.Requirements[i].Body, "%q", h)
		assert.Equal(t, h, again.Requirements[i].Title, "%q", h)
		assert.Equal(t, []string{h}, again.Requirements[i].Acceptance, "%q", h)
	}
	assert.Contains(t, string(fsys.Files[RequirementsFile]), `body: "\tcode\nmore"`)
	ch, err := Save(again, fsys, testIDs())
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "%v", ops(ch))
}

// The guard: a rendered file that does not read back as the model stops the
// plan. Here the verifier is handed the block scalar a naive encoder would
// write for "\tcode".
func TestPlan_GuardRejectsFilesThatDoNotReadBack(t *testing.T) {
	o := &Object{Name: "O", Kind: KindEvent, Description: "\tcode\nmore"}
	msg := verifyObject(o)([]byte("name: O\nkind: event\ndescription: |-\n\tcode\n  more\n"))
	assert.NotEmpty(t, msg)
	msg = verifyObject(o)([]byte("name: O\nkind: event\ndescription: \"other\"\n"))
	assert.Contains(t, msg, "reads back differently")
}

// Plan's guard end to end: the checkout example rendered, one file's bytes
// swapped for the block scalar a naive encoder would write, then planned.
// The plan stops with model.render_mismatch (exit 70) at that file, before
// anything is planned, and the project's files are untouched.
func TestPlan_RenderMismatchStopsThePlan(t *testing.T) {
	p, tree := loadExample(t)
	fsys := modeltest.NewMemFS(tree)
	findObject(p, "Ordering", "Order").Description = "\tcode\nmore"
	next := Clone(p)
	files, err := render(next, fsys)
	require.NoError(t, err)
	target := "contexts/ordering/objects/order.yaml"
	swapped := 0
	for i := range files {
		if files[i].path == target {
			quoted := "\"\\tcode\\nmore\""
			require.Contains(t, string(files[i].data), quoted, "the encoder quotes the description")
			files[i].data = []byte(strings.Replace(string(files[i].data), quoted, "|-\n  \tcode\n  more", 1))
			swapped++
		}
	}
	require.Equal(t, 1, swapped, "the Order file was rendered")

	ch, err := planRendered(p, next, fsys, files)
	assert.Nil(t, ch)
	assert.Equal(t, CodeRenderMismatch, problemCode(t, err))
	assert.Equal(t, contract.ExitInternal, contract.ExitCode(err))
	probs := contract.ProblemsOf(err)
	require.Len(t, probs, 1)
	assert.Equal(t, target, probs[0].Location)
	got := map[string]string{}
	for _, k := range fsys.Paths() {
		got[k] = string(fsys.Files[k])
	}
	assert.Equal(t, tree, got, "nothing was written")

	// The same project with the encoder's own bytes plans cleanly.
	files, err = render(Clone(p), fsys)
	require.NoError(t, err)
	_, err = planRendered(p, Clone(p), fsys, files)
	require.NoError(t, err)
}

func TestLoad_RefusesExtraDocuments(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"object file":      {"contexts/a/context.yaml": "name: A\n", "contexts/a/objects/o.yaml": "name: O\nkind: event\n---\nname: P\n"},
		"domainforge.yaml": {ProjectFile: minimalProject + "---\noffline: true\n"},
	} {
		t.Run(name, func(t *testing.T) {
			probs := loadProblems(t, withProject(files))
			assert.Equal(t, CodeParseError, probs[0].Code)
			assert.Contains(t, probs[0].Message, "more than one YAML document")
			assert.Regexp(t, `:\d+$`, probs[0].Location)
		})
	}
	_, err := renderProjectFile([]byte("offline: true\n---\nx: 1\n"), &Project{Name: "A", Namespace: "a.b"})
	assert.Equal(t, CodeParseError, problemCode(t, err))
}

func TestPlan_Conflicts(t *testing.T) {
	cases := []struct {
		name  string
		setup func(p *Project, fsys *modeltest.MemFS)
		file  string
	}{
		{"a file to update changed since Load", func(p *Project, fsys *modeltest.MemFS) {
			p.Glossary[0].Definition = "changed here"
			fsys.Files[GlossaryFile] = append(fsys.Files[GlossaryFile], "# edited elsewhere\n"...)
		}, GlossaryFile},
		{"a file to remove changed since Load", func(p *Project, fsys *modeltest.MemFS) {
			p.Contexts[0].Objects = p.Contexts[0].Objects[1:] // drop Customer
			fsys.Files["contexts/ordering/objects/customer.yaml"] = []byte("name: Customer\nkind: aggregate\n")
		}, "contexts/ordering/objects/customer.yaml"},
		{"a loaded file was deleted", func(p *Project, fsys *modeltest.MemFS) {
			delete(fsys.Files, "contexts/ordering/objects/money.yaml")
		}, "contexts/ordering/objects/money.yaml"},
		{"a model file appeared where Save writes", func(p *Project, fsys *modeltest.MemFS) {
			p.Contexts[0].Description = "changed"
			fsys.Files["contexts/ordering/objects/refund.yaml"] = []byte("name: Refund\nkind: event\n")
		}, "contexts/ordering/objects/refund.yaml"},
		{"a file it would create already exists", func(p *Project, fsys *modeltest.MemFS) {
			p.Contexts[0].Objects = append(p.Contexts[0].Objects, &Object{Name: "Refund", Kind: KindEvent})
			fsys.Files["contexts/ordering/objects/refund.yaml"] = []byte("name: Refund\nkind: event\n")
		}, "contexts/ordering/objects/refund.yaml"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, tree := loadExample(t)
			fsys := modeltest.NewMemFS(tree)
			c.setup(p, fsys)
			before := fsys.Paths()
			_, err := Save(p, fsys, testIDs())
			assert.Equal(t, CodeConflict, problemCode(t, err))
			assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
			assert.Equal(t, reloadHint, contract.ProblemsOf(err)[0].Hint)
			assert.Equal(t, c.file, contract.ProblemsOf(err)[0].Location)
			assert.Equal(t, before, fsys.Paths(), "nothing written")
		})
	}
}

// Files Load never read are never removed, and a hand-added file in a
// directory Save does not touch is left alone without a conflict.
func TestSave_NeverRemovesFilesItDidNotLoad(t *testing.T) {
	p, tree := loadExample(t)
	fsys := modeltest.NewMemFS(tree)
	fsys.Files["contexts/payments/objects/refund.yaml"] = []byte("name: Refund\nkind: event\n")
	p.Glossary[0].Definition = "changed"
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Equal(t, []string{"update glossary.yaml"}, ops(ch))
	assert.Contains(t, fsys.Paths(), "contexts/payments/objects/refund.yaml")
}

// A project built in memory (init) has no baseline: it creates files but
// will not overwrite one it did not read. domainforge.yaml holding only tool
// config is merged into, not overwritten.
func TestSave_InMemoryProjectCreatesButDoesNotOverwrite(t *testing.T) {
	newProject := func() *Project {
		return &Project{Name: "Shop", Namespace: "com.example.shop", Contexts: []*Context{{Name: "Sales"}}}
	}
	fsys := modeltest.NewMemFS(map[string]string{ProjectFile: "offline: true # local\n"})
	ch, err := Save(newProject(), fsys, testIDs())
	require.NoError(t, err)
	assert.Equal(t, []string{"create contexts/sales/context.yaml", "update domainforge.yaml", "create glossary.yaml", "create requirements.yaml"}, ops(ch))
	assert.Contains(t, string(fsys.Files[ProjectFile]), "offline: true # local\n")

	_, err = Save(newProject(), fsys, SystemULIDs())
	assert.Equal(t, CodeConflict, problemCode(t, err), "a second init over the first")
}

// A write that fails partway loses nothing that was loaded: every file is
// either its old bytes or its new ones, and the result lists what was done.
func TestApply_FailurePartwayLosesNothing(t *testing.T) {
	p, tree := loadExample(t)
	fsys := modeltest.NewMemFS(tree)
	require.NoError(t, RenameObject(p, findObject(p, "Ordering", "Order"), "Purchase"))
	fsys.FailWrite = func(name string) error {
		if strings.Contains(name, "payment.yaml") {
			return errors.New("disk full")
		}
		return nil
	}
	done, err := Save(p, fsys, testIDs())
	assert.Equal(t, CodeWriteFailed, problemCode(t, err))
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
	require.NotNil(t, done)
	assert.NotEmpty(t, done.Files)
	for _, c := range done.Files {
		assert.NotContains(t, c.Path, "payment.yaml")
	}
	for name, data := range tree {
		got, ok := fsys.Files[name]
		assert.True(t, ok, "%s was lost", name)
		if name == "contexts/payments/objects/payment.yaml" {
			assert.Equal(t, data, string(got))
		}
	}
	for name := range fsys.Files {
		assert.False(t, strings.HasSuffix(name, ".tmp"), "temporary file %s left behind", name)
	}
}

// Plan neither changes the project nor mints identities, so two dry runs
// agree; Save without an identity source fails cleanly.
func TestPlan_IsPure(t *testing.T) {
	p, tree := loadExample(t)
	fsys := modeltest.NewMemFS(tree)
	require.NoError(t, RenameObject(p, findObject(p, "Ordering", "Order"), "Purchase"))
	before, err := json.Marshal(p)
	require.NoError(t, err)
	a, err := Plan(p, fsys)
	require.NoError(t, err)
	b, err := Plan(p, fsys)
	require.NoError(t, err)
	assert.Equal(t, a.Files, b.Files)
	after, err := json.Marshal(p)
	require.NoError(t, err)
	assert.JSONEq(t, string(before), string(after))

	for _, c := range a.Files {
		switch c.Op {
		case OpCreate:
			assert.Nil(t, c.Old)
		case OpUpdate, OpMove:
			assert.NotNil(t, c.Old, c.Path)
			assert.NotNil(t, c.Data, c.Path)
		case OpDelete:
			assert.Nil(t, c.Data)
		}
	}
	assert.Contains(t, ops(a), "move contexts/ordering/objects/purchase.yaml <- contexts/ordering/objects/order.yaml")
	assert.Equal(t, tree["contexts/ordering/objects/order.yaml"], string(changeFor(a, "contexts/ordering/objects/purchase.yaml").Old))

	p.Contexts[0].Objects = append(p.Contexts[0].Objects, &Object{Name: "Refund", Kind: KindEvent})
	_, err = Plan(p, fsys)
	assert.Equal(t, CodeMissingID, problemCode(t, err))
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "object Refund")
	_, err = Save(p, fsys, nil)
	assert.Equal(t, CodeMissingID, problemCode(t, err))
	require.NoError(t, AssignIDs(Clone(p), testIDs()))
}

func changeFor(ch *Changes, path string) Change {
	for _, c := range ch.Files {
		if c.Path == path {
			return c
		}
	}
	return Change{}
}

// After Save the project's positions describe the files as written.
func TestSave_UpdatesPositions(t *testing.T) {
	p, tree := loadExample(t)
	fsys := modeltest.NewMemFS(tree)
	order := findObject(p, "Ordering", "Order")
	order.Fields = append([]*Field{{Name: "number", Type: "string", Required: true}}, order.Fields...)
	p.Glossary = append([]*Term{{Name: "Basket", Definition: "Not used."}}, p.Glossary...)
	_, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Equal(t, Pos{File: "contexts/ordering/objects/order.yaml", Line: 13}, order.Fields[2].Pos) // customer
	assert.Equal(t, Pos{File: GlossaryFile, Line: 4}, p.Glossary[1].Pos)

	reloaded, err := Load(fsys)
	require.NoError(t, err)
	assert.Equal(t, findObject(reloaded, "Ordering", "Order").Fields[2].Pos, order.Fields[2].Pos)

	// And the baseline moved on: a further change saves without conflict.
	order.Description = "Changed again."
	_, err = Save(p, fsys, testIDs())
	require.NoError(t, err)
}

type brokenFS struct{ fstest.MapFS }

func (b brokenFS) Open(name string) (fs.File, error) {
	if name == GlossaryFile {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrPermission}
	}
	return b.MapFS.Open(name)
}

func (b brokenFS) ReadFile(name string) ([]byte, error) { return fs.ReadFile(fsOnly{b}, name) }

// fsOnly hides every method but Open.
type fsOnly struct{ fs.FS }

func TestLoad_ErrorsAreTyped(t *testing.T) {
	_, err := Load(brokenFS{fstest.MapFS{ProjectFile: {Data: []byte(minimalProject)}}})
	assert.Equal(t, CodeUnreadable, problemCode(t, err))
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))

	for name, body := range map[string]string{
		"scalar":       "just text\n",
		"list":         "- a\n",
		"syntax":       "project: [\n",
		"invalid utf8": "project:\n  name: \xff\xfe\n",
	} {
		_, err := Load(modeltest.NewMemFS(map[string]string{ProjectFile: body}))
		assert.Equal(t, CodeParseError, problemCode(t, err), name)
		assert.Equal(t, contract.ExitInvalid, contract.ExitCode(err), name)
	}

	p, tree := loadExample(t)
	p.Glossary[0].Definition = "bad \xff text"
	_, err = Plan(p, modeltest.NewMemFS(tree))
	assert.Equal(t, CodeInvalid, problemCode(t, err))
}

func TestPlan_RefusesNonASCIINames(t *testing.T) {
	for _, mut := range []func(p *Project){
		func(p *Project) { findObject(p, "Ordering", "Money").Name = "Größe" },
		func(p *Project) { p.Contexts[1].Name = "Zahlungen_ä" },
		func(p *Project) { findObject(p, "Ordering", "Money").Fields[0].Name = "betrag€" },
		func(p *Project) { findObject(p, "Ordering", "Money").Name = "___" },
	} {
		p, tree := loadExample(t)
		mut(p)
		_, err := Plan(p, modeltest.NewMemFS(tree))
		assert.Equal(t, CodeInvalidName, problemCode(t, err))
		assert.Contains(t, contract.ProblemsOf(err)[0].Message, "not an identifier")
	}
}

func TestSave_KeepsCommentsOfACommentOnlyProjectFile(t *testing.T) {
	fsys := modeltest.NewMemFS(map[string]string{ProjectFile: "# Settings for this repo.\n"})
	_, err := Save(&Project{Name: "Shop", Namespace: "com.example.shop"}, fsys, testIDs())
	require.NoError(t, err)
	got := string(fsys.Files[ProjectFile])
	assert.True(t, strings.HasPrefix(got, "# Settings for this repo.\n"), got)
	assert.Contains(t, got, "project:\n  name: Shop\n")
}

// A copied context: its unqualified references stay inside the copy even
// though their fragments point into the original.
func TestResolve_CopiedContextKeepsReferencesLocal(t *testing.T) {
	_, tree := loadExample(t)
	for name, body := range tree {
		if rest, ok := strings.CutPrefix(name, "contexts/ordering/"); ok {
			if rest == "context.yaml" {
				body = strings.Replace(body, "name: Ordering\n", "name: Returns\n", 1)
				body = strings.Replace(body, "  - to: Payments\n", "  - to: Ordering\n", 1)
			}
			tree["contexts/returns/"+rest] = body
		}
	}
	fsys := modeltest.NewMemFS(tree)
	p, err := Load(fsys)
	require.NoError(t, err)
	returns := p.Contexts[2]
	require.Equal(t, "Returns", returns.Name)
	r := Resolve(p)
	copied := objectNamed(returns, "Order") // order.yaml in returns
	require.Equal(t, "Order", copied.Name)
	require.Equal(t, "OrderLine", objectNamed(returns, "OrderLine").Name)
	assert.Same(t, objectNamed(returns, "OrderLine"), r.Object(copied, "OrderLine"), "local OrderLine, not Ordering's")
	for _, pr := range r.Problems() {
		assert.Contains(t, []string{CodeDuplicateID, CodeStaleName}, pr.Code, "%+v", pr)
		assert.Contains(t, pr.Location, "contexts/returns/")
	}

	_, err = Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Contains(t, string(fsys.Files["contexts/returns/objects/order.yaml"]), "OrderLine: df://com.example.checkout/returns/OrderLine#")
	assert.Empty(t, Resolve(p).Problems())
}

func TestLoad_NotesIgnoredFilesAndInvalidIDs(t *testing.T) {
	_, tree := loadExample(t)
	tree["contexts/ordering/objects/refund.yml"] = "name: Refund\n"
	tree["contexts/ordering/objects/old/x.yaml"] = "name: X\n"
	tree["contexts/ordering/objects/money.yaml"] = strings.Replace(tree["contexts/ordering/objects/money.yaml"],
		"#01M7N59SS620QHFB5GH7HC54W6\n", "#money\n", 1)
	p, err := Load(modeltest.NewMemFS(tree))
	require.NoError(t, err)
	probs := Validate(t.Context(), p, Options{})
	got := contracttest.CodesOf(probs)
	assert.Contains(t, got, CodeIgnoredFile)
	assert.Contains(t, got, CodeInvalidID)
	for _, pr := range probs {
		if pr.Code == CodeInvalidID {
			assert.Equal(t, contract.SeverityWarning, pr.Severity)
			assert.Equal(t, "contexts/ordering/objects/money.yaml:1 (Money)", pr.Location)
		}
	}
	assert.Empty(t, findObject(p, "Ordering", "Money").ID)
}

func TestValidate_ReservedAndCrossContextRules(t *testing.T) {
	p, tree := loadExample(t)
	findObject(p, "Ordering", "Money").Name = "string"
	_, err := Plan(p, modeltest.NewMemFS(tree))
	assert.Equal(t, CodeReservedName, problemCode(t, err))

	p, _ = loadExample(t)
	p.Contexts[1].Objects = append(p.Contexts[1].Objects, &Object{Name: "Refund", Kind: KindEntity, Aggregate: "Ordering.Order"})
	probs := Validate(t.Context(), p, Options{})
	assert.Contains(t, contracttest.CodesOf(probs), CodeEntityWithoutAggregate)

	p, _ = loadExample(t)
	findObject(p, "Ordering", "OrderPlaced").Fields[0].Type = "Order" // an event embedding an aggregate
	assert.NotContains(t, contracttest.CodesOf(Validate(t.Context(), p, Options{})), CodeAggregateByValue)

	for ns, ok := range map[string]bool{"com.example.checkout": true, "a.b": true, "checkout": false, "com/example": false, "com..x": false, "-a.b": false, "a.b c": false} {
		assert.Equal(t, ok, IsNamespace(ns), ns)
	}
}

// A file created inside a case-aliased directory is recorded under the
// disk's spelling, so later saves with no edits change nothing.
func TestSave_CreateInsideACaseAliasedDirectoryIsStable(t *testing.T) {
	_, tree := loadExample(t)
	moved := map[string]string{}
	for k, v := range tree {
		moved[strings.Replace(k, "contexts/ordering/", "contexts/Ordering/", 1)] = v
	}
	fsys := modeltest.NewMemFS(moved)
	fsys.Caseless = true
	p, err := Load(fsys)
	require.NoError(t, err)
	p.Contexts[0].Objects = append(p.Contexts[0].Objects, &Object{Name: "Coupon", Kind: KindValueObject})
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Equal(t, []string{"create contexts/Ordering/objects/coupon.yaml"}, ops(ch))
	for range 2 {
		ch, err = Save(p, fsys, testIDs())
		require.NoError(t, err)
		assert.True(t, ch.Empty(), "%v", ops(ch))
		assert.Contains(t, fsys.Paths(), "contexts/Ordering/objects/coupon.yaml")
	}
	again, err := Load(fsys)
	require.NoError(t, err)
	ch, err = Save(again, fsys, testIDs())
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "%v", ops(ch))
}

// A save that fails partway (disk full after three writes) can be retried
// with the same project once space is freed.
func TestSave_RetriesAfterAFailurePartway(t *testing.T) {
	p, tree := loadExample(t)
	fsys := modeltest.NewMemFS(tree)
	require.NoError(t, RenameObject(p, findObject(p, "Ordering", "Order"), "Purchase"))
	p.Glossary[0].Definition = "Changed."
	p.Requirements[0].Title = "Changed."
	p.Contexts[1].Description = "Changed."
	written := 0
	fsys.FailWrite = func(name string) error {
		if !strings.HasSuffix(name, ".tmp") {
			return nil
		}
		if written == 3 {
			return errors.New("disk full")
		}
		written++
		return nil
	}
	plan, err := Plan(p, fsys)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(plan.Files), 6)

	done, err := Save(p, fsys, testIDs())
	assert.Equal(t, CodeWriteFailed, problemCode(t, err))
	assert.Len(t, done.Files, 3)

	fsys.FailWrite = nil
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err, "retry")
	assert.NotEmpty(t, ch.Files)
	assert.NotContains(t, fsys.Paths(), "contexts/ordering/objects/order.yaml")

	again, err := Load(fsys)
	require.NoError(t, err)
	ch, err = Save(again, fsys, testIDs())
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "%v", ops(ch))
	assert.False(t, HasErrors(Validate(t.Context(), again, Options{})))
}

// Plan as a dry run, then Commit that same plan.
func TestCommit_AppliesAPlanAndUpdatesTheProject(t *testing.T) {
	p, tree := loadExample(t)
	fsys := modeltest.NewMemFS(tree)
	p.Contexts[0].Objects = append(p.Contexts[0].Objects, &Object{Name: "Coupon", Kind: KindValueObject})
	require.NoError(t, AssignIDs(p, testIDs()))
	plan, err := Plan(p, fsys)
	require.NoError(t, err)
	assert.Equal(t, tree, readTree(t, fsys), "a plan writes nothing")

	other, _ := loadExample(t)
	_, err = Commit(other, fsys, plan)
	assert.Equal(t, CodeMissingID, problemCode(t, err))

	done, err := Commit(p, fsys, plan)
	require.NoError(t, err)
	assert.Equal(t, ops(plan), ops(done))
	coupon := findObject(p, "Ordering", "Coupon")
	assert.Equal(t, Pos{File: "contexts/ordering/objects/coupon.yaml", Line: 1}, coupon.Pos)
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "%v", ops(ch))
}

func TestLoad_AcceptsABareTrailingDocumentMarker(t *testing.T) {
	_, err := Load(withProject(map[string]string{
		ProjectFile:               minimalProject + "---\n",
		"contexts/a/context.yaml": "name: A\n---\n# nothing more\n",
	}))
	require.NoError(t, err)
	probs := loadProblems(t, withProject(map[string]string{"contexts/a/context.yaml": "name: A\n---\n---\nname: B\n"}))
	assert.Contains(t, probs[0].Message, "more than one YAML document")
}

// Simulate agrees with Plan on a case-insensitive disk: a file loaded as
// contexts/ordering/objects/x.yaml but stored in contexts/ordering/Objects/
// is one file, so a removal, a rename or an add reads back as made (the
// safety net once compared paths by byte and kept the old file too).
func TestSimulate_CaseAliasedDirectory(t *testing.T) {
	_, tree := loadExample(t)
	moved := map[string]string{}
	for k, v := range tree {
		moved[strings.Replace(k, "contexts/ordering/objects/", "contexts/ordering/Objects/", 1)] = v
	}
	cases := []struct {
		name   string
		change func(t *testing.T, p *Project)
		check  func(t *testing.T, sim *Project)
	}{
		{"remove a field", func(t *testing.T, p *Project) {
			c := findObject(p, "Ordering", "Customer")
			c.Fields = slices.DeleteFunc(c.Fields, func(f *Field) bool { return f.Name == "email" })
		}, func(t *testing.T, sim *Project) {
			c := findObject(sim, "Ordering", "Customer")
			require.NotNil(t, c)
			assert.False(t, slices.ContainsFunc(c.Fields, func(f *Field) bool { return f.Name == "email" }))
		}},
		{"rename an object", func(t *testing.T, p *Project) {
			require.NoError(t, RenameObject(p, findObject(p, "Ordering", "Customer"), "Buyer"))
		}, func(t *testing.T, sim *Project) {
			assert.Nil(t, findObject(sim, "Ordering", "Customer"))
			assert.NotNil(t, findObject(sim, "Ordering", "Buyer"))
		}},
		{"add an object", func(t *testing.T, p *Project) {
			ordering := ContextNamed(p, "Ordering")
			ordering.Objects = append(ordering.Objects, &Object{Name: "Coupon", Kind: KindValueObject})
		}, func(t *testing.T, sim *Project) {
			assert.NotNil(t, findObject(sim, "Ordering", "Coupon"))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fsys := modeltest.NewMemFS(moved)
			fsys.Caseless = true
			p, err := Load(fsys)
			require.NoError(t, err)
			c.change(t, p)
			RefreshURIs(p)
			require.NoError(t, AssignIDs(p, testIDs()))
			ch, err := Plan(p, fsys)
			require.NoError(t, err)
			sim, err := ch.Simulate(fsys)
			require.NoError(t, err)
			c.check(t, sim)
			assert.Equal(t, Identities(p), Identities(sim), "the simulated disk holds exactly the model's elements")
		})
	}
}
