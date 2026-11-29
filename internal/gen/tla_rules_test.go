package gen

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
	"github.com/SandwichLabs/domainforge/internal/expr"
	"github.com/SandwichLabs/domainforge/internal/goldentest"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/tlacheck"
)

// rulesFixtures are the projects whose rules modules the tests below
// generate: checkout (decimal_scale 2), hostile (1), and the pilot's two
// wide aggregates (issue #59).
func rulesFixtures(t *testing.T) map[string]*model.Project {
	t.Helper()
	out := map[string]*model.Project{}
	p := loadExample(t)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{"decimal_scale": "2"}}}
	out["checkout"] = p
	for _, fx := range []struct{ name, scale string }{{"hostile", "1"}, {"condo", ""}, {"condo-relocation", ""}} {
		data, err := os.ReadFile(filepath.Join("testdata", "tla", fx.name+".yaml"))
		require.NoError(t, err)
		p := projectFrom(t, string(data))
		gt := &model.GenTarget{Name: TargetTLA, Enabled: new(true)}
		if fx.scale != "" {
			gt.Settings = map[string]string{"decimal_scale": fx.scale}
		}
		p.Gen = []*model.GenTarget{gt}
		out[fx.name] = p
	}
	return out
}

// rulesFiles generates p with opts and returns its rules modules' files.
func rulesFiles(t *testing.T, p *model.Project, opts rulesOpts) map[string][]byte {
	t.Helper()
	cfgs, err := Resolve(p, nil)
	require.NoError(t, err)
	out, err := generateWith(p, cfgs, opts)
	require.NoError(t, err)
	files := map[string][]byte{}
	for _, f := range out.Files {
		if f.Target == TargetTLA && strings.Contains(filepath.Base(f.Path), "_rules.") {
			files[filepath.Base(f.Path)] = f.Data
		}
	}
	return files
}

// The off switch (rulesOpts.plain, tests only) writes the rules modules
// exactly as they were before groups and narrowing (testdata/tla/plain,
// written by the generator of that time; never rewritten by -update):
// the fuzzer's "before" is that generator, byte for byte.
func TestTLA_PlainRulesModulesArePinned(t *testing.T) {
	// Not parallel: with -update it rewrites a directory other tests read.
	for name, p := range rulesFixtures(t) {
		dir := filepath.Join("testdata", "tla", "plain", name)
		got := rulesFiles(t, p, rulesOpts{plain: true})
		if goldentest.Update() {
			// Re-pinned when the translation itself changes (exact
			// decimals, issue #59 items 4-5); Oracle 2 still compares the
			// plain module's verdicts with the factored one's.
			require.NoError(t, os.RemoveAll(dir))
			require.NoError(t, os.MkdirAll(dir, 0o755))
			for file, data := range got {
				require.NoError(t, os.WriteFile(filepath.Join(dir, file), data, 0o644))
			}
		}
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		assert.Len(t, entries, len(got), name)
		for file, data := range got {
			want, err := os.ReadFile(filepath.Join(dir, file))
			require.NoError(t, err, "%s/%s", name, file)
			assert.Equal(t, string(want), string(data), "%s/%s", name, file)
		}
	}
}

// runCheck runs one check of a generated module with the Go checker.
func runCheck(t *testing.T, files map[string][]byte, module, cfgName, check string) (*tlacheck.Result, error) {
	t.Helper()
	sp, err := tlacheck.Load(module, reader(files), tlacheck.Limits{})
	require.NoError(t, err)
	cfg, err := tlacheck.ParseConfig(cfgName, []byte(oneCheck(string(files[cfgName]), "INVARIANT", check)), tlacheck.Limits{})
	require.NoError(t, err)
	return tlacheck.Check(sp, cfg, tlacheck.Options{})
}

