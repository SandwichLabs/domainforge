package tlacheck

import (
	"fmt"
	"math/bits"
	"slices"
)

// setValue is a set: finite and normalised (SetVal), or lazy. A lazy set
// tests membership without enumerating, and is enumerated only when a
// value needs its elements (an \in that binds, equality, a fingerprint),
// with the caps the run sets (MaxSetSize).
type setValue interface {
	Value
	member(x Value) bool
	// raw returns the elements in any order, possibly with duplicates.
	raw() []Value
	// normal returns the elements sorted canonically, without duplicates.
	normal() []Value
	finite() bool
	describe() string
}

func asSet(v Value) setValue {
	s, ok := v.(setValue)
	if !ok {
		throw(CodeEval, "a %s (%s) where a set is expected", kindName(v), short(v))
	}
	return s
}

func normal(v Value) []Value { return asSet(v).normal() }

func finiteKnown(v Value) bool {
	s, ok := v.(setValue)
	return ok && s.finite()
}

// sizer is what a lazy set needs from the run: the cap on a set's size.
type sizer interface {
	checkSize(n int64, what string)
}

// SetVal is a finite set, its elements sorted and unique.
type SetVal struct {
	elems []Value
}

func newSet(elems []Value) *SetVal { return &SetVal{elems: sortUnique(elems)} }

func (*SetVal) vkind() vkind       { return kSet }
func (s *SetVal) raw() []Value     { return s.elems }
func (s *SetVal) normal() []Value  { return s.elems }
func (s *SetVal) finite() bool     { return true }
func (s *SetVal) describe() string { return Format(s) }
func (s *SetVal) member(x Value) bool {
	if n := len(s.elems); n > 0 {
		// TLC compares x with the elements, and values of different kinds
		// do not compare: the set's kinds are contiguous in its order.
		mustCompare(x, s.elems[0])
		mustCompare(x, s.elems[n-1])
	}
	_, ok := slices.BinarySearchFunc(s.elems, x, compare)
	return ok
}

// mustCompare is TLC's error on testing a value against one of another
// kind (a model value compares with anything, and equals only itself).
func mustCompare(x, e Value) {
	if !comparableKinds(x, e) {
		throw(CodeEval, "\\in of a %s (%s) in a set of %ss: TLC compares values of one kind only", kindName(x), short(x), kindName(e))
	}
}

// memberKind is TLC's error on testing a value of the wrong kind for a
// set of one kind (Int, 1..n, STRING, records, functions, sequences).
func memberKind(x Value, ok bool, set string) bool {
	if !ok {
		if _, model := x.(Model); model {
			return false
		}
		throw(CodeEval, "\\in of a %s (%s) in %s: TLC checks membership for values of the set's kind only", kindName(x), short(x), set)
	}
	return true
}

// Interval is lo..hi.
type Interval struct {
	lo, hi int64
	sz     sizer
}

func (*Interval) vkind() vkind   { return kSet }
func (s *Interval) finite() bool { return true }
func (s *Interval) describe() string {
	return fmt.Sprintf("%d..%d", s.lo, s.hi)
}
func (s *Interval) member(x Value) bool {
	n, ok := x.(Int)
	return memberKind(x, ok, s.describe()) && int64(n) >= s.lo && int64(n) <= s.hi
}
func (s *Interval) size() int64 {
	if s.hi < s.lo {
		return 0
	}
	return s.hi - s.lo + 1
}
func (s *Interval) raw() []Value { return s.normal() }
func (s *Interval) normal() []Value {
	n := s.size()
	s.sz.checkSize(n, s.describe())
	out := make([]Value, 0, n)
	for i := s.lo; i <= s.hi; i++ {
		out = append(out, Int(i))
	}
	return out
}

// InfSet is Int, Nat or STRING: membership only.
type InfSet struct {
	name string
}

func (*InfSet) vkind() vkind       { return kSet }
func (s *InfSet) finite() bool     { return false }
func (s *InfSet) describe() string { return s.name }
func (s *InfSet) member(x Value) bool {
	switch s.name {
	case "Int":
		_, ok := x.(Int)
		return memberKind(x, ok, s.name)
	case "Nat":
		n, ok := x.(Int)
		return memberKind(x, ok, s.name) && n >= 0
	}
	_, ok := x.(Str)
	return memberKind(x, ok, s.name)
}
func (s *InfSet) raw() []Value { return s.normal() }
func (s *InfSet) normal() []Value {
	throw(CodeEval, "the infinite set %s enumerated (only \\in tests membership in it)", s.name)
	return nil
}

// cached memoises a lazy set's normal form: lazy sets are immutable.
type cached struct {
	done  bool
	elems []Value
}

// RecordSet is [a : S, b : T], its names sorted.
type RecordSetV struct {
	names []string
	sets  []Value
	sz    sizer
	c     cached
}

