package model

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// sourcesProject is a project with a source on every element kind that
// carries them, written in canonical form.
func sourcesProject(t *testing.T) map[string]string {
	t.Helper()
	p := &Project{Name: "Src", Namespace: "com.example.src"}
	src := func(ref string) []Source { return []Source{{Ref: ref, URL: "https://example.org/" + ref}} }
	line := 42
	p.Glossary = []*Term{{Name: "Order", Definition: "a purchase", Sources: src("term")}}
	p.Requirements = []*Requirement{{ID: "REQ-001", ExternalID: "MCC-13-72", Title: "Place", Status: "draft", Sources: src("req")}}
	o := &Object{Name: "Order", Kind: KindAggregate, Sources: []Source{{Path: "app/order.ts", Line: &line, Symbol: "Order", Note: "two\nlines"}},
		Requirements: []string{"REQ-001"},
		Fields:       []*Field{{Name: "id", Type: "uuid", Identity: true}, {Name: "status", Type: "string", Sources: src("field")}},
		Machines: []*Machine{{Name: "lifecycle", Field: "status", Sources: src("machine"),
			States:      []*State{{Name: "Draft", Initial: true}, {Name: "Placed", Terminal: true}},
			Transitions: []*Transition{{From: "Draft", To: "Placed", Event: "OrderPlaced", Sources: src("transition")}}}},
		Rules: []*Rule{{ID: "R-001", Expression: "size(status) > 0", Sources: src("rule")}},
	}
	ev := &Object{Name: "OrderPlaced", Kind: KindEvent}
	c := &Context{Name: "Ordering", Sources: src("context"), Objects: []*Object{o, ev},
		Flows: []*Flow{{Name: "PlaceOrder", Sources: src("flow"), Steps: []*Step{{Command: "Place", Aggregate: "Order", Event: "OrderPlaced", Sources: src("step")}}}}}
	p.Contexts = []*Context{c}
	fsys := modeltest.NewMemFS(nil)
	_, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	out := map[string]string{}
	for _, name := range fsys.Paths() {
		out[name] = string(fsys.Files[name])
	}
	return out
}

func loadTree(t *testing.T, tree map[string]string) (*Project, *modeltest.MemFS) {
	t.Helper()
	fsys := modeltest.NewMemFS(tree)
	p, err := Load(fsys)
	require.NoError(t, err)
	return p, fsys
}

// Every kind keeps its sources through load, save (no change: the same
// bytes), export and apply (a no-op), and Clone.
func TestSources_RoundTripEveryKind(t *testing.T) {
	tree := sourcesProject(t)
	assert.Contains(t, tree["glossary.yaml"], "sources:\n      - ref: term")
	assert.Contains(t, tree["requirements.yaml"], "external_id: MCC-13-72")
	obj := tree["contexts/ordering/objects/order.yaml"]
	for _, want := range []string{"ref: field", "ref: machine", "ref: transition", "ref: rule", "line: 42", "symbol: Order"} {
		assert.Contains(t, obj, want)
	}
	assert.Contains(t, tree["contexts/ordering/context.yaml"], "ref: context")
	assert.Contains(t, tree["contexts/ordering/flows/place-order.yaml"], "ref: step")

	p, fsys := loadTree(t, tree)
	assert.Len(t, SourceHolders(p), 12, "requirement, term, context, 2 objects, 2 fields, machine, transition, rule, flow, step")
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "a second save changes nothing: %v", ops(ch))

	doc, err := EncodeDocument(Export(p))
	require.NoError(t, err)
	q, _ := loadTree(t, tree)
	res := applyDoc(t, q, string(doc))
	assert.Empty(t, res.Updated)
	assert.Empty(t, res.Refused)
	ch, err = Plan(q, modeltest.NewMemFS(tree))
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "export -> apply is a no-op: %v", ops(ch))

	c := Clone(p)
	co, po := ObjectNamed(c.Contexts[0], "Order"), ObjectNamed(p.Contexts[0], "Order")
	co.Sources[0].Ref = "changed"
	*co.Sources[0].Line = 7
	assert.Equal(t, 42, *po.Sources[0].Line, "Clone copies deep")
	assert.Empty(t, po.Sources[0].Ref)
}

