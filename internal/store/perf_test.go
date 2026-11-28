//go:build !js

package store

import (
	"fmt"
	"io/fs"
	"sync/atomic"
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
	_, err = saveProject(p, files, model.SystemULIDs())
	require.NoError(t, err)

	p, err = model.Load(files)
	require.NoError(t, err)
	counted := &countingFS{OSFiles: files}
	start := time.Now()
	ch, err := saveProject(p, counted, model.SystemULIDs())
	elapsed := time.Since(start)
	require.NoError(t, err)
	assert.Empty(t, ch.Files)
	// Wall time is too noisy on shared CI runners (and under -race) to
	// assert on; the listing count is what made this quadratic.
	assert.Less(t, counted.listings.Load(), int64(50),
		"a no-op save of 2000 objects listed directories %d times", counted.listings.Load())
	t.Logf("no-op save of 2000 objects: %v, %d directory listings", elapsed, counted.listings.Load())
}

// countingFS counts directory listings.
type countingFS struct {
	*OSFiles
	listings atomic.Int64
}

func (c *countingFS) ReadDir(name string) ([]fs.DirEntry, error) {
	c.listings.Add(1)
	return fs.ReadDir(c.OSFiles, name)
}
