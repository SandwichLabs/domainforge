package gen

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// sourcesDoc has a source on every element kind the outputs carry.
const sourcesDoc = `
requirements:
  - {id: REQ-001, title: Pay, status: draft, external_id: MCC-13-72, sources: [{ref: "MCC § 13-72", path: law/13-72.md}]}
  - {id: REQ-002, title: Plain, status: draft}
contexts:
  - name: Ordering
    sources: [{ref: chapter, url: "https://example.org/ch"}]
    objects:
      - name: Order
        kind: aggregate
        requirements: [REQ-001, REQ-002]
        sources: [{ref: class, path: app/order.ts, line: 7, symbol: Order, note: secret note}, {url: "javascript:alert(1)", ref: bad}]
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: status, type: string, sources: [{ref: column}]}
          - {name: total, type: integer}
        machines:
          - name: lifecycle
            field: status
            sources: [{ref: workflow}]
            states: [{name: Draft, initial: true}, {name: Placed, terminal: true}]
            transitions:
              - {from: Draft, to: Placed, event: OrderPlaced, command: place, sources: [{ref: handler, url: "https://example.org/h"}]}
        rules:
          - {id: R-001, expression: "total >= 0", sources: [{ref: clause}]}
      - {name: OrderPlaced, kind: event}
    flows:
      - name: PlaceOrder
        sources: [{ref: runbook}]
        steps:
          - {command: Place, aggregate: Order, event: OrderPlaced, sources: [{ref: "step cite"}]}
`

func fileByTarget(t *testing.T, out *Output, target, suffix string) *File {
	t.Helper()
	for _, f := range out.Files {
		if f.Target == target && strings.HasSuffix(f.Path, suffix) {
			return f
		}
	}
	t.Fatalf("no %s file %s", target, suffix)
	return nil
}

func TestSources_OpenAPIAndJSONSchema(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, sourcesDoc)
	out := generate(t, p, nil)
	doc := openAPIDoc(t, out)
	schemas := object(t, object(t, doc["components"])["schemas"])
	order := object(t, schemas["Order"])
	srcs := arr(t, order["x-domainforge-sources"])
	require.Len(t, srcs, 2)
	assert.Equal(t, map[string]any{"ref": "class"}, srcs[0], "default keys: ref and url; path, line, symbol and note are left out")
	assert.Equal(t, map[string]any{"ref": "bad"}, srcs[1], "a url of another scheme is never written")
	reqs := arr(t, order["x-domainforge-requirements"])
	require.Len(t, reqs, 1, "REQ-002 has neither an external ID nor sources")
	assert.Equal(t, "MCC-13-72", object(t, reqs[0])["external_id"])
	props := object(t, order["properties"])
	assert.Equal(t, []any{map[string]any{"ref": "column"}}, object(t, props["status"])["x-domainforge-sources"])
	assert.NotContains(t, object(t, props["total"]), "x-domainforge-sources")
	lc := object(t, arr(t, order["x-domainforge-lifecycle"])[0])
	assert.Equal(t, []any{map[string]any{"ref": "workflow"}}, lc["sources"])
	tr := object(t, arr(t, lc["transitions"])[0])
	assert.Equal(t, []any{map[string]any{"ref": "handler", "url": "https://example.org/h"}}, tr["sources"])
	rule := object(t, arr(t, order["x-domainforge-rules"])[0])
	assert.Equal(t, []any{map[string]any{"ref": "clause"}}, rule["sources"])
	for _, name := range []string{"OrderInput", "OrderPatch"} {
		assert.NotContains(t, object(t, schemas[name]), "x-domainforge-sources", name)
	}
	tag := object(t, arr(t, doc["tags"])[0])
	assert.Equal(t, []any{map[string]any{"ref": "chapter", "url": "https://example.org/ch"}}, tag["x-domainforge-sources"])
	text := string(fileByTarget(t, out, TargetOpenAPI, "openapi.yaml").Data)
	assert.Contains(t, text, "x-domainforge-transitions")
	assert.NotContains(t, text, "secret note")
	assert.NotContains(t, text, "javascript:")

	js := string(fileByTarget(t, out, TargetJSONSchema, "Order.json").Data)
	assert.Contains(t, js, `"x-domainforge-sources"`)
	assert.Contains(t, js, `"x-domainforge-requirements"`)

	// Every source line traces to its element.
	f := fileByTarget(t, out, TargetOpenAPI, "openapi.yaml")
	for n := 1; n <= f.Lines(); n++ {
		line := strings.Split(text, "\n")[n-1]
		if strings.Contains(line, "ref: column") {
			_, src, ok := f.Line(n)
			require.True(t, ok)
			assert.Equal(t, "field", src.Kind)
		}
		if strings.Contains(line, "external_id: MCC-13-72") {
			_, src, _ := f.Line(n)
			assert.Equal(t, "requirement", src.Kind)
		}
	}
}

