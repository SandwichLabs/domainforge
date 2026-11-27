package gen

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/tlacheck"
)

// REQ-039 G3 in the tla target (docs/generation.md, Several runs and
// presence): interleaved runs with shared instances, steps with several
// instances, compensation targets, presence flags.

// tlaOf generates p's tla target with settings, returning its files by
// base name.
func tlaOf(t *testing.T, p *model.Project, settings map[string]string) map[string]string {
	t.Helper()
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: settings}}
	out := map[string]string{}
	for _, f := range generate(t, p, nil).Files {
		if f.Target == TargetTLA {
			out[filepath.Base(f.Path)] = string(f.Data)
		}
	}
	return out
}

func checkoutProject(t *testing.T) *model.Project {
	t.Helper()
	p, err := model.Load(os.DirFS(filepath.Join("..", "..", "examples", "checkout")))
	require.NoError(t, err)
	return p
}

// check runs one check of a module (its .cfg's other checks left out).
func check(t *testing.T, files map[string]string, module, cfgName, name string) *tlacheck.Result {
	t.Helper()
	mod, err := tlacheck.Load(module, func(n string) ([]byte, error) {
		if d, ok := files[n+".tla"]; ok {
			return []byte(d), nil
		}
		return nil, os.ErrNotExist
	}, tlacheck.Limits{})
	require.NoError(t, err)
	var lines []string
	for _, l := range strings.Split(files[cfgName], "\n") {
		if strings.HasPrefix(l, "INVARIANT ") || strings.HasPrefix(l, "PROPERTY ") {
			continue
		}
		lines = append(lines, l)
	}
	lines = append(lines, "INVARIANT "+name)
	cfg, err := tlacheck.ParseConfig(cfgName, []byte(strings.Join(lines, "\n")), tlacheck.Limits{})
	require.NoError(t, err)
	res, err := tlacheck.Check(mod, cfg, tlacheck.Options{Workers: 1, Context: context.Background()})
	require.NoError(t, err)
	return res
}

// runs: 1 is the module a flow had before, byte for byte, shared or not;
// the setting given or left out alike.
func TestTLA_OneRunIsTheModuleBefore(t *testing.T) {
	t.Parallel()
	p := checkoutProject(t)
	before := tlaOf(t, p, map[string]string{"decimal_scale": "2"})
	assert.Equal(t, before, tlaOf(t, p, map[string]string{"decimal_scale": "2", "runs": "1"}))
	model.FlowNamed(model.ContextNamed(p, "Ordering"), "PlaceOrder").Instances[0].Shared = true
	assert.Equal(t, before, tlaOf(t, p, map[string]string{"decimal_scale": "2", "runs": "1"}), "shared means nothing with one run")
	for name, data := range before {
		golden, err := os.ReadFile(filepath.Join("testdata", "tla", "checkout", name))
		require.NoError(t, err)
		assert.Equal(t, string(golden), data, name)
	}
}

