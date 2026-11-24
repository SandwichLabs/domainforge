package gen

import (
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The over-cap fallback (issue #59; docs/generation.md, Rules modules:
// groups, parts and narrowed integers). A group of rules whose record set
// is estimated past the checker's set cap cannot be checked as one part:
// each of its rules is then a part of its own, over only the fields it
// reads, so each Satisfiable_Rnnn is still checked exactly, and the
// group's (and Satisfiable_All's) verdict is unchecked, with
// tla.group_unchecked from gen check: never a silent pass.

// tlaRecordCap is the record count past which a group falls back: the Go
// checker's default set cap (tlacheck.Limits.MaxSetSize).
const tlaRecordCap = 10_000_000

// CodeTLAGroupFallback is the generator's finding for a group checked
// rule by rule (warning).
const CodeTLAGroupFallback = "gen.tla_group_fallback"

// fallback splits each group whose records the estimate puts past the cap
// into one part per rule, over the fields that rule reads.
func (rm *rulesModule) fallback() {
	var out []*rulesPart
	split := false
	for _, p := range rm.parts {
		if p.none || len(p.ops) < 2 {
			out = append(out, p)
			continue
		}
		n := rm.m.recordEstimate(rm.o, p.fields)
		if n.Cmp(big.NewInt(tlaRecordCap)) <= 0 {
			out = append(out, p)
			continue
		}
		split = true
		var ids []string
		first := slices.MinFunc(p.ops, func(a, b int) int { return cmpRuleIDs(rm.ops[a].r.ID, rm.ops[b].r.ID) })
		group := rm.m.names.take("Satisfiable_Group_" + rm.ops[first].name)
		for _, i := range p.ops {
			fields := map[string]bool{}
			for _, a := range rm.ops[i].atoms {
				for _, rd := range a.reads {
					if rd.o == rm.o {
						fields[rd.f] = true
					}
				}
			}
			name := rm.m.names.take("Part_" + rm.ops[i].name + "_Alone")
			out = append(out, &rulesPart{name: name, tag: name, ops: []int{i}, fields: fields, none: len(fields) == 0, alone: group})
			ids = append(ids, rm.ops[i].r.ID)
		}
		why := fmt.Sprintf("%s (%s at once) ranges over about %s records, past the checker's cap of %d: each rule is checked alone, over the fields it reads; the group's verdict is unchecked",
			group, strings.Join(ids, ", "), approx(n), tlaRecordCap)
		rm.unchecked = append(rm.unchecked, TLADerived{Name: group, Unchecked: why, Source: rm.osrc})
		rm.g.find(CodeTLAGroupFallback, contract.SeverityWarning, rm.osrc, "the rules module of "+rm.o.Name+": "+why)
	}
	if !split {
		return
	}
	if len(rm.parts) == 1 {
		// Once one part, now several: name them as rulesPlan does.
		for _, p := range out {
			if p.name == "" {
				p.name = rm.m.names.take("Part_All")
				p.tag = p.name
			}
		}
	}
	rm.parts = out
	rm.m.header = append(rm.m.header, "A group of rules past the checker's record cap is checked rule by rule (Part_*_Alone, over the fields each reads): its verdict, and Satisfiable_All's, are unchecked (gen check: tla.group_unchecked).")
}

// approx writes a large count: 8.2e10.
func approx(n *big.Int) string {
	if n.IsInt64() && n.Int64() < 1e6 {
		return n.String()
	}
	f, _ := new(big.Float).SetInt(n).Float64()
	return fmt.Sprintf("%.2g", f)
}

// recordEstimate bounds how many records a part over o's top-level fields
// has: the product of each field's set's size (an upper bound: a
// narrowed integer counts its constants and k values in each gap, k the
// part's free positions).
func (m *tlaModule) recordEstimate(o *model.Object, fields map[string]bool) *big.Int {
	n := big.NewInt(1)
	positions := m.positionsEstimate(o, fields, map[*model.Object]bool{})
	for _, f := range o.Fields {
		if fields[f.Name] && m.keep[o][f.Name] {
			n.Mul(n, m.fieldEstimate(o, f, positions, map[*model.Object]bool{}))
			if n.BitLen() > 128 {
				return n
			}
		}
	}
	return n
}

// positionsEstimate counts the numeric free positions in the record (each
// list's elements ListMax times).
func (m *tlaModule) positionsEstimate(o *model.Object, fields map[string]bool, seen map[*model.Object]bool) int64 {
	if seen[o] {
		return 0
	}
	seen[o] = true
	defer delete(seen, o)
	var k int64
	for _, f := range o.Fields {
		if fields != nil && !fields[f.Name] || !m.keep[o][f.Name] {
			continue
		}
		ft, err := model.ParseType(f.Type)
		if err != nil {
			continue
		}
		here := int64(0)
		if m.free(f) {
			here = 1
		}
		if t := m.nested(o, ft); t != nil {
			here += m.positionsEstimate(t, nil, seen)
		}
		if ft.List {
			here *= int64(max(m.b.listMax, 1))
		}
		k += here
	}
	return k
}

// fieldEstimate bounds the size of field f's set.
func (m *tlaModule) fieldEstimate(o *model.Object, f *model.Field, k int64, seen map[*model.Object]bool) *big.Int {
	ft, err := model.ParseType(f.Type)
	if err != nil {
		return big.NewInt(1)
	}
	elem := big.NewInt(1)
	switch {
	case len(f.Enum) > 0:
		elem = big.NewInt(int64(len(f.Enum)))
	case ft.Ref || ft.Primitive != "" && textPrimitive(ft.Primitive):
		elem = big.NewInt(int64(m.b.strs + len(m.vals.order) + len(m.strs)))
	case ft.Primitive == "boolean":
		elem = big.NewInt(2)
	case ft.Primitive == "integer" || ft.Primitive == "number" || ft.Primitive == "decimal" ||
		m.ticksOn() && (ft.Primitive == "date" || ft.Primitive == "datetime" || ft.Primitive == "duration"):
		// Timestamps and durations are integers of ticks too (with
		// time_ticks; Opaque, one value, without).
		span := m.intsSpan()
		if name := m.intsOf[tlaPair{o, f.Name}]; name != "" {
			c := int64(m.narrowConsts[name])
			if nb := c + (c+1)*max(k, 1); nb < span {
				span = nb
			}
		}
		if sc := declaredScale(f); ft.Primitive == "decimal" && sc >= 0 && sc < m.scale {
			span += int64(m.b.intMax) - int64(m.b.intMin) + 1 // its own multiples (multiplesOf)
		}
		elem = big.NewInt(max(span, 1))
	case ft.Primitive == "":
		if t := m.nested(o, ft); t != nil && !seen[t] {
			seen[t] = true
			for _, tf := range t.Fields {
				if m.keep[t][tf.Name] {
					elem.Mul(elem, m.fieldEstimate(t, tf, k, seen))
				}
			}
			delete(seen, t)
		}
	}
	if !ft.List {
		return elem
	}
	l := m.b.listMax
	if f.MaxLength != nil {
		l = min(l, *f.MaxLength)
	}
	total, pow := big.NewInt(0), big.NewInt(1)
	for range l + 1 {
		total.Add(total, pow)
		pow = new(big.Int).Mul(pow, elem)
	}
	return total
}

// textPrimitive reports whether prim is held as text.
func textPrimitive(prim string) bool {
	switch prim {
	case "string", "text", "uuid", "uri", "email":
		return true
	}
	return false
}
