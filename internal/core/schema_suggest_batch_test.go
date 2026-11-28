package core

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// countingMatcher is a SchemaDB and PropertyMatcher that counts its calls.
// Every type has the properties name and email; a text's similarity to a
// property is high when the text holds the property's label, so a row
// read at the wrong offset scores another field's text.
type countingMatcher struct {
	SchemaDB
	searches, matches *int
	texts             *[]int                // texts per MatchProperties call
	missing           string                // a type the database does not have
	fail              error                 // every MatchProperties call's error, when set
	block             func(context.Context) // when set, Search calls it, then waits for its context to end
}

var props = []PropertyCandidate{
	{ID: "schema:email", Label: "email", Range: []string{"schema:Text"}, From: "schema:Thing"},
	{ID: "schema:name", Label: "name", Range: []string{"schema:Text"}, From: "schema:Thing"},
}

func (c countingMatcher) Search(ctx context.Context, q SearchQuery) (SearchResult, error) {
	*c.searches++
	if c.block != nil {
		c.block(ctx)
		<-ctx.Done()
		return SearchResult{}, ctx.Err()
	}
	return SearchResult{Mode: ModeHybrid, Hits: []SchemaHit{{ID: "schema:Thing", Kind: "type", Label: "Thing", Score: 1}}}, nil
}

func (c countingMatcher) MatchProperties(_ context.Context, q PropertyQuery) (PropertyMatches, error) {
	*c.matches++
	*c.texts = append(*c.texts, len(q.Texts))
	if c.fail != nil {
		return PropertyMatches{}, c.fail
	}
	if q.Type == c.missing {
		return PropertyMatches{}, contract.Fail(contract.ExitNotFound, CodeSchemaNotFound, q.Type+" is not in the database", "")
	}
	m := PropertyMatches{Type: TermRef{ID: q.Type, Kind: "type", Label: strings.TrimPrefix(q.Type, "schema:")}, Properties: props}
	for _, t := range q.Texts {
		row := make([]float64, len(props))
		for j, p := range props {
			row[j] = 0.25
			if strings.Contains(t, p.Label) {
				row[j] = 0.75
			}
		}
		m.Similarity = append(m.Similarity, row)
	}
	return m, nil
}

func newCounting() (countingMatcher, *int, *int, *[]int) {
	var s, m int
	var texts []int
	return countingMatcher{searches: &s, matches: &m, texts: &texts}, &s, &m, &texts
}

// batchProject has objects mapped to two types (three to Person) and
// unmapped ones; every field is unmapped unless named mapped.
func batchProject() *model.Project {
	obj := func(name, schema string, fields ...string) *model.Object {
		o := &model.Object{Name: name, Kind: model.KindEntity, Schema: schema}
		for _, f := range fields {
			fl := &model.Field{Name: f, Type: "string"}
			switch f {
			case "mapped":
				fl.Schema = "schema:name"
			case "own":
				fl.Custom = true
			}
			o.Fields = append(o.Fields, fl)
		}
		return o
	}
	return &model.Project{Name: "Shop", Namespace: "com.example.shop", SchemaorgVersion: "30.1",
		Contexts: []*model.Context{
			{Name: "A", Objects: []*model.Object{
				obj("Customer", "schema:Person", "email", "mapped", "name", "own"),
				obj("Draft", "", "name"),
				obj("Vendor", "schema:Organization", "name"),
				obj("Done", "schema:Person", "mapped", "own"), // nothing left to suggest
			}},
			{Name: "B", Objects: []*model.Object{
				obj("Agent", "schema:Person", "name", "email"),
				obj("Note", ""),
			}},
		}}
}

func targets(out SchemaSuggestOut) []string {
	var got []string
	for _, t := range out.Targets {
		got = append(got, t.Target)
	}
	return got
}

