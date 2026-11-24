package gen

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"cel.dev/cel-go/common/ast"
	"cel.dev/cel-go/common/types"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Effects in TLA+ (docs/generation.md, Effects in TLA+): a transition's
// effects update its instance's record in the same action, from the
// values before it. An effect that cannot be translated exactly makes its
// field take any value of its domain (\E n \in F : …), never a guess; an
// exact one that computes a value may leave the bounds, so the module is
// bounded (CONSTRAINT InBounds) and TypeOK checks that field by type.

// CodeTLABounds is an effect that can compute a value outside its field's
// bounded domain: exploration stops at the bounds (info).
const CodeTLABounds = "gen.tla_bounds"

// tlaValue is one translated effect expression.
type tlaValue struct {
	text    string
	reasons []string // why it is not exact ("" text)
	event   bool     // it reads the event
	literal bool     // it is a literal (cannot leave an enum it was checked against)
}

// translateValue translates an effect's expression on field f of o.
func (m *tlaModule) translateValue(vars []model.ExprVar, src string, env tlaEnv, o *model.Object, f *model.Field) tlaValue {
	ck := m.g.checker()
	if ck == nil {
		return tlaValue{reasons: []string{"expressions cannot be checked"}}
	}
	a, iss := ck.Check(vars, src)
	if len(iss) > 0 {
		return tlaValue{reasons: []string{"it does not type-check"}}
	}
	env.present = nil // an effect that reads an optional field is not exact (it errs when the field is absent)
	t := &tlaTr{m: m, a: a, byID: map[int64]ast.Expr{}, env: env, bound: map[string]string{}, whole: map[int64]string{},
		units: map[int64]int{}, loose: map[int64]bool{}, boundUnits: map[string]int{}}
	ast.PreOrderVisit(a.Expr(), ast.NewExprVisitor(func(e ast.Expr) { t.byID[e.ID()] = e }))
	t.markLoose()
	root := a.Expr()
	text, why := t.tr(root) // off the spine: any part that fails fails the whole value
	if why == "" && len(t.res.unknowns) > 0 {
		why = whyDyn // never: off the spine nothing becomes an unknown
	}
	if why == "" && len(t.divs) > 0 {
		why = whyZeroDivision // the effect may err: not exact
	}
	if why != "" {
		return tlaValue{reasons: []string{why}}
	}
	ft := model.FieldExprType(m.g.r, o, f.Type)
	levels := 0
	for ft.Kind == model.ExprList && ft.Elem != nil {
		ft, levels = *ft.Elem, levels+1
	}
	if ft.Kind == model.ExprDouble || ft.Kind == model.ExprDecimal {
		if m.scale < 0 || m.offGrid(f) || m.unmodelledNumber(f) {
			return tlaValue{reasons: []string{whyDecimal}}
		}
		switch k := t.k(root); {
		case numKind(elemType(t.typeOf(root))) == numInt || k == 0:
			// An int (or ints) set into a decimal: in its units.
			if levels == 0 {
				text = "(" + text + " * Scale)"
			} else {
				text = t.rescale(text, levels, 1)
			}
		case k > 1:
			// More places than the field's grid: CEL errs past a declared
			// scale, and the grid cannot hold the value otherwise.
			return tlaValue{reasons: []string{whyPlacesEffect}}
		case ft.Kind == model.ExprDecimal && t.loose[root.ID()] && root.Kind() != ast.LiteralKind && declaredScale(f) >= 0:
			// A loose value into a declared field: its places may pass
			// the scale, where CEL errs.
			return tlaValue{reasons: []string{whyRounding}}
		}
	}
	for _, n := range t.nums {
		m.number(n)
	}
	return tlaValue{text: text, event: t.res.event && strings.Contains(text, env.eventText), literal: root.Kind() == ast.LiteralKind}
}

// fieldSet names the set field f of o ranges over (defined with o's
// record domain): an effect that cannot be translated takes any value of
// it.
func (m *tlaModule) fieldSet(o *model.Object, f *model.Field) string {
	m.recField(o, f.Name)
	if m.fieldSets[o] == nil {
		m.fieldSets[o] = map[string]string{}
	}
	if n, ok := m.fieldSets[o][f.Name]; ok {
		return n
	}
	name := o.Name
	if c := m.g.r.ContextOf(o); c != nil {
		name = c.Name + "_" + o.Name
	}
	n := m.names.take("F_" + name + "_" + f.Name)
	m.fieldSets[o][f.Name] = n
	return n
}

// typeDom names o's record domain with the fields effects compute ranging
// over their types rather than their bounds (TypeOK in a bounded module).
func (m *tlaModule) typeDom(o *model.Object) string {
	if n, ok := m.typeDoms[o]; ok {
		return n
	}
	name := o.Name
	if c := m.g.r.ContextOf(o); c != nil {
		name = c.Name + "_" + o.Name
	}
	n := m.names.take("T_" + name)
	m.typeDoms[o] = n
	return n
}

