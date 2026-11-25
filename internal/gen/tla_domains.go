package gen

// The TLA+ module's value domains: numeric literals and ranges, enum sets, record fields and the object domains.

import (
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// number records a numeric literal of an expression: Ints holds it and
// its neighbours, so a comparison with it is explored on both sides.
func (m *tlaModule) number(n int64) {
	if !m.inRange(n, "the literal") {
		return
	}
	if slices.Contains(m.nums, n) {
		return
	}
	if len(m.nums) >= tlaMaxNums {
		if !slices.Contains(m.dropped, n) {
			m.dropped = append(m.dropped, n)
		}
		return
	}
	m.nums = append(m.nums, n)
}

// lits are the values the literals add to Ints, sorted.
func (m *tlaModule) lits() []int64 {
	var out []int64
	add := func(v int64) {
		if (v < int64(m.b.intMin) || v > int64(m.b.intMax)) && tlcRange(v) && !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	for _, n := range m.nums {
		add(n - 1)
		add(n)
		add(n + 1)
	}
	for _, n := range m.enumNums {
		add(n)
	}
	slices.Sort(out)
	return out
}

// tlcMax is the largest integer TLC computes with.
const tlcMax = 1<<31 - 1

func tlcRange(v int64) bool { return v >= -tlcMax && v <= tlcMax }

// inRange records a value past TLC's integers (the module is then not
// written) and reports whether v is within them.
func (m *tlaModule) inRange(v int64, what string) bool {
	if tlcRange(v) {
		return true
	}
	if t := fmt.Sprintf("%s %d", what, v); len(m.outRange) < 4 && !slices.Contains(m.outRange, t) {
		m.outRange = append(m.outRange, t)
	}
	return false
}

// rangeProblem says why the module is not written: a value TLC cannot
// hold. "" when there is none.
func (m *tlaModule) rangeProblem(src *Source) string {
	m.magnitudeProblems()
	if len(m.outRange) == 0 {
		return ""
	}
	return fmt.Sprintf("the tla module of %s needs %s, past TLC's integers (-%d to %d), so it is not written; lower the value or decimal_scale",
		tlaComment(src.Label), strings.Join(m.outRange, ", "), tlcMax, tlcMax)
}

// enumPass puts every enum value of the fields the module models into its
// pools before anything is computed from them (Ints, Strings, the
// empty-domain checks): integer values as integers and at the scale,
// decimal values at the scale and, when whole, as integers, strings
// through the one pool.
func (m *tlaModule) enumPass() {
	seen := map[*model.Object]bool{}
	var walk func(o *model.Object)
	walk = func(o *model.Object) {
		if seen[o] {
			return
		}
		seen[o] = true
		for _, f := range o.Fields {
			if !slices.Contains(m.used[o], f.Name) {
				continue
			}
			m.enumValues(f)
			if t := m.target(o, f); t != nil && !m.g.recursive[t] {
				walk(t)
			}
		}
	}
	for _, o := range slices.Clone(m.domOrd) {
		walk(o)
	}
}

func (m *tlaModule) enumValues(f *model.Field) {
	ft, err := model.ParseType(f.Type)
	if err != nil || len(f.Enum) == 0 {
		return
	}
	switch {
	case ft.Primitive == "integer" || ft.Primitive == "number" || ft.Primitive == "decimal":
		for _, e := range f.Enum {
			if r, ok := new(big.Rat).SetString(strings.TrimSpace(e)); ok {
				m.enumNumber(r)
			}
		}
	case ft.Primitive == "boolean" || ft.Primitive == "date" || ft.Primitive == "datetime" || ft.Primitive == "duration":
	case ft.Ref || ft.Primitive != "":
		for _, e := range f.Enum {
			m.vals.lit(e)
		}
	}
}

// enumNumber adds a numeric enum value to Ints in every unit it can meet:
// as an integer and at the scale, where it is whole.
func (m *tlaModule) enumNumber(r *big.Rat) {
	for _, sc := range []int{0, m.scale} {
		if sc < 0 {
			continue
		}
		x := new(big.Rat).Mul(r, new(big.Rat).SetInt(pow10(sc)))
		switch {
		case !x.IsInt():
		case !x.Num().IsInt64():
			m.outRange = append(m.outRange, "the enum value "+x.Num().String())
		case !m.inRange(x.Num().Int64(), "the enum value"):
		case !slices.Contains(m.enumNums, x.Num().Int64()):
			m.enumNums = append(m.enumNums, x.Num().Int64())
		}
	}
}

// offGrid reports whether a decimal field's enum has a value finer than
// the scale: its values cannot all be written, so a read of it is an
// unknown (gen.tla_rounding).
func (m *tlaModule) offGrid(f *model.Field) bool {
	ft, err := model.ParseType(f.Type)
	if err != nil || m.scale < 0 || len(f.Enum) == 0 || (ft.Primitive != "number" && ft.Primitive != "decimal") {
		return false
	}
	for _, e := range f.Enum {
		if x, ok := scaledRat(e, m.scale); !ok || !x.IsInt() {
			return true
		}
	}
	return false
}

// within reports whether Ints has a value in lo..hi (nil: unbounded).
func (m *tlaModule) within(lo, hi *big.Int) bool {
	in := func(v int64) bool {
		x := big.NewInt(v)
		return (lo == nil || x.Cmp(lo) >= 0) && (hi == nil || x.Cmp(hi) <= 0)
	}
	l, h := int64(m.b.intMin), int64(m.b.intMax)
	if lo != nil && lo.IsInt64() && lo.Int64() > l {
		l = lo.Int64()
	}
	if hi != nil && hi.IsInt64() && hi.Int64() < h {
		h = hi.Int64()
	}
	if l <= h && in(l) {
		return true
	}
	return slices.ContainsFunc(m.lits(), in)
}

// scaledText writes n units of 10^-scale as a decimal.
func scaledText(n int64, scale int) string {
	return new(big.Rat).SetFrac(big.NewInt(n), pow10(scale)).FloatString(scale)
}

// objectOf is the model object of a CEL struct type, or nil.
func (m *tlaModule) objectOf(ty *types.Type) *model.Object {
	if ty == nil || ty.Kind() != types.StructKind {
		return nil
	}
	return m.g.tla().byName[ty.TypeName()]
}

// recField is the record field of o's field name (and records it read).
func (m *tlaModule) recField(o *model.Object, name string) string {
	if m.readHook != nil {
		m.readHook(o, name)
	}
	if !slices.Contains(m.used[o], name) {
		m.used[o] = append(m.used[o], name)
	}
	if m.recs[o] == nil {
		m.recs[o], m.recSets[o] = map[string]string{}, newTLANames(false)
	}
	if r, ok := m.recs[o][name]; ok {
		return r
	}
	r := m.recSets[o].take(name)
	m.recs[o][name] = r
	return r
}

// useAll records every field of o as read (and of the objects it
// embeds): o is compared whole. False for a recursive type.
func (m *tlaModule) useAll(o *model.Object) bool {
	return m.useAllSeen(o, map[*model.Object]bool{})
}

func (m *tlaModule) useAllSeen(o *model.Object, seen map[*model.Object]bool) bool {
	if m.g.recursive[o] {
		return false
	}
	if seen[o] {
		return true
	}
	seen[o] = true
	for _, f := range o.Fields {
		m.recField(o, f.Name)
		if t := m.target(o, f); t != nil && !m.useAllSeen(t, seen) {
			return false
		}
	}
	return true
}

// useElems records the fields of a list's object elements as read.
func (m *tlaModule) useElems(ty *types.Type) {
	for ty != nil && ty.Kind() == types.ListKind && len(ty.Parameters()) == 1 {
		ty = ty.Parameters()[0]
	}
	if o := m.objectOf(ty); o != nil {
		m.useAll(o)
	}
}

// target is the object a field of o embeds (itself or as list items), or
// nil.
func (m *tlaModule) target(o *model.Object, f *model.Field) *model.Object {
	ft, err := model.ParseType(f.Type)
	if err != nil || ft.Ref || ft.Primitive != "" {
		return nil
	}
	return m.g.r.Object(o, ft.Target())
}

func (m *tlaModule) comparableObject(o *model.Object, seen map[*model.Object]bool) string {
	if m.g.recursive[o] {
		return whyRecursive
	}
	if seen[o] {
		return ""
	}
	seen[o] = true
	for _, f := range o.Fields {
		if !required(f) {
			return whyOptional // a value without it is another value
		}
		if m.offGrid(f) {
			return whyRounding
		}
		var et model.ExprType = model.FieldExprType(m.g.r, o, f.Type)
		for et.Kind == model.ExprList && et.Elem != nil {
			et = *et.Elem
		}
		switch et.Kind {
		case model.ExprString, model.ExprInt, model.ExprBool:
		case model.ExprDouble, model.ExprDecimal:
			if m.scale < 0 || m.unmodelledNumber(f) {
				return whyDecimal
			}
		case model.ExprTimestamp, model.ExprDuration:
			if !m.ticksOn() {
				return whyTime
			}
		case model.ExprObject:
			if t := m.target(o, f); t == nil {
				return whyDyn
			} else if why := m.comparableObject(t, seen); why != "" {
				return why
			}
		default:
			return whyDyn
		}
	}
	return ""
}

// dom is the name of o's record domain (defined when the module is
// written, with the fields read by then).
func (m *tlaModule) dom(o *model.Object) string {
	if d, ok := m.doms[o]; ok {
		return d
	}
	c := m.g.r.ContextOf(o)
	name := o.Name
	if c != nil {
		name = c.Name + "_" + o.Name
	}
	if imp := m.g.r.ImportOf(o); imp != nil {
		name = imp.Name + "_" + name
	}
	d := m.names.take("D_" + name)
	m.doms[o] = d
	m.domOrd = append(m.domOrd, o)
	return d
}

// fieldDom is the set a field of o ranges over: its type within the
// bounds and its constraints (enum, min, max, min_length, max_length).
func (m *tlaModule) fieldDom(o *model.Object, f *model.Field) string {
	ft, err := model.ParseType(f.Type)
	if err != nil {
		return "Opaque"
	}
	elem := m.elemDom(o, f, ft)
	if !ft.List {
		return elem
	}
	if f.MinLength != nil || f.MaxLength != nil {
		lo, hi := 0, tlaMaxList
		if f.MinLength != nil {
			lo = *f.MinLength
		}
		if f.MaxLength != nil {
			hi = min(*f.MaxLength, tlaMaxList)
		}
		if lo > min(hi, m.b.listMax) {
			m.empty(o, f, fmt.Sprintf("its min_length %d is above its max_length or list_max (%d)", lo, m.b.listMax))
		}
		m.asserts = append(m.asserts, fmt.Sprintf("ASSUME Max2(0, %d) <= Min2(ListMax, %d)", min(lo, tlaMaxList+1), hi))
		return fmt.Sprintf("SeqsIn(%s, %d, %d)", elem, min(lo, tlaMaxList+1), hi)
	}
	return "Seqs(" + elem + ")"
}

func (m *tlaModule) elemDom(o *model.Object, f *model.Field, ft model.FieldType) string {
	// A field's enum is its domain, in the field's units.
	scaled := func(sc int) func(string) (string, bool) {
		return func(v string) (string, bool) {
			x, ok := scaledRat(v, sc)
			if !ok || !x.IsInt() || !x.Num().IsInt64() || !tlcRange(x.Num().Int64()) {
				return "", false
			}
			return intLit(x.Num().Int64()), true
		}
	}
	switch {
	case ft.Ref:
		if s := m.enumSet(f, func(v string) (string, bool) { return m.vals.lit(v), true }); s != "" {
			return s
		}
		return "Strings"
	case ft.Primitive != "":
		switch ft.Primitive {
		case "integer":
			if s := m.enumSet(f, scaled(0)); s != "" {
				return s
			}
			return m.rangeDom(o, f, 0)
		case "number", "decimal":
			return m.numberDom(o, f, scaled(m.scale))
		case "boolean":
			if s := m.enumSet(f, func(v string) (string, bool) {
				b, err := strconv.ParseBool(strings.TrimSpace(v))
				return map[bool]string{true: "TRUE", false: "FALSE"}[b], err == nil
			}); s != "" {
				return s
			}
			return "BOOLEAN"
		case "date", "datetime", "duration":
			return m.timeDom(o, f, ft)
		}
		if s := m.enumSet(f, func(v string) (string, bool) { return m.vals.lit(v), true }); s != "" {
			return s
		}
		return "Strings"
	}
	t := m.g.r.Object(o, ft.Target())
	if t == nil || m.g.recursive[t] {
		return "Opaque"
	}
	return m.dom(t)
}

// numberDom is a number's or decimal's set: its enum, else Ints in units
// of the scale within its bounds (a declared scale's multiples); Opaque
// when it is not modelled.
func (m *tlaModule) numberDom(o *model.Object, f *model.Field, conv func(string) (string, bool)) string {
	if m.scale < 0 || m.offGrid(f) || m.unmodelledNumber(f) {
		return "Opaque" // never read: a read is an unknown
	}
	if s := m.enumSet(f, conv); s != "" {
		return s
	}
	if sc := declaredScale(f); sc >= 0 && sc < m.scale {
		return m.multiplesOf(o, f, sc)
	}
	return m.rangeDom(o, f, m.scale)
}

// timeDom is a timestamp's or duration's set, in ticks (a date's whole
// days); Opaque with time_ticks off.
func (m *tlaModule) timeDom(o *model.Object, f *model.Field, ft model.FieldType) string {
	if !m.ticksOn() {
		return "Opaque"
	}
	d := m.rangeDom(o, f, 0)
	if ft.Primitive == "date" && m.ticksPerDay() > 1 {
		// A date is a UTC midnight: whole days of ticks.
		d = "{x \\in " + d + " : x % " + strconv.FormatInt(m.ticksPerDay(), 10) + " = 0}"
		m.asserts = append(m.asserts, "ASSUME "+d+" /= {}")
	}
	return d
}

// enumSet is f's enum as a set, or "" when it has none or a value does
// not convert.
func (m *tlaModule) enumSet(f *model.Field, conv func(string) (string, bool)) string {
	if len(f.Enum) == 0 {
		return ""
	}
	var vs []string
	for _, e := range f.Enum {
		v, ok := conv(e)
		if !ok {
			return ""
		}
		if !slices.Contains(vs, v) {
			vs = append(vs, v)
		}
	}
	return "{" + strings.Join(vs, ", ") + "}"
}

// rangeDom is Ints within f's min and max, scaled by 10^scale (from
// the bound's decimal text, exactly: no float arithmetic), with a finding
// when no value is left.
func (m *tlaModule) rangeDom(o *model.Object, f *model.Field, scale int) string {
	return m.rangeDomOr(o, f, scale, false)
}

// rangeDomOr is rangeDom; with more, the caller adds values to the set,
// so an empty one is not reported here.
func (m *tlaModule) rangeDomOr(o *model.Object, f *model.Field, scale int, more bool) string {
	base := "Ints"
	if n := m.intsOf[tlaPair{o, f.Name}]; n != "" {
		base = n // narrowed (tla_rules.go)
	}
	if f.Min == nil && f.Max == nil {
		return base
	}
	lo, hi := m.fieldBounds(f, scale)
	if !more && !m.within(lo, hi) {
		m.empty(o, f, fmt.Sprintf("its min and max leave none of the integers %d..%d and the expressions' literals", m.b.intMin, m.b.intMax))
	}
	d := base
	of := func(op string) string {
		if base == "Ints" {
			return op + "("
		}
		return op + "Of(" + base + ", "
	}
	switch {
	case lo != nil && hi != nil:
		d = of("Within") + intLit(lo.Int64()) + ", " + intLit(hi.Int64()) + ")"
	case lo != nil:
		d = of("AtLeast") + intLit(lo.Int64()) + ")"
	case hi != nil:
		d = of("AtMost") + intLit(hi.Int64()) + ")"
	}
	if d != base {
		m.asserts = append(m.asserts, "ASSUME "+d+" /= {}")
	}
	return d
}

// fieldBounds are f's min and max in units of 10^-scale, from the bound's
// decimal text, rounded inward (nil: none, or not a TLC integer).
func (m *tlaModule) fieldBounds(f *model.Field, scale int) (lo, hi *big.Int) {
	unit := new(big.Rat).SetInt(pow10(scale))
	bound := func(v *float64, up bool) *big.Int {
		r, ok := decimalRat(*v)
		if !ok {
			return nil
		}
		r.Mul(r, unit)
		q := new(big.Int).Quo(r.Num(), r.Denom()) // toward zero
		if !r.IsInt() && (r.Sign() > 0) == up {
			q.Add(q, big.NewInt(int64(r.Sign())))
		}
		if !q.IsInt64() || !m.inRange(q.Int64(), "the bound") {
			return nil
		}
		return q
	}
	if f.Min != nil {
		lo = bound(f.Min, true)
	}
	if f.Max != nil {
		hi = bound(f.Max, false)
	}
	return lo, hi
}

// empty records that a field's set is empty within the bounds.
func (m *tlaModule) empty(o *model.Object, f *model.Field, why string) {
	src := m.g.src.project
	if c := m.g.r.ContextOf(o); c != nil {
		src = m.g.src.field(c, o, f)
	}
	m.g.find(CodeTLAEmptyDomain, contract.SeverityWarning, src,
		fmt.Sprintf("field %s.%s can take no value in the tla target's bounds: %s; TLC stops at the module's ASSUME rather than check nothing (widen them: gen set tla int_min, int_max or list_max)", o.Name, f.Name, why))
}

// kept reports whether a rules module's records keep o's field (every
// field, outside one), and records its set as written.
func (m *tlaModule) kept(o *model.Object, name, set string) bool {
	if m.keep != nil && !m.keep[o][name] {
		return false
	}
	if m.fieldText != nil {
		if m.fieldText[o] == nil {
			m.fieldText[o] = map[string]string{}
		}
		m.fieldText[o][name] = set
	}
	return true
}

// typedSet is the set TypeOK checks a field against: by type for a field
// an exact effect computes, else its domain d.
func (m *tlaModule) typedSet(o *model.Object, f *model.Field, d string) string {
	if m.typed[o][f.Name] {
		return m.typeSet(o, f)
	}
	return d
}

// domains writes the record domains the module uses, each after those it
// is made of.
func (m *tlaModule) domains() []tlaLine {
	m.enumPass()
	var out []tlaLine
	done := map[*model.Object]bool{}
	var def func(o *model.Object)
	def = func(o *model.Object) {
		if done[o] {
			return
		}
		done[o] = true
		var parts, typed []string
		m.asserts = nil
		var asserts []string
		var sets []tlaLine
		for _, f := range o.Fields {
			if !slices.Contains(m.used[o], f.Name) {
				continue
			}
			d := m.fieldDom(o, f)
			asserts, m.asserts = append(asserts, m.asserts...), nil
			if t := m.target(o, f); t != nil && !m.g.recursive[t] {
				def(t)
			}
			if !m.kept(o, f.Name, d) {
				continue // read only under an unknown: in no record, its ASSUME kept
			}
			parts = append(parts, m.recField(o, f.Name)+" : "+d)
			typed = append(typed, m.recField(o, f.Name)+" : "+m.typedSet(o, f, d))
			if n, ok := m.fieldSets[o][f.Name]; ok {
				sets = append(sets, tlaLine{nil, n + " == " + d})
			}
		}
		flags := m.presenceParts(o)
		parts, typed = append(parts, flags...), append(typed, flags...)
		c := m.g.r.ContextOf(o)
		src := m.g.src.project
		if c != nil {
			src = m.g.src.object(c, o)
		}
		body := "Opaque"
		if len(parts) > 0 {
			body = "[" + strings.Join(parts, ", ") + "]"
		}
		out = append(out, tlaLine{src, "\\* @df " + tlaComment(src.Label)}, tlaLine{src, m.dom(o) + " == " + body})
		for _, l := range sets {
			out = append(out, tlaLine{src, l.text})
		}
		if n, ok := m.typeDoms[o]; ok {
			out = append(out, tlaLine{src, n + " == [" + strings.Join(typed, ", ") + "]"})
		}
		// Each field's set is non-empty (so the record set is), asserted
		// field by field: TLC never builds the product to check it.
		for _, a := range slices.Compact(asserts) {
			out = append(out, tlaLine{src, a})
		}
	}
	// Domains named while defining others are added to domOrd as they go.
	for i := 0; i < len(m.domOrd); i++ {
		def(m.domOrd[i])
	}
	return out
}
