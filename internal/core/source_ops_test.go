package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

func exitOf(err error) int {
	var ce *contract.Error
	if e, ok := err.(*contract.Error); ok {
		ce = e
	}
	if ce == nil {
		return -1
	}
	return ce.Exit
}

func orderSources(t *testing.T, d Deps) []model.Source {
	t.Helper()
	p, _, err := loadProject(d)
	require.NoError(t, err)
	return model.ObjectNamed(model.ContextNamed(p, "Ordering"), "Order").Sources
}

func TestSourceOps_AddSetClear(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	add := func(in SourceAddIn) (Result[EditOut], error) { return SourceAdd().Run(ctx, d, in) }

	// A dry run writes nothing and shows the same change the real run makes.
	dry, err := add(SourceAddIn{Ref: "Ordering.Order", Source: []string{`{ref: "RFC 9457", url: "https://example.org/rfc"}`}, DryRun: true})
	require.NoError(t, err)
	assert.Empty(t, orderSources(t, d))
	real, err := add(SourceAddIn{Ref: "Ordering.Order", Source: []string{`{ref: "RFC 9457", url: "https://example.org/rfc"}`}})
	require.NoError(t, err)
	assert.Equal(t, paths(dry.Data.Files), paths(real.Data.Files))
	assert.Equal(t, []model.Source{{Ref: "RFC 9457", URL: "https://example.org/rfc"}}, orderSources(t, d))

	// --if-not-exists skips a source already there (its note aside).
	res, err := add(SourceAddIn{Ref: "Ordering.Order", Source: []string{`{ref: "RFC 9457", url: "https://example.org/rfc", note: other}`}, IfNotExists: true})
	require.NoError(t, err)
	assert.Equal(t, ActionUnchanged, res.Data.Action)

	_, err = SourceSet().Run(ctx, d, SourceEditIn{Ref: "Ordering.Order", Source: []string{`{path: app/order.ts, line: 3}`}})
	require.NoError(t, err)
	line := 3
	assert.Equal(t, []model.Source{{Path: "app/order.ts", Line: &line}}, orderSources(t, d))

	_, err = SourceClear().Run(ctx, d, SourceClearIn{Ref: "Ordering.Order"})
	require.NoError(t, err)
	assert.Empty(t, orderSources(t, d))
	data, err := os.ReadFile(filepath.Join(d.ProjectDir, "contexts", "ordering", "objects", "order.yaml"))
	require.NoError(t, err)
	assert.NotContains(t, string(data), "sources:", "an empty list is not written")

	// Every kind that carries sources takes them; a state does not.
	for _, ref := range []string{"Ordering", "Ordering.Order.total", "Order", "REQ-001", "Ordering.Order#lifecycle",
		"Ordering.Order#lifecycle/Placed:PaymentReceived:Paid", "R-001", "Ordering.PlaceOrder", "Ordering.PlaceOrder/PlaceOrder"} {
		kind := ""
		if ref == "Order" {
			kind = KindTerm
		}
		_, err := add(SourceAddIn{Ref: ref, Kind: kind, Source: []string{`{ref: x}`}})
		assert.NoError(t, err, ref)
	}
	_, err = add(SourceAddIn{Ref: "Ordering.Order#lifecycle/Draft", Source: []string{`{ref: x}`}})
	assert.Equal(t, contract.ExitUsage, exitOf(err))
}

// What no command may write is refused before anything is written.
func TestSourceOps_RefusesHostileSources(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	many := make([]string, model.MaxSources+1)
	for i := range many {
		many[i] = `{ref: x}`
	}
	for name, srcs := range map[string][]string{
		"empty":       {`{note: only}`},
		"javascript":  {`{url: "javascript:alert(1)"}`},
		"userinfo":    {`{url: "https://u:p@example.org"}`},
		"bad path":    {`{path: /etc/passwd}`},
		"bad line":    {`{path: a.go, line: 0}`},
		"not a map":   {`[1, 2]`},
		"unknown key": {`{ref: x, page: 2}`},
		"too long":    {`{ref: "` + strings.Repeat("a", model.MaxSourceRef+1) + `"}`},
		"too many":    many,
		"hidden rune": {"{ref: \"a‮b\"}"},
		"alias bomb":  {"a: &a [1]\nb: *a\n"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := SourceAdd().Run(ctx, d, SourceAddIn{Ref: "Ordering.Order", Source: srcs})
			require.Error(t, err)
			assert.Equal(t, contract.ExitUsage, exitOf(err))
			assert.Empty(t, orderSources(t, d))
		})
	}
	// Appending past 64 on the element is refused too.
	_, err := SourceAdd().Run(ctx, d, SourceAddIn{Ref: "Ordering.Order", Source: many[:model.MaxSources]})
	require.NoError(t, err)
	_, err = SourceAdd().Run(ctx, d, SourceAddIn{Ref: "Ordering.Order", Source: []string{`{ref: y}`}})
	assert.Equal(t, contract.ExitUsage, exitOf(err))
}

