package gen

import (
	"context"
	"fmt"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/tlacheck"
)

// The rules-domain fuzzer (docs/tla-checking.md, The rules-domain fuzzer):
// random rules over small random objects, each case checked three ways.
// Oracle 1: CEL (internal/expr) by brute force over the original bounded
// domain (today's sets, read from the plain module's Lits and Strings),
// against tlacheck on the generated module. Oracle 2: the plain module
// (before groups and narrowing) against the new one, every verdict equal,
// and the new TypeOK's state count exactly the sum of its parts' sizes,
// computed here from the module's sets and Narrow's definition. And every
// case generated twice, byte for byte. A mutation self-test breaks
// narrowing four ways and asserts the seeds catch each.

// fzField is one field of the fuzzed object, Thing.
type fzField struct {
	name   string
	kind   string // int, intenum, dec, bool, str, strenum, list, slist, opt, item, items
	lo, hi string // bound text ("" for none)
	enum   []string
	maxLen int // lists: 0 for none
}

// fzCase is a fuzzed model: Thing's fields (and Item's bounds on v), its
// rules, the bounds, and an optional .cfg override of IntMax.
type fzCase struct {
	name           string
	fields         []fzField
	itemLo, itemHi string
	rules          []string
	intMin, intMax int
	listMax, strs  int
	cfgIntMax      *int // a .cfg that substitutes IntMax (both modules)
	maxRecords     int  // the brute force's cap (0: 2,000)
}

func (c fzCase) doc() string {
	var b strings.Builder
	b.WriteString("contexts:\n  - name: F\n    objects:\n")
	b.WriteString("      - name: Item\n        kind: value_object\n        fields:\n          - {name: v, type: integer, required: true")
	if c.itemLo != "" {
		b.WriteString(", min: " + c.itemLo)
	}
	if c.itemHi != "" {
		b.WriteString(", max: " + c.itemHi)
	}
	b.WriteString("}\n      - name: Thing\n        kind: aggregate\n        fields:\n")
	for _, f := range c.fields {
		ty := map[string]string{"int": "integer", "intenum": "integer", "dec": "decimal", "decs": "decimal", "bool": "boolean", "str": "string",
			"strenum": "string", "list": "list integer", "slist": "list string", "opt": "integer", "item": "Item", "items": "list Item"}[f.kind]
		fmt.Fprintf(&b, "          - {name: %s, type: %s", f.name, ty)
		if f.kind != "opt" {
			b.WriteString(", required: true")
		}
		if f.kind == "decs" {
			b.WriteString(", scale: 1") // exact: arithmetic on it translates
		}
		if f.lo != "" {
			b.WriteString(", min: " + f.lo)
		}
		if f.hi != "" {
			b.WriteString(", max: " + f.hi)
		}
		if f.maxLen > 0 {
			fmt.Fprintf(&b, ", max_length: %d", f.maxLen)
		}
		if len(f.enum) > 0 {
			var q []string
			for _, e := range f.enum {
				q = append(q, "'"+e+"'")
			}
			b.WriteString(", enum: [" + strings.Join(q, ", ") + "]")
		}
		b.WriteString("}\n")
	}
	b.WriteString("        rules:\n")
	for i, r := range c.rules {
		fmt.Fprintf(&b, "          - {id: R-%03d, expression: %q}\n", i+1, r)
	}
	return b.String()
}

func (c fzCase) project(t testing.TB) *model.Project {
	parsed, err := model.ParseDocument([]byte(c.doc()))
	require.NoError(t, err, c.doc())
	p := &model.Project{Name: "Fz", Namespace: "com.example.fz"}
	_, err = model.ApplyDocument(p, parsed)
	require.NoError(t, err, c.doc())
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{
		"int_min": strconv.Itoa(c.intMin), "int_max": strconv.Itoa(c.intMax), "list_max": strconv.Itoa(c.listMax),
		"string_values": strconv.Itoa(c.strs), "decimal_scale": "1"}}}
	return p
}

// fzModule is a generated rules module: its files and what the oracles
// read of it.
type fzModule struct {
	tla, cfg, wit string
}

const fzName = "F_Thing_rules"

func fzGenerate(t testing.TB, p *model.Project, opts rulesOpts) (fzModule, bool) {
	cfgs, err := Resolve(p, nil)
	require.NoError(t, err)
	out, err := generateWith(p, cfgs, opts)
	require.NoError(t, err)
	var m fzModule
	for _, f := range out.Files {
		switch f.Path {
		case "gen/tla/" + fzName + ".tla":
			m.tla = string(f.Data)
		case "gen/tla/" + fzName + ".cfg":
			m.cfg = string(f.Data)
		case "gen/tla/" + fzName + ".witness.cfg":
			m.wit = string(f.Data)
		}
	}
	return m, m.tla != ""
}

// fzVerdict is one check's result: reached (violated) or not, the first
// state's variables, or the checker's error code.
type fzVerdict struct {
	violated bool
	state    map[string]string
	states   int64
	err      string
}

func fzRun(t testing.TB, m fzModule, check string, cfgIntMax *int) fzVerdict {
	sp, err := tlacheck.Load(fzName, func(name string) ([]byte, error) {
		if name == fzName {
			return []byte(m.tla), nil
		}
		return nil, fmt.Errorf("no module %s", name)
	}, tlacheck.Limits{})
	require.NoError(t, err, m.tla)
	src := oneCheck(m.cfg, "INVARIANT", check)
	if cfgIntMax != nil {
		src = strings.Replace(src, "IntMax <- Default_IntMax", "IntMax = "+strconv.Itoa(*cfgIntMax), 1)
	}
	cfg, err := tlacheck.ParseConfig(fzName+".cfg", []byte(src), tlacheck.Limits{})
	require.NoError(t, err)
	res, err := tlacheck.Check(sp, cfg, tlacheck.Options{Limits: tlacheck.Limits{MaxStates: 200_000}})
	if err != nil {
		return fzVerdict{err: tlacheck.CodeOf(err)}
	}
	v := fzVerdict{violated: res.Verdict == tlacheck.Violated, states: res.Distinct}
	if v.violated && len(res.Trace) > 0 {
		v.state = map[string]string{}
		for _, x := range res.Trace[len(res.Trace)-1].State {
			v.state[x.Name] = x.Value
		}
	}
	return v
}

