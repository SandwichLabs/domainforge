package gen

import (
	"cmp"
	"fmt"
	"maps"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/operators"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// A rules module's groups, parts and narrowed integers
// (docs/tla.md, Rules modules: groups, parts and narrowed
// integers). The translation reports its text's atoms (tla_expr.go): what
// each reads, the numerals it writes, and whether it computes (arithmetic,
// scaling) or lets a count meet a value. From them: what the records keep
// (what the text reads), the groups of rules over common top-level
// fields (one part of the state space each), and the classes of fields
// read together, each narrowed or wide.

// tlaPair is an object's field.
type tlaPair struct {
	o *model.Object
	f string
}

// tlaAtom is one atom of a translated text: a maximal subformula that is
// no connective.
type tlaAtom struct {
	reads []tlaPair
	nums  []int64 // the numerals it writes, in their units
	arith bool    // it computes: + - * / %, unary minus, scaling, sum()
	count bool    // a count (size()) meets something but a literal or a count
	// conj is the rule's top-level && conjunct the atom is in, from 1
	// (0: the rule has one, so there is nothing to split).
	conj int
}

// onRead records a field the text reads in the atom being translated
// (outside one, as an atom of its own that is wide: never narrowed).
func (t *tlaTr) onRead(o *model.Object, name string) {
	p := tlaPair{o, name}
	if t.cur == nil {
		t.atoms = append(t.atoms, tlaAtom{reads: []tlaPair{p}, arith: true})
		return
	}
	if !slices.Contains(t.cur.reads, p) {
		t.cur.reads = append(t.cur.reads, p)
	}
}

func (t *tlaTr) numeral(n int64) {
	if t.cur != nil {
		t.cur.nums = append(t.cur.nums, n)
	}
}

func (t *tlaTr) arithmetic() {
	if t.cur != nil {
		t.cur.arith = true
	}
}

func (t *tlaTr) countMeets() {
	if t.cur != nil {
		t.cur.count = true
	}
}

// allowCounts lets a size() operand of a comparison meet the other when
// that is a literal or a size() too: the count is then a function of the
// lists' lengths and their values' order, compared with a constant or
// another such count.
func (t *tlaTr) allowCounts(a, b ast.Expr) {
	isSize := func(e ast.Expr) bool {
		return e.Kind() == ast.CallKind && e.AsCall().FunctionName() == "size"
	}
	isLit := func(e ast.Expr) bool {
		_, ok := t.litRat(e)
		return ok
	}
	if isSize(a) && (isSize(b) || isLit(b)) {
		t.countOK[a.ID()] = true
	}
	if isSize(b) && (isSize(a) || isLit(a)) {
		t.countOK[b.ID()] = true
	}
}

// connective reports whether e is part of the propositional skeleton:
// &&, ||, !, a boolean conditional, a boolean literal.
func (t *tlaTr) connective(e ast.Expr) bool {
	switch e.Kind() {
	case ast.LiteralKind:
		_, ok := e.AsLiteral().(types.Bool)
		return ok
	case ast.CallKind:
		switch e.AsCall().FunctionName() {
		case operators.LogicalAnd, operators.LogicalOr, operators.LogicalNot, operators.NotStrictlyFalse:
			return true
		case operators.Conditional:
			return t.typeOf(e).Kind() == types.BoolKind
		}
	}
	return false
}

// tlaNarrowPrelude are the operators a module that narrows adds: Narrow
// keeps the values of S that are constants and, in each gap between
// consecutive constants, the n lowest (in the gap below every constant,
// the n highest); WithinOf and the others are Within and the others over
// S. Their bound names are the prelude's.
var tlaNarrowPrelude = []string{
	"Narrow(S, a, n) == {x \\in S : x \\in a \\/ (IF \\E s \\in a : s < x",
	"    THEN Cardinality({i \\in S : i < x /\\ ~(\\E s \\in a : i <= s /\\ s < x)})",
	"    ELSE Cardinality({i \\in S : x < i /\\ ~(\\E s \\in a : x < s /\\ s <= i)})) < n}",
	"WithinOf(S, lo, hi) == {n \\in S : lo <= n /\\ n <= hi}",
	"AtLeastOf(S, lo) == {n \\in S : lo <= n}",
	"AtMostOf(S, hi) == {n \\in S : n <= hi}",
}

// Narrowing's caps: a class with more constants, or a module whose Ints
// may hold more values, stays wide.
const (
	tlaNarrowMaxConstants = 32
	tlaNarrowMaxInts      = 256
	tlaNarrowMaxPositions = 1 << 12 // a class's free positions in one record, per product of list factors
	tlaNarrowMaxTerms     = 16      // distinct products of list factors
)

// rulesPart is one part of a rules module's state space: a group of rules
// over common top-level fields, or every rule that reads none.
type rulesPart struct {
	name   string // Part_<R>
	tag    string // the TLA+ string part takes in it
	ops    []int  // the rules, in declaration order
	fields map[string]bool
	none   bool // the rules that read no field
	// alone names the group witness a rule of an over-cap group stands
	// in for (tla_fallback.go): its part is the rule alone.
	alone string
}

// rulesPlan computes a rules module's records, classes and parts from its
// rules' atoms (atoms[i] the i-th rule's). It sets the module's keep,
// intsOf and narrowDef, and returns the parts (one: today's shape).
func (m *tlaModule) rulesPlan(o *model.Object, atoms [][]tlaAtom, ids []string, opNames []string) []*rulesPart {
	m.keep = map[*model.Object]map[string]bool{}
	m.intsOf = map[tlaPair]string{}
	m.fieldText = map[*model.Object]map[string]string{}
	top := make([]map[string]bool, len(atoms))
	for i, as := range atoms {
		top[i] = map[string]bool{}
		for _, a := range as {
			for _, p := range a.reads {
				if m.keep[p.o] == nil {
					m.keep[p.o] = map[string]bool{}
				}
				m.keep[p.o][p.f] = true
				if p.o == o {
					top[i][p.f] = true
				}
			}
		}
	}
	parts := groupParts(top)
	if len(parts) > 1 {
		for _, p := range parts {
			base := "None"
			if !p.none {
				// Named by the group's smallest rule ID: stable when rules
				// are reordered or added to other groups.
				first := slices.MinFunc(p.ops, func(a, b int) int { return cmpRuleIDs(ids[a], ids[b]) })
				base = opNames[first]
			}
			p.name = m.names.take("Part_" + base)
			p.tag = p.name
		}
	}
	m.classes(o, atoms, parts)
	return parts
}

// cmpRuleIDs orders rule IDs by their prefix, then their trailing number
// as a number (R-9 before R-10), then as written.
func cmpRuleIDs(a, b string) int {
	split := func(s string) (string, int64, bool) {
		i := len(s)
		for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
			i--
		}
		n, err := strconv.ParseInt(s[i:], 10, 64)
		return s[:i], n, err == nil
	}
	pa, na, oka := split(a)
	pb, nb, okb := split(b)
	if c := cmp.Compare(pa, pb); c != 0 || !oka || !okb {
		return cmp.Or(c, cmp.Compare(a, b))
	}
	return cmp.Or(cmp.Compare(na, nb), cmp.Compare(a, b))
}