func (*RecordSetV) vkind() vkind { return kSet }
func (s *RecordSetV) finite() bool {
	for _, t := range s.sets {
		if !finiteKnown(t) {
			return false
		}
	}
	return true
}
func (s *RecordSetV) describe() string {
	b := "["
	for i, n := range s.names {
		if i > 0 {
			b += ", "
		}
		b += n + " : " + asSet(s.sets[i]).describe()
	}
	return b + "]"
}
func (s *RecordSetV) member(x Value) bool {
	r, ok := x.(*Record)
	if !memberKind(x, ok, "a set of records") || !slices.Equal(r.Names, s.names) {
		return false
	}
	for i, v := range r.Vals {
		if !asSet(s.sets[i]).member(v) {
			return false
		}
	}
	return true
}
func (s *RecordSetV) raw() []Value { return s.normal() }
func (s *RecordSetV) normal() []Value {
	if s.c.done {
		return s.c.elems
	}
	choices := make([][]Value, len(s.sets))
	n := int64(1)
	for i, t := range s.sets {
		choices[i] = normal(t)
		n = mulCap(n, int64(len(choices[i])))
	}
	s.sz.checkSize(n, s.describe())
	out := make([]Value, 0, n)
	product(choices, func(vals []Value) {
		out = append(out, &Record{Names: s.names, Vals: slices.Clone(vals)})
	})
	// The product of sorted choices in name order is already sorted.
	s.c = cached{done: true, elems: sortUnique(out)}
	return s.c.elems
}

// mulCap multiplies without overflow, saturating.
func mulCap(a, b int64) int64 {
	hi, lo := bits.Mul64(uint64(a), uint64(b))
	if hi != 0 || lo > 1<<62 {
		return 1 << 62
	}
	return int64(lo)
}

// product calls f with every choice of one element per slot.
func product(choices [][]Value, f func([]Value)) {
	vals := make([]Value, len(choices))
	var rec func(i int)
	rec = func(i int) {
		if i == len(choices) {
			f(vals)
			return
		}
		for _, v := range choices[i] {
			vals[i] = v
			rec(i + 1)
		}
	}
	rec(0)
}

// FuncSetV is [S -> T].
type FuncSetV struct {
	dom, rng Value
	sz       sizer
	c        cached
}

func (*FuncSetV) vkind() vkind { return kSet }
func (s *FuncSetV) finite() bool {
	return finiteKnown(s.dom) && finiteKnown(s.rng)
}
func (s *FuncSetV) describe() string {
	return "[" + asSet(s.dom).describe() + " -> " + asSet(s.rng).describe() + "]"
}
func (s *FuncSetV) member(x Value) bool {
	if !memberKind(x, x.vkind() == kFcn, s.describe()) {
		return false
	}
	dom := fcnDomain(x)
	d := asSet(s.dom)
	if iv, ok := d.(*Interval); ok {
		if int64(len(dom)) != iv.size() {
			return false
		}
		for _, k := range dom {
			if !iv.member(k) {
				return false
			}
		}
	} else if !slices.EqualFunc(dom, d.normal(), func(a, b Value) bool { return compare(a, b) == 0 }) {
		return false
	}
	r := asSet(s.rng)
	for _, v := range fcnVals(x) {
		if !r.member(v) {
			return false
		}
	}
	return true
}
func (s *FuncSetV) raw() []Value { return s.normal() }
func (s *FuncSetV) normal() []Value {
	if s.c.done {
		return s.c.elems
	}
	dom := normal(s.dom)
	rng := normal(s.rng)
	n := int64(1)
	for range dom {
		n = mulCap(n, int64(len(rng)))
	}
	s.sz.checkSize(n, s.describe())
	choices := make([][]Value, len(dom))
	for i := range choices {
		choices[i] = rng
	}
	out := make([]Value, 0, n)
	product(choices, func(vals []Value) {
		out = append(out, mkFcn(dom, slices.Clone(vals)))
	})
	s.c = cached{done: true, elems: sortUnique(out)}
	return s.c.elems
}

// SeqSetV is Seq(S): membership only.
type SeqSetV struct {
	elem Value
}

func (*SeqSetV) vkind() vkind       { return kSet }
func (s *SeqSetV) finite() bool     { return false }
func (s *SeqSetV) describe() string { return "Seq(" + asSet(s.elem).describe() + ")" }
func (s *SeqSetV) member(x Value) bool {
	t, ok := x.(Tuple)
	if !memberKind(x, ok, s.describe()) {
		return false
	}
	e := asSet(s.elem)
	for _, v := range t {
		if !e.member(v) {
			return false
		}
	}
	return true
}
func (s *SeqSetV) raw() []Value { return s.normal() }
func (s *SeqSetV) normal() []Value {
	throw(CodeEval, "the infinite set %s enumerated (only \\in tests membership in it)", s.describe())
	return nil
}

// FilterV is {x \in S : P}.
type FilterV struct {
	base Value
	pred func(Value) bool
	sz   sizer
	c    cached
}