func TestSourceOps_List(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := checkoutDeps(t, nil)
	set := func(ref string, src ...string) {
		t.Helper()
		_, err := SourceSet().Run(ctx, d, SourceEditIn{Ref: ref, Source: src})
		require.NoError(t, err)
	}
	set("Ordering.Order", `{path: app/src/order.ts, ref: "Order class"}`, `{url: "https://example.org/a"}`)
	set("Ordering.Order.total", `{path: app/src/order/total.ts}`)
	set("Payments.Payment", `{path: app/srcx/pay.ts}`)
	set("REQ-001", `{ref: "MCC § 13-72"}`)

	list := func(in SourceListIn) SourceListOut {
		t.Helper()
		res, err := SourceList().Run(ctx, d, in)
		require.NoError(t, err)
		return res.Data
	}
	labels := func(out SourceListOut) []string {
		var l []string
		for _, r := range out.Sources {
			l = append(l, r.Element.Label)
		}
		return l
	}
	assert.Len(t, list(SourceListIn{}).Sources, 5)
	// A path on this machine, rebased to the base (the project directory).
	assert.Equal(t, []string{"object Ordering.Order", "field Ordering.Order.total"}, labels(list(SourceListIn{Path: filepath.Join(dir, "app", "src")})),
		"by whole segments: app/srcx is not under app/src")
	assert.Equal(t, []string{"field Ordering.Order.total"}, labels(list(SourceListIn{Path: filepath.Join(dir, "app/src/order/total.ts")})))
	out := list(SourceListIn{Path: filepath.Join(dir, "..")})
	assert.Empty(t, out.Sources)
	assert.NotEmpty(t, out.Note, "a path outside the base says why")
	assert.Equal(t, []string{"requirement REQ-001"}, labels(list(SourceListIn{Ref: "mcc"})))
	assert.Equal(t, []string{"object Ordering.Order"}, labels(list(SourceListIn{URL: "https://example.org/"})))
	assert.Equal(t, []string{"object Ordering.Order", "object Ordering.Order", "field Ordering.Order.total"}, labels(list(SourceListIn{Within: "Ordering"})))
	assert.Equal(t, []string{"object Payments.Payment"}, labels(list(SourceListIn{Within: "Payments.Payment"})))

	// A base that leaves the git work tree is refused natively.
	require.NoError(t, os.Mkdir(filepath.Join(dir, ".git"), 0o755))
	pf := filepath.Join(dir, model.ProjectFile)
	data, err := os.ReadFile(pf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(pf, append(data, "sources:\n  base: ..\n"...), 0o600))
	d.RealPath = func(s string) string { a, _ := filepath.Abs(s); return a }
	_, err = SourceList().Run(ctx, d, SourceListIn{})
	assert.Equal(t, contract.ExitUsage, exitOf(err))
	require.Equal(t, CodeSourceBadBase, contract.ProblemsOf(err)[0].Code)
	assert.Contains(t, contract.ProblemsOf(err)[0].Message, "the git work tree holding the project")

	// With no git work tree at all, the message says why and what to do;
	// the hint stays empty (hints are exact commands).
	require.NoError(t, os.Remove(filepath.Join(dir, ".git")))
	_, err = SourceList().Run(ctx, d, SourceListIn{})
	require.Equal(t, contract.ExitUsage, exitOf(err))
	pr := contract.ProblemsOf(err)[0]
	assert.Equal(t, CodeSourceBadBase, pr.Code)
	assert.Contains(t, pr.Message, "the project is in no git work tree, so the base must be inside the project directory")
	assert.Contains(t, pr.Message, "or put the project in a git work tree that also holds ..")
	assert.Empty(t, pr.Hint)
}