// Two runs: each has its own pc and copies of its instances, a shared
// instance is one set of variables; NeverStuck covers both runs; the
// witnesses are run 1's plus Reachable_all_done.
func TestTLA_TwoRuns(t *testing.T) {
	t.Parallel()
	p := checkoutProject(t)
	f := model.FlowNamed(model.ContextNamed(p, "Ordering"), "PlaceOrder")
	unshared := tlaOf(t, p, map[string]string{"decimal_scale": "2", "runs": "2"})
	mod := unshared["Ordering_PlaceOrder.tla"]
	for _, want := range []string{
		"VARIABLES pc, pc_2, order_lifecycle, payment_lifecycle, order_2_lifecycle, payment_2_lifecycle, order, payment, order_2, payment_2",
		"Step_PlaceOrder_2 ==\n  (pc_2 = \"PlaceOrder\") /\\",
		"NeverStuck == (pc /= \"stuck\") /\\ (pc_2 /= \"stuck\")",
		"Reachable_all_done == ~((pc = \"done\") /\\ (pc_2 = \"done\"))",
		"2 runs of the flow interleave, one step at a time, each with its own pc and its own copy of every instance.",
	} {
		assert.Contains(t, mod, want)
	}
	assert.NotContains(t, mod, "StepDelivers_PlaceOrder_2", "the witnesses are run 1's")
	assert.Contains(t, unshared["Ordering_PlaceOrder.witness.cfg"], "INVARIANT Reachable_all_done")
	assert.Contains(t, unshared["Ordering_PlaceOrder.cfg"], "\\* 2 runs of the flow interleave")

	f.Instances[1].Shared = true // the payment
	shared := tlaOf(t, p, map[string]string{"decimal_scale": "2", "runs": "2"})
	smod := shared["Ordering_PlaceOrder.tla"]
	assert.Contains(t, smod, "VARIABLES pc, pc_2, order_lifecycle, payment_lifecycle, order_2_lifecycle, order, payment, order_2")
	assert.Contains(t, smod, "but the shared ones (payment), which every run drives")
	assert.Contains(t, smod, "Fire_payment_PaymentReceived_lifecycle(ev_9) /\\ Fire_order_2_PaymentReceived_lifecycle(ev_9)", "run 2's step fires the one payment's operators")

	// Two orders and one payment: only one run captures it, so both runs
	// never end done together, and neither is ever stuck. Money's currency
	// is one value here: as a string it ranges over every string the module
	// compares with (eleven), which made the space 909,315 states (~290 s
	// under -race) for a property no currency touches; it is 765 now.
	f.Steps[1].Failures[0].Instances = nil // the default: the step's instances
	model.FieldNamed(model.ObjectNamed(model.ContextNamed(p, "Ordering"), "Money"), "currency").Enum = []string{"EUR"}
	smallSettings := map[string]string{"decimal_scale": "off", "runs": "2", "int_min": "0", "int_max": "1", "string_values": "1", "list_max": "1"}
	small := tlaOf(t, p, smallSettings)
	assert.Equal(t, tlacheck.Holds, check(t, small, "Ordering_PlaceOrder", "Ordering_PlaceOrder.cfg", "NeverStuck").Verdict)
	assert.Equal(t, tlacheck.Holds, check(t, small, "Ordering_PlaceOrder", "Ordering_PlaceOrder.witness.cfg", "Reachable_all_done").Verdict)
	assert.Equal(t, tlacheck.Violated, check(t, small, "Ordering_PlaceOrder", "Ordering_PlaceOrder.witness.cfg", "Reachable_done").Verdict)
	// The contrast: with a payment each, both runs can end done.
	f.Instances[1].Shared = false
	apart := tlaOf(t, p, smallSettings)
	assert.Equal(t, tlacheck.Violated, check(t, apart, "Ordering_PlaceOrder", "Ordering_PlaceOrder.witness.cfg", "Reachable_all_done").Verdict, "two payments")
}

// runs past its bounds is a setting error; a flow whose runs × parts ×
// instances passes the cap is refused before anything is built.
func TestTLA_RunsBounded(t *testing.T) {
	t.Parallel()
	p := checkoutProject(t)
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{"runs": "4"}}}
	_, err := Resolve(p, nil)
	assert.Error(t, err)

	c := model.ContextNamed(p, "Ordering")
	f := model.FlowNamed(c, "PlaceOrder")
	for i := range 300 {
		f.Instances = append(f.Instances, &model.Instance{Name: "o" + strings.Repeat("x", i%5) + string(rune('a'+i%26)) + string(rune('a'+i/26)), Aggregate: "Order"})
	}
	for i := range 300 {
		f.Steps = append(f.Steps, &model.Step{Command: "S" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Instance: "order", Event: "OrderPlaced"})
	}
	p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{"runs": "3"}}}
	out := generate(t, p, nil)
	var refused bool
	for _, pr := range out.Findings {
		if pr.Code == CodeTLATooLarge && strings.Contains(pr.Message, "would interleave 3 runs") {
			refused = true
		}
	}
	assert.True(t, refused, "%+v", out.Findings)
	for _, fl := range out.Files {
		assert.NotContains(t, fl.Path, "Ordering_PlaceOrder", "refused before it is built")
	}
}