var (
	fzLitsRe    = regexp.MustCompile(`(?m)^Lits == \{(.*)\}$`)
	fzStrsRe    = regexp.MustCompile(`(?m)^Default_Strings == \{(.*)\}$`)
	fzPartRe    = regexp.MustCompile(`(?m)^\\\* @df object F\.Thing: rules (.*)\n(Part_\w+) == (.*)$`)
	fzGroupRe   = regexp.MustCompile(`(?m)^(Satisfiable_Group_\w+) == ~\(part = "(\w+)"`)
	fzNarrowRe  = regexp.MustCompile(`(?m)^(Ints_\d+) == Narrow\(Ints, \{(.*)\}, (.*)\)$`)
	fzRecordRe  = regexp.MustCompile(`(?m)^D_F_(Thing|Item) == (.*)$`)
	fzWitnessRe = regexp.MustCompile(`(?m)^INVARIANT (\w+)$`)
)

func fzInts(s string) []int64 {
	var out []int64
	for _, x := range strings.Split(s, ",") {
		x = strings.Trim(strings.TrimSpace(x), "()")
		if x == "" {
			continue
		}
		n, err := strconv.ParseInt(x, 10, 64)
		if err == nil {
			out = append(out, n)
		}
	}
	return out
}

// fzDomain is the original bounded domain: each field's values, as CEL
// values (fzAbsent for an optional field left out).
type fzDomain struct {
	ints  []int64 // Ints, sorted
	strs  []string
	sets  map[string][]any
	itemV []int64
}

type fzAbsentT struct{}

var fzAbsent = fzAbsentT{}

func within(vs []int64, lo, hi *int64) []int64 {
	var out []int64
	for _, v := range vs {
		if (lo == nil || v >= *lo) && (hi == nil || v <= *hi) {
			out = append(out, v)
		}
	}
	return out
}

// fzBound is a bound's text in units of 10^-scale, rounded inward.
func fzBound(text string, scale int, up bool) *int64 {
	if text == "" {
		return nil
	}
	f := &model.Field{Type: "decimal"}
	v, err := strconv.ParseFloat(text, 64)
	if err != nil {
		return nil
	}
	if up {
		f.Min = &v
	} else {
		f.Max = &v
	}
	m := &tlaModule{}
	lo, hi := m.fieldBounds(f, scale)
	if up && lo != nil {
		n := lo.Int64()
		return &n
	}
	if !up && hi != nil {
		n := hi.Int64()
		return &n
	}
	return nil
}

func decValue(units int64) float64 {
	v, _ := strconv.ParseFloat(scaledText(units, 1), 64) // from its text
	return v
}

func seqs(elems []any, maxLen int) []any {
	out := []any{[]any{}}
	prev := [][]any{{}}
	for l := 1; l <= maxLen; l++ {
		var next [][]any
		for _, p := range prev {
			for _, e := range elems {
				next = append(next, append(slices.Clone(p), e))
			}
		}
		for _, n := range next {
			out = append(out, n)
		}
		prev = next
	}
	return out
}

func (c fzCase) domain(plain fzModule) fzDomain {
	var d fzDomain
	intMax := c.intMax
	if c.cfgIntMax != nil {
		intMax = *c.cfgIntMax
	}
	set := map[int64]bool{}
	for n := int64(c.intMin); n <= int64(intMax); n++ {
		set[n] = true
	}
	if m := fzLitsRe.FindStringSubmatch(plain.tla); m != nil {
		for _, n := range fzInts(m[1]) {
			set[n] = true
		}
	}
	for n := range set {
		d.ints = append(d.ints, n)
	}
	slices.Sort(d.ints)
	if m := fzStrsRe.FindStringSubmatch(plain.tla); m != nil {
		for _, s := range strings.Split(m[1], ", ") {
			d.strs = append(d.strs, strings.Trim(s, `"`))
		}
	}
	d.itemV = within(d.ints, fzBound(c.itemLo, 0, true), fzBound(c.itemHi, 0, false))
	d.sets = map[string][]any{}
	for _, f := range c.fields {
		d.sets[f.name] = d.values(f, c.listMax)
	}
	return d
}

// values are a field's values in the domain, as CEL values.
func (d fzDomain) values(f fzField, listMax int) []any {
	var vs []any
	listLen := listMax
	if f.maxLen > 0 {
		listLen = min(listLen, f.maxLen)
	}
	switch f.kind {
	case "int", "opt", "list":
		for _, n := range within(d.ints, fzBound(f.lo, 0, true), fzBound(f.hi, 0, false)) {
			vs = append(vs, n)
		}
	case "intenum":
		for _, e := range f.enum {
			n, _ := strconv.ParseInt(e, 10, 64)
			vs = append(vs, n)
		}
	case "dec", "decs":
		for _, n := range within(d.ints, fzBound(f.lo, 1, true), fzBound(f.hi, 1, false)) {
			vs = append(vs, decValue(n))
		}
	case "bool":
		vs = []any{false, true}
	case "str", "slist":
		for _, s := range d.strs {
			vs = append(vs, s)
		}
	case "strenum":
		for _, e := range f.enum {
			vs = append(vs, e)
		}
	case "item", "items":
		for _, n := range d.itemV {
			vs = append(vs, map[string]any{"v": n})
		}
	}
	switch f.kind {
	case "list", "slist", "items":
		vs = seqs(vs, listLen)
	case "opt":
		vs = append(vs, fzAbsent)
	}
	return vs
}

// records calls f with every record of the domain, up to max; false
// when there are more.
func (c fzCase) records(d fzDomain, max int, f func(map[string]any)) bool {
	n := 1
	for _, fl := range c.fields {
		n *= max1(len(d.sets[fl.name]))
		if n > max {
			return false
		}
	}
	idx := make([]int, len(c.fields))
	for {
		rec := map[string]any{}
		for i, fl := range c.fields {
			vs := d.sets[fl.name]
			if len(vs) == 0 {
				continue // no value within the bounds: left out (a rule reading it errs; its module refuses)
			}
			if v := vs[idx[i]]; v != fzAbsent {
				rec[fl.name] = v
			}
		}
		f(rec)
		i := 0
		for ; i < len(idx); i++ {
			idx[i]++
			if idx[i] < max1(len(d.sets[c.fields[i].name])) {
				break
			}
			idx[i] = 0
		}
		if i == len(idx) {
			return true
		}
	}
}

func max1(n int) int { return max(n, 1) }

// fzResult is what a case found wrong; empty when every oracle agrees.
type fzResult struct {
	ran      bool
	failures []string
	// What the case exercised: a narrowed class, several parts, a
	// witness CEL checked, unknowns.
	narrowed, parts, witnessed, unknowns bool
}

func (r *fzResult) failf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