// Without sources the files are the bytes they were: the key is never
// written empty.
func TestSources_NoSourcesNoKey(t *testing.T) {
	p, tree := loadExample(t)
	fsys := modeltest.NewMemFS(tree)
	ch, err := Save(p, fsys, testIDs())
	require.NoError(t, err)
	assert.True(t, ch.Empty())
	for name, data := range tree {
		assert.NotContains(t, data, "sources:", name)
	}
}

func validateTree(t *testing.T, tree map[string]string) []contract.Problem {
	t.Helper()
	p, _ := loadTree(t, tree)
	return Validate(context.Background(), p, Options{})
}

// The semantic checks, each at its element with Problem.Field.
func TestSources_ValidateCodes(t *testing.T) {
	tree := sourcesProject(t)
	tree["glossary.yaml"] = strings.Replace(tree["glossary.yaml"], "      - ref: term\n        url: https://example.org/term\n",
		"      - note: only a note\n"+
			"      - url: \"javascript:alert(1)\"\n"+
			"      - url: https://user:pw@example.org/x\n"+
			"      - path: /etc/passwd\n"+
			"      - path: a/../b\n"+
			"      - ref: zero\n        path: a.go\n        line: 0\n"+
			"      - ref: noPath\n        line: 3\n"+
			"      - url: https://example.org/x?access_token=abc\n"+
			"      - ref: same\n"+
			"      - ref: same\n        note: but a note\n", 1)
	probs := validateTree(t, tree)
	got := map[string][]string{}
	for _, pr := range probs {
		if strings.HasPrefix(pr.Code, "source.") {
			got[pr.Code] = append(got[pr.Code], pr.Field)
		}
	}
	assert.Equal(t, []string{"sources/0"}, got[CodeSourceEmpty])
	assert.Equal(t, []string{"sources/1/url", "sources/2/url"}, got[CodeSourceBadURL])
	assert.Equal(t, []string{"sources/3/path", "sources/4/path"}, got[CodeSourceBadPath])
	assert.Equal(t, []string{"sources/5/line", "sources/6/line"}, got[CodeSourceBadLine])
	assert.Equal(t, []string{"sources/7/url"}, got[CodeSourceURLToken])
	assert.Equal(t, []string{"sources/9"}, got[CodeSourceDuplicate])
	assert.False(t, BlocksWrite(probs), "semantic: writes go ahead")
}

// Hostile sources: more than 64, a field over its limit, a hidden rune
// are structural (a write refuses them); a line that is not a number does
// not parse; an unknown key does not parse; a shorthand does not parse.
func TestSources_Caps(t *testing.T) {
	base := sourcesProject(t)
	many := strings.Repeat("      - ref: x\n", MaxSources+1)
	for name, body := range map[string]string{
		"too many":    many,
		"long ref":    "      - ref: " + strings.Repeat("a", MaxSourceRef+1) + "\n",
		"long url":    "      - url: https://example.org/" + strings.Repeat("a", MaxSourceURL) + "\n",
		"long note":   "      - ref: x\n        note: " + strings.Repeat("a", MaxSourceNote+1) + "\n",
		"hidden rune": "      - ref: \"a\\u202eb\"\n",
		"line break":  "      - ref: \"a\\nb\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			tree := maps2(base)
			tree["glossary.yaml"] = strings.Replace(tree["glossary.yaml"], "      - ref: term\n        url: https://example.org/term\n", body, 1)
			probs := validateTree(t, tree)
			assert.Contains(t, contracttest.CodesOf(probs), CodeInvalid)
			assert.True(t, BlocksWrite(probs))
		})
	}
	for name, body := range map[string]string{
		"line text":   "      - ref: x\n        line: forty\n",
		"unknown key": "      - ref: x\n        page: 3\n",
		"shorthand":   "      - MCC 13-72\n",
	} {
		t.Run(name, func(t *testing.T) {
			tree := maps2(base)
			tree["glossary.yaml"] = strings.Replace(tree["glossary.yaml"], "      - ref: term\n        url: https://example.org/term\n", body, 1)
			_, err := Load(modeltest.NewMemFS(tree))
			require.Error(t, err)
			assert.Contains(t, contracttest.CodesOf(contract.ProblemsOf(err)), CodeParseError)
		})
	}
}