// The pilot's wide aggregates (issue #59): CondominiumProject, past the
// checker's set cap as one product, checks in three parts with three
// fields narrowed, trustworthy; RelocationClaim's money fields meet in
// arithmetic, so its one group stays past the cap: the over-cap fallback
// checks each rule alone, and the group's verdict is unchecked.
func TestTLA_CondoPilot(t *testing.T) {
	t.Parallel()
	fx := rulesFixtures(t)
	condo := rulesFiles(t, fx["condo"], rulesOpts{})
	tla := string(condo["Condo_CondominiumProject_rules.tla"])
	for _, want := range []string{
		"Part_R001 == [isConversion : BOOLEAN, postJan2012 : BOOLEAN, unitCount : WithinOf(Ints_1, 1, 500)",
		"Ints_1 == Narrow(Ints, {1, 5, 6, 500}, 1)",
		"Ints_2 == Narrow(Ints, {0, 200, 1000}, 1)",
		"Ints_3 == Narrow(Ints, {0, 90, 365}, 1)",
		"Satisfiable_Group_R001 == ~(part = \"Part_R001\" /\\ (R001(self) /\\ R002(self) /\\ R003(self)))",
	} {
		assert.Contains(t, tla, want)
	}
	assert.NotContains(t, tla, "This module has unknowns")
	res, err := runCheck(t, condo, "Condo_CondominiumProject_rules", "Condo_CondominiumProject_rules.cfg", "TypeOK")
	require.NoError(t, err)
	assert.Equal(t, tlacheck.Holds, res.Verdict)
	assert.Equal(t, int64(10_262), res.Distinct, "10,240 + 2 + 20, where one product was 13,045,760")
	plain := rulesFiles(t, fx["condo"], rulesOpts{plain: true})
	_, err = runCheck(t, plain, "Condo_CondominiumProject_rules", "Condo_CondominiumProject_rules.cfg", "TypeOK")
	assert.Equal(t, "tla.too_large", tlacheck.CodeOf(err), "before: past the set cap")

	reloc := rulesFiles(t, fx["condo-relocation"], rulesOpts{})
	rtla := string(reloc["Condo_RelocationClaim_rules.tla"])
	assert.Contains(t, rtla, "Narrow(Ints, {0, 20000}, 1)", "damageDeductionDollars, compared only with 0")
	assert.Contains(t, rtla, "Narrow(Ints, {0, 7, 60}, 1)", "daysAfterVacationPaid")
	assert.Contains(t, rtla, "grossFeeDollars : Within(0, 2500)", "wide: R-010 subtracts from it")
	// The over-cap fallback: the one group (8.2e10 records as one part)
	// is checked rule by rule, each over the fields it reads; the group's
	// verdict is unchecked (gen check: tla.group_unchecked).
	for _, want := range []string{
		"Part_R008_Alone == [isQualifiedTenant : BOOLEAN, householdIncomeDollars : Within(0, 500000), pmsaMedianIncomeDollars : Within(1, 500000)]",
		`Satisfiable_R008 == ~(part = "Part_R008_Alone" /\ R008(self))`,
		`Satisfiable_R010 == ~(part = "Part_R010_Alone" /\ R010(self))`,
	} {
		assert.Contains(t, rtla, want)
	}
	assert.NotContains(t, rtla, "Satisfiable_Group_R008 ==", "no group witness: it is unchecked")
	res, err = runCheck(t, reloc, "Condo_RelocationClaim_rules", "Condo_RelocationClaim_rules.cfg", "TypeOK")
	require.NoError(t, err, "the parts are under the cap")
	assert.Equal(t, tlacheck.Holds, res.Verdict)
	for _, w := range []string{"Satisfiable_R008", "Satisfiable_R009", "Satisfiable_R010"} {
		res, err := runCheck(t, reloc, "Condo_RelocationClaim_rules", "Condo_RelocationClaim_rules.witness.cfg", w)
		require.NoError(t, err, w)
		assert.Equal(t, tlacheck.Violated, res.Verdict, "%s: each rule is satisfiable on its own", w)
	}
	out := generate(t, fx["condo-relocation"], nil)
	var group, all *TLADerived
	for _, f := range out.Files {
		if f.TLA == nil {
			continue
		}
		for i := range f.TLA.Derived {
			switch f.TLA.Derived[i].Name {
			case "Satisfiable_Group_R008":
				group = &f.TLA.Derived[i]
			case "Satisfiable_All":
				all = &f.TLA.Derived[i]
			}
		}
	}
	require.NotNil(t, group, "the group is a derived check with no verdict")
	assert.Contains(t, group.Unchecked, "past the checker's cap")
	require.NotNil(t, all)
	assert.Equal(t, []string{"Satisfiable_Group_R008"}, all.Of, "every rule at once is the group's: unchecked too")
	assert.Contains(t, contracttest.CodesOf(out.Findings), CodeTLAGroupFallback)
}

