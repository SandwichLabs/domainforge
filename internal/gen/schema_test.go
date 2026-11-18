package gen

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
)

func jsonDoc(t *testing.T, data []byte) any {
	t.Helper()
	v, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	require.NoError(t, err)
	return v
}

// yamlDoc reads YAML into the values encoding/json would give for the same
// document as JSON, numbers as json.Number, as the validator wants them.
func yamlDoc(t *testing.T, data []byte) any {
	t.Helper()
	var v any
	require.NoError(t, yaml.Unmarshal(data, &v))
	j, err := json.Marshal(v)
	require.NoError(t, err)
	return jsonDoc(t, j)
}

// object is v as a JSON object.
func object(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	require.True(t, ok, "%T is not an object", v)
	return m
}

func metaschema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	c := jsonschema.NewCompiler()
	s, err := c.Compile(JSONSchemaDialect)
	require.NoError(t, err)
	return s
}

// schemaFiles compiles every generated JSON Schema file, so references
// between them resolve, and returns the compiler.
func schemaFiles(t *testing.T, out *Output) (*jsonschema.Compiler, map[string]string) {
	t.Helper()
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	ids := map[string]string{} // object name: $id
	for _, f := range out.Files {
		if f.Target != TargetJSONSchema {
			continue
		}
		doc := jsonDoc(t, f.Data)
		id, ok := object(t, doc)["$id"].(string)
		require.True(t, ok, f.Path)
		require.NoError(t, c.AddResource(id, doc))
		name := strings.TrimSuffix(id[strings.LastIndexByte(id, '/')+1:], ".json")
		ids[name] = id
	}
	return c, ids
}

// Every generated JSON Schema, and every OpenAPI component schema, is a
// valid JSON Schema 2020-12 document, and the files compile together (their
// references resolve).
func TestSchemas_AreValidJSONSchema(t *testing.T) {
	for _, tc := range []struct {
		name string
		ov   map[string]Override
	}{
		{"defaults", nil},
		{"every other setting", map[string]Override{
			TargetOpenAPI: {Set: map[string]string{"path_style": "snake", "pagination": "offset", "transitions": "patch",
				"ids": "ulid", "decimal": "string", "version": "3.1.1"}},
			TargetJSONSchema: {Set: map[string]string{"ids": "opaque", "decimal": "string", "base_uri": "https://schemas.example.org/v1/"}},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			meta := metaschema(t)
			out := generate(t, loadExample(t), tc.ov)
			c, ids := schemaFiles(t, out)
			require.Len(t, ids, 11)
			for name, id := range ids {
				_, err := c.Compile(id)
				assert.NoError(t, err, name)
			}
			for _, f := range out.Files {
				switch f.Target {
				case TargetJSONSchema:
					assert.NoError(t, meta.Validate(jsonDoc(t, f.Data)), f.Path)
				case TargetOpenAPI:
					schemas := object(t, object(t, object(t, yamlDoc(t, f.Data))["components"])["schemas"])
					assert.Greater(t, len(schemas), 11)
					for name, s := range schemas {
						assert.NoError(t, meta.Validate(s), name)
					}
				}
			}
		})
	}
}

