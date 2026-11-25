package core

import (
	"context"
	"encoding/json"
	"fmt"
	"runtime"
	"runtime/debug"
	"sync"
	"testing"
	"time"

	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// peakHeap runs f and returns the most heap in use, above what was in use
// before, that sampling saw while it ran. Sampling can miss a peak, never
// invent one, so a bound on it cannot fail spuriously.
func peakHeap(f func()) uint64 {
	defer debug.SetGCPercent(debug.SetGCPercent(25))
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	base, peak := ms.HeapInuse, ms.HeapInuse
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				var ms runtime.MemStats
				runtime.ReadMemStats(&ms)
				peak = max(peak, ms.HeapInuse)
			}
		}
	})
	f()
	close(stop)
	wg.Wait()
	return peak - base
}

// bigDocument is an apply document with one object holding rules rules
// of cases cases each, every case's payload a distinct list of items
// numbers: what made apply hold the whole object file's YAML events.
func bigDocument(rules, cases, items int) string {
	var rs []map[string]any
	for i := range rules {
		var tests []map[string]any
		for j := range cases {
			xs := make([]int, items)
			for k := range xs {
				xs[k] = i*100000 + j*1000 + k
			}
			tests = append(tests, map[string]any{"name": fmt.Sprintf("case %d", j), "expect": "pass", "payload": map[string]any{"xs": xs}})
		}
		rs = append(rs, map[string]any{"id": fmt.Sprintf("R-%03d", i+1), "expression": "size(xs) >= 0", "tests": tests})
	}
	doc := map[string]any{"contexts": []any{map[string]any{"name": "Bulk", "objects": []any{map[string]any{
		"name": "Item", "kind": "aggregate",
		"fields": []any{map[string]any{"name": "id", "type": "uuid", "identity": true}, map[string]any{"name": "xs", "type": "list integer"}},
		"rules":  rs,
	}}}}}
	data, err := json.Marshal(doc)
	if err != nil {
		panic(err)
	}
	return string(data)
}

// Applying a large document holds memory of the order validating the
// result does, not several times it: object files are encoded in parts
// (model.encode), not as one YAML document whose events the encoder keeps.
// Here apply peaked at about 102 MB before that (validate: 28 MB) and
// about 37 MB after. The bound is on apply alone, so a validate peak the
// sampling missed cannot fail it.
func TestApply_LargeDocumentPeakHeapIsNearValidate(t *testing.T) {
	if testing.Short() {
		t.Skip("applies a 1 MB document")
	}
	dir := t.TempDir()
	files := modeltest.OpenRoot(t, dir)
	d := Deps{Files: func() (Files, error) { return files, nil }}
	ctx := context.Background()
	_, err := Init().Run(ctx, d, InitIn{Name: "Big"})
	require.NoError(t, err)
	doc := bigDocument(100, 10, 100) // 1,000 cases, 100,000 numbers

	var applyErr error
	apply := peakHeap(func() { _, applyErr = Apply().Run(ctx, d, ApplyIn{Document: doc}) })
	require.NoError(t, applyErr)
	validate := peakHeap(func() { _, _ = Validate().Run(ctx, d, ValidateIn{}) })
	t.Logf("peak heap: apply %d MB, validate %d MB", apply>>20, validate>>20)
	assert.Less(t, apply, uint64(70<<20), "apply peaked at %d MB (validate: %d MB)", apply>>20, validate>>20)
}
