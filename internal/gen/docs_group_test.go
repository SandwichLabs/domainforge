package gen

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// longGuard is over the 80 bytes an edge label may have.
const longGuard = `size(lines) > 0 && total.amount > 0 && status != "cancelled" && status != "refunded" && customer != null`

// withGroupedTransitions is the checkout example with transitions the
// edge-label and grouping tests (and the Pele fixture) need on Order's
// lifecycle: a group of three from-states with a guard over 80 bytes, a
// short guard with &&, and a guarded transition that shares everything
// but its description with the group (so it is not in it).
func withGroupedTransitions(t *testing.T) *model.Project {
	t.Helper()
	p := loadExample(t)
	var m *model.Machine
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if c.Name == "Ordering" && o.Name == "Order" {
				m = o.Machines[0]
			}
		}
	}
	require.NotNil(t, m)
	for _, from := range []string{"Draft", "Placed", "Shipped"} {
		m.Transitions = append(m.Transitions, &model.Transition{From: from, To: "Refunded", Event: "OrderRefunded", Command: "chargeback", Guard: longGuard, Description: "A chargeback."})
	}
	m.Transitions = append(m.Transitions,
		&model.Transition{From: "Delivered", To: "Refunded", Event: "OrderRefunded", Command: "return", Guard: "size(lines) > 0 && total.amount > 0"},
		&model.Transition{From: "Paid", To: "Refunded", Event: "OrderRefunded", Command: "chargeback", Guard: longGuard, Description: "Another."})
	// Sources with keys beyond the default ref,url, so source_keys matters.
	line := 7
	srcs := func(n string) []model.Source {
		return []model.Source{{Ref: n, Path: "src/" + n + ".go", Line: &line, Symbol: "Sym" + n, Note: "note " + n}}
	}
	for _, c := range p.Contexts {
		c.Sources = srcs("ctx")
		for _, o := range c.Objects {
			o.Sources = srcs(o.Name)
			for _, f := range o.Fields {
				f.Sources = srcs(o.Name + f.Name)
			}
			for _, mc := range o.Machines {
				for _, tr := range mc.Transitions {
					tr.Sources = srcs(tr.To + tr.Event)
				}
			}
		}
	}
	return p
}

func TestDocs_GroupedTransitionsAndEdgeLabels(t *testing.T) {
	t.Parallel()
	fs, _ := docsFiles(t, withGroupedTransitions(t), nil)
	var page *File
	for _, f := range fs {
		if strings.HasSuffix(f.Path, "/ordering.md") {
			page = f
		}
	}
	require.NotNil(t, page)
	lines := strings.Split(string(page.Data), "\n")
	count := func(label string, prefix string) (n int) {
		for i, l := range lines {
			if _, src, ok := page.Line(i + 1); ok && src.Label == label && strings.HasPrefix(l, prefix) {
				n++
			}
		}
		return n
	}
	for _, l := range lines {
		if strings.HasPrefix(l, "| Draft, Placed, Shipped | Refunded") {
			assert.Contains(t, l, "customer", "the table has the full guard")
		}
	}
	// One row for the group; Paid shares all but its description.
	rows := 0
	for _, l := range lines {
		if strings.HasPrefix(l, "| Draft, Placed, Shipped | Refunded |") {
			rows++
		}
		assert.False(t, strings.HasPrefix(l, "| Placed | Refunded |"), "a member has no row of its own")
	}
	assert.Equal(t, 1, rows)
	// The first member's row and edge trace to it; the others' edges do
	// too (gen locate finds them), and they have no table line.
	first, second, third := "transition Ordering.Order#lifecycle/Draft:OrderRefunded:Refunded",
		"transition Ordering.Order#lifecycle/Placed:OrderRefunded:Refunded", "transition Ordering.Order#lifecycle/Shipped:OrderRefunded:Refunded"
	assert.Equal(t, 1, count(first, "| "), "the group's row")
	assert.Equal(t, 1, count(first, "  s"), "its edge")
	for _, l := range []string{second, third} {
		assert.Equal(t, 0, count(l, "| "), "no row")
		assert.Equal(t, 1, count(l, "  s"), "its diagram edge, which gen locate finds")
	}
	// A long guard: the name and the marker, never a cut guard.
	edges, short := 0, 0
	for _, l := range lines {
		if strings.HasSuffix(l, " : OrderRefunded #91;guard#93;") {
			edges++
		}
		if strings.Contains(l, "#38;#38;") && strings.HasPrefix(l, "  s") {
			short++
			assert.Contains(t, l, " #91;size(lines) #62; 0 #38;#38; total.amount #62; 0#93;")
		}
		if strings.HasPrefix(l, "  s") {
			assert.NotContains(t, l, "#8230;", "an edge is not cut with an ellipsis")
		}
	}
	assert.Equal(t, 4, edges, "three group members and Paid")
	assert.Equal(t, 1, short)
}