// The native enforcement is real: for every field constraint, a JSON
// Schema validator and DomainForge's own check (model.FieldCheck, what rule
// test runs) agree on values at and around each bound. The example gets
// more constraints first, so every keyword is exercised.
func TestNativeConstraints_AgreeWithTheModel(t *testing.T) {
	p := loadExample(t)
	edit := func(ctx, obj, field string, f func(*model.Field)) {
		c := model.Resolve(p).ContextNamed(ctx)
		require.NotNil(t, c)
		for _, o := range c.Objects {
			if o.Name == obj {
				fl := model.FieldNamed(o, field)
				require.NotNil(t, fl)
				f(fl)
				return
			}
		}
		t.Fatalf("no %s.%s", ctx, obj)
	}
	zero, one, three, twelve, two := 0.0, 1, 3, 12, 2
	edit("Ordering", "OrderLine", "sku", func(f *model.Field) {
		f.Pattern, f.MinLength, f.MaxLength = "^[A-Z]{3}-[0-9]+$", &three, &twelve
	})
	edit("Ordering", "Customer", "name", func(f *model.Field) { f.MinLength = &one })
	edit("Ordering", "Money", "amount", func(f *model.Field) { f.Min = &zero })
	edit("Ordering", "Order", "lines", func(f *model.Field) { f.MinLength, f.MaxLength = &one, &two })

	out := generate(t, p, nil)
	c, ids := schemaFiles(t, out)
	sc, err := model.NewScope(expr.New(), p, model.Resolve(p))
	require.NoError(t, err)
	line := map[string]any{"id": "0b6f6a4c-5a3e-4a39-9f2b-6a1f4f6b8f00", "sku": "ABC-1", "quantity": 1,
		"price": map[string]any{"amount": 1, "currency": "EUR"}}
	values := map[string][]any{
		"quantity": {-1, 0, 1, 2, 98, 99, 100, 1000},
		"sku":      {"", "AB", "ABC", "ABC-", "ABC-1", "abc-1", "ABC-12345678", "ABC-123456789", "XABC-1"},
		"name":     {"", "a", "Ada Lovelace"},
		"amount":   {-1, -0.5, 0, 0.5, 10},
		"lines":    {[]any{}, []any{line}, []any{line, line}, []any{line, line, line}},
	}
	checked := 0
	for _, ctx := range p.Contexts {
		for _, o := range ctx.Objects {
			for _, f := range o.Fields {
				if model.ConstraintExpression(f) == "" {
					continue
				}
				vs, ok := values[f.Name]
				require.True(t, ok, "no sample values for %s.%s", o.Name, f.Name)
				check, issues := model.FieldCheck(p, sc, ctx, o, f)
				require.Empty(t, issues, "%s.%s", o.Name, f.Name)
				sch, err := c.Compile(ids[o.Name] + "#/properties/" + f.Name)
				require.NoError(t, err)
				for _, v := range vs {
					payload, err := model.ParsePayload(mustJSON(t, map[string]any{f.Name: v}), "payload")
					require.NoError(t, err)
					cel := model.Evaluate(context.Background(), check, model.ObjectVars(object(t, payload))).Result
					schemaErr := sch.Validate(jsonDoc(t, []byte(mustJSON(t, v))))
					assert.Equal(t, cel == model.ResultPass, schemaErr == nil,
						"%s.%s = %v: the model says %s, JSON Schema says %v", o.Name, f.Name, v, cel, schemaErr)
					checked++
				}
			}
		}
	}
	assert.Equal(t, 29, checked)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// The OpenAPI document reads back, as YAML, as exactly the tree its JSON
// form writes: every plain scalar is what it says.
func TestOpenAPI_YAMLReadsBackAsJSON(t *testing.T) {
	p := loadExample(t)
	y := generate(t, p, nil)
	j := generate(t, p, map[string]Override{TargetOpenAPI: {Output: "gen/openapi.json"}})
	var yf, jf *File
	for _, f := range y.Files {
		if f.Target == TargetOpenAPI {
			yf = f
		}
	}
	for _, f := range j.Files {
		if f.Target == TargetOpenAPI {
			jf = f
		}
	}
	require.NotNil(t, yf)
	require.NotNil(t, jf)
	want := object(t, jsonDoc(t, jf.Data))
	delete(want, "x-generated-by")
	assert.Equal(t, want, yamlDoc(t, yf.Data))
}

// Strings a YAML reader could take for something else are quoted.
func TestYAMLScalars(t *testing.T) {
	cases := []string{"yes", "No", "on", "OFF", "y", "n", "null", "~", "true", "1", "1.0", "3.1.0", "0x1F", ".inf",
		"a: b", "a #b", "-x", "- x", "@x", "`x", "x'y", "{a}", "[a]", "/p/{id}", "$ref", "a,b", "a b", " a", "a ",
		"", "#x", "!x", "&x", "*x", "|", ">", "%x", "?x", "line\nbreak", "tab\there", "é", " ", "a:b", "a\"b"}
	root := obj(nil)
	for i, s := range cases {
		root.set(fmt.Sprintf("k%d", i), str(s))
		root.set(s+"_key", str("v"))
	}
	r := renderYAML(root, nil)
	var got map[string]any
	require.NoError(t, yaml.Unmarshal(r.data, &got), string(r.data))
	for i, s := range cases {
		assert.Equal(t, s, got[fmt.Sprintf("k%d", i)], "value %q", s)
		assert.Equal(t, "v", got[s+"_key"], "key %q", s)
	}
}

// Trace: every line of every generated file resolves to a model element;
// header lines to the project, a property to its field, an operation of a
// transition to the transitions it fires.
func TestTrace_EveryLineResolves(t *testing.T) {
	p := loadExample(t)
	out := generate(t, p, nil)
	for _, f := range out.Files {
		lines := strings.Split(strings.TrimSuffix(string(f.Data), "\n"), "\n")
		require.Equal(t, len(lines), f.Lines(), f.Path)
		for i, text := range lines {
			if strings.TrimSpace(text) == "" {
				continue
			}
			_, src, ok := f.Line(i + 1)
			require.True(t, ok)
			require.NotNil(t, src, "%s:%d %q", f.Path, i+1, text)
			require.NotEmpty(t, src.URI, "%s:%d", f.Path, i+1)
		}
		_, src, _ := f.Line(1)
		if f.Target == TargetOpenAPI {
			assert.Equal(t, "project", src.Kind)
		}
	}
	find := func(path string) *File {
		for _, f := range out.Files {
			if f.Path == path {
				return f
			}
		}
		t.Fatalf("no %s", path)
		return nil
	}
	at := func(f *File, contains string) *Source {
		for i, l := range strings.Split(string(f.Data), "\n") {
			if strings.Contains(l, contains) {
				_, src, _ := f.Line(i + 1)
				return src
			}
		}
		t.Fatalf("%s has no line with %q", f.Path, contains)
		return nil
	}
	api := find("gen/openapi.yaml")
	assert.Equal(t, "field Ordering.OrderLine.quantity", at(find("gen/schemas/OrderLine.json"), `"minimum": 1`).Label)
	assert.Equal(t, "rule R-001", at(api, "expression: \"total.amount").Label)
	assert.Equal(t, "transition Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", at(api, `guard: "event.amount == total"`).Label)
	assert.Equal(t, "machine Ordering.Order#lifecycle", at(api, "/orders/{id}/cancelled:").Label)
	assert.Equal(t, "project Checkout", at(api, "openapi:").Label)
	assert.Equal(t, "context Ordering", at(api, "description: Taking and tracking").Label)
	src := at(find("gen/schemas/Order.json"), `"customer": {`)
	assert.Equal(t, []string{"field", "object", "context", "project"}, kinds(src.Chain()))
	assert.Equal(t, "contexts/ordering/objects/order.yaml", src.File)
	assert.Positive(t, src.Line)
	// A JSON pointer resolves too.
	s, line, ok := api.Pointer("/paths/~1orders~1{id}~1cancelled/post/x-domainforge-transitions/1")
	require.True(t, ok)
	assert.Equal(t, "transition Ordering.Order#lifecycle/Placed:OrderCancelled:Cancelled", s.Label)
	assert.Positive(t, line)
}

func kinds(ss []*Source) []string {
	var out []string
	for _, s := range ss {
		out = append(out, s.Kind)
	}
	return out
}

// Findings say what the schemas cannot enforce natively.
func TestFindings(t *testing.T) {
	out := generate(t, loadExample(t), nil)
	var got []string
	for _, f := range out.Findings {
		got = append(got, f.Code+" "+f.URI[strings.LastIndexByte(f.URI, '/')+1:strings.IndexByte(f.URI, '#')])
	}
	assert.ElementsMatch(t, []string{
		"gen.rule_extension rule:R-001", "gen.rule_extension rule:R-002",
		"gen.rule_extension Placed:PaymentReceived:Paid",
	}, got)
}

// Settings are checked: unknown targets and keys, values outside their
// vocabulary, and outputs that would leave the project, touch the model or
// overlap.
func TestResolve_RefusesBadSettings(t *testing.T) {
	p := loadExample(t)
	for _, tc := range []struct {
		name string
		gen  []*model.GenTarget
		ov   map[string]Override
		want string
	}{
		{"unknown target", []*model.GenTarget{{Name: "asyncapi"}}, nil, "not a target"},
		{"unknown setting", nil, map[string]Override{TargetOpenAPI: {Set: map[string]string{"style": "x"}}}, `no setting "style"`},
		{"bad value", []*model.GenTarget{{Name: "openapi", Settings: map[string]string{"pagination": "pages"}}}, nil, `"pages", not one of cursor, offset`},
		{"bad url", nil, map[string]Override{TargetOpenAPI: {Set: map[string]string{"server": "ftp://x"}}}, "http(s) URL"},
		{"escapes", nil, map[string]Override{TargetOpenAPI: {Output: "../openapi.yaml"}}, "clean path inside the project"},
		{"absolute", nil, map[string]Override{TargetOpenAPI: {Output: "/tmp/openapi.yaml"}}, "relative"},
		{"model file", nil, map[string]Override{TargetJSONSchema: {Output: "contexts/ordering"}}, "would overwrite the model"},
		{"manifest", nil, map[string]Override{TargetOpenAPI: {Output: "gen/.manifest"}}, "would overwrite"},
		{"extension", nil, map[string]Override{TargetOpenAPI: {Output: "gen/openapi.txt"}}, ".yaml, .yml or .json"},
		{"overlap", nil, map[string]Override{TargetOpenAPI: {Output: "gen/schemas/openapi.json"}}, "overlap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := model.Clone(p)
			q.Gen = tc.gen
			_, err := Resolve(q, tc.ov)
			require.Error(t, err)
			assert.Contains(t, err.Error()+fmt.Sprint(err), tc.want)
		})
	}
}

