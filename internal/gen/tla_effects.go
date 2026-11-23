package gen

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"cel.dev/cel-go/common/ast"

	"github.com/SandwichLabs/domainforge/internal/contract"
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
	t := &tlaTr{m: m, a: a, byID: map[int64]ast.Expr{}, env: env, bound: map[string]string{}, whole: map[int64]string{}}
	ast.PreOrderVisit(a.Expr(), ast.NewExprVisitor(func(e ast.Expr) { t.byID[e.ID()] = e }))
	root := a.Expr()
	text, why := t.tr(root) // off the spine: any part that fails fails the whole value
	if why == "" && len(t.res.unknowns) > 0 {
		why = whyDyn // never: off the spine nothing becomes an unknown
	}
	if why != "" {
		return tlaValue{reasons: []string{why}}
	}
	ft := model.FieldExprType(m.g.r, o, f.Type)
	if ft.Kind == model.ExprDouble {
		if m.scale < 0 || m.offGrid(f) {
			return tlaValue{reasons: []string{whyDecimal}}
		}
		if numKind(t.typeOf(root)) == numInt {
			text = "(" + text + " * Scale)" // an int set into a decimal: in its units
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
		if et.Kind == model.ExprString {
			if lit, ok := m.stringLiteral(x); ok {
				return lit, ""
			}
			return "", "a string the module cannot write (not printable ASCII, over 64 bytes, or past its 32 literals)"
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
		case model.ExprDouble:
			if m.scale < 0 || m.offGrid(f) {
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
// on its record rec (only the fields the record holds).
func (m *tlaModule) withInit(c *model.Context, f *model.Flow, in *model.Instance, o *model.Object, rec string) []string {
	if in == nil || len(in.With) == 0 {
		return nil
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
	}
	return out
}
