package gen

// CEL to the eval target's expression nodes. A rule or constraint is
// type-checked by CEL itself (internal/expr's Checker, validate's
// environment) and its checked AST lowered node by node, each call by its
// overload IDs, which the Go runtime's table (evalrt.Overloads) must
// implement. Whatever does not lower exactly makes the whole expression
// unsupported, with a reason: exact or refused, never approximate
// (docs/generation.md, eval).

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
)

// evalLowering is one expression's lowering.
type evalLowering struct {
	a    *ast.AST
	refs map[int64]*ast.ReferenceInfo
	why  string
}

var (
	evalSupported = func() map[string]bool {
		m := map[string]bool{}
		for _, id := range evalrt.Overloads() {
			m[id] = true
		}
		return m
	}()
	evalSpecial = func() map[string]bool {
		m := map[string]bool{}
		for _, fn := range evalrt.Special() {
			m[fn] = true
		}
		return m
	}()
)

// lowerEval lowers a checked expression: its root node, or why it is
// unsupported.
func lowerEval(a *ast.AST) (*evalrt.Node, string) {
	l := &evalLowering{a: a, refs: a.ReferenceMap()}
	n := l.lower(a.Expr(), 0)
	if l.why != "" {
		return nil, l.why
	}
	return n, ""
}

func (l *evalLowering) refuse(why string) *evalrt.Node {
	if l.why == "" {
		l.why = why
	}
	return &evalrt.Node{K: "unsupported", Why: why}
}

func (l *evalLowering) lower(e ast.Expr, depth int) *evalrt.Node {
	if l.why != "" {
		return &evalrt.Node{K: "unsupported", Why: l.why}
	}
	if depth > evalrt.MaxDepth {
		return l.refuse(fmt.Sprintf("it nests more than %d levels", evalrt.MaxDepth))
	}
	if why := evalTypeRefused(l.a.GetType(e.ID())); why != "" {
		return l.refuse(why)
	}
	switch e.Kind() {
	case ast.LiteralKind:
		return l.literal(e)
	case ast.IdentKind:
		r := l.refs[e.ID()]
		if r != nil && r.Value != nil {
			return l.refuse("it names a constant")
		}
		if evalReadsDyn(l.a.GetType(e.ID())) {
			return l.refuse("it reads a value whose type does not resolve (dyn)")
		}
		name := e.AsIdent()
		if r != nil && r.Name != "" {
			name = r.Name
		}
		return &evalrt.Node{K: "var", Name: name}
	case ast.SelectKind:
		if _, qualified := l.refs[e.ID()]; qualified {
			return l.refuse("it names a qualified identifier")
		}
		sel := e.AsSelect()
		if !sel.IsTestOnly() && evalReadsDyn(l.a.GetType(e.ID())) {
			return l.refuse("it reads a value whose type does not resolve (dyn)")
		}
		return &evalrt.Node{K: "sel", Name: sel.FieldName(), Test: sel.IsTestOnly(), X: l.lower(sel.Operand(), depth+1)}
	case ast.CallKind:
		return l.call(e, depth)
	case ast.ListKind:
		ls := e.AsList()
		if len(ls.OptionalIndices()) > 0 {
			return l.refuse("optional list elements")
		}
		n := &evalrt.Node{K: "list"}
		for _, x := range ls.Elements() {
			n.Args = append(n.Args, l.lower(x, depth+1))
		}
		return n
	case ast.MapKind:
		t := l.a.GetType(e.ID())
		if t == nil || len(t.Parameters()) != 2 || !evalKeyType(t.Parameters()[0]) {
			return l.refuse("a map literal whose keys are not all strings, ints, uints or bools")
		}
		n := &evalrt.Node{K: "map"}
		for _, en := range e.AsMap().Entries() {
			me := en.AsMapEntry()
			if me.IsOptional() {
				return l.refuse("optional map entries")
			}
			n.Keys = append(n.Keys, l.lower(me.Key(), depth+1))
			n.Args = append(n.Args, l.lower(me.Value(), depth+1))
		}
		return n
	case ast.StructKind:
		return l.refuse("an object built in the expression")
	case ast.ComprehensionKind:
		return l.comprehension(e, depth)
	}
	return l.refuse("an expression of an unknown kind")
}