// Narrowing never costs more than a bounded constant: a class whose
// constants pass the cap (an enum of 40 values) stays wide, today's set.
func TestTLA_NarrowingIsCapped(t *testing.T) {
	t.Parallel()
	var enum []string
	for i := range 40 {
		enum = append(enum, "'"+strconv.Itoa(i*3)+"'")
	}
	p := projectFrom(t, `
contexts:
  - name: C
    objects:
      - name: T
        kind: aggregate
        fields:
          - {name: n, type: integer, required: true}
          - {name: e, type: integer, required: true, enum: [`+strings.Join(enum, ", ")+`]}
          - {name: m, type: integer, required: true}
        rules:
          - {id: R-001, expression: "n == e"}
          - {id: R-002, expression: "m < 2"}
`)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
	out := generate(t, p, nil)
	tla := string(fileNamed(t, out, "C_T_rules.tla"))
	assert.Contains(t, tla, "Part_R001 == [n : Ints,", "n and e: 40 constants, wide")
	assert.Contains(t, tla, "Narrow(Ints, {2}, 1)", "m: narrowed")
	assert.Equal(t, []string{"the rules module of T does not narrow the integers of T.n, T.e (more than 32 constants): they range over Ints, as before narrowing, which is exact but larger"},
		wideFindings(out))

	// Ints itself past the cap (int_min..int_max 64 values, 70 literals'
	// neighbours): nothing narrows, each class says why.
	var rules []string
	for i := range 70 {
		rules = append(rules, fmt.Sprintf("          - {id: R-%03d, expression: \"m != %d\"}", i+1, 100+i*10))
	}
	p = projectFrom(t, `
contexts:
  - name: C
    objects:
      - name: T
        kind: aggregate
        fields:
          - {name: m, type: integer, required: true}
        rules:
`+strings.Join(rules, "\n")+"\n")
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{"int_min": "-30", "int_max": "30"}}}
	out = generate(t, p, nil)
	assert.NotContains(t, string(fileNamed(t, out, "C_T_rules.tla")), "Narrow(")
	assert.Equal(t, []string{"the rules module of T does not narrow the integers of T.m (more than 32 constants): they range over Ints, as before narrowing, which is exact but larger"},
		wideFindings(out), "the constants' cap is checked first")
}

func fileNamed(t *testing.T, out *Output, base string) []byte {
	t.Helper()
	for _, f := range out.Files {
		if filepath.Base(f.Path) == base {
			return f.Data
		}
	}
	require.Failf(t, "no file", "%s", base)
	return nil
}

func wideFindings(out *Output) []string {
	var ws []string
	for _, f := range out.Findings {
		if f.Code == CodeTLAWide {
			assert.Equal(nil, "info", string(f.Severity))
			ws = append(ws, f.Message)
		}
	}
	return ws
}

