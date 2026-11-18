//go:build !js

package tui

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/store"
)

// bigProject writes a project of contexts × objects (each with five
// fields) and terms through init and apply, and returns its Deps.
func bigProject(t testing.TB, contexts, objects, terms int) core.Deps {
	t.Helper()
	dir := t.TempDir()
	files := sync.OnceValues(func() (core.Files, error) { return store.Open(dir) })
	d := core.Deps{Files: files, Schema: knownTerms{}, Log: slog.New(slog.DiscardHandler)}
	ctx := context.Background()
	_, err := core.Init().Run(ctx, d, core.InitIn{Name: "Big"})
	require.NoError(t, err)
	var b strings.Builder
	b.WriteString("glossary:\n")
	for i := range terms {
		fmt.Fprintf(&b, "  - name: Term%d\n    definition: term %d\n    synonyms: [Syn%d]\n", i, i, i)
	}
	b.WriteString("requirements: []\ncontexts:\n")
	for c := range contexts {
		fmt.Fprintf(&b, "  - name: Ctx%d\n    objects:\n", c)
		fmt.Fprintf(&b, "      - name: Happened\n        kind: event\n        fields:\n          - name: at\n            type: string\n")
		for o := range objects / contexts {
			kind := "value_object"
			if o%5 == 0 {
				kind = "aggregate"
			}
			fmt.Fprintf(&b, "      - name: Obj%d\n        kind: %s\n        description: object %d\n        fields:\n", o, kind, o)
			for f := range 5 {
				fmt.Fprintf(&b, "          - name: field%d\n            type: string\n", f)
			}
			if kind == "aggregate" {
				writeLifecycle(&b)
			}
		}
		writeFlows(&b)
	}
	_, err = core.Apply().Run(ctx, d, core.ApplyIn{Document: b.String()})
	require.NoError(t, err)
	return d
}

// writeLifecycle writes an aggregate's lifecycle of five states, each step
// guarded, fired by the context's Happened event.
func writeLifecycle(b *strings.Builder) {
	b.WriteString("        machines:\n          - name: lifecycle\n            field: field0\n            states:\n")
	for s := range 5 {
		fmt.Fprintf(b, "              - name: S%d\n", s)
		switch s {
		case 0:
			b.WriteString("                initial: true\n")
		case 4:
			b.WriteString("                terminal: true\n")
		}
	}
	b.WriteString("            transitions:\n")
	for s := range 4 {
		fmt.Fprintf(b, "              - from: S%d\n                to: S%d\n                event: Happened\n                command: step%d\n                guard: size(field1) > %d\n", s, s+1, s, s)
	}
}

// writeFlows writes a context's three flows of three steps.
func writeFlows(b *strings.Builder) {
	b.WriteString("    flows:\n")
	for f := range 3 {
		fmt.Fprintf(b, "      - name: Flow%d\n        steps:\n", f)
		for st := range 3 {
			fmt.Fprintf(b, "          - command: Do%d\n            actor: User\n            aggregate: Obj%d\n            event: Happened\n", st, st*5)
		}
	}
}

// A snapshot is three loads (export, validate, term list --usage),
// whatever the project's size: under 300 ms for 500 objects and 50 terms,
// 100 machines with guarded transitions and 30 flows (Flows reads them all
// from it).
func TestSnapshot_500ObjectsIsFast(t *testing.T) {
	if raceEnabled || testing.Short() {
		t.Skip("timing is meaningless under -race; BenchmarkSnapshot500 measures it")
	}
	d := bigProject(t, 10, 500, 50)
	loadSnapshot(context.Background(), d, 1) // warm the file cache
	best := time.Hour
	for range 3 {
		start := time.Now()
		s := loadSnapshot(context.Background(), d, 1)
		best = min(best, time.Since(start))
		require.Equal(t, stateReady, s.state)
		require.Len(t, s.terms, 50)
		machines, flows := 0, 0
		for _, c := range s.doc.Contexts {
			flows += len(c.Flows)
			for _, o := range c.Objects {
				machines += len(o.Machines)
			}
		}
		require.Equal(t, 100, machines, "the snapshot carries every machine: Flows needs no read per machine")
		require.Equal(t, 30, flows)
	}
	t.Logf("snapshot of 500 objects: %v", best)
	assert.Less(t, best, 300*time.Millisecond)
}

func BenchmarkSnapshot500(b *testing.B) {
	d := bigProject(b, 10, 500, 50)
	for b.Loop() {
		loadSnapshot(context.Background(), d, 1)
	}
}

// bigRulesProject is bigProject (contexts × objects) with a rule on every
// value object, two cases each (one failing), and a rule that does not
// type-check on every tenth: the Rules workspace's worst case, a set of
// hundreds of rules and hundreds of problems.
func bigRulesProject(t testing.TB, contexts, objects int) core.Deps {
	t.Helper()
	d := bigProject(t, contexts, objects, 0)
	var b strings.Builder
	b.WriteString("contexts:\n")
	for c := range contexts {
		fmt.Fprintf(&b, "  - name: Ctx%d\n    objects:\n", c)
		for o := range objects / contexts {
			if o%5 == 0 {
				continue
			}
			expr := "size(field0) > 0"
			if o%10 == 1 {
				expr = "field0 > 1"
			}
			fmt.Fprintf(&b, "      - name: Obj%d\n        rules:\n          - id: R-%03d\n            expression: %s\n            tests:\n", o, c*1000+o+1, expr)
			b.WriteString("              - {name: ok, expect: pass, payload: {field0: a}}\n              - {name: wrong, expect: fail, payload: {field0: a}}\n")
		}
	}
	_, err := core.Apply().Run(context.Background(), d, core.ApplyIn{Document: b.String()})
	require.NoError(t, err)
	return d
}

// Rules does no work per frame that grows with the problems: they are
// indexed once per snapshot (probScans), and moving through a set of
// hundreds of rules and drawing it scans none again. Only the rows in view
// are drawn. The time of one key and frame on 960 objects is logged, not
// asserted.
func TestRules_FrameWorkIsBounded(t *testing.T) {
	d := bigRulesProject(t, 4, 960)
	h := newHarness(t, "", 120, 36, func(o *Options) { o.Deps.Files = d.Files })
	h.press("g", "r")
	require.Equal(t, stateReady, h.m.snap.state)
	require.Greater(t, len(h.m.rwProblems()), 300, "hundreds of rule problems")
	require.Greater(t, len(h.m.rwRules()), 300, "the first context's set holds hundreds of rules")
	h.frame()
	scans := h.m.probScans
	require.Equal(t, len(h.m.snap.problems), scans, "one index build per snapshot")
	start := time.Now()
	const keys = 50
	for i := range keys {
		k := "j"
		if i%10 == 9 {
			k = "2"
		}
		h.press(k)
		h.frame()
	}
	per := time.Since(start) / keys
	assert.Equal(t, scans, h.m.probScans, "no problem is scanned again per key or frame")
	h.press("3", "j", "j", "1", "j")
	h.frame()
	assert.Equal(t, scans, h.m.probScans)
	t.Logf("Rules, 960 objects: %v per key and frame (logged, not asserted: timing is noise in CI)", per)
}