// One MatchProperties call per mapped type, with every object's texts;
// one Search per unmapped object; rows in model order, each field's
// candidates scored from its own row of similarities.
func TestSuggestBatch_OneCallPerType(t *testing.T) {
	t.Parallel()
	db, searches, matches, texts := newCounting()
	res, err := suggestBatch(context.Background(), Deps{Schema: db}, batchProject(), SchemaSuggestIn{All: true})
	require.NoError(t, err)
	assert.Equal(t, 2, *matches, "Person and Organization")
	assert.Equal(t, []int{4, 1}, *texts, "Customer's two and Agent's two fields in one call")
	assert.Equal(t, 2, *searches, "Draft and Note")
	assert.Equal(t, []string{"A.Customer.email", "A.Customer.name", "A.Draft", "A.Vendor.name", "B.Agent.name", "B.Agent.email", "B.Note"}, targets(res.Data))
	for _, row := range res.Data.Targets {
		if row.Kind != "field" {
			assert.Equal(t, []SchemaHit{{ID: "schema:Thing", Kind: "type", Label: "Thing", Score: 1}}, row.Types, row.Target)
			continue
		}
		field := row.Target[strings.LastIndex(row.Target, ".")+1:]
		require.NotEmpty(t, row.Candidates, row.Target)
		assert.Equal(t, "schema:"+field, row.Candidates[0].ID, "%s read its own similarities", row.Target)
		assert.Equal(t, 1.0, row.Candidates[0].Semantic, row.Target)
	}
	assert.True(t, res.Data.Batch)
	assert.Equal(t, ModeHybrid, res.Data.Mode)
	assert.Empty(t, res.Problems)
	assert.Equal(t, "domainforge schema map A.Customer.email schema:email", res.Next[0])

	*matches, *searches = 0, 0
	res, err = suggestBatch(context.Background(), Deps{Schema: db}, batchProject(), SchemaSuggestIn{Context: "B"})
	require.NoError(t, err)
	assert.Equal(t, []string{"B.Agent.name", "B.Agent.email", "B.Note"}, targets(res.Data))
	assert.Equal(t, "B", res.Data.For)
	assert.Equal(t, 1, *matches)
	assert.Equal(t, 1, *searches)
}

// A batch over the cap fails before any database call.
func TestSuggestBatch_CapFailsFast(t *testing.T) {
	t.Parallel()
	p := &model.Project{Name: "Big", Namespace: "com.example.big", SchemaorgVersion: "30.1", Contexts: []*model.Context{{Name: "A"}}}
	o := &model.Object{Name: "Wide", Kind: model.KindEntity, Schema: "schema:Thing"}
	for i := range MaxSuggestTargets {
		o.Fields = append(o.Fields, &model.Field{Name: fmt.Sprintf("f%d", i), Type: "string"})
	}
	p.Contexts[0].Objects = []*model.Object{o}
	db, searches, matches, _ := newCounting()
	_, err := suggestBatch(context.Background(), Deps{Schema: db}, p, SchemaSuggestIn{All: true})
	require.NoError(t, err, "exactly the cap is allowed")
	assert.Equal(t, 1, *matches)

	*matches = 0
	p.Contexts[0].Objects = append(p.Contexts[0].Objects, &model.Object{Name: "Loose", Kind: model.KindEntity})
	_, err = suggestBatch(context.Background(), Deps{Schema: db}, p, SchemaSuggestIn{All: true})
	require.Error(t, err)
	assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
	assert.Equal(t, CodeSuggestTooLarge, contract.ProblemsOf(err)[0].Code)
	assert.Contains(t, contract.ProblemsOf(err)[0].Hint, "--context A")
	assert.Zero(t, *matches)
	assert.Zero(t, *searches)
}

// A spent budget stops the calls: the rows reached come back, and one
// warning counts the rest.
func TestSuggestBatch_TimeBudget(t *testing.T) {
	t.Parallel()
	db, searches, matches, _ := newCounting()
	start := time.Now()
	ticks := 0
	d := Deps{Schema: db, suggestClock: func() time.Time {
		ticks++
		if ticks > 2 { // the deadline, then one call
			return start.Add(SuggestBudget)
		}
		return start
	}}
	res, err := suggestBatch(context.Background(), d, batchProject(), SchemaSuggestIn{All: true})
	require.NoError(t, err)
	assert.Equal(t, 1, *matches)
	assert.Zero(t, *searches)
	assert.Equal(t, []string{"A.Customer.email", "A.Customer.name", "B.Agent.name", "B.Agent.email"}, targets(res.Data))
	require.Len(t, res.Problems, 1)
	assert.Equal(t, CodeSuggestUnfinished, res.Problems[0].Code)
	assert.Equal(t, contract.SeverityWarning, res.Problems[0].Severity)
	assert.Contains(t, res.Problems[0].Message, "3 of 7 rows")
}