// Ints past its cap (four enums of 40 values join it, in two units each),
// with few constants in the class: the Ints cap.
func TestTLA_NarrowingIntsCap(t *testing.T) {
	t.Parallel()
	var fields, rules []string
	for i := range 4 {
		var enum []string
		for k := range 40 {
			enum = append(enum, fmt.Sprintf("'%d'", 1000*(i+1)+k))
		}
		fields = append(fields, fmt.Sprintf("          - {name: e%d, type: integer, required: true, enum: [%s]}", i, strings.Join(enum, ", ")))
		rules = append(rules, fmt.Sprintf("          - {id: R-%03d, expression: \"e%d > 1\"}", i+1, i))
	}
	p := projectFrom(t, `
contexts:
  - name: C
    objects:
      - name: T
        kind: aggregate
        fields:
          - {name: m, type: integer, required: true}
`+strings.Join(fields, "\n")+`
        rules:
          - {id: R-009, expression: "m < 2"}
`+strings.Join(rules, "\n")+"\n")
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{"decimal_scale": "1"}}}
	out := generate(t, p, nil)
	assert.NotContains(t, string(fileNamed(t, out, "C_T_rules.tla")), "Narrow(")
	assert.Equal(t, []string{"the rules module of T does not narrow the integers of T.m (Ints may hold more than 256 values): they range over Ints, as before narrowing, which is exact but larger"},
		wideFindings(out), "only m has free positions")
}

// Positions are counted per object, not per path: a value object nested
// along two paths at every level is 2^depth places, a count computed in
// linear time and written as a number, and past the cap the class stays
// wide; the module stays linear in the depth.
func TestTLA_NestedPositionsStayLinear(t *testing.T) {
	t.Parallel()
	doc := func(depth int) string {
		var b strings.Builder
		b.WriteString("contexts:\n  - name: C\n    objects:\n      - name: T\n        kind: aggregate\n        fields:\n")
		b.WriteString("          - {name: p, type: A0, required: true}\n        rules:\n")
		x, y := "p", "p"
		for range depth {
			x, y = x+".x", y+".y"
		}
		fmt.Fprintf(&b, "          - {id: R-001, expression: %q}\n", x+".v < "+y+".v")
		for i := range depth {
			fmt.Fprintf(&b, "      - name: A%d\n        kind: value_object\n        fields:\n", i)
			fmt.Fprintf(&b, "          - {name: x, type: A%d, required: true}\n          - {name: y, type: A%d, required: true}\n", i+1, i+1)
		}
		fmt.Fprintf(&b, "      - name: A%d\n        kind: value_object\n        fields:\n          - {name: v, type: integer, required: true}\n", depth)
		return b.String()
	}
	size := map[int]int{}
	for _, depth := range []int{6, 12, 24, 48} {
		p := projectFrom(t, doc(depth))
		p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
		out := generate(t, p, nil)
		tla := string(fileNamed(t, out, "C_T_rules.tla"))
		size[depth] = len(tla)
		switch depth {
		case 6:
			assert.Contains(t, tla, "Narrow(Ints, {}, 64)", "2^6 places, one number")
			assert.Empty(t, wideFindings(out))
		case 12:
			assert.Contains(t, tla, "Narrow(Ints, {}, 4096)")
		default:
			assert.NotContains(t, tla, "Narrow(")
			require.Len(t, wideFindings(out), 1)
			assert.Contains(t, wideFindings(out)[0], "free positions pass 4096")
		}
	}
	assert.Less(t, size[48], 2*size[24]+4096, "linear in the depth")
}