func TestReq_ExternalID(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	_, err := ReqEdit().Run(ctx, d, ReqEditIn{ID: "REQ-001", ExternalID: ptr("MCC-13-72")})
	require.NoError(t, err)
	res, err := ReqShow().Run(ctx, d, ReqShowIn{ID: "mcc-13-72"})
	require.NoError(t, err, "found by external ID, ignoring case")
	assert.Equal(t, "REQ-001", res.Data.ID)
	assert.Equal(t, "MCC-13-72", res.Data.ExternalID)

	_, err = ReqAdd().Run(ctx, d, ReqAddIn{Title: "Another", ExternalID: "Mcc-13-72"})
	assert.Equal(t, contract.ExitConflict, exitOf(err), "unique ignoring case")
	for _, bad := range []string{"REQ-004", "R-001", "df:x", "-x", "RLTO:REQ-001"} {
		_, err = ReqAdd().Run(ctx, d, ReqAddIn{Title: "Bad " + bad, ExternalID: bad})
		assert.Equal(t, contract.ExitUsage, exitOf(err), bad)
	}
	// A link through an external ID writes the REQ-nnn ID.
	_, err = ReqLink().Run(ctx, d, ReqLinkIn{ID: "MCC-13-72", Object: "Ordering.Customer"})
	require.NoError(t, err)
	p, _, err := loadProject(d)
	require.NoError(t, err)
	assert.Contains(t, model.ObjectNamed(model.ContextNamed(p, "Ordering"), "Customer").Requirements, "REQ-001")
	// The root rm never reads an external ID; req rm, req unlink and
	// rule link|unlink do.
	_, err = Rm().Run(ctx, d, RmIn{Ref: "MCC-13-72", Yes: true})
	assert.Error(t, err)
	_, err = ReqUnlink().Run(ctx, d, ReqLinkIn{ID: "mcc-13-72", Object: "Ordering.Customer"})
	require.NoError(t, err)
	_, err = RuleLink().Run(ctx, d, RuleLinkIn{Rule: "R-002", ID: "MCC-13-72"})
	require.NoError(t, err)
	_, err = RuleUnlink().Run(ctx, d, RuleLinkIn{Rule: "R-002", ID: "MCC-13-72"})
	require.NoError(t, err)
	_, err = ReqRm().Run(ctx, d, ReqRmIn{ID: "MCC-13-72", Yes: true})
	require.NoError(t, err)
	p, _, err = loadProject(d)
	require.NoError(t, err)
	for _, q := range p.Requirements {
		assert.NotEqual(t, "REQ-001", q.ID)
	}
}

func shardDeps(t *testing.T) (string, Deps) {
	t.Helper()
	dir, d := checkoutDeps(t, nil)
	pf := filepath.Join(dir, model.ProjectFile)
	data, err := os.ReadFile(pf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(pf, append(data, "layout:\n  glossary: dir\n"...), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "glossary"), 0o755))
	require.NoError(t, os.Rename(filepath.Join(dir, "glossary.yaml"), filepath.Join(dir, "glossary", "ordering.yaml")))
	return dir, d
}

func TestTerm_Shards(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := shardDeps(t)
	res, err := TermAdd().Run(ctx, d, TermAddIn{Name: "Refund"})
	require.NoError(t, err)
	assert.True(t, hasProblemCode(res.Problems, model.CodeShardDefault), "the fallback is said")
	assert.Equal(t, []string{"update glossary/ordering.yaml"}, paths(res.Data.Files))

	res, err = TermAdd().Run(ctx, d, TermAddIn{Name: "Chargeback", Shard: ptr("payments")})
	require.NoError(t, err)
	assert.Equal(t, []string{"create glossary/payments.yaml"}, paths(res.Data.Files))

	_, err = TermEdit().Run(ctx, d, TermEditIn{Term: "Refund", Shard: ptr("payments")})
	require.NoError(t, err)
	data, err := os.ReadFile(filepath.Join(dir, "glossary", "payments.yaml"))
	require.NoError(t, err)
	assert.Contains(t, string(data), "name: Refund")

	_, err = TermAdd().Run(ctx, d, TermAddIn{Name: "Bad", Shard: ptr("Not_A_Shard")})
	assert.Equal(t, contract.ExitUsage, exitOf(err))
	_, err = ReqAdd().Run(ctx, d, ReqAddIn{Title: "File layout", Shard: ptr("x")})
	assert.Equal(t, contract.ExitUsage, exitOf(err), "requirements are in one file here")
	_, statErr := os.Stat(filepath.Join(dir, "glossary.yaml"))
	assert.True(t, os.IsNotExist(statErr), "the dir layout never writes the single file")

	// export -> apply is a no-op in the dir layout.
	exp, err := Export().Run(ctx, d, ExportIn{})
	require.NoError(t, err)
	doc, err := model.EncodeDocument(&exp.Data)
	require.NoError(t, err)
	ap, err := Apply().Run(ctx, d, ApplyIn{Document: string(doc)})
	require.NoError(t, err)
	assert.Empty(t, ap.Data.Files)
}