// fzRunState is one case under the oracles.
type fzRunState struct {
	t                testing.TB
	c                fzCase
	d                fzDomain
	mod, plain       fzModule
	plainGroup       fzModule
	parts            []fzPart
	got, before      map[string]fzVerdict
	sat, groupSat    []bool
	allSat, unknowns bool
	eval             func(i int, rec map[string]any) bool
	res              fzResult
}

// fzCheck runs every oracle on c with the new generator's opts.
func fzCheck(t testing.TB, c fzCase, opts rulesOpts) fzResult {
	x := &fzRunState{t: t, c: c}
	p := c.project(t)
	var ok bool
	if x.plain, ok = fzGenerate(t, p, rulesOpts{plain: true}); !ok {
		return x.res // refused (a value past TLC's integers): no module either way
	}
	x.mod, ok = fzGenerate(t, p, opts)
	require.True(t, ok)
	if again, _ := fzGenerate(t, c.project(t), opts); again != x.mod {
		x.res.failf("generated twice, not byte for byte")
	}
	if !x.compile(p) || !x.brute() {
		return x.res // a rule that does not type-check, or past the brute force's cap
	}
	x.res.ran = true
	x.unknowns = strings.Contains(x.mod.tla, "This module has unknowns")
	x.res.narrowed, x.res.parts, x.res.unknowns = fzNarrowRe.MatchString(x.mod.tla), len(x.parts) > 1, x.unknowns
	x.got, x.before = map[string]fzVerdict{}, map[string]fzVerdict{}
	for _, w := range fzWitnessRe.FindAllStringSubmatch(x.mod.wit, -1) {
		x.got[w[1]] = fzRun(t, x.mod, w[1], c.cfgIntMax)
	}
	for _, w := range fzWitnessRe.FindAllStringSubmatch(x.plain.wit, -1) {
		x.before[w[1]] = fzRun(t, x.plain, w[1], c.cfgIntMax)
	}
	x.writePlainGroups()
	for i := range c.rules {
		x.rule(i)
	}
	x.groupsAndAll()
	// The state space is exactly the parts' sum.
	typeOK := fzRun(t, x.mod, "TypeOK", c.cfgIntMax)
	if want, ok := fzStates(c, x.d, x.mod.tla, x.parts); ok && typeOK.err == "" && typeOK.states != want {
		x.res.failf("TypeOK explores %d states, the parts' sizes sum to %d", typeOK.states, want)
	}
	return x.res
}

// compile compiles the rules with CEL, the engine validate uses.
func (x *fzRunState) compile(p *model.Project) bool {
	g := newGenerator(p)
	ctx := model.ContextNamed(p, "F")
	o := model.ObjectNamed(ctx, "Thing")
	sc, err := model.NewScope(expr.New(), p, g.r)
	require.NoError(x.t, err)
	var progs []model.Expression
	for _, r := range x.c.rules {
		pr, iss := sc.Compile(model.RuleVars(g.r, ctx, o), r)
		if len(iss) > 0 {
			return false
		}
		progs = append(progs, pr)
	}
	x.eval = func(i int, rec map[string]any) bool {
		ok, err := progs[i].Eval(context.Background(), model.ObjectVars(rec))
		return err == nil && ok // an error fails a rule
	}
	return true
}

// brute evaluates every rule on every record of the original domain.
func (x *fzRunState) brute() bool {
	x.d = x.c.domain(x.plain)
	maxRecords := x.c.maxRecords
	if maxRecords == 0 {
		maxRecords = 2_000
	}
	x.parts = fzParts(x.mod.tla, len(x.c.rules))
	x.sat, x.groupSat = make([]bool, len(x.c.rules)), make([]bool, len(x.parts))
	return x.c.records(x.d, maxRecords, func(rec map[string]any) {
		one := make([]bool, len(x.c.rules))
		every := true
		for i := range x.c.rules {
			one[i] = x.eval(i, rec)
			x.sat[i] = x.sat[i] || one[i]
			every = every && one[i]
		}
		x.allSat = x.allSat || every
		for k, p := range x.parts {
			all := true
			for _, i := range p.rules {
				all = all && one[i]
			}
			x.groupSat[k] = x.groupSat[k] || all
		}
	})
}

// writePlainGroups writes each group's witness over the plain module's
// operators: today's semantics of the group.
func (x *fzRunState) writePlainGroups() {
	x.plainGroup = x.plain
	for k, p := range x.parts {
		if len(p.rules) < 2 {
			continue
		}
		var calls, us []string
		for _, i := range p.rules {
			call, binds := fzCall(x.plain.tla, i)
			calls, us = append(calls, call), append(us, binds...)
		}
		x.plainGroup.tla = strings.Replace(x.plainGroup.tla, "\n====\n",
			fmt.Sprintf("\nPlainGroup_%d == ~%s\n\n====\n", k, quant(us, "("+strings.Join(calls, " /\\ ")+")")), 1)
	}
}

// rule checks rule i's witness against the plain module's and CEL's.
func (x *fzRunState) rule(i int) {
	name := fmt.Sprintf("Satisfiable_R%03d", i+1)
	v, b := x.got[name], x.before[name]
	if v.err != "" || b.err != "" {
		if v.err != b.err {
			x.res.failf("%s: error %q after, %q before", name, v.err, b.err)
		}
		return
	}
	if v.violated != b.violated {
		x.res.failf("%s: reached %v after, %v before (oracle 2)", name, v.violated, b.violated)
	}
	if x.sat[i] && !v.violated {
		x.res.failf("%s: CEL satisfies it over the original domain, the module never does (oracle 1)", name)
	}
	if x.unknowns || !v.violated {
		return
	}
	if !x.sat[i] {
		x.res.failf("%s: reached, but CEL satisfies it nowhere in the original domain", name)
	}
	rec := fzRecord(x.c, x.d, v.state)
	switch {
	case rec == nil:
		x.res.failf("%s: its witness %v cannot be read", name, v.state)
	case !x.eval(i, rec):
		x.res.failf("%s: its witness %v does not satisfy it by CEL", name, rec)
	}
	x.res.witnessed = true
}

// groupsAndAll checks each group's witness, and every rule at once.
func (x *fzRunState) groupsAndAll() {
	allReached := true
	for k, p := range x.parts {
		allReached = x.group(k, p) && allReached
	}
	b, ok := x.before["Satisfiable_All"]
	if !ok || b.err != "" {
		return
	}
	if all, ok := x.got["Satisfiable_All"]; ok {
		allReached = all.violated
	}
	if b.violated != allReached {
		x.res.failf("every rule at once: reached %v after (derived), %v before (oracle 2)", allReached, b.violated)
	}
	if x.allSat && !allReached {
		x.res.failf("every rule at once: CEL satisfies them, the module's parts do not (oracle 1)")
	}
}

