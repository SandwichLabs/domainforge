package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSuccess_NeverEmitsNullSlices(t *testing.T) {
	b, err := json.Marshal(Success(struct{}{}, nil, nil))
	require.NoError(t, err)
	assert.JSONEq(t, `{"ok":true,"data":{},"problems":[],"next":[]}`, string(b))
}

func TestFailure_CarriesProblemsOfTheError(t *testing.T) {
	env := Failure[struct{}](Fail(ExitUnavailable, "db.not_installed", "no database", "domainforge db pull"))
	assert.False(t, env.OK)
	assert.Nil(t, env.Data)
	require.Len(t, env.Problems, 1)
	assert.Equal(t, "db.not_installed", env.Problems[0].Code)
	assert.Equal(t, "domainforge db pull", env.Problems[0].Hint)
}

func TestExitCode(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"nil is ok", nil, ExitOK},
		{"typed error keeps its code", Fail(ExitNotFound, "x", "y", ""), ExitNotFound},
		{"wrapped typed error keeps its code", fmt.Errorf("ctx: %w", Fail(ExitConflict, "x", "y", "")), ExitConflict},
		{"usage", Usage(errors.New("bad flag"), "domainforge --help"), ExitUsage},
		{"untyped error is internal", errors.New("boom"), ExitInternal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ExitCode(tc.err))
		})
	}
}

func TestProblemsOf_UntypedErrorBecomesInternalProblem(t *testing.T) {
	ps := ProblemsOf(errors.New("boom"))
	require.Len(t, ps, 1)
	assert.Equal(t, "internal", ps[0].Code)
}