// groupParts joins the rules that read a common top-level field (top[i],
// rule i's); every rule that reads none is in one more part.
func groupParts(top []map[string]bool) []*rulesPart {
	gp := newUnionFind(len(top))
	owner := map[string]int{}
	for i := range top {
		for _, f := range sortedKeys(top[i]) {
			if j, ok := owner[f]; ok {
				gp.union(i, j)
			} else {
				owner[f] = i
			}
		}
	}
	var parts []*rulesPart
	byRoot := map[int]*rulesPart{}
	var none *rulesPart
	for i := range top {
		var p *rulesPart
		switch {
		case len(top[i]) == 0 && none == nil:
			none = &rulesPart{none: true, fields: map[string]bool{}}
			p = none
			parts = append(parts, p)
		case len(top[i]) == 0:
			p = none
		case byRoot[gp.find(i)] == nil:
			p = &rulesPart{fields: map[string]bool{}}
			byRoot[gp.find(i)] = p
			parts = append(parts, p)
		default:
			p = byRoot[gp.find(i)]
		}
		p.ops = append(p.ops, i)
		for f := range top[i] {
			p.fields[f] = true
		}
	}
	return parts
}

// tlaClass is a class of fields read together: whether it is wide, its
// constants, and its free positions per part (TLA+).
type tlaClass struct {
	wide bool
	cons map[int64]bool
	k    []string
	// tooMany: its free positions in some part pass the cap
	tooMany bool
}