// group checks part k's witness (its rules' own when it has none) and
// says whether it is reached.
func (x *fzRunState) group(k int, p fzPart) bool {
	if p.witness == "" {
		reached := true
		for _, i := range p.rules {
			reached = reached && x.got[fmt.Sprintf("Satisfiable_R%03d", i+1)].violated
		}
		return reached
	}
	v := x.got[p.witness]
	if v.err != "" {
		return false
	}
	if b := fzRun(x.t, x.plainGroup, fmt.Sprintf("PlainGroup_%d", k), x.c.cfgIntMax); b.err == "" && b.violated != v.violated {
		x.res.failf("%s: reached %v after, %v before (oracle 2)", p.witness, v.violated, b.violated)
	}
	if x.groupSat[k] && !v.violated {
		x.res.failf("%s: CEL satisfies the group, the module never does (oracle 1)", p.witness)
	}
	if !x.unknowns && v.violated && !x.groupSat[k] {
		x.res.failf("%s: reached, but CEL satisfies the group nowhere", p.witness)
	}
	return v.violated
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// fzCall is the plain module's call of rule i's operator with its
// unknowns, and their bindings.
func fzCall(tla string, i int) (string, []string) {
	op := fmt.Sprintf("R%03d", i+1)
	m := regexp.MustCompile(`(?m)^` + op + `\(o(.*)\) ==$`).FindStringSubmatch(tla)
	if m == nil {
		return "TRUE", nil
	}
	var us []string
	for _, u := range strings.Split(strings.TrimPrefix(m[1], ", "), ", ") {
		if u != "" {
			us = append(us, u)
		}
	}
	return op + "(" + strings.Join(append([]string{"self"}, us...), ", ") + ")", unknownBinds(us)
}

// fzPart is a part of the new module: its rules (indexes), group witness
// and record (its fields' sets as written).
type fzPart struct {
	rules   []int
	witness string
	record  string
	tag     string
}

func fzParts(tla string, n int) []fzPart {
	ms := fzPartRe.FindAllStringSubmatch(tla, -1)
	if len(ms) == 0 {
		p := fzPart{}
		for i := range n {
			p.rules = append(p.rules, i)
		}
		if n > 1 {
			p.witness = "Satisfiable_All"
		}
		if m := fzRecordRe.FindAllStringSubmatch(tla, -1); m != nil {
			for _, x := range m {
				if x[1] == "Thing" {
					p.record = x[2]
				}
			}
		}
		return []fzPart{p}
	}
	groups := map[string]string{}
	for _, g := range fzGroupRe.FindAllStringSubmatch(tla, -1) {
		groups[g[2]] = g[1]
	}
	var out []fzPart
	for _, m := range ms {
		p := fzPart{tag: m[2], witness: groups[m[2]], record: m[3]}
		for _, id := range strings.Split(m[1], ", ") {
			k, _ := strconv.Atoi(strings.TrimPrefix(id, "R-"))
			p.rules = append(p.rules, k-1)
		}
		out = append(out, p)
	}
	return out
}

// fzRecord is a witness's record as CEL values, every field the record
// lacks given its domain's first value (no rule reads it).
func fzRecord(c fzCase, d fzDomain, state map[string]string) map[string]any {
	self, ok := state["self"]
	if !ok {
		return nil
	}
	v, rest := parseTLAValue(self)
	if strings.TrimSpace(rest) != "" {
		return nil
	}
	rec, _ := v.(map[string]any)
	out := map[string]any{}
	for _, f := range c.fields {
		x, ok := rec[f.name]
		if !ok {
			if vs := d.sets[f.name]; len(vs) > 0 && vs[0] != fzAbsent {
				out[f.name] = vs[0]
			}
			continue
		}
		if n, ok := x.(int64); ok && (f.kind == "dec" || f.kind == "decs") {
			x = decValue(n)
		}
		out[f.name] = x
	}
	return out
}

// parseTLAValue reads a value as tlacheck prints it: integers, strings,
// booleans, sequences and records.
func parseTLAValue(s string) (any, string) {
	s = strings.TrimLeft(s, " ")
	switch {
	case strings.HasPrefix(s, "TRUE"):
		return true, s[4:]
	case strings.HasPrefix(s, "FALSE"):
		return false, s[5:]
	case strings.HasPrefix(s, `"`):
		end := strings.Index(s[1:], `"`)
		return s[1 : end+1], s[end+2:]
	case strings.HasPrefix(s, "<<"):
		var out []any
		s = strings.TrimLeft(s[2:], " ")
		for !strings.HasPrefix(s, ">>") {
			var v any
			v, s = parseTLAValue(s)
			out = append(out, v)
			s = strings.TrimLeft(strings.TrimPrefix(strings.TrimLeft(s, " "), ","), " ")
		}
		if out == nil {
			out = []any{}
		}
		return out, s[2:]
	case strings.HasPrefix(s, "["):
		out := map[string]any{}
		s = s[1:]
		for {
			s = strings.TrimLeft(s, " ")
			if strings.HasPrefix(s, "]") {
				return out, s[1:]
			}
			name, after, _ := strings.Cut(s, " |-> ")
			var v any
			v, s = parseTLAValue(after)
			out[strings.TrimSpace(name)] = v
			s = strings.TrimPrefix(strings.TrimLeft(s, " "), ",")
		}
	}
	i := 0
	for i < len(s) && (s[i] == '-' || (s[i] >= '0' && s[i] <= '9')) {
		i++
	}
	n, _ := strconv.ParseInt(s[:i], 10, 64)
	return n, s[i:]
}

// fzStates is the sum of the new module's parts' sizes, from its records
// as written: each field's set is today's (the domain) or, for a field
// over Ints_k, Narrow's definition of it computed here.
func fzStates(c fzCase, d fzDomain, tla string, parts []fzPart) (int64, bool) {
	z := fzSizer{c: c, d: d, narrow: map[string][]int64{}}
	for _, m := range fzNarrowRe.FindAllStringSubmatch(tla, -1) {
		k, ok := evalK(m[3], c.listMax)
		if !ok {
			return 0, false
		}
		z.narrow[m[1]] = goNarrow(d.ints, fzInts(m[2]), k)
	}
	for _, x := range fzRecordRe.FindAllStringSubmatch(tla, -1) {
		if x[1] == "Item" {
			z.itemRec = x[2]
		}
	}
	var total int64
	for _, p := range parts {
		if p.record == "Opaque" || p.record == "" {
			total++
			continue
		}
		size := int64(1)
		for _, fd := range splitRecord(p.record) {
			name, text, _ := strings.Cut(fd, " : ")
			n, ok := z.size(name, text)
			if !ok {
				return 0, false
			}
			size *= n
		}
		total += size
	}
	return total, true
}

// fzSizer sizes the sets a module writes for the case's fields.
type fzSizer struct {
	c       fzCase
	d       fzDomain
	narrow  map[string][]int64 // Ints_k's values, by Narrow's definition
	itemRec string
}

// ints is the size of an integer set as written (over Ints or Ints_k),
// cut by the bounds.
func (z fzSizer) ints(text string, lo, hi *int64) int64 {
	base := z.d.ints
	for name, vs := range z.narrow {
		if strings.Contains(text, name+",") || strings.Contains(text, name+")") || strings.HasSuffix(text, name) {
			base = vs
		}
	}
	return int64(len(within(base, lo, hi)))
}

// size is a field's set's size, its set written as text.
func (z fzSizer) size(name, text string) (int64, bool) {
	var f *fzField
	for i := range z.c.fields {
		if z.c.fields[i].name == name {
			f = &z.c.fields[i]
		}
	}
	if f == nil {
		return 0, false
	}
	var n int64
	switch f.kind {
	case "int", "list":
		n = z.ints(text, fzBound(f.lo, 0, true), fzBound(f.hi, 0, false))
	case "dec", "decs":
		n = z.ints(text, fzBound(f.lo, 1, true), fzBound(f.hi, 1, false))
	case "item", "items":
		n = 1
		if z.itemRec != "Opaque" {
			for _, ifd := range splitRecord(z.itemRec) {
				_, it, _ := strings.Cut(ifd, " : ")
				n *= z.ints(it, fzBound(z.c.itemLo, 0, true), fzBound(z.c.itemHi, 0, false))
			}
		}
	case "slist":
		n = int64(len(z.d.strs))
	case "opt":
		n = int64(len(z.d.sets[f.name])) - 1 // absent is no TLA+ value
	default:
		n = int64(len(z.d.sets[f.name]))
	}
	if f.kind != "list" && f.kind != "slist" && f.kind != "items" {
		return n, true
	}
	listLen := z.c.listMax
	if f.maxLen > 0 {
		listLen = min(listLen, f.maxLen)
	}
	var sum, pow int64 = 0, 1
	for range listLen + 1 {
		sum += pow
		pow *= n
	}
	return sum, true
}

// splitRecord splits "[a : X, b : Y]" at its top-level commas.
func splitRecord(rec string) []string {
	rec = strings.TrimSuffix(strings.TrimPrefix(rec, "["), "]")
	var out []string
	depth, start := 0, 0
	for i, r := range rec {
		switch r {
		case '(', '[', '{', '<':
			depth++
		case ')', ']', '}', '>':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, strings.TrimSpace(rec[start:i]))
				start = i + 1
			}
		}
	}
	return append(out, strings.TrimSpace(rec[start:]))
}

