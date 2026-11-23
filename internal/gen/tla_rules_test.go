package gen

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	for name, p := range rulesFixtures(t) {
		dir := filepath.Join("testdata", "tla", "plain", name)
		got := rulesFiles(t, p, rulesOpts{plain: true})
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
// arithmetic, so its one group stays past the cap, refused by the
// checker (tla.too_large), as before.
func TestTLA_CondoPilot(t *testing.T) {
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
	assert.NotContains(t, rtla, "Part_", "one group")
	assert.Contains(t, rtla, "Narrow(Ints, {0, 20000}, 1)", "damageDeductionDollars, compared only with 0")
	assert.Contains(t, rtla, "Narrow(Ints, {0, 7, 60}, 1)", "daysAfterVacationPaid")
	assert.Contains(t, rtla, "grossFeeDollars : Within(0, 2500)", "wide: R-010 subtracts from it")
	_, err = runCheck(t, reloc, "Condo_RelocationClaim_rules", "Condo_RelocationClaim_rules.cfg", "TypeOK")
	assert.Equal(t, "tla.too_large", tlacheck.CodeOf(err), "still past the set cap: 8.2e10 records")
}

// Narrowing never costs more than a bounded constant: a class whose
// constants pass the cap (an enum of 40 values) stays wide, today's set.
func TestTLA_NarrowingIsCapped(t *testing.T) {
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
	tla := string(rulesFiles(t, p, rulesOpts{})["C_T_rules.tla"])
	assert.Contains(t, tla, "Part_R001 == [n : Ints,", "n and e: 40 constants, wide")
	assert.Contains(t, tla, "Narrow(Ints, {2}, 1)", "m: narrowed")
}
