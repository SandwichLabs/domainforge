package model

// Traces: why a rule (or guard, or field constraint) gave its result, as
// the values its sub-expressions had (docs/project-behaviour.md, Why a
// rule failed: traces). A trace is a second evaluation by the engine; the
// result always comes from Evaluate, never from the trace.

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// Limits on traces.
const (
	// MaxTraceNodes is the most nodes one trace lists.
	MaxTraceNodes = 256
	// MaxTraceBytes bounds one trace's text, values and errors.
	MaxTraceBytes = 32 << 10
	// MaxTraceOutput bounds every trace of one output (as JSON).
	MaxTraceOutput = 256 << 10
	// MaxTraceText is the most code points of a node's text.
	MaxTraceText = 120
	// MaxTraceWhy is the most why clauses, and MaxTraceWhyText the most
	// code points of one.
	MaxTraceWhy     = 3
	MaxTraceWhyText = 160
)

// Node states.
const (
	TraceValue   = "value"
	TraceError   = "error"
	TraceSkipped = "skipped"
)

// What cut a trace (Trace.Truncated).
const (
	TraceCutNodes = "nodes"
	TraceCutBytes = "bytes"
)

// Why a trace was left out (Trace.Omitted).
const (
	TraceOmittedEngine    = "the expression engine gives no trace"
	TraceOmittedDisagreed = "the trace's run disagreed with the result"
	TraceOmittedOutput    = "the output's trace budget is spent"
	TraceOmittedTime      = "the time budget ran out"
	TraceOmittedBind      = "the payload did not bind: "
	TraceOmittedErred     = "the evaluation erred in the trace run: "
)

// Trace is the values an expression's sub-expressions had in one
// evaluation, as a flat list (MCP output schemas cannot nest).
type Trace struct {
	Source    string      `json:"source,omitempty" jsonschema:"the expression the spans index (for a field's constraints, the checked text !has(self.f) || (…))"`
	Nodes     []TraceNode `json:"nodes,omitempty" jsonschema:"the sub-expressions in source order (pre-order): id from 1, parent 0 for the root"`
	Why       []string    `json:"why,omitempty" jsonschema:"at most 3 one-line clauses naming what decided the result"`
	Truncated string      `json:"truncated,omitempty" jsonschema:"the cap that cut the nodes: nodes (256) or bytes (32 KiB); the decided nodes are kept first"`
	Omitted   string      `json:"omitted,omitempty" jsonschema:"set, instead of nodes, when no trace was made: why"`
}

// TraceNode is one sub-expression of a trace.
type TraceNode struct {
	ID     int    `json:"id" jsonschema:"the node's number, from 1 in pre-order"`
	Parent int    `json:"parent" jsonschema:"the parent node's id; 0 for the root"`
	Depth  int    `json:"depth" jsonschema:"0 at the root"`
	Start  int    `json:"start" jsonschema:"where its text starts in source, in code points"`
	End    int    `json:"end" jsonschema:"where its text ends in source (exclusive), in code points"`
	Text   string `json:"text" jsonschema:"its text in source, at most 120 code points"`
	// TextLine is the text on one line, for people: whitespace outside
	// string literals collapsed, line breaks in them escaped; not part
	// of the JSON (in process, text_line: the playground's x).
	TextLine string `json:"-" inproc:"text_line"`
	// TextCut marks a text cut in the middle.
	TextCut bool   `json:"text_cut,omitempty" jsonschema:"the text is cut in the middle (…)"`
	Op      string `json:"op,omitempty" jsonschema:"the operator or function as written: &&, >=, size, all, has, literal, [], ?:, in; absent for a field read"`
	State   string `json:"state" jsonschema:"value, error (it could not be evaluated) or skipped (a branch of &&, || or ?: the evaluation did not need; its inside is not listed)"`
	// Value is set when State is value: its JSON (a json.RawMessage), in a
	// pointer so a null is kept.
	Value *any `json:"value,omitempty" jsonschema:"its value, as a payload writes it (a decimal or timestamp as text, a duration as 1h30m); NaN, +Inf, -Inf as text"`
	// ValueCut marks a value over MaxSimValue bytes, cut.
	ValueCut bool   `json:"truncated,omitempty" jsonschema:"the value was over 256 bytes of JSON and is shown cut, as text"`
	Opaque   bool   `json:"opaque,omitempty" jsonschema:"the value has no payload form (bytes, a type) and is shown as <its CEL type>"`
	Error    string `json:"error,omitempty" jsonschema:"with state error: the error"`
	Decided  bool   `json:"decided" jsonschema:"the node determined the result"`
	// Shown is the value as people read it (a decimal as 7.5, not "7.5"),
	// for text output; it is not part of the JSON (in process, shown: the
	// playground's x).
	Shown string `json:"-" inproc:"shown"`
}

// Tracer is the part of an Expression that can trace an evaluation. An
// engine without it gives no traces.
type Tracer interface {
	// Trace evaluates the expression on bound values (Check.Bind) with
	// the same limits as Eval, recording each sub-expression's value. An
	// evaluation error is the root's state, not an error; err is a trace
	// that could not be made at all.
	Trace(ctx context.Context, vars map[string]any) (*Trace, error)
}

// TraceResult traces e on vars and checks the trace against res, the
// result Evaluate gave on the same vars: a trace whose root gives another
// class of result (pass, fail, error) is left out. It never changes res.
// ctx is the traces' own budget: once it is done, traces are left out.
func TraceResult(ctx context.Context, e *Check, vars map[string]any, res TestResult) *Trace {
	if ctx.Err() != nil {
		return &Trace{Omitted: TraceOmittedTime}
	}
	tr, ok := e.e.(Tracer)
	if !ok {
		return &Trace{Omitted: TraceOmittedEngine}
	}
	bound, err := e.Bind(vars)
	if err != nil {
		return &Trace{Omitted: TraceOmittedBind + whyText(err.Error())}
	}
	t, err := tr.Trace(ctx, bound)
	switch {
	case ctx.Err() != nil && (err != nil || traceClass(t) != res.Result):
		return &Trace{Omitted: TraceOmittedTime}
	case err != nil:
		return &Trace{Omitted: TraceOmittedErred + whyText(err.Error())}
	case traceClass(t) != res.Result:
		return &Trace{Omitted: TraceOmittedDisagreed}
	}
	return t
}

// traceClass is the result a trace's root gives: pass, fail or error.
func traceClass(t *Trace) string {
	if t == nil || len(t.Nodes) == 0 {
		return ""
	}
	root := t.Nodes[0]
	if root.State != TraceValue || root.Value == nil {
		return ResultError
	}
	if raw, ok := (*root.Value).(json.RawMessage); ok {
		switch string(raw) {
		case "true":
			return ResultPass
		case "false":
			return ResultFail
		}
	}
	return ResultError
}

// whyText is an error's text for a trace: its white space collapsed to
// single spaces, at most MaxTraceWhyText code points.
func whyText(s string) string {
	return textsafe.ClipRunes(strings.Join(strings.Fields(s), " "), MaxTraceWhyText)
}

// WhyClause is the trace's why as one clause for a message, "" when it has
// none.
func (t *Trace) WhyClause() string {
	if t == nil || len(t.Why) == 0 {
		return ""
	}
	return strings.Join(t.Why, "; ")
}
