package core

// rule test and rule report's trace (docs/project-behaviour.md, Why a rule
// failed: traces): after the verdicts, each result gets the values that
// decided it, under a budget of its own, so a trace never changes a
// verdict, an unchecked count or an exit code.

import (
	"context"
	"encoding/json"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// traceItem is one result to trace: the compiled check and the values it
// was evaluated on.
type traceItem struct {
	check *model.Check
	vars  map[string]any
	res   *model.TestResult
}

// traceResults attaches a trace to each item's result: the results that
// are not ok first (in the order given: model order, then case order),
// then the rest, so passing cases never spend the output's budget
// (MaxTraceOutput) before a failure. The budget counts each trace's JSON
// and, for a result that is not ok, the why its problem's message repeats;
// past it each result gets only the fixed stub (omitted: the budget is
// spent), so an output's traces and whys are at most MaxTraceOutput plus
// one stub per result. The traces get a time budget of their own
// (Deps.TraceBudget, else the rule budget again), from parent: never what
// is left of the verdicts'.
func traceResults(parent context.Context, d Deps, items []traceItem) {
	budget := d.TraceBudget
	if budget <= 0 {
		budget = d.RuleBudget
	}
	if budget <= 0 {
		budget = model.ValidateTimeout
	}
	ctx, cancel := context.WithTimeout(parent, budget)
	defer cancel()
	ordered := make([]traceItem, 0, len(items))
	for _, it := range items {
		if !it.res.OK {
			ordered = append(ordered, it)
		}
	}
	for _, it := range items {
		if it.res.OK {
			ordered = append(ordered, it)
		}
	}
	used, spent := 0, false
	for _, it := range ordered {
		if spent {
			it.res.Trace = &model.Trace{Omitted: model.TraceOmittedOutput}
			continue
		}
		tr := model.TraceResult(ctx, it.check, it.vars, *it.res)
		b, err := json.Marshal(tr)
		size := len(b)
		if !it.res.OK {
			size += len(tr.WhyClause()) // repeated in the problem's message
		}
		if err != nil || used+size > model.MaxTraceOutput {
			spent = true
			it.res.Trace = &model.Trace{Omitted: model.TraceOmittedOutput}
			continue
		}
		used += size
		it.res.Trace = tr
	}
}

// withWhy is a failed case's message with its trace's why clause.
func withWhy(msg string, t *model.Trace) string {
	if w := t.WhyClause(); w != "" {
		return msg + ": " + w
	}
	return msg
}