// Presence: an optional field an effect sets has a flag in the record,
// FALSE at the start (TRUE with with:), set by the effect; a guard that
// reads it is exact under the flag and errs only without it.
func TestTLA_Presence(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "tla", "effects.yaml"))
	require.NoError(t, err)
	p := projectFrom(t, string(data))
	files := tlaOf(t, p, nil)
	flow := files["Fx_NoteFlow.tla"]
	for _, want := range []string{
		"D_Fx_Note == [text : {\"hi\", \"lo\"}, n : Ints, has_text : BOOLEAN, has_n : BOOLEAN]",
		"(note.has_text = FALSE) /\\ (note.has_n = FALSE)",
		"!.has_text = TRUE",
		"(IF note.has_text THEN (note.text = \"lo\") ELSE u_5)",
		"(~(u_6 /\\ ~note.has_text))",
	} {
		assert.Contains(t, flow, want)
	}
	// Counter's tag is optional and set by an effect, but no guard reads
	// it: no flag.
	assert.NotContains(t, files["Fx_Counter_lifecycle.tla"], "has_tag")
	assert.Equal(t, tlacheck.Holds, check(t, files, "Fx_NoteFlow", "Fx_NoteFlow.witness.cfg", "Reachable_failed").Verdict,
		"after the write the guards are exact: the failure path is never taken")

	// with: sets text: its flag starts TRUE.
	nf := model.FlowNamed(model.ContextNamed(p, "Fx"), "NoteFlow")
	nf.Instances[0].With = map[string]any{"text": "hi"}
	with := tlaOf(t, p, nil)["Fx_NoteFlow.tla"]
	assert.Contains(t, with, "(note.text = \"hi\") /\\ (note.has_text = TRUE) /\\ (note.has_n = FALSE)")
}

// A with: value the module cannot write (an embedded object, a string
// over 64 bytes, an integer past TLC's, a decimal off the scale's grid)
// starts its field as any value, so its presence flag starts FALSE (the
// read stays an unknown); only a value written exactly starts it TRUE.
func TestTLA_PresenceOnlyForWithWrittenExactly(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `
contexts:
  - name: R
    objects:
      - name: Money
        kind: value_object
        fields: [{name: amount, type: integer, required: true}]
      - name: Rec
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: status, type: string}
          - {name: m, type: Money}
          - {name: s, type: string}
          - {name: n, type: integer}
          - {name: d, type: decimal}
        machines:
          - name: lifecycle
            field: status
            states: [{name: A, initial: true}, {name: B, terminal: true}]
            transitions:
              - {from: A, to: A, event: Set, effects: {m: "{'amount': 1}", s: "'x'", n: "1", d: "1.5"}}
              - {from: A, to: B, event: Go, guard: "m.amount > 0 && s == 'x' && n > 0 && d > 1.0"}
      - {name: Set, kind: event}
      - {name: Go, kind: event}
    flows:
      - name: F
        instances:
          - {name: refused, aggregate: Rec, with: {m: {amount: 1}, s: "`+strings.Repeat("y", 70)+`", n: 3000000000, d: 0.001}}
          - {name: accented, aggregate: Rec, with: {s: "café"}}
          - {name: exact, aggregate: Rec, with: {s: x, n: 2, d: 1.5}}
        steps:
          - {command: GoIt, instance: refused, event: Go}
          - {command: GoToo, instance: accented, event: Go}
          - {command: GoExact, instance: exact, event: Go}
`)
	mod := tlaOf(t, p, map[string]string{"decimal_scale": "2"})["R_F.tla"]
	require.NotEmpty(t, mod)
	for _, want := range []string{
		"(refused.has_m = FALSE)", "(refused.has_s = FALSE)", "(refused.has_n = FALSE)", "(refused.has_d = FALSE)",
		// Not printable ASCII, yet written exactly: escaped and kept
		// distinct from every other string (docs/generation.md, TLA+).
		"(accented.s = \"caf??~1\") /\\ (accented.has_m = FALSE) /\\ (accented.has_s = TRUE)",
		"(exact.has_m = FALSE)", "(exact.has_s = TRUE)", "(exact.has_n = TRUE)", "(exact.has_d = TRUE)",
	} {
		assert.Contains(t, mod, want)
	}
}