func (*FilterV) vkind() vkind       { return kSet }
func (s *FilterV) finite() bool     { return finiteKnown(s.base) }
func (s *FilterV) describe() string { return "{x \\in " + asSet(s.base).describe() + " : ...}" }
func (s *FilterV) member(x Value) bool {
	return asSet(s.base).member(x) && s.pred(x)
}
func (s *FilterV) raw() []Value { return s.normal() }
func (s *FilterV) normal() []Value {
	if s.c.done {
		return s.c.elems
	}
	var out []Value
	for _, v := range normal(s.base) {
		if s.pred(v) {
			out = append(out, v)
		}
	}
	s.c = cached{done: true, elems: out}
	return out
}

// MapV is {e : x \in S}: its elements computed, normalised when needed.
type MapV struct {
	elems []Value
	c     cached
}

func (*MapV) vkind() vkind       { return kSet }
func (s *MapV) finite() bool     { return true }
func (s *MapV) describe() string { return Format(s) }
func (s *MapV) member(x Value) bool {
	for _, e := range s.elems {
		mustCompare(x, e)
		if compare(x, e) == 0 {
			return true
		}
	}
	return false
}
func (s *MapV) raw() []Value { return s.elems }
func (s *MapV) normal() []Value {
	if !s.c.done {
		s.c = cached{done: true, elems: sortUnique(slices.Clone(s.elems))}
	}
	return s.c.elems
}

// UnionV is UNION S.
type UnionV struct {
	of Value
	sz sizer
	c  cached
}

func (*UnionV) vkind() vkind { return kSet }
func (s *UnionV) finite() bool {
	if !finiteKnown(s.of) {
		return false
	}
	for _, y := range asSet(s.of).raw() {
		if !finiteKnown(y) {
			return false
		}
	}
	return true
}
func (s *UnionV) describe() string { return "UNION " + asSet(s.of).describe() }
func (s *UnionV) member(x Value) bool {
	for _, y := range asSet(s.of).raw() {
		if asSet(y).member(x) {
			return true
		}
	}
	return false
}
func (s *UnionV) raw() []Value { return s.normal() }
func (s *UnionV) normal() []Value {
	if s.c.done {
		return s.c.elems
	}
	var out []Value
	for _, y := range asSet(s.of).raw() {
		out = append(out, normal(y)...)
		s.sz.checkSize(int64(len(out)), s.describe())
	}
	s.c = cached{done: true, elems: sortUnique(out)}
	return s.c.elems
}

// BinSetV is a \cup b, a \cap b or a \ b.
type BinSetV struct {
	op   string
	a, b Value
	sz   sizer
	c    cached
}

func (*BinSetV) vkind() vkind { return kSet }
func (s *BinSetV) finite() bool {
	switch s.op {
	case `\cup`:
		return finiteKnown(s.a) && finiteKnown(s.b)
	case `\cap`:
		return finiteKnown(s.a) || finiteKnown(s.b)
	}
	return finiteKnown(s.a)
}
func (s *BinSetV) describe() string {
	return "(" + asSet(s.a).describe() + " " + s.op + " " + asSet(s.b).describe() + ")"
}
func (s *BinSetV) member(x Value) bool {
	switch s.op {
	case `\cup`:
		return asSet(s.a).member(x) || asSet(s.b).member(x)
	case `\cap`:
		return asSet(s.a).member(x) && asSet(s.b).member(x)
	}
	return asSet(s.a).member(x) && !asSet(s.b).member(x)
}
func (s *BinSetV) raw() []Value { return s.normal() }
func (s *BinSetV) normal() []Value {
	if s.c.done {
		return s.c.elems
	}
	var out []Value
	switch s.op {
	case `\cup`:
		out = append(slices.Clone(normal(s.a)), normal(s.b)...)
		s.sz.checkSize(int64(len(out)), s.describe())
		out = sortUnique(out)
	case `\cap`:
		a, b := asSet(s.a), asSet(s.b)
		if !a.finite() {
			a, b = b, a
		}
		for _, v := range a.normal() {
			if b.member(v) {
				out = append(out, v)
			}
		}
	default:
		b := asSet(s.b)
		for _, v := range normal(s.a) {
			if !b.member(v) {
				out = append(out, v)
			}
		}
	}
	s.c = cached{done: true, elems: out}
	return out
}

// setEqual is = on sets: equal elements.
func setEqual(a, b Value) bool {
	sa, sb := asSet(a), asSet(b)
	ea, eb := sa.normal(), sb.normal()
	if len(ea) != len(eb) {
		return false
	}
	for i := range ea {
		if compare(ea[i], eb[i]) != 0 {
			return false
		}
	}
	return true
}

// subsetEq is a \subseteq b, never enumerating b.
func subsetEq(a, b Value) bool {
	sb := asSet(b)
	for _, v := range asSet(a).raw() {
		if !sb.member(v) {
			return false
		}
	}
	return true
}