func TestSources_SourceKeysWidens(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, sourcesDoc)
	out := generate(t, p, map[string]Override{TargetOpenAPI: {Set: map[string]string{"source_keys": "note,path,line,symbol,ref,url"}}})
	order := object(t, object(t, object(t, openAPIDoc(t, out)["components"])["schemas"])["Order"])
	assert.Equal(t, map[string]any{"ref": "class", "path": "app/order.ts", "line": json.Number("7"), "symbol": "Order", "note": "secret note"},
		arr(t, order["x-domainforge-sources"])[0])

	for _, bad := range []string{"ref,ref", "page", ""} {
		_, err := Resolve(p, map[string]Override{TargetOpenAPI: {Set: map[string]string{"source_keys": bad}}})
		assert.Error(t, err, bad)
	}
	// Only url: the source of only a ref writes nothing, and an element
	// left with none has no key.
	out = generate(t, p, map[string]Override{TargetOpenAPI: {Set: map[string]string{"source_keys": "url"}}})
	props := object(t, object(t, object(t, object(t, openAPIDoc(t, out)["components"])["schemas"])["Order"])["properties"])
	assert.NotContains(t, object(t, props["status"]), "x-domainforge-sources")
}

func tlaOut(t *testing.T, p *model.Project, cap int) (*generator, []*File) {
	t.Helper()
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	cfgs, err := Resolve(p, nil)
	require.NoError(t, err)
	g := newGenerator(p)
	g.tlaCap = cap
	var cfg *Config
	for _, c := range cfgs {
		if c.Target.Name == TargetTLA {
			cfg = c
		}
	}
	return g, genTLA(g, cfg)
}

func TestSources_TLAComments(t *testing.T) {
	t.Parallel()
	g, files := tlaOut(t, projectFrom(t, sourcesDoc), 0)
	byPath := map[string]string{}
	for _, f := range files {
		byPath[f.Path] = string(f.Data)
	}
	mach := byPath["gen/tla/Ordering_Order_lifecycle.tla"]
	assert.Contains(t, mach, "---- MODULE Ordering_Order_lifecycle ----\n\\* source: workflow\n\\* @df machine")
	assert.Contains(t, mach, "\\* source: handler | <https://example.org/h>\n\\* @df transition")
	rules := byPath["gen/tla/Ordering_Order_rules.tla"]
	assert.Contains(t, rules, "\\* source: class | app/order.ts:7 | Order | secret note\n\\* source: bad\n")
	assert.Contains(t, rules, "\\* source: clause\n\\* @df rule R-001")
	flow := byPath["gen/tla/Ordering_PlaceOrder.tla"]
	assert.Contains(t, flow, "\\* source: runbook")
	assert.Contains(t, flow, "\\* source: step cite\n\\* @df step")
	assert.NotContains(t, flow, "source: handler", "a flow module leaves out the transitions' sources")
	assert.Contains(t, byPath["gen/tla/Ordering_PlaceOrder.tla"], "@df")
	assert.False(t, slices.ContainsFunc(g.findings, func(f contract.Problem) bool { return f.Code == CodeTLASourcesDropped }))

	// Without sources, the same model's modules are what they were.
	bare := projectFrom(t, stripSources(sourcesDoc))
	_, bareFiles := tlaOut(t, bare, 0)
	for _, f := range bareFiles {
		assert.NotContains(t, string(f.Data), "source:", f.Path)
		withCites := byPath[f.Path]
		var kept []string
		for _, l := range strings.SplitAfter(withCites, "\n") {
			if !strings.HasPrefix(l, `\* source: `) {
				kept = append(kept, l)
			}
		}
		assert.Equal(t, string(f.Data), strings.Join(kept, ""), "sources add comment lines and nothing else: %s", f.Path)
	}
}

// A module over the cap with its source comments is written without
// them (gen.tla_sources_dropped); a check is never lost to a comment.
func TestSources_TLADroppedBeforeRefused(t *testing.T) {
	t.Parallel()
	_, files := tlaOut(t, projectFrom(t, sourcesDoc), 0)
	var full, bare int
	for _, f := range files {
		if f.Path == "gen/tla/Ordering_Order_rules.tla" {
			full = len(f.Data)
			for _, l := range strings.SplitAfter(string(f.Data), "\n") {
				if !strings.HasPrefix(l, `\* source: `) {
					bare += len(l)
				}
			}
		}
	}
	require.Positive(t, full)
	require.Less(t, bare, full)
	g, files := tlaOut(t, projectFrom(t, sourcesDoc), bare)
	var got *File
	for _, f := range files {
		if f.Path == "gen/tla/Ordering_Order_rules.tla" {
			got = f
		}
	}
	require.NotNil(t, got, "written without its comments")
	assert.NotContains(t, string(got.Data), "source:")
	assert.True(t, slices.ContainsFunc(g.findings, func(f contract.Problem) bool { return f.Code == CodeTLASourcesDropped }))
	for n := 1; n <= got.Lines(); n++ {
		ptr, src, ok := got.Line(n)
		require.True(t, ok)
		require.NotNil(t, src)
		assert.Empty(t, ptr, "no mark is left on a written line")
	}
}

// stripSources removes every sources: entry from the document above.
func stripSources(doc string) string {
	var out []string
	for _, l := range strings.Split(doc, "\n") {
		if i := strings.Index(l, ", sources: ["); i >= 0 {
			l = l[:i] + "}"
		}
		if strings.Contains(strings.TrimSpace(l), "sources: [") && strings.HasPrefix(strings.TrimSpace(l), "sources:") {
			continue
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

func arr(t *testing.T, v any) []any {
	t.Helper()
	a, ok := v.([]any)
	require.True(t, ok, "%T is not a list", v)
	return a
}
