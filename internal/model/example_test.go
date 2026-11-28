package model

import (
	"context"
	"encoding/json"
	"io/fs"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

const exampleDir = "../../examples/checkout"

// testIDs mints deterministic ULIDs.
func testIDs() *ULIDs {
	return NewULIDs(func() time.Time { return time.UnixMilli(1_790_000_000_000) }, rand.NewChaCha8([32]byte{1}))
}

// ops summarises changes as "op path[ <- from]".
func ops(ch *Changes) []string {
	out := []string{}
	for _, c := range ch.Files {
		s := c.Op + " " + c.Path
		if c.From != "" {
			s += " <- " + c.From
		}
		out = append(out, s)
	}
	return out
}

// readTree returns every file under dir that Save writes, by relative path.
func readTree(t *testing.T, fsys fs.FS) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || p == "model.yaml" || strings.HasPrefix(p, "gen/") {
			return err
		}
		data, err := fs.ReadFile(fsys, p)
		out[p] = string(data)
		return err
	}))
	return out
}

func loadExample(t *testing.T) (*Project, map[string]string) {
	t.Helper()
	tree := readTree(t, os.DirFS(exampleDir))
	p, err := Load(modeltest.NewMemFS(tree))
	require.NoError(t, err)
	return p, tree
}

// loadExampleG2 is the checkout example with its PlaceOrder flow as it
// was before G3 (modeltest.PlaceOrderG2): one instance per step, the
// shape the tests of single-instance semantics are written against.
func loadExampleG2(t *testing.T) (*Project, map[string]string) {
	t.Helper()
	tree := readTree(t, os.DirFS(exampleDir))
	tree[modeltest.PlaceOrderFile] = modeltest.PlaceOrderG2
	p, err := Load(modeltest.NewMemFS(tree))
	require.NoError(t, err)
	return p, tree
}

func TestExample_ValidatesWithoutErrors(t *testing.T) {
	p, _ := loadExample(t)
	all := Validate(context.Background(), p, Options{})
	assert.False(t, HasErrors(all), "%+v", all)
	// Every failure path can be taken (docs/project-behaviour.md, Flows):
	// Draft:OrderPlaced:Placed is guarded, and CapturePayment, on Payment
	// (no machine), has none.
	for _, pr := range all {
		assert.NotEqual(t, CodeFlowFailureUnreach, pr.Code, "%+v", pr)
	}
	probs := validateNoCEL(p)
	// The only finding is that there was no schema database to check with.
	require.Len(t, probs, 1, "%+v", probs)
	assert.Equal(t, CodeSchemaUnchecked, probs[0].Code)
	assert.Equal(t, contract.SeverityWarning, probs[0].Severity)
}

// Load then Save of the unchanged example writes nothing, and saving it into
// an empty directory reproduces every file byte for byte.
func TestExample_RoundTripsByteForByte(t *testing.T) {
	p, tree := loadExample(t)

	ch, err := Plan(p, modeltest.NewMemFS(tree))
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "unchanged project should write nothing: %+v", ch)

	p, _ = loadExample(t)
	p.Detach()
	empty := modeltest.NewMemFS(nil)
	_, err = Save(p, empty, testIDs())
	require.NoError(t, err)
	got := map[string]string{}
	for _, k := range empty.Paths() {
		got[k] = string(empty.Files[k])
	}
	assert.Equal(t, tree, got)
}