// A step on a shared instance is never settled by
// flow.failure_unreachable: another run may move the instance first, as
// two runs show (its failure path is reached).
func TestTLA_SharedTargetsSettleNothing(t *testing.T) {
	t.Parallel()
	doc := func(shared bool) string {
		return `
contexts:
  - name: D
    objects:
      - name: Door
        kind: aggregate
        fields: [{name: status, type: string, required: true}]
        machines:
          - name: lifecycle
            field: status
            states: [{name: Closed, initial: true}, {name: Open, terminal: true}]
            transitions: [{from: Closed, to: Open, event: Push}]
      - {name: Push, kind: event}
    flows:
      - name: F
        instances: [{name: d, aggregate: Door, shared: ` + map[bool]string{true: "true", false: "false"}[shared] + `}]
        steps:
          - {command: push, instance: d, event: Push, failures: [{when: it is open already}]}
`
	}
	unreachable := func(p *model.Project) bool {
		for _, pr := range model.Validate(context.Background(), p, model.Options{}) {
			if pr.Code == model.CodeFlowFailureUnreach {
				return true
			}
		}
		return false
	}
	assert.True(t, unreachable(projectFrom(t, doc(false))), "one run: never blocked")
	p := projectFrom(t, doc(true))
	assert.False(t, unreachable(p), "shared: another run may open the door first")
	files := tlaOf(t, p, map[string]string{"runs": "2"})
	assert.Equal(t, tlacheck.Violated, check(t, files, "D_F", "D_F.witness.cfg", "Reachable_failed").Verdict, "the failure path is reached")
}

// A module's trust counts the unknowns its text holds: none taken for
// text it never writes (counting a step's unknowns across its instances,
// a delivery or an expression past the cap replaced by fewer).
func TestTLA_UnknownsCountedAreTheModules(t *testing.T) {
	t.Parallel()
	for _, fx := range []struct{ name, scale string }{{"hostile", "1"}, {"effects", ""}} {
		data, err := os.ReadFile(filepath.Join("testdata", "tla", fx.name+".yaml"))
		require.NoError(t, err)
		p := projectFrom(t, string(data))
		settings := map[string]string{}
		if fx.scale != "" {
			settings["decimal_scale"] = fx.scale
		}
		p.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: settings}}
		for _, f := range generate(t, p, nil).Files {
			if f.TLA == nil || !strings.HasSuffix(f.Path, ".tla") {
				continue
			}
			names := map[string]bool{}
			for _, l := range strings.Split(string(f.Data), "\n") {
				if strings.HasPrefix(l, "\\*") {
					continue // the header names u_1 as an example
				}
				for _, m := range regexp.MustCompile(`\bu_[0-9]+\b`).FindAllString(l, -1) {
					names[m] = true
				}
			}
			assert.Equal(t, len(names), f.TLA.Unknowns, "%s: the unknowns counted are the ones it holds", f.Path)
		}
	}
}

// REQ-044, locks in several runs (docs/generation.md, Locks in several
// runs): the fixtures tla:check runs, checked here with the Go checker.
func TestTLA_LocksFixture(t *testing.T) {
	t.Parallel()
	load := func(name string) string {
		data, err := os.ReadFile(filepath.Join("testdata", "tla", name+".yaml"))
		require.NoError(t, err)
		return string(data)
	}
	src := load("locks")
	files := tlaOf(t, projectFrom(t, src), map[string]string{"runs": "2"})
	verdict := func(files map[string]string, module, cfg, name string) (tlacheck.Verdict, int) {
		res := check(t, files, module, cfg, name)
		return res.Verdict, res.Depth
	}
	for _, m := range []string{"Lk_Skip", "Lk_ReleaseMid", "Lk_TwoLocks"} {
		for _, name := range []string{"NeverStuck", "LockHeldByItsRun", "TypeOK"} {
			v, _ := verdict(files, m, m+".cfg", name)
			assert.Equal(t, tlacheck.Holds, v, "%s %s", m, name)
		}
	}
	v, depth := verdict(files, "Lk_SkipUnheld", "Lk_SkipUnheld.cfg", "NeverStuck")
	assert.Equal(t, tlacheck.Violated, v, "without holds the other run's interruption resets the worker")
	assert.Equal(t, 4, depth)
	assert.NotContains(t, files["Lk_SkipUnheld.cfg"], "LockHeldByItsRun", "no lock, no self-check")
	v, _ = verdict(files, "Lk_ReleaseMid", "Lk_ReleaseMid.witness.cfg", "Reachable_all_done")
	assert.Equal(t, tlacheck.Violated, v, "a mid-run release passes the lock on")

	skip := files["Lk_Skip.tla"]
	for _, want := range []string{
		"VARIABLES pc, pc_2, x_lifecycle, x_holder\n",
		"(x_holder \\in 0..2)",
		"(x_holder = 0)",
		"Declaring holds asserts that every writer of a held instance respects its lock",
		"\\* @df step Lk.Skip/Take (instance x) (holds x)\n",
		"((x_holder \\in {0, 1}) /\\ Fire_x_Start_lifecycle /\\ (x_holder' = 1) /\\ (pc' = \"Finish\") /\\ UNCHANGED pc_2)",
		"(IF x_holder \\in {0, 2} THEN ((IF Take_x_Reset_lifecycle THEN Fire_x_Reset_lifecycle ELSE UNCHANGED x_lifecycle)) ELSE UNCHANGED x_lifecycle)",
		"(x_holder' = IF x_holder = 2 THEN 0 ELSE x_holder) /\\ (pc_2' = \"interrupted\")",
	} {
		assert.Contains(t, skip, want)
	}
	assert.Contains(t, files["Lk_Skip.cfg"], "INVARIANT LockHeldByItsRun\n")

	three := tlaOf(t, projectFrom(t, load("locks3")), map[string]string{"runs": "3"})
	for _, name := range []string{"NeverStuck", "LockHeldByItsRun"} {
		v, _ := verdict(three, "Lk3_Three", "Lk3_Three.cfg", name)
		assert.Equal(t, tlacheck.Holds, v, name)
	}
	v, _ = verdict(three, "Lk3_Three", "Lk3_Three.witness.cfg", "Reachable_all_done")
	assert.Equal(t, tlacheck.Violated, v, "three runs each take the worker in turn")
}

