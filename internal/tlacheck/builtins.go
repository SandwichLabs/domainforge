package tlacheck

// The standard modules of the subset, in Go: Naturals, Integers, Sequences,
// FiniteSets. TLC's own module may be extended (the generator does, to
// reserve its names) but none of its operators is in the subset: using one
// is refused by name.

type builtinID uint8

const (
	bNone builtinID = iota
	// Naturals (and Integers).
	bPlus
	bMinus
	bTimes
	bDiv
	bMod
	bPow
	bLt
	bGt
	bLe
	bGe
	bRange
	bNat
	// Integers.
	bInt
	bNeg
	// Sequences.
	bSeq
	bLen
	bConcat
	bAppend
	bHead
	bTail
	bSubSeq
	bSelectSeq
	// FiniteSets.
	bIsFiniteSet
	bCardinality
	// TLC: refused when used.
	bTLC
)

// stdModule says whether name is a standard module the checker provides.
func stdModule(name string) bool {
	switch name {
	case "Naturals", "Integers", "Sequences", "FiniteSets", "TLC":
		return true
	}
	return false
}

// stdOps lists what a standard module defines: its named operators with
// their arity, and its infix and prefix operators (arity -1).
type stdOp struct {
	name  string
	id    builtinID
	arity int
}

func stdOps(module string) []stdOp {
	naturals := []stdOp{
		{"+", bPlus, 2}, {"-", bMinus, 2}, {"*", bTimes, 2}, {`\div`, bDiv, 2}, {"%", bMod, 2},
		{"^", bPow, 2}, {"<", bLt, 2}, {">", bGt, 2}, {"<=", bLe, 2}, {">=", bGe, 2},
		{"..", bRange, 2}, {"Nat", bNat, 0},
	}
	switch module {
	case "Naturals":
		return naturals
	case "Integers":
		return append(naturals, stdOp{"Int", bInt, 0}, stdOp{"-.", bNeg, 1})
	case "Sequences":
		return []stdOp{
			{"Seq", bSeq, 1}, {"Len", bLen, 1}, {`\o`, bConcat, 2}, {"Append", bAppend, 2},
			{"Head", bHead, 1}, {"Tail", bTail, 1}, {"SubSeq", bSubSeq, 3}, {"SelectSeq", bSelectSeq, 2},
		}
	case "FiniteSets":
		return []stdOp{{"IsFiniteSet", bIsFiniteSet, 1}, {"Cardinality", bCardinality, 1}}
	case "TLC":
		var out []stdOp
		for _, n := range []string{"Print", "PrintT", "Assert", "JavaTime", "TLCGet", "TLCSet", ":>", "@@",
			"Permutations", "SortSeq", "RandomElement", "Any", "ToString", "TLCEval"} {
			out = append(out, stdOp{n, bTLC, -2})
		}
		return out
	}
	return nil
}

func builtinName(id builtinID) string {
	switch id {
	case bPlus:
		return "+"
	case bMinus:
		return "-"
	case bTimes:
		return "*"
	case bDiv:
		return `\div`
	case bMod:
		return "%"
	case bPow:
		return "^"
	case bLt:
		return "<"
	case bGt:
		return ">"
	case bLe:
		return "<="
	case bGe:
		return ">="
	case bRange:
		return ".."
	case bNat:
		return "Nat"
	case bInt:
		return "Int"
	case bNeg:
		return "-"
	case bSeq:
		return "Seq"
	case bLen:
		return "Len"
	case bConcat:
		return `\o`
	case bAppend:
		return "Append"
	case bHead:
		return "Head"
	case bTail:
		return "Tail"
	case bSubSeq:
		return "SubSeq"
	case bSelectSeq:
		return "SelectSeq"
	case bIsFiniteSet:
		return "IsFiniteSet"
	case bCardinality:
		return "Cardinality"
	}
	return "?"
}

func toInt(v Value, op string) int64 {
	n, ok := v.(Int)
	if !ok {
		throw(CodeEval, "%s of a %s (%s), which is no integer", op, kindName(v), short(v))
	}
	return int64(n)
}

func toSeq(v Value, op string) Tuple {
	t, ok := v.(Tuple)
	if !ok {
		throw(CodeEval, "%s of a %s (%s), which is no sequence", op, kindName(v), short(v))
	}
	return t
}