// A project written without meta gets identities on the first Save; a second
// Load and Save changes nothing.
func TestSave_MintsIdentityOnceThenIsStable(t *testing.T) {
	fsys := modeltest.NewMemFS(map[string]string{
		"domainforge.yaml":              "project:\n  name: Shop\n  namespace: com.example.shop\n",
		"contexts/sales/context.yaml":   "name: Sales\n",
		"contexts/sales/objects/x.yaml": "name: Cart\nkind: aggregate\nfields:\n  - {name: id, type: uuid, identity: true}\n  - {name: lines, type: list CartLine}\n",
		"contexts/sales/objects/y.yaml": "name: CartLine\nkind: entity\naggregate: Cart\n",
	})
	p, err := Load(fsys)
	require.NoError(t, err)
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.Equal(t, []string{
		"update contexts/sales/context.yaml",
		"move contexts/sales/objects/cart-line.yaml <- contexts/sales/objects/y.yaml",
		"move contexts/sales/objects/cart.yaml <- contexts/sales/objects/x.yaml",
		"update domainforge.yaml",
		"create glossary.yaml",
		"create requirements.yaml",
	}, ops(ch))
	assert.Equal(t, []string{
		"contexts/sales/context.yaml", "contexts/sales/objects/cart-line.yaml", "contexts/sales/objects/cart.yaml",
		"domainforge.yaml", "glossary.yaml", "requirements.yaml",
	}, fsys.Paths())
	assert.True(t, IsULID(p.Contexts[0].Objects[0].ID))
	assert.Equal(t, "df://com.example.shop/sales/Cart#"+p.Contexts[0].Objects[0].ID, p.Contexts[0].Objects[0].URI)

	first := readTree(t, fsys)
	p, err = Load(fsys)
	require.NoError(t, err)
	ch, err = Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "%+v", ch)
	assert.Equal(t, first, readTree(t, fsys))
	probs := validateNoCEL(p)
	require.Len(t, probs, 1)
	assert.Equal(t, CodeMissingTerm, probs[0].Code)
}

// examples/checkout/model.yaml, the apply-document form of the example,
// holds the same model as the project files (apart from meta: and object
// order, which on disk is file order).
func TestExample_ApplyDocumentMatchesTheFiles(t *testing.T) {
	p, _ := loadExample(t)
	data, err := os.ReadFile(exampleDir + "/model.yaml")
	require.NoError(t, err)
	var doc struct {
		Project struct {
			Name             string `yaml:"name"`
			Namespace        string `yaml:"namespace"`
			SchemaorgVersion string `yaml:"schemaorg_version"`
		} `yaml:"project"`
		Glossary     []*Term        `yaml:"glossary"`
		Requirements []*Requirement `yaml:"requirements"`
		Contexts     []*Context     `yaml:"contexts"`
	}
	require.NoError(t, yaml.Unmarshal(data, &doc))

	want := &Project{
		Name: doc.Project.Name, Namespace: doc.Project.Namespace, SchemaorgVersion: doc.Project.SchemaorgVersion,
		Glossary: doc.Glossary, Requirements: doc.Requirements, Contexts: doc.Contexts,
	}
	for _, c := range want.Contexts {
		slices.SortFunc(c.Objects, func(a, b *Object) int { return strings.Compare(Kebab(a.Name)+".yaml", Kebab(b.Name)+".yaml") })
	}
	// As JSON: YAML reads payload numbers as int, the loader as int64.
	x, err := json.Marshal(stripIdentity(want))
	require.NoError(t, err)
	y, err := json.Marshal(stripIdentity(p))
	require.NoError(t, err)
	assert.JSONEq(t, string(x), string(y))
}

// stripIdentity clears identity, meta and positions, leaving what people
// write.
func stripIdentity(p *Project) *Project {
	p.ID, p.URI, p.Pos, p.loaded = "", "", Pos{}, nil
	for _, t := range p.Glossary {
		t.ID, t.URI, t.Pos = "", "", Pos{}
	}
	for _, q := range p.Requirements {
		q.Pos = Pos{}
	}
	for _, c := range p.Contexts {
		c.ID, c.URI, c.Refs, c.Pos = "", "", nil, Pos{}
		for _, r := range c.Relations {
			r.Pos = Pos{}
		}
		for _, o := range c.Objects {
			stripObject(o)
		}
		for _, f := range c.Flows {
			f.ID, f.URI, f.Refs, f.Pos = "", "", nil, Pos{}
			for _, s := range f.Steps {
				s.ID, s.URI, s.Pos = "", "", Pos{}
			}
		}
	}
	return p
}

func stripObject(o *Object) {
	o.ID, o.URI, o.Refs, o.Pos = "", "", nil, Pos{}
	for _, f := range o.Fields {
		f.ID, f.URI, f.Pos = "", "", Pos{}
	}
	for _, m := range o.Machines {
		m.ID, m.URI, m.Pos = "", "", Pos{}
		for _, s := range m.States {
			s.ID, s.URI, s.Pos = "", "", Pos{}
		}
		for _, t := range m.Transitions {
			t.ID, t.URI, t.Pos = "", "", Pos{}
		}
	}
	for _, r := range o.Rules {
		r.UID, r.URI, r.Pos = "", "", Pos{}
		for _, t := range r.Tests {
			t.Pos = Pos{}
		}
	}
}
