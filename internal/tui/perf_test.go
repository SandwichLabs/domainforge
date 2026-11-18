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
		for o := range objects / contexts {
			kind := "value_object"
			if o%5 == 0 {
				kind = "aggregate"
			}
			fmt.Fprintf(&b, "      - name: Obj%d\n        kind: %s\n        description: object %d\n        fields:\n", o, kind, o)
			for f := range 5 {
				fmt.Fprintf(&b, "          - name: field%d\n            type: string\n", f)
			}
		}
	}
	_, err = core.Apply().Run(ctx, d, core.ApplyIn{Document: b.String()})
	require.NoError(t, err)
	return d
}

// A snapshot is three loads (export, validate, term list --usage),
// whatever the project's size: under 300 ms for 500 objects and 50 terms.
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