// Generation is total: a model with every kind of hole still generates,
// with a finding for each, valid schemas, and unique names, paths and
// operation IDs (two contexts share an aggregate's name).
func TestGenerate_AwkwardModel(t *testing.T) {
	doc := `
project: {name: Awkward, namespace: com.example.awkward}
contexts:
  - name: Sales
    objects:
      - name: Order
        kind: aggregate
        fields:
          - {name: id, type: string, identity: true}
          - {name: broken, type: "list<"}
          - {name: coupon, type: ref Coupon}
          - {name: thing, type: Thing}
          - {name: holder, type: ref Holder}
          - {name: code, type: string, pattern: '(?i)^[a-z]+\z'}
          - {name: price, type: decimal, min: 0}
          - {name: state, type: string}
        machines:
          - name: lifecycle
            field: status
            states: [{name: Open, initial: true}, {name: Closed, terminal: true}]
            transitions:
              - {from: Open, to: Closed, event: Closed}
              - {from: Open, to: Closed, event: Vanished}
        rules:
          - {id: R-001, message: Orders are reviewed by a person.}
      - {name: Closed, kind: event}
      - name: Holder
        kind: aggregate
        fields: [{name: name, type: string}]
      - {name: Problem, kind: value_object}
      - {name: Notify, kind: service}
  - name: Billing
    objects:
      - name: Order
        kind: aggregate
        fields: [{name: id, type: uuid, identity: true}]
`
	parsed, err := model.ParseDocument([]byte(doc))
	require.NoError(t, err)
	p := &model.Project{Name: "Awkward", Namespace: "com.example.awkward"}
	_, err = model.ApplyDocument(p, parsed)
	require.NoError(t, err)
	out := generate(t, p, map[string]Override{
		TargetOpenAPI:    {Set: map[string]string{"decimal": "string"}},
		TargetJSONSchema: {Set: map[string]string{"decimal": "string"}},
	})
	var got []string
	for _, f := range out.Findings {
		got = append(got, f.Code)
	}
	for _, code := range []string{CodeUnresolvedType, CodeNoIdentity, CodePatternDialect, CodeConstraintLost,
		CodeLifecycleUnbound, CodeUnknownEvent, CodeRuleDocs} {
		assert.Contains(t, got, code)
	}
	meta := metaschema(t)
	c, ids := schemaFiles(t, out)
	assert.Contains(t, ids, "SalesOrder")
	assert.Contains(t, ids, "BillingOrder")
	assert.NotContains(t, ids, "Notify", "services get no schema")
	for name, id := range ids {
		_, err := c.Compile(id)
		assert.NoError(t, err, name)
	}
	var api *File
	for _, f := range out.Files {
		if f.Target == TargetOpenAPI {
			api = f
		} else {
			assert.NoError(t, meta.Validate(jsonDoc(t, f.Data)), f.Path)
		}
	}
	require.NotNil(t, api)
	doc2 := object(t, yamlDoc(t, api.Data))
	schemas := object(t, object(t, doc2["components"])["schemas"])
	assert.Contains(t, schemas, "Problem2", "the helper gives way to an object called Problem")
	for name, s := range schemas {
		assert.NoError(t, meta.Validate(s), name)
	}
	paths := object(t, doc2["paths"])
	assert.Contains(t, paths, "/sales/orders")
	assert.Contains(t, paths, "/billing/orders")
	assert.Contains(t, paths, "/sales/orders/{id}/closed")
	opIDs := map[string]bool{}
	for p, item := range paths {
		for k, op := range object(t, item) {
			if k == "parameters" {
				continue
			}
			id, ok := object(t, op)["operationId"].(string)
			require.True(t, ok, p+" "+k)
			assert.False(t, opIDs[id], "operationId %s twice", id)
			opIDs[id] = true
		}
	}
	// Every line still traces.
	for _, f := range out.Files {
		for n := 1; n <= f.Lines(); n++ {
			_, src, _ := f.Line(n)
			require.NotNil(t, src, "%s:%d", f.Path, n)
		}
	}
}