// runs: 1 is the module before, byte for byte, holds and releases or not:
// no lock variable, no header line, no (holds x) in a trace comment.
func TestTLA_OneRunIgnoresLocks(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "tla", "locks.yaml"))
	require.NoError(t, err)
	src := string(data)
	bare := regexp.MustCompile(`\n\s*(holds|releases): \[[^\]]*\]|,? (holds|releases): \[[^\]]*\]`).ReplaceAllString(src, "")
	require.NotContains(t, bare, "holds:")
	require.NotContains(t, bare, "releases:")
	with := tlaOf(t, projectFrom(t, src), map[string]string{"runs": "1"})
	without := tlaOf(t, projectFrom(t, bare), map[string]string{"runs": "1"})
	assert.Equal(t, without, with)
	for name, text := range with {
		assert.NotContains(t, text, "_holder", name)
		assert.NotContains(t, text, "(holds ", name)
	}
}

// A step that just completes (no event) on its own instance, held off by
// another run's lock, takes its failure path, whose event goes to the
// step's instance by default, as flow simulate delivers it.
func TestTLA_LockedStepWithNoEventCompensatesItsInstance(t *testing.T) {
	t.Parallel()
	p := projectFrom(t, `
contexts:
  - name: Lk
    objects:
      - name: Worker
        kind: aggregate
        fields: [{name: status, type: string}]
        machines:
          - name: lifecycle
            field: status
            states: [{name: Idle, initial: true}, {name: Busy}]
            transitions: [{from: Idle, to: Busy, event: Start}]
      - name: Journal
        kind: aggregate
        fields: [{name: status, type: string}]
        machines:
          - name: lifecycle
            field: status
            states: [{name: Empty, initial: true}, {name: Written}]
            transitions: [{from: Empty, to: Written, event: Note}]
      - {name: Start, kind: event}
      - {name: Note, kind: event}
    flows:
      - name: Gate
        instances: [{name: x, aggregate: Worker, shared: true}, {name: y, aggregate: Journal}]
        steps:
          - {command: Gate, instance: y, holds: [x], failures: [{when: another run holds x, event: Note}]}
          - {command: Use, instance: x, event: Start}
`)
	files := tlaOf(t, p, map[string]string{"runs": "2"})
	mod := files["Lk_Gate.tla"]
	require.Contains(t, mod, "Fire_y_2_Note_lifecycle", "the failure path delivers to the step's instance")
	files["Lk_Gate.tla"] = strings.Replace(mod, "\n====", "\nProbe == ~((pc_2 = \"failed\") /\\ (y_2_lifecycle = \"Written\"))\n====", 1)
	assert.Equal(t, tlacheck.Violated, check(t, files, "Lk_Gate", "Lk_Gate.cfg", "Probe").Verdict, "run 2 refused by the lock writes its journal")
	assert.Equal(t, tlacheck.Holds, check(t, files, "Lk_Gate", "Lk_Gate.cfg", "LockHeldByItsRun").Verdict)
}

