package tlacheck

import (
	"slices"
	"strconv"
	"strings"
)

// Values, with TLC's semantics:
//   - integers are TLC's 32 bits: a result past them is an error;
//   - records and sequences are functions: a function on 1..n is a Tuple,
//     one on a set of strings a Record, any other a Fcn, and the empty
//     function is the empty Tuple, so equal values have one form;
//   - sets are kept sorted in one canonical order once normalised, and the
//     sets TLA+ writes lazily ([S -> T], [a : S], Seq(S), Int, filters,
//     unions) answer membership without enumerating;
//   - values of different kinds compared with = are an error, as in TLC,
//     except model values, which equal only themselves.

// Value is a TLA+ value.
type Value interface {
	vkind() vkind
}

type vkind uint8

const (
	kBool vkind = iota
	kInt
	kStr
	kModel
	kFcn
	kSet
	kOp // an operator argument (LAMBDA): no value of TLA+, never in a state
)

type Bool bool
type Int int64
type Str string

// Model is a model value from the .cfg (a constant set to a name).
type Model string

// Tuple is a function on 1..n, n >= 0 (a sequence; the empty function).
type Tuple []Value

// Record is a function on a non-empty set of strings, its names sorted.
type Record struct {
	Names []string
	Vals  []Value
}

// Fcn is any other function with a finite, non-empty domain, sorted.
type Fcn struct {
	Dom  []Value
	Vals []Value
}

func (Bool) vkind() vkind    { return kBool }
func (Int) vkind() vkind     { return kInt }
func (Str) vkind() vkind     { return kStr }
func (Model) vkind() vkind   { return kModel }
func (Tuple) vkind() vkind   { return kFcn }
func (*Record) vkind() vkind { return kFcn }
func (*Fcn) vkind() vkind    { return kFcn }

const (
	minInt = -1 << 31
	maxInt = 1<<31 - 1
)

func checkInt(n int64) Int {
	if n < minInt || n > maxInt {
		throw(CodeOverflow, "the integer %d is past TLC's 32 bits (-2147483648 to 2147483647)", n)
	}
	return Int(n)
}

// evalPanic carries an evaluation error up to the run, which says where.
type evalPanic struct{ err *Error }

func throw(code, format string, args ...any) {
	panic(evalPanic{errf(code, format, args...)})
}

func kindName(v Value) string {
	switch v := v.(type) {
	case Bool:
		return "boolean"
	case Int:
		return "integer"
	case Str:
		return "string"
	case Model:
		return "model value"
	case Tuple:
		return "sequence"
	case *Record:
		return "record"
	case *Fcn:
		return "function"
	case *opValue:
		return "operator"
	default:
		_ = v
		return "set"
	}
}

// mkFcn makes the canonical function on dom (sorted and unique) to vals.
func mkFcn(dom, vals []Value) Value {
	if len(dom) == 0 {
		return Tuple{}
	}
	seq := true
	strs := true
	for i, d := range dom {
		if n, ok := d.(Int); !ok || int(n) != i+1 {
			seq = false
		}
		if _, ok := d.(Str); !ok {
			strs = false
		}
		if !seq && !strs {
			break
		}
	}
	switch {
	case seq:
		return Tuple(vals)
	case strs:
		names := make([]string, len(dom))
		for i, d := range dom {
			s, _ := d.(Str)
			names[i] = string(s)
		}
		return &Record{Names: names, Vals: vals}
	}
	return &Fcn{Dom: dom, Vals: vals}
}

// mkRecord makes a record from names in any order.
func mkRecord(names []string, vals []Value) *Record {
	idx := make([]int, len(names))
	for i := range idx {
		idx[i] = i
	}
	slices.SortFunc(idx, func(a, b int) int { return strings.Compare(names[a], names[b]) })
	r := &Record{Names: make([]string, len(names)), Vals: make([]Value, len(names))}
	for i, j := range idx {
		r.Names[i] = names[j]
		r.Vals[i] = vals[j]
	}
	return r
}

func (r *Record) field(name string) (Value, bool) {
	i, ok := slices.BinarySearch(r.Names, name)
	if !ok {
		return nil, false
	}
	return r.Vals[i], true
}

// fcnDomain returns a function's domain, sorted.
func fcnDomain(f Value) []Value {
	switch f := f.(type) {
	case Tuple:
		d := make([]Value, len(f))
		for i := range f {
			d[i] = Int(i + 1)
		}
		return d
	case *Record:
		d := make([]Value, len(f.Names))
		for i, n := range f.Names {
			d[i] = Str(n)
		}
		return d
	case *Fcn:
		return f.Dom
	}
	throw(CodeEval, "DOMAIN of a %s, which is no function", kindName(f))
	return nil
}

func fcnVals(f Value) []Value {
	switch f := f.(type) {
	case Tuple:
		return f
	case *Record:
		return f.Vals
	case *Fcn:
		return f.Vals
	}
	return nil
}

// apply is f[x]; ok is false when x is not in f's domain.
func apply(f, x Value) (Value, bool) {
	switch f := f.(type) {
	case Tuple:
		n, ok := x.(Int)
		if !ok || n < 1 || int64(n) > int64(len(f)) {
			return nil, false
		}
		return f[n-1], true
	case *Record:
		s, ok := x.(Str)
		if !ok {
			return nil, false
		}
		return f.field(string(s))
	case *Fcn:
		i, ok := slices.BinarySearchFunc(f.Dom, x, compare)
		if !ok {
			return nil, false
		}
		return f.Vals[i], true
	}
	throw(CodeEval, "a %s applied to an argument, as if it were a function", kindName(f))
	return nil, false
}

