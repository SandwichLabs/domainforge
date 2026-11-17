//go:build !js

package store

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// A save that changes nothing stays fast in a large project: Plan lists
// each directory once, not once per file in it.
func TestSave_NoOpIsFastWith2000Objects(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 2000 files")
	}
	dir := t.TempDir()
	files, err := Open(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = files.Close() })
	p := &model.Project{Name: "Big", Namespace: "com.example.big"}
	c := &model.Context{Name: "Sales"}
	for i := range 2000 {
		c.Objects = append(c.Objects, &model.Object{
			Name: fmt.Sprintf("Thing%04d", i), Kind: model.KindValueObject,
			Fields: []*model.Field{{Name: "amount", Type: "decimal"}, {Name: "note", Type: "text"}},
		})
	}
	p.Contexts = []*model.Context{c}
	_, err = model.Save(p, files, model.SystemULIDs())
	require.NoError(t, err)

	p, err = model.Load(files)
	require.NoError(t, err)
	start := time.Now()
	ch, err := model.Save(p, files, model.SystemULIDs())
	elapsed := time.Since(start)
	require.NoError(t, err)
	assert.True(t, ch.Empty())
	limit := 200 * time.Millisecond
	if raceEnabled {
		limit *= 10 // the race detector slows everything down about tenfold
	}
	assert.Less(t, elapsed, limit, "a no-op save of 2000 objects took %v", elapsed)
	t.Logf("no-op save of 2000 objects: %v", elapsed)
}