// evalK evaluates a class's k as the generator writes it: sums of
// products of 1, ListMax and Min2(ListMax, n), under Max2.
func evalK(s string, listMax int) (int, bool) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "Max2(") && strings.HasSuffix(s, ")") {
		inner := s[5 : len(s)-1]
		depth := 0
		for i, r := range inner {
			switch r {
			case '(':
				depth++
			case ')':
				depth--
			case ',':
				if depth == 0 {
					a, ok1 := evalK(inner[:i], listMax)
					b, ok2 := evalK(inner[i+1:], listMax)
					return max(a, b), ok1 && ok2
				}
			}
		}
		return 0, false
	}
	total := 0
	for _, term := range strings.Split(s, " + ") {
		prod := 1
		for _, f := range strings.Split(term, " * ") {
			switch {
			case f == "ListMax":
				prod *= listMax
			case strings.HasPrefix(f, "Min2(ListMax, "):
				n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(f, "Min2(ListMax, "), ")"))
				if err != nil {
					return 0, false
				}
				prod *= min(listMax, n)
			default:
				n, err := strconv.Atoi(f)
				if err != nil {
					return 0, false
				}
				prod *= n
			}
		}
		total += prod
	}
	return total, true
}

// goNarrow is Narrow(S, C, k) as docs/generation.md defines it.
func goNarrow(s, c []int64, k int) []int64 {
	var out []int64
	for _, x := range s {
		if slices.Contains(c, x) {
			out = append(out, x)
			continue
		}
		below := slices.ContainsFunc(c, func(v int64) bool { return v < x })
		n := 0
		for _, y := range s {
			if below && y < x && !slices.ContainsFunc(c, func(v int64) bool { return y <= v && v < x }) {
				n++
			}
			if !below && x < y && !slices.ContainsFunc(c, func(v int64) bool { return x < v && v <= y }) {
				n++
			}
		}
		if n < k {
			out = append(out, x)
		}
	}
	return out
}