// typeSet is the set of every value of f's type the module can write:
// integers and decimals over Int, text and references over Strings,
// booleans, lists as Seq of their elements' sets, embedded objects their
// record domain.
func (m *tlaModule) typeSet(o *model.Object, f *model.Field) string {
	ft, err := model.ParseType(f.Type)
	if err != nil {
		return "Opaque"
	}
	base := ""
	switch {
	case ft.Ref:
		base = "Strings"
	case ft.Primitive == "integer":
		base = "Int"
	case ft.Primitive == "number" || ft.Primitive == "decimal":
		base = "Int"
		if m.scale < 0 || m.offGrid(f) {
			base = "Opaque"
		}
	case ft.Primitive == "boolean":
		base = "BOOLEAN"
	case ft.Primitive == "date" || ft.Primitive == "datetime" || ft.Primitive == "duration":
		base = "Opaque"
	case ft.Primitive != "":
		base = "Strings"
	default:
		t := m.g.r.Object(o, ft.Target())
		if t == nil || m.g.recursive[t] {
			base = "Opaque"
		} else {
			base = m.dom(t)
		}
	}
	if ft.List {
		return "Seq(" + base + ")"
	}
	return base
}

// tlaUpdate is a transition's effects as one record update.
type tlaUpdate struct {
	text    string   // rec' = [rec EXCEPT !.f = …, …]
	binds   []string // n_1 \in F_…: the values of the effects not translated exactly
	event   bool     // an effect reads the event
	inexact bool     // some effect takes any value (it may also err)
}

// effectsOf translates t's effects into an update of rec, recording the
// findings: gen.tla_untranslated for an effect that takes any value,
// gen.tla_bounds for one that may leave its domain (the module is then
// bounded).
func (m *tlaModule) effectsOf(c *model.Context, o *model.Object, mc *model.Machine, t *model.Transition, env tlaEnv, rec string) tlaUpdate {
	g := m.g
	tsrc := g.src.transition(c, o, mc, t)
	ref := c.Name + "." + model.MachineRef(o, mc) + "/" + t.Key()
	var u tlaUpdate
	var sets []string
	for _, name := range t.EffectFields() {
		f := model.FieldNamed(o, name)
		if code, _ := model.EffectTarget(o, name); f == nil || code != "" {
			continue // validate's error; the generator leaves it out
		}
		field := m.recField(o, name)
		v := m.translateValue(model.GuardVars(g.r, c, o, t), t.Effects[name], env, o, f)
		what := "the effect on " + name + " of transition " + ref
		if env.present != nil && m.tracked(o, name) {
			// The field is written now, whatever value it takes.
			sets = append(sets, "!."+m.presField(o, name)+" = TRUE")
		}
		if v.text == "" {
			n := m.names.take("n_" + name)
			u.binds = append(u.binds, n+" \\in "+m.fieldSet(o, f))
			sets = append(sets, "!."+field+" = "+n)
			u.inexact = true
			m.inexact++
			g.find(CodeTLAUntranslated, contract.SeverityWarning, tsrc, fmt.Sprintf(
				"%s is not exactly TLA+ (%s): the tla target lets the field take any value of its domain there", what, strings.Join(v.reasons, "; ")))
			continue
		}
		u.event = u.event || v.event
		sets = append(sets, "!."+field+" = "+v.text)
		if !v.literal && mayLeave(g, o, f) {
			if m.typed[o] == nil {
				m.typed[o] = map[string]bool{}
			}
			m.typed[o][name] = true
			m.bounded = true
			g.find(CodeTLABounds, contract.SeverityWarning, tsrc, fmt.Sprintf(
				"%s computes a value that may leave the field's bounded domain: the tla module explores only states within the bounds (CONSTRAINT InBounds), its TypeOK checks the field by type, and its checks are trustworthy only if INVARIANT InBounds holds", what))
		}
	}
	if len(sets) == 0 {
		return tlaUpdate{}
	}
	u.text = "(" + rec + "' = [" + rec + " EXCEPT " + strings.Join(sets, ", ") + "])"
	m.hasEffects = true
	return u
}

// tracked reports whether o's field name has a presence flag where o's
// record is a variable: it is optional (not required, nor an identity)
// and some effect of o's machines sets it.
func (m *tlaModule) tracked(o *model.Object, name string) bool {
	if f := model.FieldNamed(o, name); f == nil || required(f) || !m.g.guardsRead(o)[name] {
		return false
	}
	for _, mc := range o.Machines {
		for _, t := range mc.Transitions {
			if _, ok := t.Effects[name]; ok {
				if code, _ := model.EffectTarget(o, name); code == "" {
					return true
				}
			}
		}
	}
	return false
}