// apply refuses (exit 2) a source it writes that no command could.
func TestApply_RefusesBadSources(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	_, err := Apply().Run(ctx, d, ApplyIn{Document: "requirements:\n  - {id: REQ-001, sources: [{url: \"javascript:x\"}]}\n"})
	assert.Equal(t, contract.ExitUsage, exitOf(err))
	assert.Contains(t, codesOf(contract.ProblemsOf(err)), "error "+model.CodeSourceBadURL)
	_, err = Apply().Run(ctx, d, ApplyIn{Document: "glossary:\n  - {name: Order, shard: x}\n"})
	require.NoError(t, err, "the file layout ignores shard keys")
}

func ptr[T any](v T) *T { return &v }

// project delete removes the shards it loaded and their directory, and
// refuses a foreign file in a declared shard directory; duplicate keeps
// the layout.
func TestShards_DeleteAndDuplicate(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := shardDeps(t)
	_, err := TermAdd().Run(ctx, d, TermAddIn{Name: "Refund", Shard: ptr("payments")})
	require.NoError(t, err)

	copyDir := filepath.Join(t.TempDir(), "copy")
	_, err = ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: dir, Dest: copyDir})
	require.NoError(t, err)
	for _, f := range []string{"glossary/ordering.yaml", "glossary/payments.yaml"} {
		_, err := os.Stat(filepath.Join(copyDir, f))
		assert.NoError(t, err, f)
	}
	cp, err := os.ReadFile(filepath.Join(copyDir, model.ProjectFile))
	require.NoError(t, err)
	assert.Contains(t, string(cp), "layout:")

	require.NoError(t, os.WriteFile(filepath.Join(dir, "glossary", "notes.md"), []byte("mine"), 0o644))
	_, err = ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, DryRun: true})
	assert.Equal(t, CodeForeignFiles, codeOf(err))
	require.NoError(t, os.Remove(filepath.Join(dir, "glossary", "notes.md")))
	res, err := ProjectDelete().Run(ctx, d, ProjectDeleteIn{Dir: dir, Yes: true, ConfirmName: "Checkout"})
	require.NoError(t, err)
	assert.Contains(t, paths(res.Data.Files), "delete glossary/payments.yaml")
	_, statErr := os.Stat(filepath.Join(dir, "glossary"))
	assert.True(t, os.IsNotExist(statErr), "the emptied shard directory goes")
}

// A term moved by hand to another shard keeps its identity when an
// unrelated edit comes first (the edit writes the moved meta line too).
func TestShards_HandMoveThenEdit(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := shardDeps(t)
	_, err := TermAdd().Run(ctx, d, TermAddIn{Name: "Refund", Shard: ptr("payments"), Definition: "money back"})
	require.NoError(t, err)
	p, _, err := loadProject(d)
	require.NoError(t, err)
	id := model.TermNamed(p, "Refund").ID
	// Move Refund by hand into ordering.yaml, leaving its meta line behind.
	pay := filepath.Join(dir, "glossary", "payments.yaml")
	ord := filepath.Join(dir, "glossary", "ordering.yaml")
	payData, err := os.ReadFile(pay)
	require.NoError(t, err)
	ordData, err := os.ReadFile(ord)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(pay, []byte(strings.Replace(string(payData), "terms:\n  - name: Refund\n    definition: money back\n", "terms: []\n", 1)), 0o600))
	require.NoError(t, os.WriteFile(ord, []byte(strings.Replace(string(ordData), "terms:\n", "terms:\n  - name: Refund\n    definition: money back\n", 1)), 0o600))
	_, err = TermEdit().Run(ctx, d, TermEditIn{Term: "Order", Definition: ptr("edited")})
	require.NoError(t, err)
	p, _, err = loadProject(d)
	require.NoError(t, err)
	assert.Equal(t, id, model.TermNamed(p, "Refund").ID)
	assert.Equal(t, "ordering", model.TermNamed(p, "Refund").Shard)

	// element_ref.paths names the shard.
	res, err := TermEdit().Run(ctx, d, TermEditIn{Term: "Refund", Definition: ptr("money returned")})
	require.NoError(t, err)
	assert.Equal(t, []string{"glossary/ordering.yaml"}, res.Data.ElementRef.Paths)
}