// tlaClasses are a module's classes: the fields read, and a union-find
// over them.
type tlaClasses struct {
	idx   map[tlaPair]int
	pairs []tlaPair
	uf    unionFind
	cls   map[int]*tlaClass
}

func (cs *tlaClasses) of(i int) *tlaClass {
	r := cs.uf.find(i)
	if cs.cls[r] == nil {
		cs.cls[r] = &tlaClass{cons: map[int64]bool{}}
	}
	return cs.cls[r]
}

func newTLAClasses(atoms [][]tlaAtom) *tlaClasses {
	cs := &tlaClasses{idx: map[tlaPair]int{}, cls: map[int]*tlaClass{}}
	for _, as := range atoms {
		for _, a := range as {
			for _, p := range a.reads {
				if _, ok := cs.idx[p]; !ok {
					cs.idx[p] = len(cs.pairs)
					cs.pairs = append(cs.pairs, p)
				}
			}
		}
	}
	cs.uf = newUnionFind(len(cs.pairs))
	for _, as := range atoms {
		for _, a := range as {
			for _, p := range a.reads[min(1, len(a.reads)):] {
				cs.uf.union(cs.idx[a.reads[0]], cs.idx[p])
			}
		}
	}
	return cs
}

// classes joins the fields read in one atom, and narrows each class that
// neither computes nor lets a count meet a value and has free positions.
func (m *tlaModule) classes(o *model.Object, atoms [][]tlaAtom, parts []*rulesPart) {
	mut := m.g.rules.mutate
	cs := newTLAClasses(atoms)
	for _, as := range atoms {
		for _, a := range as {
			if len(a.reads) == 0 {
				continue
			}
			c := cs.of(cs.idx[a.reads[0]])
			if (a.arith && mut != mutateArithmetic) || (a.count && mut != mutateCounts) {
				c.wide = true
			}
			for _, n := range a.nums {
				c.cons[n] = true
			}
		}
	}
	for i, p := range cs.pairs {
		m.fieldConstants(cs.of(i), model.FieldNamed(p.o, p.f), mut)
	}
	pc := &positionCounter{m: m, cs: cs, mut: mut, memo: map[*model.Object]map[int]tlaPoly{}, busy: map[*model.Object]bool{}}
	for _, p := range parts {
		for r, poly := range pc.part(o, p, len(parts) == 1) {
			if text, ok := poly.text(); ok {
				cs.cls[r].k = append(cs.cls[r].k, text)
			} else {
				cs.cls[r].tooMany = true
			}
		}
	}
	m.narrowClasses(o, cs, mut)
}

// narrowClasses defines each class's narrowed set, in the order its first
// free field is met, unless it is wide (or a cap keeps it wide: said).
func (m *tlaModule) narrowClasses(o *model.Object, cs *tlaClasses, mut rulesMutation) {
	span := m.intsSpan()
	for _, r := range m.classOrder(o, cs) {
		c := cs.cls[r]
		if c.wide {
			continue
		}
		if why := c.capped(span); why != "" {
			m.wideFinding(o, cs, r, why)
			continue
		}
		name := m.names.take("Ints_" + strconv.Itoa(len(m.narrowDef)+1))
		if m.narrowConsts == nil {
			m.narrowConsts = map[string]int{}
		}
		m.narrowConsts[name] = len(c.cons)
		m.narrowDef = append(m.narrowDef, name+" == Narrow(Ints, {"+joinInts(slices.Sorted(maps.Keys(c.cons)))+"}, "+c.kText(mut)+")")
		for i, p := range cs.pairs {
			if cs.uf.find(i) == r && m.free(model.FieldNamed(p.o, p.f)) {
				m.intsOf[p] = name
			}
		}
	}
}

