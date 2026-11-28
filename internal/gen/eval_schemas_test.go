package gen

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// evalSchemasPath is the eval target's JSON Schema document (json_schema: true).
const evalSchemasPath = "gen/eval/ts/schemas.json"

// relocalRefs rewrites every $ref of a jsonschema target's file ("Money.json")
// to the eval document's form (#/$defs/<qualified name>).
func relocalRefs(v any, qualified map[string]string) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			if s, ok := e.(string); ok && k == "$ref" {
				if q, ok := qualified[s]; ok {
					out[k] = "#/$defs/" + q
					continue
				}
			}
			out[k] = relocalRefs(e, qualified)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = relocalRefs(e, qualified)
		}
		return out
	}
	return v
}

// json_schema: true writes ts/schemas.json, whose $defs are the
// jsonschema target's schemas (its defaults) keyed by the bundle's object
// names, every reference local; it adds no finding, is written only with
// ts, goes when the setting does, is capped and total, and deterministic.
func TestEval_JSONSchemaSetting(t *testing.T) {
	t.Parallel()
	p := loadExample(t)
	evalOn(p, nil)
	off := generate(t, p, nil)
	require.NotContains(t, evalFiles(off), evalSchemasPath, "off by default")
	evalOn(p, map[string]string{"json_schema": "true"})
	on := generate(t, p, nil)
	assert.Equal(t, off.Findings, on.Findings, "the jsonschema target's findings are its own: schemas.json adds none")
	data := evalFiles(on)[evalSchemasPath]
	require.NotNil(t, data)
	assert.Equal(t, data, evalFiles(generate(t, p, nil))[evalSchemasPath], "deterministic")

	var doc struct {
		Schema  string                     `json:"$schema"`
		Comment string                     `json:"$comment"`
		Defs    map[string]json.RawMessage `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal(data, &doc))
	assert.Equal(t, JSONSchemaDialect, doc.Schema)
	assert.Contains(t, doc.Comment, "domainforge gen eval")
	qualified := map[string]string{}
	n := 0
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if o.Kind == model.KindService {
				continue
			}
			qualified[o.Name+".json"] = c.Name + "." + o.Name
		}
	}
	for _, f := range off.Files {
		name, ok := strings.CutPrefix(f.Path, "gen/schemas/")
		if !ok {
			continue
		}
		n++
		var file map[string]any
		require.NoError(t, json.Unmarshal(f.Data, &file))
		for _, k := range []string{"$schema", "$id", "$comment"} {
			delete(file, k)
		}
		q := qualified[name]
		require.NotEmpty(t, q, name)
		var def any
		require.NoError(t, json.Unmarshal(doc.Defs[q], &def), q)
		assert.Equal(t, relocalRefs(file, qualified), def, "%s is the jsonschema target's %s, references local", q, name)
	}
	assert.Equal(t, 12, n, "checkout's objects")
	assert.Len(t, doc.Defs, n, "every object the jsonschema target writes, once")
	assert.NotContains(t, string(data), `.json"`, "no reference to a file")
	for _, f := range on.Files {
		if f.Path == evalSchemasPath {
			for i := range f.Lines() {
				_, src, ok := f.Line(i + 1)
				require.True(t, ok)
				require.NotNil(t, src, "%s:%d", f.Path, i+1)
			}
			src, _, ok := f.Pointer("/$defs/Ordering.Order/properties/lines")
			require.True(t, ok)
			assert.Contains(t, src.Label, "lines", "a property traces to its field")
		}
	}

	// The project's jsonschema settings do not reach it: the defaults.
	p.Gen = append(p.Gen, &model.GenTarget{Name: TargetJSONSchema, Settings: map[string]string{"decimal": "number", "ids": "opaque"}})
	assert.Equal(t, data, evalFiles(generate(t, p, nil))[evalSchemasPath], "the jsonschema target's defaults, whatever gen.jsonschema sets")

	// TypeScript only.
	evalOn(p, map[string]string{"json_schema": "true", "languages": "go"})
	assert.NotContains(t, evalFiles(generate(t, p, nil)), evalSchemasPath)

	// Turned off, a run removes the one it wrote.
	fsys := modeltest.NewMemFS(map[string]string{})
	evalOn(p, map[string]string{"json_schema": "true"})
	pl, err := PlanRun(fsys, p, generate(t, p, nil), []string{TargetEval})
	require.NoError(t, err)
	require.NoError(t, Apply(fsys, pl))
	evalOn(p, nil)
	pl, err = PlanRun(fsys, p, generate(t, p, nil), []string{TargetEval})
	require.NoError(t, err)
	status := map[string]string{}
	for _, f := range pl.Files {
		status[f.Path] = f.Status
	}
	assert.Equal(t, StatusRemoved, status[evalSchemasPath])
	assert.Equal(t, StatusUnchanged, status["gen/eval/ts/index.ts"])
}

// Every fixture's document is whole: each reference names a $defs key
// (a missing one is what Zod's fromJSONSchema refuses), imports among them.
func TestEval_JSONSchemaRefsResolve(t *testing.T) {
	t.Parallel()
	ref := regexp.MustCompile(`"\$ref": "([^"]*)"`)
	imported := 0
	for _, fx := range evalFixtures(t) {
		evalOn(fx.p, map[string]string{"json_schema": "true"})
		out := generate(t, fx.p, nil)
		for _, f := range out.Files {
			if strings.HasSuffix(f.Path, ".json") {
				assert.True(t, json.Valid(f.Data), "%s: %s is JSON (a NaN enum value is text)", fx.name, f.Path)
			}
		}
		data := evalFiles(out)[evalSchemasPath]
		require.NotNil(t, data, fx.name)
		var doc struct {
			Defs map[string]json.RawMessage `json:"$defs"`
		}
		require.NoError(t, json.Unmarshal(data, &doc), fx.name)
		require.NotEmpty(t, doc.Defs, fx.name)
		for _, m := range ref.FindAllStringSubmatch(string(data), -1) {
			key, ok := strings.CutPrefix(m[1], "#/$defs/")
			require.True(t, ok, "%s: a local reference: %s", fx.name, m[1])
			assert.Contains(t, doc.Defs, strings.NewReplacer("~1", "/", "~0", "~").Replace(key), "%s: %s resolves", fx.name, m[1])
		}
		for k := range doc.Defs {
			if strings.Contains(k, ":") {
				imported++
			}
		}
	}
	assert.Positive(t, imported, "an imported object is under $defs, by its Import:Context.Name")
}

// The findings are the jsonschema target's: a constraint schemas.json
// drops (a decimal's min, its default decimal: string) is no finding of
// the eval target's, even when gen.jsonschema (decimal: number) keeps it.
func TestEval_JSONSchemaAddsNoFinding(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, "contexts:\n  - name: C\n    objects:\n      - name: O\n        kind: aggregate\n        fields: [{name: d, type: decimal, min: 1}]\n")
	for _, tg := range []string{TargetJSONSchema, TargetOpenAPI} {
		p.Gen = append(p.Gen, &model.GenTarget{Name: tg, Settings: map[string]string{"decimal": "number"}})
	}
	evalOn(p, nil)
	off := generate(t, p, nil)
	evalOn(p, map[string]string{"json_schema": "true"})
	on := generate(t, p, nil)
	require.Contains(t, evalFiles(on), evalSchemasPath)
	assert.Equal(t, off.Findings, on.Findings)
	for _, f := range on.Findings {
		assert.NotEqual(t, CodeConstraintLost, f.Code, "schemas.json drops the min, silently: %s", f.Message)
	}
	assert.NotContains(t, string(evalFiles(on)[evalSchemasPath]), `"minimum"`, "the default decimal: string has no bound keyword")
}