// guardsRead are the fields of o its machines' guards read (by name, or
// as self.name), from their checked ASTs: only those get a presence
// flag (one no guard reads would only grow the state space).
func (g *generator) guardsRead(o *model.Object) map[string]bool {
	if out, ok := g.reads[o]; ok {
		return out
	}
	out := map[string]bool{}
	if g.reads == nil {
		g.reads = map[*model.Object]map[string]bool{}
	}
	g.reads[o] = out
	ck, c := g.checker(), g.r.ContextOf(o)
	if ck == nil || c == nil {
		return out
	}
	for _, mc := range o.Machines {
		for _, t := range mc.Transitions {
			if strings.TrimSpace(t.Guard) == "" {
				continue
			}
			a, iss := ck.Check(model.GuardVars(g.r, c, o, t), t.Guard)
			if len(iss) > 0 {
				continue
			}
			ast.PreOrderVisit(a.Expr(), ast.NewExprVisitor(func(e ast.Expr) {
				switch e.Kind() {
				case ast.IdentKind:
					out[e.AsIdent()] = true
				case ast.SelectKind:
					if op := e.AsSelect().Operand(); op.Kind() == ast.IdentKind && op.AsIdent() == model.VarSelf {
						out[e.AsSelect().FieldName()] = true
					}
				}
			}))
		}
	}
	return out
}

// presField is the record field of o's presence flag for its field name
// (allocated through o's record names, and added to its domain).
func (m *tlaModule) presField(o *model.Object, name string) string {
	if m.recs[o] == nil {
		m.recs[o], m.recSets[o] = map[string]string{}, newTLANames(false)
	}
	key := "\x00has\x00" + name
	if r, ok := m.recs[o][key]; ok {
		return r
	}
	r := m.recSets[o].take("has_" + name)
	m.recs[o][key] = r
	if m.presence[o] == nil {
		m.presence[o] = map[string]bool{}
	}
	m.presence[o][name] = true
	return r
}

// presentFunc is env.present for o's record rec: the flag of a tracked
// field, "" for any other.
func (m *tlaModule) presentFunc(o *model.Object, rec string) func(string) string {
	return func(name string) string {
		if !m.tracked(o, name) {
			return ""
		}
		return rec + "." + m.presField(o, name)
	}
}

// presenceParts are o's presence flags as parts of its record domain
// (has_f : BOOLEAN), in field order.
func (m *tlaModule) presenceParts(o *model.Object) []string {
	var out []string
	for _, f := range o.Fields {
		if m.presence[o][f.Name] {
			out = append(out, m.presField(o, f.Name)+" : BOOLEAN")
		}
	}
	return out
}

// presenceInit is the conjuncts of Init that start each presence flag
// of o's record rec: TRUE for a field whose with: value Init writes
// exactly (written), FALSE for the others (a with: value the module cannot
// write starts as any value, so its reads stay unknowns).
func (m *tlaModule) presenceInit(o *model.Object, rec string, written map[string]bool) []string {
	var out []string
	for _, f := range o.Fields {
		if !m.presence[o][f.Name] {
			continue
		}
		out = append(out, "("+rec+"."+m.presField(o, f.Name)+" = "+map[bool]string{true: "TRUE", false: "FALSE"}[written[f.Name]]+")")
	}
	return out
}

// mayLeave reports whether an exact effect on f can compute a value
// outside f's domain: a number (past the bounds or its min and max), a
// list (past list_max or its lengths), or a text or reference with an
// enum (another string). A boolean, a plain text (every string the module
// can write is in Strings) or an embedded object (a record of its one
// domain) cannot.
func mayLeave(g *generator, o *model.Object, f *model.Field) bool {
	ft, err := model.ParseType(f.Type)
	if err != nil {
		return false
	}
	switch {
	case ft.List:
		return true
	case ft.Ref:
		return len(f.Enum) > 0
	case ft.Primitive == "integer" || ft.Primitive == "number" || ft.Primitive == "decimal":
		return true
	case ft.Primitive == "boolean" || ft.Primitive == "":
		return false
	}
	return len(f.Enum) > 0
}

// hasEffects reports whether t has an effect the generator writes.
func hasEffects(o *model.Object, t *model.Transition) bool {
	return slices.ContainsFunc(t.EffectFields(), func(n string) bool { code, _ := model.EffectTarget(o, n); return code == "" })
}