// capped says why a class narrowing would cost too much stays wide, or "".
func (c *tlaClass) capped(span int64) string {
	switch {
	case len(c.cons) > tlaNarrowMaxConstants:
		return fmt.Sprintf("more than %d constants", tlaNarrowMaxConstants)
	case span > tlaNarrowMaxInts:
		return fmt.Sprintf("Ints may hold more than %d values", tlaNarrowMaxInts)
	case c.tooMany:
		return fmt.Sprintf("its free positions pass %d (nested objects and lists)", tlaNarrowMaxPositions)
	}
	return ""
}

// wideFinding says that class r stays wide because of a cap (info).
func (m *tlaModule) wideFinding(o *model.Object, cs *tlaClasses, r int, why string) {
	var names []string
	for i, p := range cs.pairs {
		if cs.uf.find(i) == r {
			names = append(names, p.o.Name+"."+p.f)
		}
	}
	src := m.g.src.project
	if c := m.g.r.ContextOf(o); c != nil {
		src = m.g.src.object(c, o)
	}
	m.g.find(CodeTLAWide, contract.SeverityInfo, src, fmt.Sprintf(
		"the rules module of %s does not narrow the integers of %s (%s): they range over Ints, as before narrowing, which is exact but larger",
		o.Name, strings.Join(names, ", "), why))
}

// kText is the class's k as TLA+: the largest part's.
func (c *tlaClass) kText(mut rulesMutation) string {
	if mut == mutateKOne {
		return "1"
	}
	k := slices.Compact(slices.Sorted(slices.Values(c.k)))
	if mut == mutateOnePart {
		return k[0]
	}
	kt := k[0]
	for _, x := range k[1:] {
		kt = "Max2(" + kt + ", " + x + ")"
	}
	return kt
}

// fieldConstants adds a field's enum values and, for a free field, its
// bounds to its class's constants, in the field's units.
func (m *tlaModule) fieldConstants(c *tlaClass, f *model.Field, mut rulesMutation) {
	sc, ok := m.numScale(f)
	if !ok {
		return
	}
	if len(f.Enum) > 0 {
		for _, e := range f.Enum {
			if x, ok := scaledRat(e, sc); ok && x.IsInt() && x.Num().IsInt64() && tlcRange(x.Num().Int64()) {
				c.cons[x.Num().Int64()] = true
			}
		}
		return
	}
	if mut == mutateNoBounds || (f.Min == nil && f.Max == nil) {
		return
	}
	lo, hi := m.fieldBounds(f, sc)
	for _, b := range []*big.Int{lo, hi} {
		if b != nil {
			c.cons[b.Int64()] = true
		}
	}
}

// tlaPoly is a count of free positions: a coefficient per product of
// list factors (the product's factors sorted and joined, "" for 1).
type tlaPoly map[string]int64

func (a tlaPoly) add(b tlaPoly) {
	for k, v := range b {
		a[k] += v
	}
}

// times is a times one more list factor.
func (a tlaPoly) times(factor string) tlaPoly {
	out := tlaPoly{}
	for k, v := range a {
		fs := []string{factor}
		if k != "" {
			fs = append(strings.Split(k, " * "), factor)
		}
		slices.Sort(fs)
		out[strings.Join(fs, " * ")] += v
	}
	return out
}

// big reports whether the count passes the cap: then it is not written.
func (a tlaPoly) big() bool {
	if len(a) > tlaNarrowMaxTerms {
		return true
	}
	for _, v := range a {
		if v > tlaNarrowMaxPositions {
			return true
		}
	}
	return false
}