// Seeds: every construct a review found, and the argument's cases.
func fzSeeds() []fzCase {
	i := func(n string, lo, hi string) fzField { return fzField{name: n, kind: "int", lo: lo, hi: hi} }
	base := func(name string, fields []fzField, rules ...string) fzCase {
		return fzCase{name: name, fields: fields, rules: rules, intMin: -2, intMax: 3, listMax: 2, strs: 2}
	}
	small := func(c fzCase) fzCase { c.listMax = 1; return c }
	narrowB := func(c fzCase) fzCase { c.intMin, c.intMax = -1, 1; return c }
	oneStr := func(c fzCase) fzCase { c.strs = 1; return c }
	seventeen := []string{}
	for k := range 17 {
		seventeen = append(seventeen, fmt.Sprintf("a != %d", 20+k))
	}
	fixedMax := 5
	out := []fzCase{
		base("days beside 1500 and 2500", []fzField{i("days", "0", "60"), i("fee", "0", "2500")}, "days <= 7", "fee == 1500 || fee == 2500"),
		base("multiplicity: a < b < 7", []fzField{i("a", "", ""), i("b", "", "")}, "a < b && b < 7"),
		narrowB(base("three in one gap beside d == 55", []fzField{i("a", "", ""), i("b", "", ""), i("c", "", ""), {name: "d", kind: "intenum", enum: []string{"55"}}},
			"a > 50 && a < b && b < c && c < 60", "d > 0")),
		base("bounds as constants", []fzField{i("a", "55", ""), i("b", "", "56"), i("d", "", "")}, "a > 50 && b < 60 && a < b", "d == 55"),
		base("subset of Ints: a > 7 && b > a", []fzField{i("a", "", ""), i("b", "", "")}, "a > 7 && b > a"),
		narrowB(base("arithmetic: a * 3 == b beside c == 33", []fzField{i("a", "", ""), i("b", "", ""), {name: "c", kind: "intenum", enum: []string{"33"}}}, "a * 3 == b && a > 10", "c == 33")),
		base("arithmetic: a * a == 2500 beside c == 50", []fzField{i("a", "", ""), i("c", "", "")}, "a * a == 2500", "c == 50"),
		base("a + b > 7", []fzField{i("a", "", ""), i("b", "", "")}, "a + b > 7"),
		base("documented forms", []fzField{i("n", "", "")}, "n * 2 == 100", "n / 2 == 50", "-n == 100", "n + 5 == 100"),
		base("division by -2 and modulo", []fzField{i("a", "", "")}, "a / -2 == 1", "a % 3 == 2"),
		oneStr(base("counts: size(xs + ys) == a", []fzField{{name: "xs", kind: "slist"}, {name: "ys", kind: "slist"}, i("a", "", ""), i("c", "", "")},
			"size(xs + ys) == a && size(xs) == 2 && size(ys) == 2", "c == 5")),
		oneStr(base("count flow through ?:", []fzField{{name: "xs", kind: "slist"}, {name: "ys", kind: "slist"}, {name: "b", kind: "bool"}, i("a", "", ""), i("c", "", "")},
			"(b ? size(xs + ys) : 2) == a && size(xs) == 2 && size(ys) == 2 && b", "c == 5")),
		oneStr(base("count flow through in", []fzField{{name: "xs", kind: "slist"}, {name: "ys", kind: "slist"}, i("a", "", ""), i("c", "", "")},
			"size(xs + ys) in [a, 3] && size(xs) == 2 && size(ys) == 2 && a != 3", "c == 5")),
		small(base("count flow through a list", []fzField{{name: "xs", kind: "slist"}, {name: "ys", kind: "list"}, i("c", "", "")},
			"[size(xs)] == ys", "c == 5")),
		base("counts meeting counts", []fzField{{name: "xs", kind: "list"}}, "xs.filter(v, v > 3).size() == size(xs)"),
		base("size(xs) > a", []fzField{{name: "xs", kind: "list"}, i("a", "", "")}, "size(xs) > a"),
		base("all over a field", []fzField{{name: "xs", kind: "list"}, i("a", "", "")}, "xs.all(v, v > a) && size(xs) == 2"),
		base("exists and exists_one", []fzField{{name: "xs", kind: "list", maxLen: 2}}, "xs.exists(v, v == 1) || xs.exists_one(v, v > 2)"),
		base("sums", []fzField{{name: "xs", kind: "list"}}, "xs.map(v, v > 0, v * 2).sum() >= 0 && xs.map(v, -v).sum() <= 0"),
		base("in and concatenation", []fzField{{name: "xs", kind: "list"}, {name: "k", kind: "intenum", enum: []string{"1", "2"}}},
			"k in xs && (xs + [k]).size() > 1 && [1, 2] == [1, 2]"),
		base("numeric ?: with / and %", []fzField{{name: "k", kind: "intenum", enum: []string{"1", "2"}}}, "(k > 1 ? k / 2 : -k % 2) <= 1"),
		base("numeric ?: of a field", []fzField{{name: "b", kind: "bool"}, i("a", "", ""), i("c", "", "")}, "(b ? a : 5) > c"),
		base("decimals: int(d), finer literal", []fzField{{name: "d", kind: "dec", lo: "0"}}, "int(d) >= 0 && d * 2.0 >= 0.05"),
		base("a string function beside k == 1", []fzField{{name: "s", kind: "str"}, {name: "k", kind: "intenum", enum: []string{"1", "2"}}}, "size(s) > 0 || k == 1"),
		base("string against an enum", []fzField{{name: "tag", kind: "str"}, {name: "kind", kind: "strenum", enum: []string{"cafe", "x"}}},
			"tag == kind", "kind != 'cafe' && kind != 'y'", "tag != 's2'"),
		base("integer against an integer enum", []fzField{i("n", "", ""), {name: "level", kind: "intenum", enum: []string{"7", "9"}}}, "n == level"),
		base("decimal enum and double(level)", []fzField{{name: "price", kind: "dec"}, {name: "level", kind: "intenum", enum: []string{"7", "9"}}, {name: "d", kind: "dec"}},
			"price > 1.0", "price < 0.5", "decimal(level) == d"),
		base("exact decimals (scale 1)", []fzField{{name: "d", kind: "decs"}, {name: "e", kind: "decs"}},
			"d * 3.0 == 0.6", "d + e == 0.3", "d * 2.0 == 0.05", "decimals.divide(1, d, 0) > 2.0", "decimals.round(d * e, 1, 'half_even') == 0.0"),
		base("two units in one atom", []fzField{i("a", "", ""), {name: "d", kind: "dec"}}, "(a > 3) == (d > 1.5)"),
		base("min 0.15 at scale 1", []fzField{{name: "d", kind: "dec", lo: "0.15", hi: "0.3"}}, "d < 0.3", "d > 0.1"),
		base("a bound not in Ints", []fzField{i("a", "2", "50"), i("b", "", "")}, "a > 2 && a < 50", "b == 7"),
		base("optional reads", []fzField{{name: "opt", kind: "opt"}, i("a", "", "")}, "has(self.opt) && opt > 2", "!(has(self.opt) && opt > a)"),
		base("from != to", []fzField{{name: "from", kind: "str"}, {name: "to", kind: "str"}}, "from != to"),
		base("two field-less rules", []fzField{i("a", "", "")}, "1 < 2", "size('ab') > 1 || 2 > 1", "a > 1"),
		base("empty C: a < b < c", []fzField{i("a", "", ""), i("b", "", ""), i("c", "", "")}, "a < b && b < c"),
		narrowB(base("a chain in the top gap", []fzField{i("a", "", ""), i("b", "", ""), i("c", "", ""), {name: "d", kind: "intenum", enum: []string{"20"}}}, "a > 7 && a < b && b < c", "d == 20")),
		narrowB(base("a chain in the bottom gap", []fzField{i("a", "", ""), i("b", "", ""), i("c", "", ""), {name: "d", kind: "intenum", enum: []string{"-20"}}}, "c < -7 && a < b && b < c", "d == -20")),
		base("list of objects with a nested integer", []fzField{{name: "items", kind: "items"}, i("a", "", "")}, "items.all(it, it.v > a) && size(items) == 2"),
		{name: "shared pair, k from the larger part", fields: []fzField{{name: "p", kind: "item"}, {name: "q", kind: "item"}, {name: "items", kind: "items"}},
			rules: []string{"p.v < 2", "q.v > 3", "items.exists(it, it.v == q.v) && size(items) == 2"}, intMin: -1, intMax: 1, listMax: 2, strs: 1},
		{name: "k from the largest part, along lists", fields: []fzField{{name: "p", kind: "item"}, {name: "xs", kind: "items", maxLen: 1},
			{name: "ys", kind: "items"}, {name: "c", kind: "int", lo: "9", hi: "15"}},
			rules:  []string{"p.v > 10", "xs.all(x, x.v > 10) && size(xs) == 1", "size(ys) == 2 && ys.exists(a, ys.exists(b, a.v > 10 && a.v < b.v))", "c == 11 || c == 14"},
			itemLo: "9", itemHi: "50", intMin: -2, intMax: 3, listMax: 2, strs: 1, maxRecords: 25_000},
		base("two groups, one class", []fzField{{name: "p", kind: "item"}, {name: "q", kind: "item"}}, "p.v > 5", "q.v < 3"),
		base("more than 16 literals", []fzField{i("a", "", ""), i("b", "", "")}, strings.Join(seventeen, " && "), "b < a"),
		{name: "a .cfg bounds override", fields: []fzField{i("a", "", ""), i("b", "", "")}, rules: []string{"a < b && b < 2", "a > 4"},
			intMin: -1, intMax: 1, listMax: 1, strs: 1, cfgIntMax: &fixedMax},
	}
	return out
}

