package core

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// readOnlyFiles is a Files over a directory that never writes: checkWrite
// only reads.
type readOnlyFiles struct{ fs.ReadFileFS }

func (readOnlyFiles) WriteFile(string, []byte) error { return errors.New("read only") }
func (readOnlyFiles) WriteNew(string, []byte) error  { return errors.New("read only") }
func (readOnlyFiles) Rename(string, string) error    { return errors.New("read only") }
func (readOnlyFiles) Remove(string) error            { return errors.New("read only") }

// copyTree copies examples/checkout (without model.yaml) to a new directory.
func copyTree(t *testing.T) string {
	t.Helper()
	src, dst := filepath.Join("..", "..", "examples", "checkout"), t.TempDir()
	require.NoError(t, filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		rel, _ := filepath.Rel(src, p)
		if err != nil || d.IsDir() || rel == "model.yaml" {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		require.NoError(t, os.MkdirAll(filepath.Join(dst, filepath.Dir(rel)), 0o755))
		return os.WriteFile(filepath.Join(dst, rel), data, 0o644)
	}))
	return dst
}

// The safety net refuses a plan that would lose an element the change
// kept, or keep one it removed, whatever produced the plan.
func TestCheckWrite_SafetyNet(t *testing.T) {
	ctx := context.Background()
	setup := func(t *testing.T, handRename bool) (Files, *model.Project, map[string]string, map[string]string, map[string]bool) {
		dir := copyTree(t)
		if handRename {
			path := filepath.Join(dir, "contexts", "ordering", "objects", "money.yaml")
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(data), "name: Money\n", "name: Cash\n", 1)), 0o644))
		}
		dirFS, ok := os.DirFS(dir).(fs.ReadFileFS)
		require.True(t, ok)
		files := readOnlyFiles{dirFS}
		p, err := model.Load(files)
		require.NoError(t, err)
		onDisk := model.Identities(p)
		blocking := blockingKeys(model.Validate(ctx, p, model.Options{}))
		model.RefreshURIs(p)
		require.NoError(t, model.AssignIDs(p, model.SystemULIDs()))
		return files, p, onDisk, model.Identities(p), blocking
	}
	without := func(ch *model.Changes, path string) *model.Changes {
		out := *ch
		out.Files = slices.DeleteFunc(slices.Clone(ch.Files), func(c model.Change) bool { return c.Path == path })
		return &out
	}

	t.Run("lost", func(t *testing.T) {
		files, p, onDisk, before, blocking := setup(t, true)
		ordering := model.ContextNamed(p, "Ordering")
		ordering.Objects = append(ordering.Objects, &model.Object{Name: "Money", Kind: model.KindValueObject})
		require.NoError(t, model.AssignIDs(p, model.SystemULIDs()))
		ch, err := model.Plan(p, files)
		require.NoError(t, err)
		require.NoError(t, checkWrite(files, ch, onDisk, before, model.Identities(p), blocking))
		err = checkWrite(files, without(ch, "contexts/ordering/objects/cash.yaml"), onDisk, before, model.Identities(p), blocking)
		require.Error(t, err)
		assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
		assert.Contains(t, contract.ProblemsOf(err)[0].Message, "object Cash")
		assert.Equal(t, "domainforge fmt", contract.ProblemsOf(err)[0].Hint)
	})
	t.Run("apply and fmt: nothing may disappear", func(t *testing.T) {
		files, p, onDisk, _, blocking := setup(t, true)
		ch, err := model.Plan(p, files)
		require.NoError(t, err)
		require.NoError(t, checkWrite(files, ch, onDisk, nil, nil, blocking))
		broken := *ch
		broken.Files = nil
		for _, c := range ch.Files {
			if c.Op == model.OpMove { // the move's delete without its write
				c.Op, c.Path, c.Data = model.OpDelete, c.From, nil
			}
			broken.Files = append(broken.Files, c)
		}
		err = checkWrite(files, &broken, onDisk, nil, nil, blocking)
		require.Error(t, err)
		assert.Contains(t, contract.ProblemsOf(err)[0].Message, "object Cash")
	})
	t.Run("removed but still there", func(t *testing.T) {
		files, p, onDisk, before, blocking := setup(t, false)
		ordering := model.ContextNamed(p, "Ordering")
		require.NoError(t, model.RemoveObject(p, model.ObjectNamed(ordering, "OrderPlaced")))
		ch, err := model.Plan(p, files)
		require.NoError(t, err)
		require.NoError(t, checkWrite(files, ch, onDisk, before, model.Identities(p), blocking))
		err = checkWrite(files, without(ch, "contexts/ordering/objects/order-placed.yaml"), onDisk, before, model.Identities(p), blocking)
		require.Error(t, err)
		assert.Contains(t, contract.ProblemsOf(err)[0].Message, "object OrderPlaced")
	})
	t.Run("new duplicates", func(t *testing.T) {
		files, p, onDisk, before, blocking := setup(t, true)
		ordering := model.ContextNamed(p, "Ordering")
		cash := model.ObjectNamed(ordering, "Cash")
		cash.Fields = append(cash.Fields, &model.Field{Name: "note", Type: "text"})
		require.NoError(t, model.AssignIDs(p, model.SystemULIDs()))
		ch, err := model.Plan(p, files)
		require.NoError(t, err)
		// Writing cash.yaml but not removing money.yaml leaves Cash twice.
		broken := *ch
		broken.Files = nil
		for _, c := range ch.Files {
			if c.Op == model.OpMove {
				c.Op, c.From = model.OpCreate, ""
			}
			broken.Files = append(broken.Files, c)
		}
		err = checkWrite(files, &broken, onDisk, before, model.Identities(p), blocking)
		require.Error(t, err)
		assert.Equal(t, contract.ExitConflict, contract.ExitCode(err))
	})
}
