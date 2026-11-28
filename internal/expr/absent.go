package expr

// Absent-field errors: an evaluation that ended reading a declared
// top-level field the variables leave out (docs/project-behaviour.md, A
// rule on an object). cel-go labels an error with the expression ID of
// the node it arose at; a chain of selections and indexes is fused into
// one attribute labelled at its outermost node, with the same message
// whether its root or a deeper key is missing, so the chain is mapped to
// its root field (and an index's own attribute arguments), and the
// error is an absent-field error when such a root is absent.

import (
	"errors"
	"strings"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// absentRoot is a top-level field a read's chain starts at: by name, or
// as self.field.
type absentRoot struct {
	field   string
	viaSelf bool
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

// chain is e's root fields when e is a read chain: an identifier, a
// selection, an index or a fused conditional.
func (w rootWalk) chain(e ast.Expr, shadow map[string]bool) []absentRoot {
	switch e.Kind() {
	case ast.IdentKind:
		name := e.AsIdent()
		if _, declared := w.vars[name]; declared && !shadow[name] && name != model.VarSelf {
			return []absentRoot{{field: name}}
		}
	case ast.SelectKind:
		sel := e.AsSelect()
		op := sel.Operand()
		if op.Kind() != ast.IdentKind || op.AsIdent() != model.VarSelf || shadow[model.VarSelf] {
			return w.chain(op, shadow)
		}
		if _, declared := w.vars[model.VarSelf]; declared && !sel.IsTestOnly() {
			return []absentRoot{{field: sel.FieldName(), viaSelf: true}}
		}
	case ast.CallKind:
		call := e.AsCall()
		fn, args := call.FunctionName(), call.Args()
		if (fn == operators.Index && len(args) == 2) || (fn == operators.Conditional && len(args) == 3) {
			// cel-go fuses c ? a : b into a conditional attribute,
			// labelled at the call: any of its parts may be the read.
			var out []absentRoot
			for _, arg := range args {
				out = append(out, w.chain(arg, shadow)...)
			}
			return out
		}
	}
	return nil
}

// visit records every read chain under e.
func (w rootWalk) visit(e ast.Expr, shadow map[string]bool) {
	if roots := w.chain(e, shadow); len(roots) > 0 {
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
// at a read chain whose root field vars leave out, and its message names
// that field as missing (a fused conditional holds several reads, of
// which only the one that erred is the cause), else err.
func (c *compiled) absentField(celErr, err error, vars map[string]any) error {
	var e *types.Err
	if !errors.As(celErr, &e) {
		return err
	}
	msg := e.Error()
	for _, r := range c.roots[e.NodeID()] {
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