// fzRandom draws a case from r: fields, then rules over them from a
// grammar of depth at most 3.
func fzRandom(r *rand.Rand) fzCase {
	c := fzCase{intMin: -1 - r.IntN(2), intMax: 1 + r.IntN(2), listMax: 1 + r.IntN(2), strs: 1 + r.IntN(2)}
	kinds := []string{"int", "int", "int", "intenum", "dec", "decs", "bool", "str", "strenum", "list", "slist", "opt", "item", "items"}
	if r.IntN(4) == 0 {
		c.itemLo = strconv.Itoa(r.IntN(3) - 1)
	}
	if r.IntN(4) == 0 {
		c.itemHi = strconv.Itoa(3 + r.IntN(20))
	}
	if r.IntN(6) == 0 {
		alt := c.intMax + 1 + r.IntN(3) // a .cfg that substitutes IntMax
		c.cfgIntMax = &alt
	}
	n := 1 + r.IntN(4)
	for k := range n {
		f := fzField{name: string(rune('a' + k)), kind: kinds[r.IntN(len(kinds))]}
		if (f.kind == "list" || f.kind == "slist" || f.kind == "items") && r.IntN(3) == 0 {
			f.maxLen = 1
		}
		if f.kind == "strenum" {
			f.enum = []string{"s1", "x", "y"}[:1+r.IntN(3)]
		}
		if (f.kind == "int" || f.kind == "list") && r.IntN(3) == 0 {
			f.lo = strconv.Itoa(r.IntN(5) - 2)
		}
		if f.kind == "int" && r.IntN(3) == 0 {
			f.hi = strconv.Itoa(5 + r.IntN(50))
		}
		if f.kind == "intenum" {
			f.enum = []string{strconv.Itoa(r.IntN(10)), strconv.Itoa(10 + r.IntN(10))}
		}
		c.fields = append(c.fields, f)
	}
	g := fzGrammar{r: r, c: &c}
	for range 1 + r.IntN(3) {
		c.rules = append(c.rules, g.boolean(3))
	}
	return c
}

type fzGrammar struct {
	r *rand.Rand
	c *fzCase
}

// decimalAtom is an atom over a decimal: one without a declared scale
// compared with a literal or an int, else one with a declared scale in
// sums, products, finer literals, rounding and division, exact in TLA+.
func (g fzGrammar) decimalAtom() string {
	if d := g.pick("dec"); d != "" {
		return []string{d + " > " + []string{"0.5", "1.5", "0.0", "0.25"}[g.r.IntN(4)], "decimal(" + cmpOr(g.pick("int"), "1") + ") == " + d}[g.r.IntN(2)]
	}
	d := g.pick("decs")
	if d == "" {
		return ""
	}
	e := cmpOr(g.pick("decs", "int"), "1")
	return []string{d + " + 0.1 " + g.cmp() + " " + e, d + " * " + e + " " + g.cmp() + " 0.25", d + " * " + d + " < 0.05",
		"decimals.round(" + d + " * 1.5, 1) == 0.3", "decimals.divide(" + d + ", 2, 1, 'half_even') " + g.cmp() + " 0.1",
		"decimals.divide(" + e + ", " + d + ", 0) > 1.0", "0.1 + 0.2 == " + d}[g.r.IntN(7)]
}