// text is the count as TLA+ (2 + 3 * ListMax), false past the cap.
func (a tlaPoly) text() (string, bool) {
	if a.big() {
		return "", false
	}
	var terms []string
	for _, k := range slices.Sorted(maps.Keys(a)) {
		switch {
		case k == "":
			terms = append(terms, strconv.FormatInt(a[k], 10))
		case a[k] == 1:
			terms = append(terms, k)
		default:
			terms = append(terms, strconv.FormatInt(a[k], 10)+" * "+k)
		}
	}
	return strings.Join(terms, " + "), true
}

// positionCounter counts each class's free positions in a record, once
// per object (memoised), so a value object nested along many paths costs
// its fields once, not once per path.
type positionCounter struct {
	m    *tlaModule
	cs   *tlaClasses
	mut  rulesMutation
	memo map[*model.Object]map[int]tlaPoly
	busy map[*model.Object]bool
}

// part is each class's free positions in part p's record (all of o's
// kept fields when whole).
func (pc *positionCounter) part(o *model.Object, p *rulesPart, whole bool) map[int]tlaPoly {
	out := map[int]tlaPoly{}
	for _, f := range o.Fields {
		if pc.m.keep[o][f.Name] && (whole || p.fields[f.Name]) {
			pc.field(o, f, out)
		}
	}
	return out
}

// field adds f's free positions (its own, or its nested object's, times
// its list factor) to out.
func (pc *positionCounter) field(ob *model.Object, f *model.Field, out map[int]tlaPoly) {
	ft, err := model.ParseType(f.Type)
	if err != nil {
		return
	}
	here := map[int]tlaPoly{}
	if i, ok := pc.cs.idx[tlaPair{ob, f.Name}]; ok && pc.m.free(f) {
		here[pc.cs.uf.find(i)] = tlaPoly{"": 1}
	}
	if t := pc.m.nested(ob, ft); t != nil {
		for r, poly := range pc.object(t) {
			if here[r] == nil {
				here[r] = tlaPoly{}
			}
			here[r].add(poly)
		}
	}
	for r, poly := range here {
		if ft.List && pc.mut != mutateNoListFactor {
			poly = poly.times(listFactor(f))
		}
		if out[r] == nil {
			out[r] = tlaPoly{}
		}
		if !out[r].big() {
			out[r].add(poly)
		}
	}
}

// object is each class's free positions in one value of t.
func (pc *positionCounter) object(t *model.Object) map[int]tlaPoly {
	if got, ok := pc.memo[t]; ok {
		return got
	}
	out := map[int]tlaPoly{}
	if pc.busy[t] {
		return out // recursive: not modelled
	}
	pc.busy[t] = true
	for _, tf := range t.Fields {
		if pc.m.keep[t][tf.Name] {
			pc.field(t, tf, out)
		}
	}
	delete(pc.busy, t)
	pc.memo[t] = out
	return out
}

// classOrder is the classes in the order their first free field is met,
// walking o's record depth first, each object once.
func (m *tlaModule) classOrder(o *model.Object, cs *tlaClasses) []int {
	var order []int
	seen := map[*model.Object]bool{o: true}
	var walk func(ob *model.Object)
	walk = func(ob *model.Object) {
		for _, f := range ob.Fields {
			if !m.keep[ob][f.Name] {
				continue
			}
			if i, ok := cs.idx[tlaPair{ob, f.Name}]; ok && m.free(f) {
				if r := cs.uf.find(i); !slices.Contains(order, r) {
					order = append(order, r)
				}
			}
			ft, err := model.ParseType(f.Type)
			if err != nil {
				continue
			}
			if t := m.nested(ob, ft); t != nil && !seen[t] {
				seen[t] = true
				walk(t)
			}
		}
	}
	walk(o)
	return order
}

