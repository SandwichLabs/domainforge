package expr

// Absent-field errors: an evaluation that ended reading a declared
// top-level field the variables leave out (docs/project-behaviour.md, A
// rule on an object). cel-go labels an error with the expression ID of
// the node it arose at; a chain of selections and indexes is fused into
// one attribute labelled at its outermost node, with the same message
// whether its root or a deeper key is missing, so the chain is mapped to
// its root field (and an index's own attribute arguments), and the
// error is an absent-field error when such a root is absent. A fused
// conditional (c ? a : b) is labelled at the ?: whichever branch erred,
// so a branch's roots count only when the condition took that branch:
// the condition's value comes from a state-tracking run of the same
// program, made only then.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"
	"cel.dev/cel-go/common/types/ref"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// absentRoot is a top-level field a read's chain starts at: by name, or
// as self.field; when, the conditionals' branches it is read under.
type absentRoot struct {
	field   string
	viaSelf bool
	when    []condBranch
}

// condBranch is a branch of a fused conditional: the condition's node and
// the value that takes the branch.
type condBranch struct {
	cond int64
	want bool
}

// stateProgram is the same program tracking each node's value, built on
// first use (only an error under a fused conditional needs it).
type stateProgram struct {
	once sync.Once
	env  *cel.Env
	ast  *cel.Ast
	prg  cel.Program
	err  error
}

func (sp *stateProgram) values(ctx context.Context, vars map[string]any) interface {
	Value(int64) (any, bool)
} {
	sp.once.Do(func() {
		sp.prg, sp.err = sp.env.Program(sp.ast, append(programOptions(), cel.EvalOptions(cel.OptTrackState))...)
	})
	if sp.err != nil {
		return nil
	}
	_, det, _ := sp.prg.ContextEval(ctx, vars)
	if det == nil || det.State() == nil {
		return nil
	}
	return stateValues{det.State()}
}

type stateValues struct {
	st interface{ Value(int64) (ref.Val, bool) }
}

func (s stateValues) Value(id int64) (any, bool) {
	v, ok := s.st.Value(id)
	if !ok || v == nil {
		return nil, false
	}
	return v, true
}

// absentRoots maps each node of a read chain to its root fields, in the
// order they are evaluated (the root first, then each index's own reads).
// An identifier a comprehension binds (iteration or accumulator
// variable) is never a field there.
func absentRoots(a *ast.AST, vars map[string]model.ExprType) map[int64][]absentRoot {
	w := rootWalk{vars: vars, out: map[int64][]absentRoot{}}
	w.visit(a.Expr(), map[string]bool{})
	return w.out
}

type rootWalk struct {
	vars map[string]model.ExprType
	out  map[int64][]absentRoot
}

// chain is e's root fields when e is a read chain (an identifier, a
// selection, an index or a fused conditional), each read under when.
func (w rootWalk) chain(e ast.Expr, shadow map[string]bool, when []condBranch) []absentRoot {
	switch e.Kind() {
	case ast.IdentKind:
		name := e.AsIdent()
		if _, declared := w.vars[name]; declared && !shadow[name] && name != model.VarSelf {
			return []absentRoot{{field: name, when: when}}
		}
	case ast.SelectKind:
		sel := e.AsSelect()
		op := sel.Operand()
		if op.Kind() != ast.IdentKind || op.AsIdent() != model.VarSelf || shadow[model.VarSelf] {
			return w.chain(op, shadow, when)
		}
		if _, declared := w.vars[model.VarSelf]; declared && !sel.IsTestOnly() {
			return []absentRoot{{field: sel.FieldName(), viaSelf: true, when: when}}
		}
	case ast.CallKind:
		call := e.AsCall()
		fn, args := call.FunctionName(), call.Args()
		switch {
		case fn == operators.Index && len(args) == 2:
			return append(w.chain(args[0], shadow, when), w.chain(args[1], shadow, when)...)
		case fn == operators.Conditional && len(args) == 3:
			// cel-go fuses c ? a : b into a conditional attribute,
			// labelled at the call whichever part erred: a branch's
			// reads count only when the condition took it.
			cond := args[0].ID()
			out := w.chain(args[0], shadow, when)
			out = append(out, w.chain(args[1], shadow, slices.Concat(when, []condBranch{{cond, true}}))...)
			return append(out, w.chain(args[2], shadow, slices.Concat(when, []condBranch{{cond, false}}))...)
		}
	}
	return nil
}

