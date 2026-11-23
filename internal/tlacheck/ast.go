package tlacheck

// The syntax tree. Resolution (resolve.go) fills in each name's referent,
// so the evaluator never looks a name up by its text.

// Expr is an expression of the subset.
type Expr interface {
	pos() Pos
}

type refKind uint8

const (
	refNone    refKind = iota
	refVar             // a state variable: idx
	refConst           // a CONSTANT: idx
	refDef             // a definition (top level, or a LET's: then up/idx find its slot)
	refBound           // a bound name or an operator's parameter: up frames up, slot idx
	refBuiltin         // a standard module's operator: builtin
)

type ref struct {
	kind    refKind
	idx     int
	up      int
	def     *Def
	builtin builtinID
	let     bool // a LET definition: its closure or lazy value is in a frame
}

// Ident is a name, or an operator applied to arguments: F, F(a, b).
type Ident struct {
	P    Pos
	Name string
	Args []Expr
	ref  ref
}

// NumLit, StrLit and BoolLit are literals.
type NumLit struct {
	P Pos
	V int64
}

type StrLit struct {
	P   Pos
	V   string
	val Value // Str(V), boxed once by the parser
}

type BoolLit struct {
	P Pos
	V bool
}

// SetConst is BOOLEAN or STRING.
type SetConst struct {
	P    Pos
	Name string
}

// OpApp is a built-in operator: infix (a + b), prefix (~a, -a, DOMAIN s)
// or postfix (x'). Op is its canonical spelling.
type OpApp struct {
	P       Pos
	Op      string
	Args    []Expr
	builtin builtinID // for the standard modules' operators (+, \div, \o, ...)
}

// Junction is a conjunction or disjunction: a bullet list, or a chain of
// the same infix operator.
type Junction struct {
	P     Pos
	Or    bool
	Items []Expr
}

type IfExpr struct {
	P                Pos
	Cond, Then, Else Expr
}

type CaseArm struct {
	Guard, Val Expr
}

type CaseExpr struct {
	P     Pos
	Arms  []CaseArm
	Other Expr // nil: no OTHER
}

type LetExpr struct {
	P    Pos
	Defs []*Def
	Body Expr
}

// Bound is "x, y \in S" (one set, several names) in a quantifier, a set
// map, a function constructor.
type Bound struct {
	Names []string
	Set   Expr
}

// Quant is \A or \E over bounds.
type Quant struct {
	P      Pos
	All    bool
	Bounds []Bound
	Body   Expr
}

type SetEnum struct {
	P     Pos
	Elems []Expr
}

// SetFilter is {x \in S : P}.
type SetFilter struct {
	P    Pos
	Name string
	Set  Expr
	Pred Expr
	lazy bool // constant-level: kept lazy (membership never enumerates)
}

// SetMap is {e : x \in S, ...}.
type SetMap struct {
	P      Pos
	Elem   Expr
	Bounds []Bound
}

type TupleLit struct {
	P     Pos
	Elems []Expr
}

// RecordLit is [a |-> e, ...]; RecordSet is [a : S, ...].
type RecordLit struct {
	P     Pos
	Names []string
	Vals  []Expr
	// sorted is Names sorted (one slice every record it builds shares),
	// and slot[j] the position in sorted of Names[j]: set by the parser.
	sorted []string
	slot   []int
}

type RecordSet struct {
	P     Pos
	Names []string
	Sets  []Expr
}

// FuncCons is [x \in S, y \in T |-> e].
type FuncCons struct {
	P      Pos
	Bounds []Bound
	Body   Expr
}

// FuncSet is [S -> T].
type FuncSet struct {
	P        Pos
	Dom, Rng Expr
}

// ExceptStep is one step of an EXCEPT path: .field or [index].
type ExceptStep struct {
	Field string
	Index Expr // nil for a field
}

type ExceptUpd struct {
	Path []ExceptStep
	Val  Expr
}

// Except is [f EXCEPT !.a = e, ![i] = e2]; @ in a value is At.
type Except struct {
	P       Pos
	Fn      Expr
	Updates []ExceptUpd
}

type At struct {
	P Pos
}

// FuncApp is f[a] (f[a, b] applies f to <<a, b>>).
type FuncApp struct {
	P    Pos
	Fn   Expr
	Args []Expr
}

// FieldAcc is r.field.
type FieldAcc struct {
	P     Pos
	Rec   Expr
	Field string
}

// Lambda is LAMBDA x, y : e, an operator argument.
type Lambda struct {
	P      Pos
	Params []string
	Body   Expr
}

// BoxAction is [A]_v; AngleAction is <<A>>_v.
type BoxAction struct {
	P           Pos
	Action, Sub Expr
}

type AngleAction struct {
	P           Pos
	Action, Sub Expr
}

// Fair is WF_v(A) or SF_v(A).
type Fair struct {
	P           Pos
	Strong      bool
	Sub, Action Expr
}

func (e *Ident) pos() Pos       { return e.P }
func (e *NumLit) pos() Pos      { return e.P }
func (e *StrLit) pos() Pos      { return e.P }
func (e *BoolLit) pos() Pos     { return e.P }
func (e *SetConst) pos() Pos    { return e.P }
func (e *OpApp) pos() Pos       { return e.P }
func (e *Junction) pos() Pos    { return e.P }
func (e *IfExpr) pos() Pos      { return e.P }
func (e *CaseExpr) pos() Pos    { return e.P }
func (e *LetExpr) pos() Pos     { return e.P }
func (e *Quant) pos() Pos       { return e.P }
func (e *SetEnum) pos() Pos     { return e.P }
func (e *SetFilter) pos() Pos   { return e.P }
func (e *SetMap) pos() Pos      { return e.P }
func (e *TupleLit) pos() Pos    { return e.P }
func (e *RecordLit) pos() Pos   { return e.P }
func (e *RecordSet) pos() Pos   { return e.P }
func (e *FuncCons) pos() Pos    { return e.P }
func (e *FuncSet) pos() Pos     { return e.P }
func (e *Except) pos() Pos      { return e.P }
func (e *At) pos() Pos          { return e.P }
func (e *FuncApp) pos() Pos     { return e.P }
func (e *FieldAcc) pos() Pos    { return e.P }
func (e *Lambda) pos() Pos      { return e.P }
func (e *BoxAction) pos() Pos   { return e.P }
func (e *AngleAction) pos() Pos { return e.P }
func (e *Fair) pos() Pos        { return e.P }

// Def is an operator definition: Name == e, Name(p, q) == e, or a function
// definition f[x \in S] == e (read as f == [x \in S |-> e]).
type Def struct {
	P         Pos
	Name      string
	Params    []string
	Body      Expr
	Recursive bool // declared RECURSIVE
	Module    string

	level    int  // 0 constant, 1 state, 2 action, 3 temporal (resolve.go)
	lvlDone  bool // a LET definition's level is computed
	constant bool // a constant-level definition with no parameters: evaluated once
	let      bool // defined in a LET
	slot     int  // a LET definition's slot in its frame
	id       int  // index among the top-level definitions, for the constant cache
}

// moduleAST is one parsed module.
type moduleAST struct {
	Name      string
	P         Pos
	Extends   []string
	Constants []decl
	Variables []decl
	Defs      []*Def
	Assumes   []Expr
	Recursive []decl
}

type decl struct {
	P     Pos
	Name  string
	Arity int
}
