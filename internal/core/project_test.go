package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// lookupOnly is a SchemaDB whose Lookup knows some terms and fails with err
// otherwise; every other method panics, so the check cannot use them.
type lookupOnly struct {
	SchemaDB
	version string
	known   map[string]bool
	err     error
	calls   *int
}

func (s lookupOnly) Lookup(_ context.Context, ids []string) (TermSet, error) {
	*s.calls++
	if s.err != nil {
		return TermSet{}, s.err
	}
	out := TermSet{Version: s.version, Found: map[string]bool{}}
	for _, id := range ids {
		out.Found[id] = s.known[id]
	}
	return out, nil
}

func mapped(version string) *model.Project {
	return &model.Project{Name: "Shop", Namespace: "com.example.shop", SchemaorgVersion: version,
		Glossary: []*model.Term{{Name: "Order"}},
		Contexts: []*model.Context{{Name: "Sales", Objects: []*model.Object{{
			Name: "Order", Kind: model.KindAggregate, Schema: "schema:Order",
			Fields: []*model.Field{{Name: "x", Type: "string", Schema: "Nope"}, {Name: "y", Type: "string", Schema: "schema:Order"}},
		}}}}}
}

func codesOf(ps []contract.Problem) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, string(p.Severity)+" "+p.Code)
	}
	return out
}

func TestValidateProject_SchemaChecks(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	calls := 0
	known := map[string]bool{"schema:Order": true}

	probs := validateProject(ctx, Deps{Schema: lookupOnly{version: "30.1", known: known, calls: &calls}}, mapped("30.1"))
	assert.Equal(t, []string{"error model.schema_unknown"}, codesOf(probs))
	assert.Equal(t, 1, calls, "one lookup for every mapping")

	probs = validateProject(ctx, Deps{Schema: lookupOnly{version: "29.0", known: known, calls: &calls}}, mapped("30.1"))
	assert.Equal(t, []string{"warning model.schema_unknown", "warning model.schema_version_mismatch"}, codesOf(probs))

	missing := contract.Fail(contract.ExitUnavailable, "db.unavailable", "not installed", "domainforge db pull")
	probs = validateProject(ctx, Deps{Schema: lookupOnly{err: missing, calls: &calls}}, mapped("30.1"))
	assert.Equal(t, []string{"warning model.schema_unchecked"}, codesOf(probs))
	assert.Equal(t, "domainforge db pull", probs[0].Hint)

	probs = validateProject(ctx, Deps{Schema: lookupOnly{err: errors.New("disk on fire"), calls: &calls}}, mapped("30.1"))
	assert.Equal(t, []string{"warning model.schema_unchecked"}, codesOf(probs))

	probs = validateProject(ctx, Deps{}, mapped("30.1"))
	assert.Equal(t, []string{"warning model.schema_unchecked"}, codesOf(probs))
}

func TestInit_NeedsProjectStorage(t *testing.T) {
	t.Parallel()
	_, err := Init().Run(context.Background(), Deps{}, InitIn{Name: "Shop"})
	assert.Equal(t, contract.ExitUnavailable, contract.ExitCode(err))
}

func TestApply_RefusesHugeDocuments(t *testing.T) {
	t.Parallel()
	big := make([]byte, MaxDocumentBytes+1)
	_, err := Apply().Run(context.Background(), Deps{}, ApplyIn{Document: string(big)})
	require.Error(t, err)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	assert.Equal(t, "apply.too_large", contract.ProblemsOf(err)[0].Code)
}

func TestIsVersion(t *testing.T) {
	t.Parallel()
	for v, want := range map[string]bool{"30.1": true, "29": true, "30.": false, "v30": false, "": false, "30.1-rc": false} {
		assert.Equal(t, want, isVersion(v), v)
	}
}

func TestQuote(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "Checkout", quote("Checkout"))
	assert.Equal(t, "'My Shop'", quote("My Shop"))
	assert.Equal(t, `'it'\''s'`, quote("it's"))
}

// init checks a project's identity like project edit and duplicate do, with
// the same codes: a name over model.MaxNameLen bytes is refused at once.
func TestInit_ChecksIdentityLikeProjectEdit(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("n", model.MaxNameLen+1)
	for _, tc := range []struct {
		in   InitIn
		code string
	}{
		{InitIn{Name: ""}, "project.bad_name"},
		{InitIn{Name: "a\nb"}, "project.bad_name"},
		{InitIn{Name: long}, "project.bad_name"},
		{InitIn{Name: "Shop", Namespace: "not a namespace"}, "project.bad_namespace"},
		{InitIn{Name: "!!!"}, "project.bad_namespace"},
		{InitIn{Name: "Shop", SchemaorgVersion: "v30"}, "project.bad_version"},
	} {
		_, err := Init().Run(context.Background(), Deps{}, tc.in)
		require.Error(t, err, "%+v", tc.in)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "%+v", tc.in)
		assert.Equal(t, tc.code, contract.ProblemsOf(err)[0].Code, "%+v", tc.in)
	}
	_, err := ProjectEdit().Run(context.Background(), Deps{}, ProjectEditIn{Name: &long})
	assert.Equal(t, "project.bad_name", codeOf(err))
}
