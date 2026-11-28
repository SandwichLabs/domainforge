package gen

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// lateFS adds a file to dir just before dir's own Remove: another writer
// between RemoveEmptyDirs' listing and its remove (OPFS's and filesapi's
// "not empty").
type lateFS struct {
	*modeltest.MemFS
	dir string
}

func (l lateFS) Remove(name string) error {
	if name == l.dir {
		if err := l.MemFS.WriteFile(l.dir+"/late.txt", []byte("theirs\n")); err != nil {
			return err
		}
	}
	return l.MemFS.Remove(name)
}

// A prune that fails is a warning, never the run's failure: the files and
// the manifest are written, the directory stays (with what was added) and
// the result's dirs leaves it out.
func TestPlan_FailedPruneIsAWarning(t *testing.T) {
	t.Parallel()
	p := evalFixtureProject(t)
	evalOn(p, nil)
	mem := modeltest.NewMemFS(map[string]string{})
	pl, err := PlanRun(mem, p, generate(t, p, nil), []string{TargetEval})
	require.NoError(t, err)
	require.NoError(t, Apply(mem, pl))

	evalOn(p, map[string]string{"languages": "ts"})
	fsys := lateFS{mem, "gen/eval/go"}
	pl, err = PlanRun(fsys, p, generate(t, p, nil), []string{TargetEval})
	require.NoError(t, err)
	require.Len(t, pl.Dirs, 1)
	require.NoError(t, Apply(fsys, pl), "the run does not fail")
	assert.Empty(t, pl.Dirs, "nothing was removed")
	require.Len(t, pl.Problems, 1)
	assert.Equal(t, CodeDirKept, pl.Problems[0].Code)
	assert.Equal(t, "gen/eval/go", pl.Problems[0].Location)
	assert.Equal(t, "theirs\n", string(mem.Files["gen/eval/go/late.txt"]))
	m := ReadManifest(mem)
	require.NotNil(t, m)
	for _, e := range m.Files {
		assert.NotContains(t, e.Path, "gen/eval/go/", "the manifest no longer lists the removed files")
	}
}

// The directories a plan lists are removed only if they are still empty
// when Apply reaches them: a file added after the plan (by hand, or by
// another writer) keeps its directory, and Apply does not fail on it.
// Without one, the plan's directory goes and the output stays.
func TestPlan_EmptiedDirsAreRecheckedAtApply(t *testing.T) {
	t.Parallel()
	for _, late := range []bool{false, true} {
		p := evalFixtureProject(t)
		evalOn(p, nil)
		fsys := modeltest.NewMemFS(map[string]string{})
		pl, err := PlanRun(fsys, p, generate(t, p, nil), []string{TargetEval})
		require.NoError(t, err)
		require.NoError(t, Apply(fsys, pl))
		require.Empty(t, pl.Dirs, "a first run removes nothing")

		evalOn(p, map[string]string{"languages": "ts"})
		pl, err = PlanRun(fsys, p, generate(t, p, nil), []string{TargetEval})
		require.NoError(t, err)
		assert.Equal(t, []PlannedDir{{Path: "gen/eval/go", Target: TargetEval}}, pl.Dirs)
		if late {
			require.NoError(t, fsys.WriteFile("gen/eval/go/late.txt", []byte("mine\n")))
		}
		require.NoError(t, Apply(fsys, pl))
		assert.Equal(t, late, fsys.Dirs["gen/eval/go"], "late %v", late)
		assert.True(t, fsys.Dirs["gen/eval"], "the output stays")
		if late {
			assert.Equal(t, "mine\n", string(fsys.Files["gen/eval/go/late.txt"]))
		}

		pl, err = PlanRun(fsys, p, generate(t, p, nil), []string{TargetEval})
		require.NoError(t, err)
		assert.Empty(t, pl.Dirs, "a second run removes nothing")
	}
}