func TestDocs_TableColumns(t *testing.T) {
	t.Parallel()
	pg := &docsPage{e: newEmitter()}
	pg.table(nil, []string{"A", "B", "C"}, [][]string{{"a1", "", "c1"}, {"a2", "", ""}}, nil)
	pg.table(nil, []string{"A", "B"}, [][]string{{"", ""}}, nil)
	pg.table(nil, []string{"A", "B"}, nil, nil)
	got := string(pg.e.done().data)
	assert.Equal(t, "| A | C |\n|---|---|\n| a1 | c1 |\n| a2 |  |\n\n| A |\n|---|\n|  |\n\n| A | B |\n|---|---|\n\n", got)
}

// A target's settings are its own (issue #136): each target's source_keys
// set in gen: (not --set, which runs one target alone) changes no byte of
// another target's files, with every target enabled and eval's
// json_schema on (its schemas.json embeds the jsonschema target's output
// with that target's defaults).
func TestGen_SettingsAreTheTargetsOwn(t *testing.T) {
	t.Parallel()
	run := func(settings map[string]map[string]string) map[string]map[string]string {
		p := withGroupedTransitions(t)
		for _, name := range []string{TargetOpenAPI, TargetJSONSchema, TargetTLA, TargetDocs, TargetEval} {
			gt := &model.GenTarget{Name: name, Enabled: new(true), Settings: map[string]string{}}
			for k, v := range settings[name] {
				gt.Settings[k] = v
			}
			if name == TargetEval {
				gt.Settings["json_schema"] = "true"
			}
			p.Gen = append(p.Gen, gt)
		}
		cfgs, err := Resolve(p, nil)
		require.NoError(t, err)
		out, err := Generate(p, cfgs)
		require.NoError(t, err)
		byTarget := map[string]map[string]string{}
		for _, f := range out.Files {
			if byTarget[f.Target] == nil {
				byTarget[f.Target] = map[string]string{}
			}
			byTarget[f.Target][f.Path] = string(f.Data)
		}
		return byTarget
	}
	wide := "ref,path,line,symbol,url,note"
	base := run(nil)
	require.NotEmpty(t, base[TargetEval])
	for _, changed := range []string{TargetOpenAPI, TargetJSONSchema, TargetDocs} {
		got := run(map[string]map[string]string{changed: {"source_keys": wide}})
		// Not vacuous: the setting moves its own target's bytes.
		assert.NotEqual(t, base[changed], got[changed], "source_keys of %s changes its own files", changed)
		for target, files := range base {
			if target == changed {
				continue
			}
			assert.Equal(t, files, got[target], "source_keys of %s moved %s's files", changed, target)
		}
	}
}

// A guard that grows past the cap when oneLineText shows U+00AD as &shy;
// (2 bytes, 6 shown) is measured after that, so it falls back to the name
// and marker rather than being cut by mmdText.
func TestDocs_EdgeLabelMeasuredAfterOneLine(t *testing.T) {
	t.Parallel()
	guard := strings.Repeat("\u00ad", 20) + "x" // 41 bytes raw
	tr := &model.Transition{Event: "Ev", Guard: guard}
	for len(tr.Guard) < 60 {
		tr.Guard += "\u00ad"
	}
	require.LessOrEqual(t, len("Ev ["+tr.Guard+"]"), docsMaxEdgeLabel)
	require.Greater(t, len(oneLineText("Ev ["+tr.Guard+"]")), docsMaxEdgeLabel)
	assert.Equal(t, "Ev "+docsGuardMarker, edgeLabel(tr))
	tr.Guard = strings.Repeat("\u00ad", 5)
	assert.NotContains(t, edgeLabel(tr), docsGuardMarker, "a short one is written in full")
}

// TestDocs_GroupFromStatesInStateOrder: a group's From cell follows the
// machine's state order, whatever order the model lists the transitions
// in, so two groups over the same states read alike; a from-state the
// machine lacks comes last, and the group itself is not reordered.
func TestDocs_GroupFromStatesInStateOrder(t *testing.T) {
	mc := &model.Machine{States: []*model.State{{Name: "Undecided"}, {Name: "Allowed"}, {Name: "Denied"}}}
	grp := []*model.Transition{{From: "Zed"}, {From: "Denied"}, {From: "Allowed"}, {From: "Undecided"}}
	var got []string
	for _, tr := range byStateOrder(mc, grp) {
		got = append(got, tr.From)
	}
	assert.Equal(t, []string{"Undecided", "Allowed", "Denied", "Zed"}, got)
	assert.Equal(t, "Zed", grp[0].From, "the group keeps its own order: its row stands where its first member does")

	p := withGroupedTransitions(t)
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			if c.Name == "Ordering" && o.Name == "Order" {
				m := o.Machines[0]
				// The chargeback group listed backwards: its cell must not change.
				var rev []*model.Transition
				for i := len(m.Transitions) - 1; i >= 0; i-- {
					rev = append(rev, m.Transitions[i])
				}
				m.Transitions = rev
			}
		}
	}
	fs, _ := docsFiles(t, p, nil)
	var page *File
	for _, f := range fs {
		if strings.HasSuffix(f.Path, "/ordering.md") {
			page = f
		}
	}
	require.NotNil(t, page)
	assert.Contains(t, string(page.Data), "| Draft, Placed, Shipped | Refunded |")
}