// nested is the embedded object a field of ob holds, or nil.
func (m *tlaModule) nested(ob *model.Object, ft model.FieldType) *model.Object {
	if ft.Ref || ft.Primitive != "" {
		return nil
	}
	t := m.g.r.Object(ob, ft.Target())
	if t == nil || m.g.recursive[t] {
		return nil
	}
	return t
}

// intsSpan bounds how many values Ints may hold: the bounds' integers,
// each literal with its neighbours, and the numeric enum values in two
// units.
func (m *tlaModule) intsSpan() int64 {
	span := int64(m.b.intMax) - int64(m.b.intMin) + 1 + 3*int64(len(m.nums))
	for o, fs := range m.used {
		for _, name := range fs {
			if f := model.FieldNamed(o, name); f != nil {
				if _, ok := m.numScale(f); ok {
					span += 2 * int64(len(f.Enum))
				}
			}
		}
	}
	return span
}

// numScale is the units a numeric field is read in: 0 for an integer,
// the scale for a decimal; ok is false for any other field (or a decimal
// not modelled).
func (m *tlaModule) numScale(f *model.Field) (int, bool) {
	if f == nil {
		return 0, false
	}
	ft, err := model.ParseType(f.Type)
	if err != nil {
		return 0, false
	}
	switch ft.Primitive {
	case "integer":
		return 0, true
	case "datetime", "duration":
		return 0, m.ticksOn()
	case "date":
		// Narrowed only when every tick is a day: a narrowed gap could
		// keep no midnight otherwise.
		return 0, m.ticksOn() && m.ticksPerDay() == 1
	case "number", "decimal":
		if m.scale < 0 || m.offGrid(f) {
			return 0, false
		}
		return m.scale, true
	}
	return 0, false
}

// free reports whether f is a free position: a number with no enum, so
// its set comes from Ints.
func (m *tlaModule) free(f *model.Field) bool {
	_, ok := m.numScale(f)
	return ok && len(f.Enum) == 0
}

func listFactor(f *model.Field) string {
	if f.MaxLength != nil {
		return "Min2(ListMax, " + strconv.Itoa(min(*f.MaxLength, tlaMaxList)) + ")"
	}
	return "ListMax"
}