func (l *evalLowering) literal(e ast.Expr) *evalrt.Node {
	raw := func(v any) json.RawMessage {
		b, _ := json.Marshal(v)
		return b
	}
	switch v := e.AsLiteral().(type) {
	case types.Null:
		return &evalrt.Node{K: "lit", T: "null"}
	case types.Bool:
		return &evalrt.Node{K: "lit", T: "bool", V: raw(bool(v))}
	case types.Int:
		return &evalrt.Node{K: "lit", T: "int", V: raw(strconv.FormatInt(int64(v), 10))}
	case types.Uint:
		return &evalrt.Node{K: "lit", T: "uint", V: raw(strconv.FormatUint(uint64(v), 10))}
	case types.Double:
		return &evalrt.Node{K: "lit", T: "double", V: evalDouble(float64(v))}
	case types.String:
		return &evalrt.Node{K: "lit", T: "string", V: raw(string(v))}
	}
	if d, ok := expr.DecimalLiteral(e.AsLiteral()); ok {
		return &evalrt.Node{K: "lit", T: "decimal", V: raw(d.String())}
	}
	return l.refuse("a literal of a type the evaluator does not support (bytes)")
}

// evalDouble writes a double exactly: its shortest text as a JSON
// number, or "NaN", "+Inf", "-Inf".
func evalDouble(f float64) json.RawMessage {
	switch {
	case math.IsNaN(f):
		return json.RawMessage(`"NaN"`)
	case math.IsInf(f, 1):
		return json.RawMessage(`"+Inf"`)
	case math.IsInf(f, -1):
		return json.RawMessage(`"-Inf"`)
	}
	return json.RawMessage(strconv.FormatFloat(f, 'g', -1, 64))
}

func (l *evalLowering) call(e ast.Expr, depth int) *evalrt.Node {
	c := e.AsCall()
	fn := c.FunctionName()
	var args []ast.Expr
	if c.IsMemberFunction() {
		args = append(args, c.Target())
	}
	args = append(args, c.Args()...)
	n := &evalrt.Node{K: "call", Fn: fn, Member: c.IsMemberFunction()}
	if evalSpecial[fn] {
		if fn == operators.Index {
			if why := l.indexRefused(args); why != "" {
				return l.refuse(why)
			}
		}
	} else {
		r := l.refs[e.ID()]
		if r == nil || len(r.OverloadIDs) == 0 {
			return l.refuse(fmt.Sprintf("the call of %s names no overload", fn))
		}
		if why := evalOverloadReason(fn, r.OverloadIDs); why != "" {
			return l.refuse(why)
		}
		n.Ov = slices.Clone(r.OverloadIDs)
		if slices.ContainsFunc(n.Ov, evalrt.ZonedGetter) {
			z, why := evalZoneArg(n.Ov, args)
			if why != "" {
				return l.refuse(why)
			}
			n.Zone = z
		}
		if fn == "matches" {
			re, why := evalRegex(args)
			if why != "" {
				return l.refuse(why)
			}
			n.Re = re
		}
	}
	for _, x := range args {
		n.Args = append(n.Args, l.lower(x, depth+1))
	}
	return n
}

// indexRefused refuses an index whose operand is not a list or a map, or
// whose index is not of the list's or map's own key type: a dynamic
// index (cel-go converts doubles and uints) is not lowered.
func (l *evalLowering) indexRefused(args []ast.Expr) string {
	if len(args) != 2 {
		return "an index with other than two arguments"
	}
	ot, it := l.a.GetType(args[0].ID()), l.a.GetType(args[1].ID())
	if ot == nil || it == nil {
		return "an index of an unknown type"
	}
	switch ot.Kind() {
	case types.ListKind:
		if it.IsExactType(types.IntType) {
			return ""
		}
	case types.MapKind:
		if k := ot.Parameters()[0]; evalKeyType(k) && it.IsExactType(k) {
			return ""
		}
	}
	return "an index of a dynamic type"
}