// visit records every read chain under e.
func (w rootWalk) visit(e ast.Expr, shadow map[string]bool) {
	if roots := w.chain(e, shadow, nil); len(roots) > 0 {
		w.out[e.ID()] = roots
	}
	for _, child := range scopeChildren(e) {
		w.visit(child, shadow)
	}
	if e.Kind() == ast.ComprehensionKind {
		c := e.AsComprehension()
		inner := make(map[string]bool, len(shadow)+3)
		for k := range shadow {
			inner[k] = true
		}
		inner[c.IterVar()] = true
		if c.HasIterVar2() {
			inner[c.IterVar2()] = true
		}
		inner[c.AccuVar()] = true
		w.visit(c.LoopCondition(), inner)
		w.visit(c.LoopStep(), inner)
		w.visit(c.Result(), inner)
	}
}

// scopeChildren are e's subexpressions in e's own scope (a comprehension's
// range and start; its loop and result are in its variables' scope).
func scopeChildren(e ast.Expr) []ast.Expr {
	var out []ast.Expr
	switch e.Kind() {
	case ast.SelectKind:
		out = append(out, e.AsSelect().Operand())
	case ast.CallKind:
		call := e.AsCall()
		if call.IsMemberFunction() {
			out = append(out, call.Target())
		}
		out = append(out, call.Args()...)
	case ast.ListKind:
		out = append(out, e.AsList().Elements()...)
	case ast.MapKind:
		for _, en := range e.AsMap().Entries() {
			me := en.AsMapEntry()
			out = append(out, me.Key(), me.Value())
		}
	case ast.StructKind:
		for _, f := range e.AsStruct().Fields() {
			out = append(out, f.AsStructField().Value())
		}
	case ast.ComprehensionKind:
		c := e.AsComprehension()
		out = append(out, c.IterRange(), c.AccuInit())
	}
	return out
}

// absentField is err as a model.AbsentFieldError when cel-go labelled it
// at a read chain whose root field vars leave out, read under the
// branches the conditionals took, and its message names that field as
// missing, else err.
func (c *compiled) absentField(ctx context.Context, celErr, err error, vars map[string]any) error {
	var e *types.Err
	if !errors.As(celErr, &e) {
		return err
	}
	msg := e.Error()
	var state interface{ Value(int64) (any, bool) }
	stated := false
	for _, r := range c.roots[e.NodeID()] {
		if len(r.when) > 0 {
			if !stated {
				state, stated = c.state.values(ctx, vars), true
			}
			if !took(state, r.when) {
				continue
			}
		}
		if r.viaSelf {
			self, ok := vars[model.VarSelf].(map[string]any)
			if !ok {
				continue
			}
			if _, has := self[r.field]; !has && msg == "no such key: "+r.field {
				return &model.AbsentFieldError{Field: r.field, ViaSelf: true, Err: err}
			}
			continue
		}
		if _, has := vars[r.field]; !has && namesAttribute(msg, r.field) {
			return &model.AbsentFieldError{Field: r.field, Err: err}
		}
	}
	return err
}

// took reports whether the conditions in when took their branches: each
// condition's value is a bool equal to its want (unknown is not).
func took(state interface{ Value(int64) (any, bool) }, when []condBranch) bool {
	if state == nil {
		return false
	}
	for _, w := range when {
		v, ok := state.Value(w.cond)
		b, isBool := v.(types.Bool)
		if !ok || !isBool || bool(b) != w.want {
			return false
		}
	}
	return true
}

// namesAttribute reports whether msg is cel-go's missing-attribute error
// naming field: "no such attribute(s): f" (several are comma-separated).
func namesAttribute(msg, field string) bool {
	rest, ok := strings.CutPrefix(msg, "no such attribute(s): ")
	if !ok {
		return false
	}
	for _, name := range strings.Split(rest, ",") {
		if strings.TrimSpace(name) == field {
			return true
		}
	}
	return false
}