// rank orders the kinds for the canonical order of sets.
func rank(v Value) int {
	switch v.(type) {
	case Bool:
		return 0
	case Int:
		return 1
	case Str:
		return 2
	case Model:
		return 3
	case Tuple:
		return 4
	case *Record:
		return 5
	case *Fcn:
		return 6
	case *opValue:
		return 8
	}
	return 7 // a set
}

// comparable says whether TLC compares a and b with = without an error.
func comparableKinds(a, b Value) bool {
	ka, kb := a.vkind(), b.vkind()
	if ka == kModel || kb == kModel {
		return true
	}
	return ka == kb && ka != kOp
}

// equal is TLA+'s = with TLC's errors on values of different kinds.
func equal(a, b Value) bool {
	if !comparableKinds(a, b) {
		throw(CodeEval, "= of a %s (%s) and a %s (%s): TLC compares values of one kind only",
			kindName(a), short(a), kindName(b), short(b))
	}
	switch a.(type) {
	case Bool, Int, Str, Model:
		return a == b
	}
	if a.vkind() == kSet {
		return setEqual(a, b)
	}
	return compare(a, b) == 0
}

// compare is the canonical total order: by kind, then by value.
func compare(a, b Value) int {
	ra, rb := rank(a), rank(b)
	if ra != rb {
		return ra - rb
	}
	switch a := a.(type) {
	case Bool:
		bb, _ := b.(Bool)
		return cmpBool(bool(a), bool(bb))
	case Int:
		bb, _ := b.(Int)
		return cmpInt(int64(a), int64(bb))
	case Str:
		bb, _ := b.(Str)
		return strings.Compare(string(a), string(bb))
	case Model:
		bb, _ := b.(Model)
		return strings.Compare(string(a), string(bb))
	case Tuple:
		bb, _ := b.(Tuple)
		return compareLists(a, bb)
	case *Record:
		bb, _ := b.(*Record)
		if len(a.Names) != len(bb.Names) {
			return len(a.Names) - len(bb.Names)
		}
		if c := slices.Compare(a.Names, bb.Names); c != 0 {
			return c
		}
		return compareLists(a.Vals, bb.Vals)
	case *Fcn:
		bb, _ := b.(*Fcn)
		if c := compareLists(a.Dom, bb.Dom); c != 0 {
			return c
		}
		return compareLists(a.Vals, bb.Vals)
	case *opValue:
		throw(CodeEval, "an operator compared as a value")
	}
	return compareLists(normal(a), normal(b))
}

func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	}
	return 1
}

func cmpInt(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// compareLists orders by length, then element by element.
func compareLists(a, b []Value) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	for i := range a {
		if c := compare(a[i], b[i]); c != 0 {
			return c
		}
	}
	return 0
}

// sortUnique sorts vs in the canonical order and drops duplicates, in place.
func sortUnique(vs []Value) []Value {
	if len(vs) < 2 {
		return vs
	}
	slices.SortFunc(vs, compare)
	out := vs[:1]
	for _, v := range vs[1:] {
		if compare(out[len(out)-1], v) != 0 {
			out = append(out, v)
		}
	}
	return out
}

// short prints a value for a message, cut to a line.
func short(v Value) string {
	s := Format(v)
	if len(s) > 120 {
		s = s[:117] + "..."
	}
	return s
}

// Format prints a value as TLC does: TRUE, 3, "a", <<1, 2>>, [a |-> 1],
// {1, 2}, (1 :> "a" @@ 2 :> "b").
func Format(v Value) string {
	var b strings.Builder
	format(&b, v, 0)
	return b.String()
}

func format(b *strings.Builder, v Value, depth int) {
	if depth > 64 || b.Len() > 1<<16 {
		b.WriteString("...")
		return
	}
	switch v := v.(type) {
	case Bool:
		if v {
			b.WriteString("TRUE")
		} else {
			b.WriteString("FALSE")
		}
	case Int:
		b.WriteString(strconv.FormatInt(int64(v), 10))
	case Str:
		b.WriteString(strconv.Quote(string(v)))
	case Model:
		b.WriteString(string(v))
	case Tuple:
		formatList(b, "<<", ">>", v, depth)
	case *Record:
		b.WriteString("[")
		for i, n := range v.Names {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString(n)
			b.WriteString(" |-> ")
			format(b, v.Vals[i], depth+1)
		}
		b.WriteString("]")
	case *Fcn:
		b.WriteString("(")
		for i, d := range v.Dom {
			if i > 0 {
				b.WriteString(" @@ ")
			}
			format(b, d, depth+1)
			b.WriteString(" :> ")
			format(b, v.Vals[i], depth+1)
		}
		b.WriteString(")")
	case *opValue, *letSlot:
		b.WriteString("<operator>")
	case setValue:
		if !v.finite() {
			b.WriteString(v.describe())
			return
		}
		formatList(b, "{", "}", v.normal(), depth)
	}
}

func formatList(b *strings.Builder, open, end string, vs []Value, depth int) {
	b.WriteString(open)
	for i, e := range vs {
		if i > 0 {
			b.WriteString(", ")
		}
		format(b, e, depth+1)
	}
	b.WriteString(end)
}