func sortedKeys(s map[string]bool) []string {
	out := make([]string, 0, len(s))
	for k := range s {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

type unionFind []int

func newUnionFind(n int) unionFind {
	u := make(unionFind, n)
	for i := range u {
		u[i] = i
	}
	return u
}

func (u unionFind) find(i int) int {
	for u[i] != i {
		u[i] = u[u[i]]
		i = u[i]
	}
	return i
}

// union joins i's and j's sets; the smaller root wins, so the result does
// not depend on the order of the unions.
func (u unionFind) union(i, j int) {
	a, b := u.find(i), u.find(j)
	if a > b {
		a, b = b, a
	}
	u[b] = a
}

// ruleOp is a rule of a rules module, translated.
type ruleOp struct {
	r        *model.Rule
	name     string
	unknowns []string
	text     string
	atoms    []tlaAtom
}

// rulesModule writes an object's rules module: each rule with an
// expression as an operator over a record of the object's fields (and its
// unknowns), and a specification whose states are every such record
// within the bounds (in parts, docs/generation.md), so a witness shows
// each rule, each group and all together satisfiable.
type rulesModule struct {
	g           *generator
	m           *tlaModule
	b           tlaBounds
	c           *model.Context
	o           *model.Object
	osrc        *Source
	self, param string
	part        string // the part variable (several parts)
	ops         []ruleOp
	parts       []*rulesPart
	partOf      map[int]*rulesPart
	wit         []tlaLine
	derived     []TLADerived
	unchecked   []TLADerived // the groups past the record cap (fallback)
}

// atoms and ids are the rules' atoms and IDs, in order.
func (rm *rulesModule) atoms() [][]tlaAtom {
	var out [][]tlaAtom
	for _, op := range rm.ops {
		out = append(out, op.atoms)
	}
	return out
}

func (rm *rulesModule) ids() []string {
	var out []string
	for _, op := range rm.ops {
		out = append(out, op.r.ID)
	}
	return out
}

func (rm *rulesModule) multi() bool { return len(rm.parts) > 1 }

// plan computes the parts and narrowed classes (none with the plain
// switch: one part, today's sets).
func (rm *rulesModule) plan() {
	rm.parts = []*rulesPart{{}}
	if !rm.g.rules.plain {
		var atoms [][]tlaAtom
		var ids, names []string
		for _, op := range rm.ops {
			atoms, ids, names = append(atoms, op.atoms), append(ids, op.r.ID), append(names, op.name)
		}
		if parts := rm.m.rulesPlan(rm.o, atoms, ids, names); len(parts) > 0 {
			rm.parts = parts
		}
	}
	if !rm.g.rules.plain {
		rm.fallback()
		// After the fallback: a group it split is a part per rule, whose
		// conjuncts the advice may still separate.
		rm.m.splits = splitAdvice(rm.o, rm.atoms(), rm.ids(), rm.parts)
	}
	rm.partOf = map[int]*rulesPart{}
	for _, p := range rm.parts {
		for _, i := range p.ops {
			rm.partOf[i] = p
		}
	}
	if len(rm.m.narrowDef) > 0 {
		rm.m.header = append(rm.m.header, "Integers compared only with each other and with constants range over fewer values (Narrow): every rule's, and every group's, verdict is the one Ints gives.")
	}
}

// head writes the state space: Object and one self, or the parts.
func (rm *rulesModule) head() {
	m, osrc, self := rm.m, rm.osrc, rm.self
	d := m.dom(rm.o)
	m.line(osrc, "")
	m.line(osrc, "\\* @df "+tlaComment(osrc.Label))
	if !rm.multi() {
		m.line(osrc, "Object == "+d)
		m.line(osrc, "")
		m.line(osrc, "VARIABLE "+self)
		m.line(osrc, "vars == <<"+self+">>")
		m.line(osrc, "TypeOK == "+self+" \\in Object")
		m.line(osrc, "Init == "+self+" \\in Object")
		m.line(osrc, "Next == UNCHANGED "+self)
	} else {
		m.header = append(m.header, "Rules that share no field are checked in separate parts (part, self): every rule at once is satisfiable exactly when each part's rules are (Satisfiable_Group_*, or Satisfiable_R* for a part of one rule); gen check reports Satisfiable_All, derived.")
		rm.part = m.names.take("part")
		m.postDoms = rm.partLines
		m.line(osrc, "VARIABLES "+rm.part+", "+self)
		m.line(osrc, "vars == <<"+rm.part+", "+self+">>")
		m.line(osrc, "TypeOK ==")
		for _, p := range rm.parts {
			m.line(osrc, "  \\/ "+rm.in(p, self+" \\in "+p.name))
		}
		m.line(osrc, "Init == TypeOK")
		m.line(osrc, "Next == UNCHANGED vars")
	}
	m.line(osrc, "Spec == Init /\\ [][Next]_vars")
}

// in is body within part p's states.
func (rm *rulesModule) in(p *rulesPart, body string) string {
	return "(" + rm.part + " = \"" + p.tag + "\" /\\ " + body + ")"
}

// partLines define the parts, once the fields' sets are written.
func (rm *rulesModule) partLines() []tlaLine {
	var out []tlaLine
	for _, p := range rm.parts {
		body := "Opaque"
		var fs, rs []string
		for _, f := range rm.o.Fields {
			if p.fields[f.Name] {
				fs = append(fs, rm.m.recField(rm.o, f.Name)+" : "+rm.m.fieldText[rm.o][f.Name])
			}
		}
		if len(fs) > 0 {
			body = "[" + strings.Join(fs, ", ") + "]"
		}
		for _, i := range p.ops {
			rs = append(rs, rm.ops[i].r.ID)
		}
		out = append(out, tlaLine{rm.osrc, "\\* @df " + tlaComment(rm.osrc.Label) + ": rules " + strings.Join(rs, ", ")}, tlaLine{rm.osrc, p.name + " == " + body})
	}
	return out
}

func (rm *rulesModule) call(op ruleOp) string {
	return op.name + "(" + strings.Join(append([]string{rm.self}, op.unknowns...), ", ") + ")"
}

// rules writes each rule's operator and witness, then the groups'
// witnesses (several parts) or Satisfiable_All (one).
func (rm *rulesModule) rules() {
	m, g := rm.m, rm.g
	var all, allUnknowns, derived []string
	for i, op := range rm.ops {
		rsrc := g.src.rule(rm.c, rm.o, op.r)
		m.line(rsrc, "")
		about := "\\* @df " + tlaComment(rsrc.Label)
		if strings.TrimSpace(op.r.Message) != "" {
			about += ": " + tlaComment(op.r.Message)
		}
		m.cite(rsrc, op.r.Sources)
		m.line(rsrc, about)
		m.line(rsrc, op.name+"("+strings.Join(append([]string{rm.param}, op.unknowns...), ", ")+") ==")
		m.line(rsrc, "  "+op.text)
		all = append(all, rm.call(op))
		allUnknowns = append(allUnknowns, op.unknowns...)
		if !rm.b.witnesses {
			continue
		}
		wn := m.names.take("Satisfiable_" + op.name)
		body := quant(unknownBinds(op.unknowns), rm.call(op))
		if rm.multi() {
			body = rm.in(rm.partOf[i], body)
			if p := rm.partOf[i]; p.alone != "" {
				if !slices.Contains(derived, p.alone) {
					derived = append(derived, p.alone) // the group's: unchecked
				}
			} else if p.none || len(p.ops) == 1 {
				derived = append(derived, wn)
			}
		}
		m.witness(rsrc, "\\* @df "+tlaComment(rsrc.Label)+": violated when some value satisfies it")
		m.line(rsrc, wn+" == ~"+body)
		rm.wit = append(rm.wit, tlaLine{rsrc, "INVARIANT " + wn})
	}
	if !rm.b.witnesses || len(rm.ops) < 2 {
		rm.derived = rm.unchecked
		return
	}
	if !rm.multi() {
		m.line(rm.osrc, "")
		m.witness(rm.osrc, "\\* @df "+tlaComment(rm.osrc.Label)+": violated when some value satisfies every rule")
		m.line(rm.osrc, "Satisfiable_All == ~"+quant(unknownBinds(allUnknowns), "("+strings.Join(all, " /\\ ")+")"))
		rm.wit = append(rm.wit, tlaLine{rm.osrc, "INVARIANT Satisfiable_All"})
		return
	}
	for _, p := range rm.parts {
		if p.none || len(p.ops) < 2 {
			continue
		}
		derived = append(derived, rm.group(p, all))
	}
	rm.derived = append(slices.Clone(rm.unchecked), TLADerived{Name: "Satisfiable_All", Of: derived, Source: rm.osrc})
}

// group writes a group's witness, named by its smallest rule ID.
func (rm *rulesModule) group(p *rulesPart, all []string) string {
	m := rm.m
	first := slices.MinFunc(p.ops, func(a, b int) int { return cmpRuleIDs(rm.ops[a].r.ID, rm.ops[b].r.ID) })
	wn := m.names.take("Satisfiable_Group_" + rm.ops[first].name)
	var calls, us, rs []string
	for _, i := range p.ops {
		calls = append(calls, all[i])
		us = append(us, rm.ops[i].unknowns...)
		rs = append(rs, rm.ops[i].r.ID)
	}
	m.line(rm.osrc, "")
	m.witness(rm.osrc, "\\* @df "+tlaComment(rm.osrc.Label)+": violated when some value satisfies "+strings.Join(rs, ", ")+" at once")
	m.line(rm.osrc, wn+" == ~"+rm.in(p, quant(unknownBinds(us), "("+strings.Join(calls, " /\\ ")+")")))
	rm.wit = append(rm.wit, tlaLine{rm.osrc, "INVARIANT " + wn})
	return wn
}