// Every name the generator defines literally is reserved (tlaFixed): an
// instance, an object or a field named after one, held by a step and
// written by an effect, never defines it twice, at runs 1 and 2.
func TestTLA_ReservedNamesAsModelNames(t *testing.T) {
	t.Parallel()
	var objs, flows strings.Builder
	var names []string
	// tlaFixed, and the literal names it once missed (listed here too, so
	// dropping one from tlaFixed fails this test).
	for _, w := range append(slices.Clone(tlaFixed), "LockHeldByItsRun", "InBounds", "Initial", "Max2", "Min2") {
		if model.IsIdentifier(w) && !slices.Contains(names, w) {
			names = append(names, w)
		}
	}
	require.Greater(t, len(names), 40)
	for k, w := range names {
		fmt.Fprintf(&objs, `      - name: %s
        kind: aggregate
        fields: [{name: status, type: string}, {name: %s, type: integer, required: true, min: 0, max: 2}]
        machines:
          - name: lifecycle
            field: status
            states: [{name: A, initial: true}, {name: B}]
            transitions: [{from: A, to: B, event: Go, guard: %s < 2, effects: {%s: %s + 1}}]
`, w, w, w, w, w)
		if k%8 != 0 {
			continue
		}
		// A flow per eight names, so each module stays small at runs 2.
		var insts, steps strings.Builder
		for _, x := range names[k:min(k+8, len(names))] {
			fmt.Fprintf(&insts, "          - {name: %s, aggregate: %s, shared: true}\n", x, x)
			fmt.Fprintf(&steps, "          - {command: Use%s, instance: %s, holds: [%s], event: Go, failures: [{when: held}]}\n", x, x, x)
			fmt.Fprintf(&steps, "          - {command: Own%s, aggregate: %s, event: Go}\n", x, x)
		}
		fmt.Fprintf(&flows, "      - name: F%d\n        instances:\n%s        steps:\n%s        interruptions: [{when: cut, event: Cut}]\n", k/8, insts.String(), steps.String())
	}
	src := "contexts:\n  - name: Rz\n    objects:\n" + objs.String() + "      - {name: Go, kind: event}\n      - {name: Cut, kind: event}\n" +
		"    flows:\n" + flows.String()
	p := projectFrom(t, src)
	require.Empty(t, model.BlockingProblems(p))
	nflows := (len(names) + 7) / 8
	for _, runs := range []string{"1", "2"} {
		files := tlaOf(t, p, map[string]string{"runs": runs})
		n := 0
		for name := range files {
			if !strings.HasSuffix(name, ".tla") {
				continue
			}
			n++
			_, err := tlacheck.Load(strings.TrimSuffix(name, ".tla"), func(m string) ([]byte, error) {
				if d, ok := files[m+".tla"]; ok {
					return []byte(d), nil
				}
				return nil, os.ErrNotExist
			}, tlacheck.Limits{})
			assert.NoError(t, err, "runs %s: %s", runs, name)
		}
		assert.Equal(t, len(names)+nflows, n, "runs %s: a machine module per object and one per flow", runs)
		if runs == "2" {
			assert.Contains(t, files["Rz_F0.tla"], "LockHeldByItsRun ==", "the self-check, beside instances named after the fixed names")
		}
	}
}

// A step's trace comment names only its real locks: a hold of an
// unshared instance (flow.lock_unshared) has none.
func TestTLA_TraceLabelNamesRealLocks(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(filepath.Join("testdata", "tla", "locks.yaml"))
	require.NoError(t, err)
	src := strings.Replace(string(data), "          - {command: Log, instance: j, event: Note}",
		"          - {command: Log, instance: j, holds: [j], releases: [j], event: Note}", 1)
	require.NotEqual(t, string(data), src)
	files := tlaOf(t, projectFrom(t, src), map[string]string{"runs": "2"})
	mod := files["Lk_ReleaseMid.tla"]
	assert.Contains(t, mod, "\\* @df step Lk.ReleaseMid/Put (instance x) (releases x)\n")
	assert.Contains(t, mod, "\\* @df step Lk.ReleaseMid/Log (instance j)\n", "j is not shared: no lock to name")
	assert.NotContains(t, mod, "j_holder")
}