// A mapping the database does not have is a warning on its objects, not
// a failed batch; the other rows still come.
func TestSuggestBatch_MissingTypeIsAWarning(t *testing.T) {
	t.Parallel()
	db, _, _, _ := newCounting()
	db.missing = "schema:Organization"
	res, err := suggestBatch(context.Background(), Deps{Schema: db}, batchProject(), SchemaSuggestIn{All: true})
	require.NoError(t, err)
	assert.NotContains(t, targets(res.Data), "A.Vendor.name")
	assert.Contains(t, targets(res.Data), "B.Note")
	require.Len(t, res.Problems, 1)
	assert.Equal(t, CodeSchemaNotFound, res.Problems[0].Code)
	assert.Equal(t, contract.SeverityWarning, res.Problems[0].Severity)
	assert.Contains(t, res.Problems[0].Message, "A.Vendor")
}

// Only a mapping's own errors become warnings. Anything else (a failed
// auto-pull, the hosted API refusing a request) fails the batch at the
// first call, with single suggest's exit, and is not retried per type.
func TestSuggestBatch_OtherErrorsFailTheBatch(t *testing.T) {
	t.Parallel()
	for _, fail := range []error{
		contract.Fail(contract.ExitNotFound, "db.not_found", "no database at the url", ""),
		contract.Fail(contract.ExitUsage, "api.too_large", "texts (2000) over 1024", ""),
		contract.Fail(contract.ExitUsage, "api.bad_request", "the body is not valid JSON", ""),
		contract.Fail(contract.ExitUnavailable, CodeDBUnavailable, "the schema.org database is not installed", ""),
	} {
		db, searches, matches, _ := newCounting()
		db.fail = fail
		_, err := suggestBatch(context.Background(), Deps{Schema: db}, batchProject(), SchemaSuggestIn{All: true})
		require.Error(t, err)
		assert.Equal(t, contract.ExitCode(fail), contract.ExitCode(err))
		assert.Equal(t, contract.ProblemsOf(fail), contract.ProblemsOf(err))
		assert.Equal(t, 1, *matches, "the first failure ends the batch")
		assert.Zero(t, *searches)
	}
}

// The budget is also a deadline on the calls' context: a call that hangs
// past it ends there, and the batch returns what it has, with the
// warning. The caller's own cancel still fails the batch. The deadline
// is expired by the test when the first Search starts, not by a
// wall-clock time, so a slow runner cannot move the counts.
func TestSuggestBatch_DeadlineStopsASlowCall(t *testing.T) {
	t.Parallel()
	db, searches, matches, _ := newCounting()
	var expire context.CancelFunc
	db.block = func(ctx context.Context) {
		_, ok := ctx.Deadline()
		assert.True(t, ok, "the calls' context carries the budget's deadline")
		expire()
	}
	start := time.Now()
	d := Deps{Schema: db, suggestExpire: func(c context.CancelFunc) { expire = c }, suggestClock: func() time.Time { return start }} // the clock never runs out
	res, err := suggestBatch(context.Background(), d, batchProject(), SchemaSuggestIn{All: true})
	require.NoError(t, err)
	assert.Equal(t, 2, *matches)
	assert.Equal(t, 1, *searches, "the first search hung until the deadline; no other was made")
	assert.Equal(t, []string{"A.Customer.email", "A.Customer.name", "A.Vendor.name", "B.Agent.name", "B.Agent.email"}, targets(res.Data))
	require.Len(t, res.Problems, 1)
	assert.Equal(t, CodeSuggestUnfinished, res.Problems[0].Code)
	assert.Contains(t, res.Problems[0].Message, "2 of 7 rows")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = suggestBatch(ctx, Deps{Schema: db}, batchProject(), SchemaSuggestIn{All: true})
	assert.ErrorIs(t, err, context.Canceled)
}

// Batch and single forms are exclusive, and a type is for one object.
func TestSchemaSuggest_BatchInputs(t *testing.T) {
	t.Parallel()
	for _, in := range []SchemaSuggestIn{
		{},
		{All: true, Context: "A"},
		{All: true, Object: "A.Customer"},
		{Context: "A", Type: "schema:Person"},
	} {
		_, err := runSchemaSuggest(context.Background(), Deps{}, in)
		require.Error(t, err, "%+v", in)
		assert.Equal(t, contract.ExitUsage, contract.ExitCode(err), "%+v", in)
		assert.Equal(t, model.CodeBadValue, contract.ProblemsOf(err)[0].Code, "%+v", in)
	}
}
