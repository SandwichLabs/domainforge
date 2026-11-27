package gen

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
)

// The directories a plan lists are removed only if they are still empty
// when Apply reaches them: a file added after the plan (by hand, or by
// another writer) keeps its directory, and Apply does not fail on it.
// Without one, the plan's directory goes and the output stays.
func TestPlan_EmptiedDirsAreRecheckedAtApply(t *testing.T) {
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
