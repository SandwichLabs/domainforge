package model

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// countEngine counts the compiles that reach the engine; "bad" does not
// type-check. It is safe for concurrent use.
type countEngine struct{ n *atomic.Int64 }

func (e countEngine) NewScope(map[string][]ExprField) (ExprScope, error) { return e, nil }
func (e countEngine) Compile(_ []ExprVar, src string) (Expression, []ExprIssue) {
	e.n.Add(1)
	if src == "bad" {
		return nil, []ExprIssue{{Message: "bad does not type-check", Line: 1, Column: 1}}
	}
	return countExpr{src}, nil
}

type countExpr struct{ src string }

func (countExpr) Fields() []string                                   { return nil }
func (countExpr) Deep() bool                                         { return false }
func (countExpr) Eval(context.Context, map[string]any) (bool, error) { return true, nil }

func countScope(t *testing.T) (*Scope, *atomic.Int64) {
	t.Helper()
	n := &atomic.Int64{}
	sc, err := NewScopeFor(countEngine{n}, map[string][]ExprField{"C.O": {{Name: "a", Type: ExprType{Kind: ExprInt}}}})
	require.NoError(t, err)
	return sc, n
}

// One text over one set of types compiles once per scope, whichever call
// asks: the same *Check, or the same issues (a copy each time, so a
// caller's edit cannot reach the memo).
func TestScopeCompile_Memoised(t *testing.T) {
	sc, n := countScope(t)
	vars := []ExprVar{{Name: "a", Type: ExprType{Kind: ExprInt}}}
	c1, iss := sc.Compile(vars, "a > 1")
	require.Empty(t, iss)
	c2, _ := sc.Compile([]ExprVar{{Name: "a", Type: ExprType{Kind: ExprInt}}}, "a > 1")
	assert.Same(t, c1, c2)
	assert.EqualValues(t, 1, n.Load())

	_, bad := sc.Compile(vars, "bad")
	require.Len(t, bad, 1)
	bad[0].Message = "edited"
	c, again := sc.Compile(vars, "bad")
	assert.Nil(t, c)
	assert.Equal(t, "bad does not type-check", again[0].Message)
	assert.EqualValues(t, 2, n.Load(), "a failed compile is remembered too")

	// Other types, another variable name or another text: another entry.
	_, _ = sc.Compile([]ExprVar{{Name: "a", Type: ExprType{Kind: ExprDouble}}}, "a > 1")
	_, _ = sc.Compile([]ExprVar{{Name: "b", Type: ExprType{Kind: ExprInt}}}, "a > 1")
	_, _ = sc.Compile(vars, "a > 2")
	assert.EqualValues(t, 5, n.Load())
	// A second scope has its own memo.
	sc2, n2 := countScope(t)
	_, _ = sc2.Compile(vars, "a > 1")
	assert.EqualValues(t, 1, n2.Load())
}

// A decimal's scale and a date's mark change how a value converts (Bind),
// so they key the memo: a Check is never handed to a caller whose
// variables convert otherwise.
func TestScopeCompile_ScaleAndDateKeyTheMemo(t *testing.T) {
	sc, n := countScope(t)
	one, two := 1, 2
	dec := func(s *int) []ExprVar { return []ExprVar{{Name: "a", Type: ExprType{Kind: ExprDecimal, Scale: s}}} }
	c1, _ := sc.Compile(dec(&one), "a > 1")
	c2, _ := sc.Compile(dec(&two), "a > 1")
	c0, _ := sc.Compile(dec(nil), "a > 1")
	assert.NotSame(t, c1, c2)
	assert.NotSame(t, c1, c0)
	assert.EqualValues(t, 3, n.Load())
	_, err := c1.Bind(map[string]any{"a": "1.25"})
	require.Error(t, err, "scale 1 refuses two places")
	_, err = c2.Bind(map[string]any{"a": "1.25"})
	require.NoError(t, err)

	ts := func(date bool) []ExprVar {
		return []ExprVar{{Name: "a", Type: ExprType{Kind: ExprTimestamp, Date: date}}}
	}
	d1, _ := sc.Compile(ts(true), "a > 1")
	d2, _ := sc.Compile(ts(false), "a > 1")
	assert.NotSame(t, d1, d2)
	_, err = d1.Bind(map[string]any{"a": "2024-01-01T10:00:00Z"})
	require.Error(t, err, "a date is a UTC midnight")
	_, err = d2.Bind(map[string]any{"a": "2024-01-01T10:00:00Z"})
	require.NoError(t, err)
}

// The memo is bounded in entries and in bytes: past either it empties and
// refills (every compile still answers), and an entry over the byte bound
// alone is never kept.
func TestScopeCompile_Bounded(t *testing.T) {
	sc, n := countScope(t)
	vars := []ExprVar{{Name: "a", Type: ExprType{Kind: ExprInt}}}
	for i := range maxCompileEntries + 100 {
		c, iss := sc.Compile(vars, fmt.Sprintf("a > %d", i))
		require.Empty(t, iss)
		require.NotNil(t, c)
		entries, bytes := sc.compiled.len()
		require.LessOrEqual(t, entries, maxCompileEntries)
		require.LessOrEqual(t, bytes, maxCompileBytes)
	}
	entries, _ := sc.compiled.len()
	assert.Equal(t, 100, entries, "emptied once, at the bound, then refilled")
	assert.EqualValues(t, maxCompileEntries+100, n.Load())

	huge := strings.Repeat("x", maxCompileBytes)
	before, _ := sc.compiled.len()
	_, _ = sc.Compile(vars, huge)
	_, _ = sc.Compile(vars, huge)
	assert.EqualValues(t, maxCompileEntries+102, n.Load(), "never kept: compiled each time")
	after, bytes := sc.compiled.len()
	assert.LessOrEqual(t, after, before)
	assert.LessOrEqual(t, bytes, maxCompileBytes)
}

// Compile from many goroutines at once (run under -race): every caller
// gets a working Check, and each text is kept once.
func TestScopeCompile_Concurrent(t *testing.T) {
	sc, n := countScope(t)
	vars := []ExprVar{{Name: "a", Type: ExprType{Kind: ExprInt}}}
	var wg sync.WaitGroup
	for g := range 16 {
		wg.Go(func() {
			for i := range 50 {
				c, iss := sc.Compile(vars, fmt.Sprintf("a > %d", (g+i)%20))
				assert.Empty(t, iss)
				ok, err := c.Eval(context.Background(), map[string]any{"a": int64(i)})
				assert.NoError(t, err)
				assert.True(t, ok)
			}
		})
	}
	wg.Wait()
	entries, _ := sc.compiled.len()
	assert.Equal(t, 20, entries)
	assert.GreaterOrEqual(t, n.Load(), int64(20))
}