// withValue is an instance's with: value of field f as a TLA+ value, or
// "" and why not: it is not a string, number or boolean of the field's
// type, a string TLA+ cannot hold, an integer past TLC's, or a decimal
// off decimal_scale's grid (or with decimals not modelled).
func (m *tlaModule) withValue(o *model.Object, f *model.Field, v any) (string, string) {
	et := model.FieldExprType(m.g.r, o, f.Type)
	switch x := v.(type) {
	case bool:
		if et.Kind == model.ExprBool {
			return map[bool]string{true: "TRUE", false: "FALSE"}[x], ""
		}
	case string:
		if et.Kind == model.ExprTimestamp || et.Kind == model.ExprDuration {
			return m.timeWith(f, x)
		}
		if et.Kind == model.ExprString {
			if lit, ok := m.stringLiteral(x); ok {
				return lit, ""
			}
			return "", "a string the module cannot write (not printable ASCII, over 64 bytes, or past its 32 literals)"
		}
	case time.Time, time.Duration:
		return m.timeWith(f, x)
	case decimal.Decimal:
		if et.Kind == model.ExprDecimal || et.Kind == model.ExprDouble {
			return m.decimalWith(f, x)
		}
	case int64, float64:
		fv := toFloat(x)
		switch et.Kind {
		case model.ExprInt:
			if fv != math.Trunc(fv) {
				return "", "not a whole number"
			}
			if !tlcRange(int64(fv)) {
				return "", "an integer past TLC's (2^31-1)"
			}
			m.number(int64(fv))
			return intLit(int64(fv)), ""
		case model.ExprDouble, model.ExprDecimal:
			if m.scale < 0 || m.offGrid(f) || m.unmodelledNumber(f) {
				return "", "a decimal, with decimals not modelled (decimal_scale off, or the field's enum finer than it)"
			}
			n, _, why := m.scaleLiteral(fv)
			if why != "" {
				return "", "a decimal finer than decimal_scale, or past TLC's integers at it"
			}
			m.number(n)
			return intLit(n), ""
		}
	}
	return "", "not a string, number or boolean the module can write (a list or an embedded object)"
}

// timeWith is a with: timestamp or duration in ticks, or why not.
func (m *tlaModule) timeWith(f *model.Field, v any) (string, string) {
	if s, ok := m.timeValue(f, v); ok {
		return s, ""
	}
	return "", "a timestamp or duration the module cannot write (time_ticks off, or not a whole number of ticks)"
}

// decimalWith is a with: decimal at the module's scale, or why not.
func (m *tlaModule) decimalWith(f *model.Field, x decimal.Decimal) (string, string) {
	if m.scale < 0 || m.offGrid(f) || m.unmodelledNumber(f) {
		return "", "a decimal, with decimals not modelled (decimal_scale off, or the field's enum finer than it)"
	}
	if x.Places() > m.scale || (declaredScale(f) >= 0 && x.Places() > declaredScale(f)) {
		return "", "a decimal finer than the module's scale or the field's"
	}
	c, p := x.Parts()
	c.Mul(c, pow10(m.scale-p))
	if !c.IsInt64() || !tlcRange(c.Int64()) {
		return "", "a decimal past TLC's integers at the scale"
	}
	m.number(c.Int64())
	return intLit(c.Int64()), ""
}

func toFloat(v any) float64 {
	switch x := v.(type) {
	case int64:
		return float64(x)
	case float64:
		return x
	}
	return 0
}

// withInit is the conjuncts of Init that fix an instance's with: values
// on its record rec (only the fields the record holds), and the fields
// it writes exactly.
func (m *tlaModule) withInit(c *model.Context, f *model.Flow, in *model.Instance, o *model.Object, rec string) ([]string, map[string]bool) {
	written := map[string]bool{}
	if in == nil || len(in.With) == 0 {
		return nil, written
	}
	keys := make([]string, 0, len(in.With))
	for k := range in.With {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []string
	for _, k := range keys {
		fld := model.FieldNamed(o, k)
		if fld == nil || !slices.Contains(m.used[o], k) {
			continue
		}
		v, why := m.withValue(o, fld, in.With[k])
		if v == "" {
			m.inexact++
			m.g.find(CodeTLAUntranslated, contract.SeverityWarning, m.g.src.flow(c, f), fmt.Sprintf(
				"the with: value of %s.%s for instance %s is %s: the tla target starts the field as any value of its domain", o.Name, k, in.Name, why))
			continue
		}
		out = append(out, "("+rec+"."+m.recField(o, k)+" = "+v+")")
		written[k] = true
	}
	return out, written
}

// elemType is a list type's innermost element type, or ty itself.
func elemType(ty *types.Type) *types.Type {
	for n := 0; ty != nil && ty.Kind() == types.ListKind && len(ty.Parameters()) == 1 && n < 8; n++ {
		ty = ty.Parameters()[0]
	}
	return ty
}