func (g fzGrammar) pick(kinds ...string) string {
	var names []string
	for _, f := range g.c.fields {
		if slices.Contains(kinds, f.kind) {
			names = append(names, f.name)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return names[g.r.IntN(len(names))]
}

func (g fzGrammar) lit() string {
	far := []int{50, 55, 100}
	if g.r.IntN(5) == 0 {
		return strconv.Itoa(far[g.r.IntN(len(far))])
	}
	return strconv.Itoa(g.r.IntN(17) - 4)
}

func (g fzGrammar) integer(depth int) string {
	if depth <= 0 || g.r.IntN(3) > 0 { // mostly a leaf: comparisons of fields and literals narrow
		if f := g.pick("int", "intenum"); f != "" && g.r.IntN(3) > 0 {
			return f
		}
		return g.lit()
	}
	switch g.r.IntN(9) {
	case 0:
		return "(" + g.integer(depth-1) + " + " + g.integer(depth-1) + ")"
	case 1:
		return "(" + g.integer(depth-1) + " - " + g.integer(depth-1) + ")"
	case 2:
		return "(" + g.integer(depth-1) + " * " + strconv.Itoa(1+g.r.IntN(3)) + ")"
	case 3:
		return "(" + g.integer(depth-1) + " / " + []string{"2", "-2", "3"}[g.r.IntN(3)] + ")"
	case 4:
		return "(" + g.integer(depth-1) + " % 3)"
	case 5:
		if l := g.pick("list"); l != "" {
			return "size(" + l + ")"
		}
	case 6:
		if b := g.pick("bool"); b != "" {
			return "(" + b + " ? " + g.integer(depth-1) + " : " + g.integer(depth-1) + ")"
		}
	case 7:
		if d := g.pick("dec"); d != "" {
			return "int(" + d + ")"
		}
	case 8:
		if l := g.pick("list"); l != "" {
			return l + ".map(v, v * 2).sum()"
		}
	}
	return "-" + g.integer(depth-1)
}

func (g fzGrammar) cmp() string {
	return []string{"<", "<=", ">", ">=", "==", "!="}[g.r.IntN(6)]
}

// stringAtom compares a string or a string list's size, or is "".
func (g fzGrammar) stringAtom() string {
	if s := g.pick("str", "strenum"); s != "" {
		return []string{s + " == 's1'", s + ".startsWith('a')", s + " != " + cmpOr(g.pick("str", "strenum"), "'x'")}[g.r.IntN(3)]
	}
	if l := g.pick("slist"); l != "" {
		return "size(" + l + " + " + cmpOr(g.pick("slist"), "['x']") + ") " + g.cmp() + " " + g.integer(1)
	}
	return ""
}

// itemAtom reads an Item's v, in a list or not, or is "".
func (g fzGrammar) itemAtom() string {
	if it := g.pick("items"); it != "" {
		return []string{it + ".all(x, x.v " + g.cmp() + " " + g.integer(1) + ")",
			it + ".exists(x, " + it + ".exists(y, x.v < y.v))"}[g.r.IntN(2)]
	}
	if it := g.pick("item"); it != "" {
		return it + ".v " + g.cmp() + " " + g.integer(1)
	}
	return ""
}

func (g fzGrammar) boolean(depth int) string {
	if depth > 0 && g.r.IntN(3) == 0 {
		switch g.r.IntN(4) {
		case 0:
			return "!(" + g.boolean(depth-1) + ")"
		case 1:
			return "(" + g.boolean(depth-1) + " && " + g.boolean(depth-1) + ")"
		case 2:
			return "(" + g.boolean(depth-1) + " || " + g.boolean(depth-1) + ")"
		case 3:
			return "(" + g.boolean(depth-1) + " ? " + g.boolean(depth-1) + " : " + g.boolean(depth-1) + ")"
		}
	}
	for range 4 {
		switch g.r.IntN(11) {
		case 0, 1, 2:
			return g.integer(depth-1) + " " + g.cmp() + " " + g.integer(depth-1)
		case 3:
			return g.integer(1) + " in [" + g.integer(1) + ", " + g.lit() + "]"
		case 4:
			if l := g.pick("list"); l != "" {
				return []string{l + ".all(v, v " + g.cmp() + " " + g.integer(1) + ")", l + ".exists(v, v " + g.cmp() + " " + g.lit() + ")",
					l + ".exists_one(v, v > " + g.lit() + ")", l + ".filter(v, v > " + g.lit() + ").size() " + g.cmp() + " " + g.integer(1),
					g.integer(1) + " in " + l}[g.r.IntN(5)]
			}
		case 5:
			if b := g.pick("bool"); b != "" {
				return b
			}
		case 6:
			if o := g.pick("opt"); o != "" {
				return []string{"has(self." + o + ")", o + " > " + g.lit()}[g.r.IntN(2)]
			}
		case 7:
			if a := g.stringAtom(); a != "" {
				return a
			}
		case 8:
			if a := g.decimalAtom(); a != "" {
				return a
			}
		case 9:
			if a := g.itemAtom(); a != "" {
				return a
			}
		case 10:
			if l := g.pick("list"); l != "" {
				return "size(" + l + " + [" + g.integer(1) + "]) " + g.cmp() + " " + g.integer(1)
			}
		}
	}
	return g.integer(depth-1) + " " + g.cmp() + " " + g.lit()
}

// The seeds and fixed-seed random cases, under every oracle.
func TestTLA_RulesDomainsSound(t *testing.T) {
	t.Parallel()
	ran := 0
	seen := map[string]int{}
	count := func(res fzResult) {
		for name, ok := range map[string]bool{"narrowed": res.narrowed, "parts": res.parts, "witnessed": res.witnessed, "unknowns": res.unknowns} {
			if ok {
				seen[name]++
			}
		}
	}
	for _, c := range fzSeeds() {
		res := fzCheck(t, c, rulesOpts{})
		assert.Empty(t, res.failures, "%s\n%s", c.name, c.doc())
		if res.ran {
			ran++
			count(res)
		}
	}
	assert.Equal(t, len(fzSeeds()), ran, "every seed runs (not refused, under the record cap)")
	r := rand.New(rand.NewPCG(59, 1))
	n, random := fzRandomCases, 0
	for k := 0; k < n*4 && random < n; k++ {
		c := fzRandom(r)
		c.name = fmt.Sprintf("random %d", k)
		res := fzCheck(t, c, rulesOpts{})
		assert.Empty(t, res.failures, "%s\n%s", c.name, c.doc())
		if res.ran {
			random++
			count(res)
		}
	}
	assert.Equal(t, n, random, "random cases run")
	for _, what := range []string{"narrowed", "parts", "witnessed", "unknowns"} {
		assert.Positive(t, seen[what], "no case %s", what)
	}
	t.Logf("random cases: %d; seeds and random cases: %v", random, seen)
}

// Each way to break narrowing is caught by some seed: the oracles can
// see what they are for.
func TestTLA_RulesDomainsFuzzerCatchesBrokenNarrowing(t *testing.T) {
	t.Parallel()
	for _, mut := range []rulesMutation{mutateKOne, mutateNoBounds, mutateArithmetic, mutateCounts, mutateOnePart, mutateNoListFactor} {
		caught := ""
		for _, c := range fzSeeds() {
			if res := fzCheck(t, c, rulesOpts{mutate: mut}); len(res.failures) > 0 {
				caught = c.name + ": " + res.failures[0]
				break
			}
		}
		assert.NotEmpty(t, caught, "mutation %d is caught by no seed", mut)
		t.Logf("mutation %d: %s", mut, caught)
	}
}

// The open-ended run: go test ./internal/gen -run '^$' -fuzz
// FuzzTLA_RulesDomains -fuzztime 10m. The fuzzer's bytes seed the case's
// draws; its cap on records is 20,000.
func FuzzTLA_RulesDomains(f *testing.F) {
	for k := range uint64(16) {
		f.Add(k, uint64(59))
	}
	f.Fuzz(func(t *testing.T, a, b uint64) {
		c := fzRandom(rand.New(rand.NewPCG(a, b)))
		c.maxRecords = 20_000
		res := fzCheck(t, c, rulesOpts{})
		assert.Empty(t, res.failures, "%s", c.doc())
	})
}