// Total: a model with errors (a type naming no object, an imported-looking
// name, a recursive object) still gets one, each object once.
func TestEval_JSONSchemaTotal(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `
contexts:
  - name: A
    objects:
      - name: Node
        kind: entity
        fields:
          - {name: id, type: string, identity: true}
          - {name: next, type: Node}
          - {name: kids, type: list Node}
          - {name: lost, type: Nowhere}
      - name: Svc
        kind: service
  - name: B
    objects:
      - name: Node
        kind: value_object
        fields: [{name: q, type: integer}]
`)
	evalOn(p, map[string]string{"json_schema": "true"})
	data := evalFiles(generate(t, p, nil))[evalSchemasPath]
	require.NotNil(t, data)
	var doc struct {
		Defs map[string]struct {
			Properties map[string]struct {
				Ref string `json:"$ref"`
			} `json:"properties"`
		} `json:"$defs"`
	}
	require.NoError(t, json.Unmarshal(data, &doc))
	assert.Len(t, doc.Defs, 2, "A.Node and B.Node; a service has no schema")
	assert.Equal(t, "#/$defs/A.Node", doc.Defs["A.Node"].Properties["next"].Ref)
}

// Past the cap schemas.json alone is left out, with one finding naming
// it (the bundle and the runtimes are written, as an oversized docs page
// is stubbed); at the cap it is written.
func TestEval_JSONSchemaCapped(t *testing.T) {
	t.Parallel()
	var fields []string
	for i := range 300 {
		fields = append(fields, fmt.Sprintf("{name: f%d, type: string, description: %q}", i, strings.Repeat("d", 400)))
	}
	p := projectFrom(t, "contexts:\n  - name: C\n    objects:\n      - name: O\n        kind: aggregate\n        fields: ["+strings.Join(fields, ", ")+"]\n")
	evalOn(p, map[string]string{"json_schema": "true"})
	cfgs, err := Resolve(p, nil)
	require.NoError(t, err)
	var cfg *Config
	for _, c := range cfgs {
		if c.Target.Name == TargetEval {
			cfg = c
		}
	}
	files := genEval(newGenerator(p), cfg)
	largest, name := 0, ""
	for _, f := range files {
		if len(f.Data) > largest {
			largest, name = len(f.Data), f.Path
		}
	}
	require.Equal(t, evalSchemasPath, name, "the descriptions make schemas.json the largest file")
	second := 0
	for _, f := range files {
		if f.Path != evalSchemasPath {
			second = max(second, len(f.Data))
		}
	}
	require.Less(t, second, largest-1, "every other file is under the cap tried")
	for range 2 { // a second run is the same
		g := newGenerator(p)
		g.evalCap = largest - 1
		got := genEval(g, cfg)
		require.Len(t, got, len(files)-1, "only schemas.json is left out")
		for _, f := range got {
			assert.NotEqual(t, evalSchemasPath, f.Path)
		}
		paths := map[string]bool{}
		for _, f := range got {
			paths[f.Path] = true
		}
		assert.True(t, paths["gen/eval/bundle.json"] && paths["gen/eval/ts/index.ts"], "the bundle and the runtimes are written")
		var capped []contract.Problem
		for _, f := range g.findings {
			if f.Code == CodeEvalTooLarge {
				capped = append(capped, f)
			}
		}
		require.Len(t, capped, 1)
		assert.Contains(t, capped[0].Message, evalSchemasPath)
		assert.Contains(t, capped[0].Message, "the rest of the eval target is")
	}
	g := newGenerator(p)
	g.evalCap = largest
	assert.Len(t, genEval(g, cfg), len(files))
}

// The emitted eval.test.ts covers a passing validate: checkout's events
// take the empty state, so its test puts {} through their validators.
func TestEvalTS_TestCoversAPassingValidate(t *testing.T) {
	t.Parallel()
	p := loadExample(t)
	evalOn(p, nil)
	test := string(evalFiles(generate(t, p, nil))["gen/eval/ts/eval.test.ts"])
	require.NotEmpty(t, test)
	assert.Contains(t, test, "schema passes ${name}")
	assert.Contains(t, test, `"Ordering.OrderCancelled"`)
	assert.NotContains(t, test, `[ "Ordering.Order",`, "Order's empty state is not ok: no identity")
}