// callBuiltin applies a standard module's operator to its arguments.
func (m *machine) callBuiltin(id builtinID, args []Value) Value {
	switch id {
	case bPlus, bMinus, bTimes, bDiv, bMod, bPow, bLt, bGt, bLe, bGe:
		name := builtinName(id)
		return arith(id, toInt(args[0], name), toInt(args[1], name))
	case bRange:
		return &Interval{lo: toInt(args[0], ".."), hi: toInt(args[1], ".."), sz: m}
	case bNeg:
		return checkInt(-toInt(args[0], "-"))
	case bNat:
		return &InfSet{name: "Nat"}
	case bInt:
		return &InfSet{name: "Int"}
	case bIsFiniteSet:
		return Bool(asSet(args[0]).finite())
	case bCardinality:
		s := asSet(args[0])
		if iv, ok := s.(*Interval); ok {
			return Int(iv.size())
		}
		return checkInt(int64(len(s.normal())))
	}
	return m.seqOp(id, args)
}

func arith(id builtinID, a, b int64) Value {
	switch id {
	case bPlus:
		return checkInt(a + b)
	case bMinus:
		return checkInt(a - b)
	case bTimes:
		return checkInt(a * b)
	case bDiv:
		if b == 0 {
			throw(CodeEval, "%d \\div 0", a)
		}
		q := a / b
		if (a%b != 0) && ((a < 0) != (b < 0)) {
			q--
		}
		return checkInt(q)
	case bMod:
		if b <= 0 {
			throw(CodeEval, "%d %% %d: the second argument of %% must be positive", a, b)
		}
		r := a % b
		if r < 0 {
			r += b
		}
		return Int(r)
	case bPow:
		return power(a, b)
	case bLt:
		return Bool(a < b)
	case bGt:
		return Bool(a > b)
	case bLe:
		return Bool(a <= b)
	}
	return Bool(a >= b)
}

func power(a, b int64) Value {
	if b < 0 {
		throw(CodeEval, "%d ^ %d: a negative exponent", a, b)
	}
	switch {
	case a == 0 && b == 0, a == 1:
		return Int(1)
	case a == 0:
		return Int(0)
	case a == -1:
		if b%2 == 0 {
			return Int(1)
		}
		return Int(-1)
	}
	r := int64(1)
	for range b { // |a| >= 2: past 32 bits within 32 steps
		r = int64(checkInt(r * a))
	}
	return Int(r)
}

// seqOp is a Sequences operator.
func (m *machine) seqOp(id builtinID, args []Value) Value {
	switch id {
	case bSeq:
		asSet(args[0])
		return &SeqSetV{elem: args[0]}
	case bLen:
		return Int(len(toSeq(args[0], "Len")))
	case bConcat:
		a, b := toSeq(args[0], `\o`), toSeq(args[1], `\o`)
		m.checkSize(int64(len(a)+len(b)), `a sequence made by \o`)
		out := make(Tuple, 0, len(a)+len(b))
		return append(append(out, a...), b...)
	case bAppend:
		a := toSeq(args[0], "Append")
		m.checkSize(int64(len(a)+1), "a sequence made by Append")
		out := make(Tuple, 0, len(a)+1)
		return append(append(out, a...), args[1])
	case bHead, bTail:
		a := toSeq(args[0], builtinName(id))
		if len(a) == 0 {
			throw(CodeEval, "%s of the empty sequence", builtinName(id))
		}
		if id == bHead {
			return a[0]
		}
		return slicesCloneTuple(a[1:])
	case bSubSeq:
		a := toSeq(args[0], "SubSeq")
		lo, hi := toInt(args[1], "SubSeq"), toInt(args[2], "SubSeq")
		if lo > hi {
			return Tuple{}
		}
		if lo < 1 || hi > int64(len(a)) {
			throw(CodeEval, "SubSeq(s, %d, %d) of a sequence of length %d", lo, hi, len(a))
		}
		return slicesCloneTuple(a[lo-1 : hi])
	case bSelectSeq:
		return selectSeq(toSeq(args[0], "SelectSeq"), args[1])
	}
	throw(CodeUnsupported, "the operator %s is outside the subset", builtinName(id))
	return nil
}

func selectSeq(a Tuple, test Value) Value {
	op, ok := test.(*opValue)
	if !ok || op.arity != 1 {
		throw(CodeEval, "SelectSeq's second argument must be an operator of one argument")
	}
	out := Tuple{}
	for _, v := range a {
		b, ok := op.call([]Value{v}).(Bool)
		if !ok {
			throw(CodeEval, "SelectSeq's test is not a boolean")
		}
		if b {
			out = append(out, v)
		}
	}
	return out
}

func slicesCloneTuple(t Tuple) Tuple {
	out := make(Tuple, len(t))
	copy(out, t)
	return out
}