// Names do not depend on the rules' order, and IDs order as numbers: a
// part and its group witness are named by the smallest rule ID.
func TestTLA_PartNamesAreStable(t *testing.T) {
	t.Parallel()
	doc := func(rules ...string) string {
		return `
contexts:
  - name: C
    objects:
      - name: T
        kind: aggregate
        fields:
          - {name: a, type: integer, required: true}
          - {name: b, type: integer, required: true}
        rules:
` + strings.Join(rules, "\n") + "\n"
	}
	r9, r10, r11 := `          - {id: R-9, expression: "a > 1"}`, `          - {id: R-10, expression: "a < 3"}`, `          - {id: R-11, expression: "b > 0"}`
	var want string
	for _, order := range [][]string{{r9, r10, r11}, {r11, r10, r9}, {r10, r11, r9}} {
		p := projectFrom(t, doc(order...))
		p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true)}}
		tla := string(rulesFiles(t, p, rulesOpts{})["C_T_rules.tla"])
		assert.Contains(t, tla, "Part_R9 == [a : Ints_1]")
		assert.Contains(t, tla, "Part_R11 == [b : Ints_2]")
		assert.Contains(t, tla, "Satisfiable_Group_R9 == ")
		var names []string
		for _, l := range strings.Split(tla, "\n") {
			if strings.HasPrefix(l, "Part_") || strings.HasPrefix(l, "Satisfiable_Group_") {
				names = append(names, strings.Fields(l)[0])
			}
		}
		slices.Sort(names)
		if want == "" {
			want = strings.Join(names, " ")
		}
		assert.Equal(t, want, strings.Join(names, " "))
	}
}

// A timestamp literal outside CEL's strict RFC 3339 shape (a one-digit
// hour, a ',0' fraction, a '+24:00' offset) is one Go's time.Parse reads
// but CEL errs on at every evaluation: the translation keeps it an unknown
// (over-approximation), never a concrete instant. The strict ones stay
// exact. A payload's text (timeValue) is read as Bind reads it.
func TestTLA_RulesLenientTimestampLiteralIsUnknown(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, timeDoc)
	c, o := p.Contexts[0], p.Contexts[0].Objects[0]
	sc, err := model.NewScope(expr.New(), p, nil)
	require.NoError(t, err)
	vars := model.RuleVars(nil, c, o)
	in := model.ObjectVars(map[string]any{
		"at": time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC), "on": time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
		"ttl": time.Hour, "n": int64(0),
	})
	for _, lit := range []string{"2024-01-01T1:00:00Z", "2024-01-01T01:00:00+24:00", "2024-01-01T01:00:00,0Z", "2024-1-01T01:00:00Z"} {
		_, perr := time.Parse(time.RFC3339Nano, lit)
		if lit != "2024-1-01T01:00:00Z" {
			require.NoError(t, perr, "Go's parse alone takes %s: the case bites", lit)
		}
		row := "on > timestamp('" + lit + "')"
		ck, iss := sc.Compile(vars, row)
		require.Empty(t, iss, row)
		_, err := ck.Eval(context.Background(), in)
		require.Error(t, err, "CEL errs on %s", row)
		g := newGenerator(p)
		g.tla()
		m := g.newTLAModule(tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: -1, ticks: tlaTickUnits["hour"]})
		res := m.translate(model.RuleVars(g.r, c, o), row, tlaEnv{self: o, selfVar: "o", selfText: "o"})
		assert.NotEmpty(t, res.unknowns, row)
		assert.Contains(t, res.reasons, whyDyn, row)
		_, ok := m.timeValue(lit)
		assert.False(t, ok, "a payload's %s is no instant", lit)
	}
	g := newGenerator(p)
	g.tla()
	m := g.newTLAModule(tlaBounds{intMin: -2, intMax: 3, strs: 2, listMax: 2, scale: -1, ticks: tlaTickUnits["hour"]})
	res := m.translate(model.RuleVars(g.r, c, o), "on > timestamp('2024-01-01T01:00:00Z')", tlaEnv{self: o, selfVar: "o", selfText: "o"})
	assert.Empty(t, res.unknowns)
	zoned, ok := m.timeValue("2024-01-01T01:00:00Z")
	require.True(t, ok)
	zoneless, ok := m.timeValue("2024-01-01T01:00:00")
	require.True(t, ok, "a zoneless payload is UTC, as Bind reads it")
	assert.Equal(t, zoned, zoneless)
	day, ok := m.timeValue("2024-01-01")
	require.True(t, ok)
	assert.NotEqual(t, zoned, day)
}