// The docs' own example: base .. and a path relative to the current
// directory, with links resolved; .git in the parent allows the base.
func TestSourceOps_ListRebasesRelativePaths(t *testing.T) {
	ctx := context.Background()
	repo := t.TempDir()
	dir := filepath.Join(repo, "spec")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.Mkdir(filepath.Join(repo, ".git"), 0o755))
	modelSrc := copyTree(t)
	entries, err := os.ReadDir(modelSrc)
	require.NoError(t, err)
	for _, e := range entries {
		require.NoError(t, os.Rename(filepath.Join(modelSrc, e.Name()), filepath.Join(dir, e.Name())))
	}
	pf := filepath.Join(dir, model.ProjectFile)
	data, err := os.ReadFile(pf)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(pf, append(data, "sources:\n  base: ..\n"...), 0o600))
	d := regDeps(t, dir, nil)
	d.RealPath = func(s string) string { a, _ := filepath.Abs(s); return filepath.Clean(a) }
	_, err = SourceSet().Run(ctx, d, SourceEditIn{Ref: "Ordering.Order", Source: []string{`{path: app/src/order.ts}`}})
	require.NoError(t, err)
	t.Chdir(dir)
	d.ProjectDir = "."
	res, err := SourceList().Run(ctx, d, SourceListIn{Path: "../app/src"})
	require.NoError(t, err)
	require.Len(t, res.Data.Sources, 1)
	assert.Equal(t, "..", res.Data.Base)
}

func TestShards_RestoreAndBundlePaths(t *testing.T) {
	t.Parallel()
	for _, p := range []string{"glossary/ordering.yaml", "requirements/ch-13-72.yaml"} {
		assert.True(t, model.IsModelPath(p), p)
	}
	for _, p := range []string{"glossary/notes.md", "glossary/Bad.yaml", "glossary/sub/x.yaml", "glossary/.x.yaml"} {
		assert.False(t, model.IsModelPath(p), p)
	}
}

// The req lookup folds as validate does: ſ1 does not find s1.
func TestReq_ExternalIDFold(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	_, err := ReqEdit().Run(ctx, d, ReqEditIn{ID: "REQ-001", ExternalID: ptr("s1")})
	require.NoError(t, err)
	_, err = ReqShow().Run(ctx, d, ReqShowIn{ID: "ſ1"})
	assert.Error(t, err)
	_, err = ReqEdit().Run(ctx, d, ReqEditIn{ID: "REQ-002", ExternalID: ptr("ſ1")})
	assert.NoError(t, err, "not a duplicate under ToLower")
	res, err := ReqShow().Run(ctx, d, ReqShowIn{ID: "S1"})
	require.NoError(t, err)
	assert.Equal(t, "REQ-001", res.Data.ID)
}

// A hidden rune in a source is a bad value (exit 2), over a limit too
// large; the shard_default info counts in totals.
func TestSourceOps_CodesAndTotals(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	_, d := checkoutDeps(t, nil)
	_, err := SourceAdd().Run(ctx, d, SourceAddIn{Ref: "Ordering.Order", Source: []string{"{ref: \"a\\x01b\"}"}})
	assert.Equal(t, model.CodeBadValue, codeOf(err))
	_, err = SourceAdd().Run(ctx, d, SourceAddIn{Ref: "Ordering.Order", Source: []string{`{ref: "` + strings.Repeat("a", model.MaxSourceRef+1) + `"}`}})
	assert.Equal(t, model.CodeTooLarge, codeOf(err))

	_, sd := shardDeps(t)
	before, err := TermAdd().Run(ctx, sd, TermAddIn{Name: "Named", Shard: ptr("ordering")})
	require.NoError(t, err)
	res, err := TermAdd().Run(ctx, sd, TermAddIn{Name: "Fallback"})
	require.NoError(t, err)
	assert.Equal(t, before.Data.Totals.Info+1, res.Data.Totals.Info, "the shard_default info is counted")
}