func evalKeyType(t *types.Type) bool {
	return t.IsExactType(types.StringType) || t.IsExactType(types.IntType) || t.IsExactType(types.UintType) || t.IsExactType(types.BoolType)
}

// evalOverloadReason says why a call is not supported ("" when every
// overload it names is): the family of the overloads the runtime lacks
// when there is one candidate, or several all of one family; when the
// checker left several candidates (an argument of type dyn) and some are
// supported or they are of several families, the dyn argument, naming
// the overloads it could dispatch to that the runtime lacks.
func evalOverloadReason(fn string, ids []string) string {
	var missing []string
	families := map[string]bool{}
	for _, id := range ids {
		if !evalSupported[id] {
			missing = append(missing, id)
			families[evalOverloadFamily(fn, id)] = true
		}
	}
	if len(missing) == 0 {
		return ""
	}
	if len(ids) > 1 && (len(missing) < len(ids) || len(families) > 1) {
		return fmt.Sprintf("%s of a dyn value, which could need overloads the evaluator lacks (%s)", fn, strings.Join(missing, ", "))
	}
	if why := evalOverloadFamily(fn, missing[0]); why != "" {
		return why
	}
	return fmt.Sprintf("%s (overload %s) is not supported yet", fn, missing[0])
}

// evalOverloadFamily is the reason an overload of a family the evaluator
// does not support yet gives, or "": decimals, timestamps and durations
// (cel-go names some by their protobuf types, google.protobuf.Timestamp
// and Duration), bytes, type().
func evalOverloadFamily(fn, id string) string {
	low := strings.ToLower(id)
	switch {
	case strings.HasPrefix(fn, "decimals.") || strings.Contains(low, "decimal"):
		return "decimal functions are not supported yet"
	case strings.Contains(low, "timestamp") || strings.Contains(low, "duration") || strings.HasPrefix(fn, "get"):
		return "timestamp and duration functions are not supported yet"
	case strings.Contains(low, "bytes"):
		return "bytes are not supported"
	case fn == "type":
		return "type() is not supported"
	}
	return ""
}

// evalTypeRefused says why a node of type t is not lowered: a decimal, a
// timestamp, a duration, bytes, a type or an optional, at any depth of a
// list or map type ("" when it lowers).
func evalTypeRefused(t *types.Type) string {
	return evalTypeRefusedAt(t, 0)
}

func evalTypeRefusedAt(t *types.Type, depth int) string {
	if t == nil {
		return "an expression of no known type"
	}
	if depth > evalrt.MaxDepth {
		return "a type that nests too deeply"
	}
	if t.IsExactType(expr.DecimalType) {
		return ""
	}
	switch t.Kind() {
	case types.BoolKind, types.IntKind, types.UintKind, types.DoubleKind, types.StringKind, types.NullTypeKind,
		types.DynKind, types.StructKind:
		return ""
	case types.ListKind, types.MapKind:
		for _, p := range t.Parameters() {
			if why := evalTypeRefusedAt(p, depth+1); why != "" {
				return why
			}
		}
		return ""
	case types.TimestampKind, types.DurationKind:
		return ""
	case types.BytesKind:
		return "bytes are not supported"
	case types.TypeKind:
		return "type values are not supported"
	}
	return fmt.Sprintf("values of type %s are not supported", t)
}

// evalReadsDyn reports whether a variable or field of type t is or holds
// dyn: a value of a type that does not resolve, which could hold
// anything at run time (expr's readsDyn).
func evalReadsDyn(t *types.Type) bool {
	if t == nil {
		return true
	}
	if t.IsExactType(types.DynType) {
		return true
	}
	return slices.ContainsFunc(t.Parameters(), evalReadsDyn)
}