func maps2(m map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Apply: a present list replaces, [] clears, absent and null keep; a bad
// source the document writes is refused, one it leaves unchanged is not.
func TestSources_Apply(t *testing.T) {
	tree := sourcesProject(t)
	p, _ := loadTree(t, tree)
	applyDoc(t, p, "glossary:\n  - name: Order\n    sources: [{ref: new}]\n")
	assert.Equal(t, []Source{{Ref: "new"}}, p.Glossary[0].Sources)
	applyDoc(t, p, "glossary:\n  - name: Order\n    sources: null\n")
	assert.Equal(t, []Source{{Ref: "new"}}, p.Glossary[0].Sources, "null keeps")
	applyDoc(t, p, "glossary:\n  - name: Order\n")
	assert.Len(t, p.Glossary[0].Sources, 1, "absent keeps")
	res := applyDoc(t, p, "glossary:\n  - name: Order\n    sources: []\n")
	assert.Nil(t, p.Glossary[0].Sources, "[] clears")
	assert.Equal(t, []string{"term Order"}, res.Updated)

	res = applyDoc(t, p, "glossary:\n  - name: Order\n    sources: [{url: \"javascript:x\"}, {note: n}, {path: a.go, line: 0}]\n")
	assert.Equal(t, []string{CodeSourceBadURL, CodeSourceEmpty, CodeSourceBadLine}, contracttest.CodesOf(res.Refused))
	assert.Contains(t, res.Refused[0].Location, "document:")

	// The same bad list given again is unchanged: not refused.
	res = applyDoc(t, p, "glossary:\n  - name: Order\n    sources: [{url: \"javascript:x\"}, {note: n}, {path: a.go, line: 0}]\n")
	assert.Empty(t, res.Refused)
}

// External IDs: shape faults are structural, duplicates (ignoring case)
// semantic; apply refuses only a duplicate it makes, and swaps work.
func TestExternalIDs(t *testing.T) {
	for _, bad := range []string{"REQ-012", "req-012", "R-001", "df://x", "-flag", " pad", "RLTO:REQ-001", strings.Repeat("a", 129), "a‮b"} {
		assert.NotEmpty(t, ExternalIDFault(bad), bad)
	}
	for _, good := range []string{"MCC-13-72-065-A", "ISO27001:2022-A.9", "JIRA-1234", ""} {
		assert.Empty(t, ExternalIDFault(good), good)
	}
	tree := sourcesProject(t)
	tree["requirements.yaml"] += "  - id: REQ-002\n    external_id: mcc-13-72\n    title: Two\n    status: draft\n"
	probs := validateTree(t, tree)
	assert.Contains(t, contracttest.CodesOf(probs), CodeDuplicateExternal)
	assert.False(t, BlocksWrite(probs))

	p, _ := loadTree(t, tree)
	// Unchanged duplicate: the document leaves both as they are.
	doc, err := ParseDocument([]byte("requirements:\n  - {id: REQ-001, external_id: MCC-13-72}\n  - {id: REQ-002, title: Two!}\n"))
	require.NoError(t, err)
	_, err = ApplyDocument(p, doc)
	require.NoError(t, err)

	fresh := sourcesProject(t)
	fresh["requirements.yaml"] += "  - id: REQ-002\n    external_id: B\n    title: Two\n    status: draft\n"
	q, _ := loadTree(t, fresh)
	applyDoc(t, q, "requirements:\n  - {id: REQ-001, external_id: B}\n  - {id: REQ-002, external_id: MCC-13-72}\n")
	assert.Equal(t, "B", q.Requirements[0].ExternalID, "a swap applies")
	doc, err = ParseDocument([]byte("requirements:\n  - {id: REQ-002, external_id: b}\n"))
	require.NoError(t, err)
	_, err = ApplyDocument(q, doc)
	require.Error(t, err, "a duplicate the document makes is refused")
	assert.Contains(t, contracttest.CodesOf(contract.ProblemsOf(err)), CodeExists)
}

// otherIDs mints IDs the fixture's seed did not.
func otherIDs() *ULIDs {
	return NewULIDs(func() time.Time { return time.UnixMilli(1_790_000_100_000) }, rand.NewChaCha8([32]byte{2}))
}

// shardTree is a project whose glossary and requirements are declared
// directories.
func shardTree(t *testing.T) map[string]string {
	t.Helper()
	tree := sourcesProject(t)
	tree["domainforge.yaml"] += "layout:\n  glossary: dir\n  requirements: dir\n"
	tree["glossary/b-terms.yaml"] = tree["glossary.yaml"]
	tree["glossary/a-terms.yaml"] = "terms:\n  - name: Customer\n    definition: who buys\n"
	tree["glossary/empty.yaml"] = "terms: []\n"
	tree["requirements/core.yaml"] = tree["requirements.yaml"]
	delete(tree, "glossary.yaml")
	delete(tree, "requirements.yaml")
	return tree
}

func TestShards_LoadMergeAndKeepLayout(t *testing.T) {
	tree := shardTree(t)
	p, fsys := loadTree(t, tree)
	require.Len(t, p.Glossary, 2)
	assert.Equal(t, "Customer", p.Glossary[0].Name, "shards in name order")
	assert.Equal(t, "a-terms", p.Glossary[0].Shard)
	assert.Equal(t, []string{"a-terms", "b-terms", "empty"}, p.GlossaryShards)
	assert.True(t, IsULID(p.Glossary[1].ID))

	ch, err := Save(p, fsys, otherIDs())
	require.NoError(t, err)
	assert.Equal(t, []string{"update glossary/a-terms.yaml"}, ops(ch), "only the shard without meta changes; the empty one stays")
	assert.Equal(t, "terms: []\n", string(fsys.Files["glossary/empty.yaml"]))
	_, single := fsys.Files["glossary.yaml"]
	assert.False(t, single, "the dir layout never writes the single file")

	// A term moved by hand to another shard, without its meta line, keeps
	// its identity (meta.terms merges across shards).
	p, _ = loadTree(t, tree)
	id := p.Glossary[1].ID
	moved := maps2(tree)
	moved["glossary/a-terms.yaml"] = "terms:\n  - name: Customer\n    definition: who buys\n  - name: Order\n    definition: a purchase\n"
	moved["glossary/b-terms.yaml"] = strings.Replace(tree["glossary/b-terms.yaml"], "terms:\n  - name: Order\n    definition: a purchase\n    sources:\n      - ref: term\n        url: https://example.org/term\n", "terms: []\n", 1)
	q, _ := loadTree(t, moved)
	require.Len(t, q.Glossary, 2)
	assert.Equal(t, id, q.Glossary[1].ID)
	assert.Equal(t, "a-terms", q.Glossary[1].Shard)

	// Export carries shards; apply into the same project is a no-op.
	p, _ = loadTree(t, tree)
	require.NoError(t, AssignIDs(p, otherIDs()))
	doc, err := EncodeDocument(Export(p))
	require.NoError(t, err)
	assert.Contains(t, string(doc), "shard: b-terms")
	assert.Contains(t, string(doc), "shards:\n  glossary: [a-terms, b-terms, empty]")
	res := applyDoc(t, p, string(doc))
	assert.Empty(t, res.Updated)
}

func TestShards_NewElementsAndMoves(t *testing.T) {
	tree := shardTree(t)
	p, fsys := loadTree(t, tree)
	res := applyDoc(t, p, "glossary:\n  - name: Fallback\n  - name: Named\n    shard: new-one\nshard: docwide\nrequirements:\n  - {id: REQ-009, title: X, status: draft}\n")
	byName := map[string]string{}
	for _, tm := range p.Glossary {
		byName[tm.Name] = tm.Shard
	}
	assert.Equal(t, "docwide", byName["Fallback"], "the document's shard is the default")
	assert.Equal(t, "new-one", byName["Named"])
	assert.Equal(t, "docwide", p.Requirements[1].Shard)
	assert.Empty(t, res.Refused)

	q, _ := loadTree(t, tree)
	res = applyDoc(t, q, "glossary:\n  - name: Fallback\n")
	assert.Equal(t, "a-terms", q.Glossary[2].Shard, "the first shard by name")
	assert.Contains(t, contracttest.CodesOf(res.Problems), CodeShardDefault)

	res = applyDoc(t, q, "glossary:\n  - name: Fallback\n    shard: Bad_Name\n")
	assert.Equal(t, []string{"model.bad_value"}, contracttest.CodesOf(res.Refused))

	// A move is explicit and writes both shards.
	applyDoc(t, p, "glossary:\n  - name: Customer\n    shard: b-terms\n")
	ch, err := Save(p, fsys, otherIDs())
	require.NoError(t, err)
	assert.Contains(t, ops(ch), "update glossary/a-terms.yaml")
	assert.Contains(t, ops(ch), "create glossary/new-one.yaml")
	assert.Contains(t, string(fsys.Files["glossary/b-terms.yaml"]), "name: Customer")

	// In the file layout shard keys are ignored with one warning.
	f, _ := loadTree(t, sourcesProject(t))
	res = applyDoc(t, f, "glossary:\n  - name: A\n    shard: x\n  - name: B\n    shard: y\n")
	assert.Equal(t, []string{CodeShardIgnored}, contracttest.CodesOf(res.Problems))
	assert.Empty(t, f.Glossary[1].Shard)
}

func TestShards_FilesystemReality(t *testing.T) {
	t.Run("other entries", func(t *testing.T) {
		tree := shardTree(t)
		tree["glossary/README.md"] = "notes"
		tree["glossary/.swap.yaml"] = "x"
		tree["glossary/Condos.yaml"] = "terms: []\n"
		tree["glossary/terms.yml"] = "terms: []\n"
		tree["glossary/sub/x.yaml"] = "terms: []\n"
		probs := validateTree(t, tree)
		bad, ignored := 0, 0
		for _, pr := range probs {
			switch pr.Code {
			case CodeLayoutBadName:
				bad++
				assert.Equal(t, contract.SeverityError, pr.Severity)
			case CodeLayoutIgnored:
				ignored++
			}
		}
		assert.Equal(t, 2, bad, "Condos.yaml and terms.yml")
		assert.Equal(t, 3, ignored, "README.md, the dot file and the directory")
	})
	t.Run("too many shards", func(t *testing.T) {
		tree := shardTree(t)
		for i := range MaxShards + 1 {
			tree[fmt.Sprintf("glossary/s%d.yaml", i)] = "terms: []\n"
		}
		_, err := Load(modeltest.NewMemFS(tree))
		require.Error(t, err)
		assert.Contains(t, contracttest.CodesOf(contract.ProblemsOf(err)), CodeTooLarge)
	})
	t.Run("linked shard", func(t *testing.T) {
		tree := shardTree(t)
		m := modeltest.NewMemFS(tree)
		m.Files["elsewhere.yaml"] = []byte("terms: []\n")
		m.Link("glossary/linked.yaml", "../elsewhere.yaml")
		_, err := Load(modeltest.LinkFS{MemFS: m})
		require.Error(t, err)
		assert.Contains(t, contracttest.CodesOf(contract.ProblemsOf(err)), CodeInvalid)
	})
	t.Run("linked shard directory", func(t *testing.T) {
		tree := shardTree(t)
		m := modeltest.NewMemFS(nil)
		for k, v := range tree {
			if !strings.HasPrefix(k, "glossary/") {
				m.Files[k] = []byte(v)
			}
		}
		m.Files["real/a.yaml"] = []byte("terms: []\n")
		m.Link("glossary", "real")
		_, err := Load(modeltest.LinkFS{MemFS: m})
		require.Error(t, err)
		assert.Contains(t, contracttest.CodesOf(contract.ProblemsOf(err)), CodeInvalid)
	})
	t.Run("a shard appears since load", func(t *testing.T) {
		tree := shardTree(t)
		p, fsys := loadTree(t, tree)
		require.NoError(t, AssignIDs(p, otherIDs()))
		p.Glossary[0].Definition = "changed"
		fsys.Files["glossary/c-later.yaml"] = []byte("terms:\n  - name: Late\n")
		_, err := Plan(p, fsys)
		require.Error(t, err)
		assert.Contains(t, contracttest.CodesOf(contract.ProblemsOf(err)), CodeConflict)
	})
	t.Run("a shard changed since load", func(t *testing.T) {
		tree := shardTree(t)
		p, fsys := loadTree(t, tree)
		require.NoError(t, AssignIDs(p, otherIDs()))
		p.Glossary[0].Definition = "changed"
		fsys.Files["glossary/a-terms.yaml"] = []byte("terms: []\n")
		_, err := Plan(p, fsys)
		require.Error(t, err)
		assert.Contains(t, contracttest.CodesOf(contract.ProblemsOf(err)), CodeConflict)
	})
	t.Run("file layout never reads the directory", func(t *testing.T) {
		tree := sourcesProject(t)
		tree["requirements/other-tool.yaml"] = "not: ours\n"
		p, _ := loadTree(t, tree)
		assert.Len(t, p.Requirements, 1)
	})
	t.Run("dir layout never reads the single file", func(t *testing.T) {
		tree := shardTree(t)
		tree["glossary.yaml"] = "this: is not read\n"
		p, _ := loadTree(t, tree)
		assert.Len(t, p.Glossary, 2)
	})
	t.Run("bad layout value", func(t *testing.T) {
		tree := sourcesProject(t)
		tree["domainforge.yaml"] += "layout:\n  glossary: folder\n"
		_, err := Load(modeltest.NewMemFS(tree))
		require.Error(t, err)
	})
}

func TestSourceBase(t *testing.T) {
	for _, ok := range []string{"", ".", "..", "../..", "../app", "app/src"} {
		assert.Empty(t, SourceBaseFault(ok), ok)
	}
	for _, bad := range []string{"/abs", "a/../b", "..\\x", "a//b", "./a", "../.", "a/.."} {
		assert.NotEmpty(t, SourceBaseFault(bad), bad)
	}
	tree := sourcesProject(t)
	tree["domainforge.yaml"] += "sources:\n  base: /etc\n"
	probs := validateTree(t, tree)
	assert.True(t, BlocksWrite(probs))
}

// A term named with a colon is warned of now (the planned imports'
// qualifier).
func TestTermReservedColon(t *testing.T) {
	tree := sourcesProject(t)
	tree["glossary.yaml"] = strings.Replace(tree["glossary.yaml"], "name: Order", "name: \"RLTO:Order\"", 1)
	assert.Contains(t, contracttest.CodesOf(validateTree(t, tree)), CodeReservedColon)
}

func FuzzParseSource(f *testing.F) {
	f.Add(`{ref: "a", url: "https://x.org", line: 3, path: a.go}`)
	f.Add(`{"ref": 1}`)
	f.Add(strings.Repeat("[", 100))
	f.Fuzz(func(t *testing.T, s string) {
		src, probs := ParseSource(s)
		if len(probs) == 0 {
			_ = CheckSource(src)
			_ = SourceFault(src)
		}
	})
}

// A document naming more shards than a directory may hold is refused
// before anything is written (the result would not load).
func TestShards_WriteCap(t *testing.T) {
	p, _ := loadTree(t, shardTree(t))
	var b strings.Builder
	b.WriteString("glossary:\n")
	for i := range MaxShards {
		fmt.Fprintf(&b, "  - {name: T%d, shard: s%d}\n", i, i)
	}
	applyDoc(t, p, b.String())
	probs := Validate(context.Background(), p, Options{})
	assert.Contains(t, contracttest.CodesOf(probs), CodeTooLarge)
	assert.True(t, BlocksWrite(probs))
	_, err := Plan(p, modeltest.NewMemFS(shardTree(t)))
	require.Error(t, err)
}

// A term moved by hand to another shard keeps its identity through an
// unrelated edit of its old shard: the next write gives the new shard its
// meta line.
func TestShards_HandMoveThenEdit(t *testing.T) {
	tree := shardTree(t)
	p, _ := loadTree(t, tree)
	id := p.Glossary[1].ID
	moved := maps2(tree)
	moved["glossary/a-terms.yaml"] = "terms:\n  - name: Customer\n    definition: who buys\n  - name: Order\n    definition: a purchase\n"
	moved["glossary/b-terms.yaml"] = "terms:\n  - name: Extra\n" + tree["glossary/b-terms.yaml"][len("terms:\n  - name: Order\n    definition: a purchase\n    sources:\n      - ref: term\n        url: https://example.org/term\n"):]
	q, fsys := loadTree(t, moved)
	require.Equal(t, id, model2(q, "Order").ID)
	model2(q, "Extra").Definition = "edited"
	_, err := Save(q, fsys, otherIDs())
	require.NoError(t, err)
	r, _ := loadTree(t, stringsOf(fsys))
	assert.Equal(t, id, model2(r, "Order").ID, "the moved term keeps its ULID")
	assert.Contains(t, string(fsys.Files["glossary/a-terms.yaml"]), "Order: df://")
}

func model2(p *Project, name string) *Term {
	for _, t := range p.Glossary {
		if t.Name == name {
			return t
		}
	}
	return nil
}

func stringsOf(m *modeltest.MemFS) map[string]string {
	out := map[string]string{}
	for k, v := range m.Files {
		out[k] = string(v)
	}
	return out
}

// export as JSON (model_get) applies back as a no-op: lines, shards and
// external IDs included.
func TestShards_JSONRoundTrip(t *testing.T) {
	tree := shardTree(t)
	p, _ := loadTree(t, tree)
	require.NoError(t, AssignIDs(p, otherIDs()))
	j, err := json.Marshal(Export(p))
	require.NoError(t, err)
	assert.Contains(t, string(j), `"line":42`)
	assert.Contains(t, string(j), `"shard":"b-terms"`)
	assert.Contains(t, string(j), `"shards":{"glossary":["a-terms","b-terms","empty"]`)
	res := applyDoc(t, p, string(j))
	assert.Empty(t, res.Updated)
	assert.Empty(t, res.Created)
}

func TestShards_DeletedSinceLoad(t *testing.T) {
	p, fsys := loadTree(t, shardTree(t))
	require.NoError(t, AssignIDs(p, otherIDs()))
	p.Glossary[0].Definition = "changed"
	delete(fsys.Files, "glossary/a-terms.yaml")
	_, err := Plan(p, fsys)
	require.Error(t, err)
	assert.Contains(t, contracttest.CodesOf(contract.ProblemsOf(err)), CodeConflict)
}

// project restore takes shard paths only for a kind domainforge.yaml
// declares dir, and never through a link.
func TestRestore_ShardPaths(t *testing.T) {
	invalid := func(t *testing.T, err error) {
		t.Helper()
		require.Error(t, err)
		assert.Contains(t, contracttest.CodesOf(contract.ProblemsOf(err)), CodeInvalid)
	}
	t.Run("a foreign requirements/ file in the file layout", func(t *testing.T) {
		tree := sourcesProject(t)
		tree["requirements/foo.yaml"] = "theirs\n"
		fsys := modeltest.NewMemFS(tree)
		_, err := PlanRestore(fsys, []RestoreFile{{Path: "requirements/foo.yaml", SHA256: HashOf([]byte("theirs\n"))}})
		invalid(t, err)
	})
	t.Run("a shard that is a link", func(t *testing.T) {
		m := modeltest.NewMemFS(shardTree(t))
		m.Link("glossary/z.yaml", "a-terms.yaml")
		a := m.Files["glossary/a-terms.yaml"]
		_, err := PlanRestore(modeltest.LinkFS{MemFS: m}, []RestoreFile{{Path: "glossary/z.yaml", SHA256: HashOf(a), Data: []byte("terms: []\n")}})
		invalid(t, err)
	})
	t.Run("a shard directory that is a link", func(t *testing.T) {
		tree := shardTree(t)
		m := modeltest.NewMemFS(nil)
		for k, v := range tree {
			if strings.HasPrefix(k, "glossary/") {
				k = "realg/" + strings.TrimPrefix(k, "glossary/")
			}
			m.Files[k] = []byte(v)
			m.Dirs["realg"] = true
		}
		m.Link("glossary", "realg")
		a := m.Files["realg/a-terms.yaml"]
		_, err := PlanRestore(modeltest.LinkFS{MemFS: m}, []RestoreFile{{Path: "glossary/a-terms.yaml", SHA256: HashOf(a), Data: []byte("terms: []\n")}})
		invalid(t, err)
	})
	t.Run("a declared shard restores", func(t *testing.T) {
		fsys := modeltest.NewMemFS(shardTree(t))
		a := fsys.Files["glossary/a-terms.yaml"]
		ch, err := PlanRestore(fsys, []RestoreFile{{Path: "glossary/a-terms.yaml", SHA256: HashOf(a), Data: []byte("terms: []\n")}})
		require.NoError(t, err)
		assert.Equal(t, []string{"update glossary/a-terms.yaml"}, ops(ch))
	})
}

// External IDs compare by strings.ToLower everywhere: "ſ1" (long s) is
// not "s1", though Unicode case folding would match them.
func TestExternalIDs_OneFold(t *testing.T) {
	tree := sourcesProject(t)
	tree["requirements.yaml"] = strings.Replace(tree["requirements.yaml"], "external_id: MCC-13-72", "external_id: ſ1", 1) +
		"  - id: REQ-002\n    external_id: s1\n    title: Two\n    status: draft\n  - id: REQ-003\n    external_id: S1\n    title: Three\n    status: draft\n"
	p, _ := loadTree(t, tree)
	var dups []string
	for _, pr := range Validate(context.Background(), p, Options{}) {
		if pr.Code == CodeDuplicateExternal {
			dups = append(dups, pr.Location)
		}
	}
	require.Len(t, dups, 1, "s1 and S1 collide; ſ1 does not")
	assert.Contains(t, dups[0], "REQ-003")
	assert.Nil(t, ExternalIDOwner(p, "ſ1", p.Requirements[0]), "s1 and S1 are not ſ1")
	assert.Equal(t, "REQ-002", ExternalIDOwner(p, "S1", p.Requirements[2]).ID)
}

func TestSources_URLNits(t *testing.T) {
	for _, u := range []string{"https://example.org/a?%zz&token=1", "https://example.org/?a=1;sig=2", "https://example.org/?Access_Token"} {
		codes := []string{}
		for _, is := range CheckSource(Source{URL: u}) {
			codes = append(codes, is.Code)
		}
		assert.Equal(t, []string{CodeSourceURLToken}, codes, u)
	}
	for _, u := range []string{"http://:80/", "https://", "http:///x"} {
		assert.False(t, SourceURLOK(u), u)
	}
	long := strings.Repeat("../", MaxPath)
	assert.Contains(t, SourceBaseFault(long), "bytes long", "the cap comes before the .. walk")
}

func TestShards_DocumentShardKeys(t *testing.T) {
	for name, doc := range map[string]string{
		"bad top-level shard, unused": "shard: Not_Valid\n",
		"shards not a mapping":        "shards: [a]\n",
		"shards unknown key":          "shards: {terms: [a]}\n",
		"shards bad name":             "shards: {glossary: [Bad_Name]}\n",
	} {
		t.Run(name, func(t *testing.T) {
			p, _ := loadTree(t, shardTree(t))
			res := applyDoc(t, p, doc)
			assert.Equal(t, []string{"model.bad_value"}, contracttest.CodesOf(res.Refused))
		})
	}
}

func FuzzDocumentSources(f *testing.F) {
	f.Add("glossary:\n  - {name: A, sources: [{ref: x, line: 3, path: a.go}], shard: s}\nshard: d\nshards: {glossary: [a]}\n")
	f.Add("requirements:\n  - {id: REQ-001, external_id: \"ſ1\", sources: [{url: \"http://:80/?token\"}]}\n")
	base := shardTree(&testing.T{})
	f.Fuzz(func(t *testing.T, doc string) {
		parsed, err := ParseDocument([]byte(doc))
		if err != nil {
			return
		}
		p, err := Load(modeltest.NewMemFS(base))
		if err != nil {
			t.Skip()
		}
		if _, err := ApplyDocument(p, parsed); err == nil {
			_ = Validate(context.Background(), p, Options{})
		}
	})
}

func FuzzSourceBaseExternalIDShardName(f *testing.F) {
	for _, s := range []string{"..", "../a/b", "REQ-001", "ſ1", "a-b", "-x", "df:1", strings.Repeat("../", 9)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		_ = SourceBaseFault(s)
		if ExternalIDFault(s) == "" && s != "" {
			assert.False(t, IsRequirementID(strings.ToUpper(s)))
			assert.LessOrEqual(t, len(s), MaxNameLen)
		}
		if IsShardName(s) {
			assert.True(t, isShardPath(ShardFile(GlossaryDir, s)))
			assert.LessOrEqual(t, len(s), MaxShardName)
		}
	})
}

// A Windows device name is no shard (bundle.ProjectName refuses the same
// set): con.yaml cannot exist there.
func TestIsShardName_WindowsDevices(t *testing.T) {
	for _, s := range []string{"con", "nul", "aux", "prn", "com1", "com9", "lpt1", "lpt9", "CON", "Nul"} {
		assert.False(t, IsShardName(s), s)
		assert.False(t, IsModelPath(ShardFile(RequirementsDir, s)), s)
	}
	for _, s := range []string{"com", "com0", "com10", "lpt", "console", "nul-1", "con-ditions", "main"} {
		assert.True(t, IsShardName(s), s)
	}
}
