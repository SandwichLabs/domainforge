package gen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/big"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// T2: the TypeScript runtime against the Go one. A corpus (JSON lines:
// the bundle, the call, its input and the Go runtime's result) is written
// from the fixtures, the expression fuzz, the edges, hostile payloads,
// mutated documents and the parsers' own inputs; scripts/eval-ts.mjs runs
// the emitted TypeScript over it under node and reports each difference.
// Results must match exactly, error kinds included (never a message's
// text). The emitted eval.test.ts runs under node --test, and with
// DOMAINFORGE_TSC (task eval:ts) tsc --strict --erasableSyntaxOnly checks
// every emitted module. It runs only with DOMAINFORGE_EVAL_TS=1 (the
// eval-ts gate, task eval:ts), which requires node 22.6 or later and tsc.

// evalTSRequired reports whether the gate requires node and tsc.
func evalTSRequired() bool { return os.Getenv("DOMAINFORGE_EVAL_TS") == "1" }

// evalTSNode is the node command and its flags for .ts modules (type
// stripping is on by default from 22.18; before it, the flag).
func evalTSNode(t *testing.T) []string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if evalTSRequired() {
			t.Fatal("node is required (DOMAINFORGE_EVAL_TS=1) and not installed")
		}
		t.Skip("no node: the TypeScript runtime is checked by the eval-ts gate")
	}
	out, err := exec.Command(node, "--version").Output()
	require.NoError(t, err)
	m := regexp.MustCompile(`^v(\d+)\.(\d+)`).FindStringSubmatch(string(out))
	require.NotNil(t, m, string(out))
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	// Type stripping came in 22.6 (behind --experimental-strip-types until
	// 22.18): before it node runs no .ts module at all.
	if major < 22 || major == 22 && minor < 6 {
		if evalTSRequired() {
			t.Fatalf("node 22.6 or later is required, found %s", out)
		}
		t.Skipf("node 22.6 or later runs the TypeScript runtime, found %s", out)
	}
	cmd := []string{node, "--no-warnings"}
	if major == 22 && minor < 18 {
		cmd = append(cmd, "--experimental-strip-types")
	}
	return cmd
}

type tsCorpus struct {
	t       *testing.T
	dir     string
	rnd     *rand.Rand
	buf     bytes.Buffer
	written map[string]int
	evs     map[string]*evalrt.Evaluator
	ids     []string
	// outcomes counts the results the lines hold, by call.
	outcomes map[string]int
	// results counts testRule's results by bundle (pass, fail, error, …).
	results map[string]map[string]int
}

func newTSCorpus(t *testing.T, dir string) *tsCorpus {
	return &tsCorpus{t: t, dir: dir, rnd: rand.New(rand.NewPCG(5402, 3)), written: map[string]int{}, evs: map[string]*evalrt.Evaluator{}, outcomes: map[string]int{}, results: map[string]map[string]int{}}
}

// bundle generates p's eval target (both languages) into dir/b/ID and
// loads its bundle in the Go runtime.
func (c *tsCorpus) bundle(id string, p *model.Project) *evalrt.Evaluator {
	c.t.Helper()
	evalOn(p, nil)
	files := evalFiles(generate(c.t, p, nil))
	require.NotEmpty(c.t, files, id)
	for path, data := range files {
		rel, ok := strings.CutPrefix(path, "gen/eval/")
		require.True(c.t, ok, path)
		full := filepath.Join(c.dir, "b", id, filepath.FromSlash(rel))
		require.NoError(c.t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(c.t, os.WriteFile(full, data, 0o644))
	}
	ev, err := evalrt.Load(files["gen/eval/bundle.json"])
	require.NoError(c.t, err, id)
	c.evs[id] = ev
	c.ids = append(c.ids, id)
	return ev
}

func (c *tsCorpus) line(v map[string]any) {
	c.t.Helper()
	data, err := json.Marshal(v)
	require.NoError(c.t, err)
	c.buf.Write(data)
	c.buf.WriteByte('\n')
	call, _ := v["call"].(string)
	c.written[call]++
	// What the lines say, so the corpus is known to cover each outcome.
	if w, ok := v["want"].(map[string]any); ok {
		if b, _ := v["b"].(string); call == "testRule" {
			if c.results[b] == nil {
				c.results[b] = map[string]int{}
			}
			r, _ := w["result"].(string)
			if r == "" {
				r = "throw"
			}
			c.results[b][r]++
		}
		for _, k := range []string{"result", "kind", "throw", "ok", "status"} {
			if x, ok := w[k]; ok && x != "" {
				c.outcomes[fmt.Sprintf("%s %s=%v", call, k, x)]++
			}
		}
	}
}

// enc writes a Go payload value as the corpus's typed form, choosing at
// random among the forms that give the same Go value: an int64 as {"int"}
// (a TS bigint), {"num"} (a TS number, when safe) or {"jnum"} (a JSON
// number's text, a json.Number); a decimal as {"dec"} or {"jnum"}; a
// double as {"double"} or, when not a safe integer, {"num"}.
func (c *tsCorpus) enc(v any) any {
	switch x := v.(type) {
	case nil, bool, string:
		return x
	case int:
		return c.enc(int64(x))
	case int64:
		if x >= -(1<<53-1) && x <= 1<<53-1 {
			switch c.rnd.IntN(3) {
			case 0:
				return map[string]any{"num": json.Number(strconv.FormatInt(x, 10))}
			case 1:
				return map[string]any{"jnum": strconv.FormatInt(x, 10)}
			}
		} else if c.rnd.IntN(2) == 0 {
			return map[string]any{"jnum": strconv.FormatInt(x, 10)}
		}
		return map[string]any{"int": strconv.FormatInt(x, 10)}
	case decimal.Decimal:
		if c.rnd.IntN(2) == 0 {
			return map[string]any{"jnum": x.String()}
		}
		return map[string]any{"dec": x.String()}
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return map[string]any{"double": evalFloatText(x)}
		}
		if (x != math.Trunc(x) || math.Abs(x) > 1<<53-1) && c.rnd.IntN(2) == 0 {
			return map[string]any{"num": json.Number(strconv.FormatFloat(x, 'g', -1, 64))}
		}
		return map[string]any{"double": json.Number(strconv.FormatFloat(x, 'g', -1, 64))}
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = c.enc(e)
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for _, k := range sortedKeysOf(x) { // in order: the corpus is the same every run
			out[k] = c.enc(x[k])
		}
		return map[string]any{"map": out}
	}
	c.t.Fatalf("enc: a %T", v)
	return nil
}

func evalFloatText(x float64) string {
	switch {
	case math.IsNaN(x):
		return "NaN"
	case math.IsInf(x, 1):
		return "+Inf"
	case math.IsInf(x, -1):
		return "-Inf"
	}
	return strconv.FormatFloat(x, 'g', -1, 64)
}

// goInput is the Go value the typed form stands for, as the TS runner
// builds its own from the same form.
func goInput(t *testing.T, v any) any {
	t.Helper()
	switch x := v.(type) {
	case nil, bool, string:
		return x
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = goInput(t, e)
		}
		return out
	case map[string]any:
		require.Len(t, x, 1)
		for k, e := range x {
			switch k {
			case "map":
				m := map[string]any{}
				for mk, mv := range e.(map[string]any) { //nolint:errcheck,forcetypeassert // the corpus's own form
					m[mk] = goInput(t, mv)
				}
				return m
			case "int":
				n, err := strconv.ParseInt(e.(string), 10, 64) //nolint:errcheck,forcetypeassert // the corpus's own form
				require.NoError(t, err)
				return n
			case "jnum":
				return json.Number(e.(string)) //nolint:errcheck,forcetypeassert // the corpus's own form
			case "dec":
				d, err := evalrt.ParseDecimal(e.(string)) //nolint:errcheck,forcetypeassert // the corpus's own form
				require.NoError(t, err)
				return d
			case "rep":
				// k references to one child (Go: one value, TS: one object).
				pair := e.([]any)                                      //nolint:errcheck,forcetypeassert // the corpus's own form
				k, err := strconv.Atoi(pair[0].(json.Number).String()) //nolint:errcheck,forcetypeassert // the corpus's own form
				require.NoError(t, err)
				child := goInput(t, pair[1])
				out := make([]any, k)
				for i := range out {
					out[i] = child
				}
				return out
			case "num", "double":
				f := evalFloatOf(t, e)
				if k == "num" && f == math.Trunc(f) && math.Abs(f) <= 1<<53-1 {
					return int64(f) // a TS number that is a safe integer is an int
				}
				return f
			}
		}
	}
	t.Fatalf("goInput: %v", v)
	return nil
}

func evalFloatOf(t *testing.T, e any) float64 {
	switch x := e.(type) {
	case json.Number:
		f, err := strconv.ParseFloat(x.String(), 64)
		require.NoError(t, err)
		return f
	case string:
		switch x {
		case "NaN":
			return math.NaN()
		case "+Inf":
			return math.Inf(1)
		case "-Inf":
			return math.Inf(-1)
		}
	}
	t.Fatalf("a float %v", e)
	return 0
}

// roundTrip is the typed form as the runner reads it back (JSON numbers as
// json.Number, so goInput sees what the line holds).
func roundTrip(t *testing.T, v any) any {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out any
	require.NoError(t, dec.Decode(&out))
	return out
}

func asMap(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

func projRule(r evalrt.RuleResult) map[string]any {
	kind := ""
	if r.Error != nil {
		kind = r.Error.Kind
	}
	missing := r.Missing
	if missing == nil {
		missing = []string{}
	}
	return map[string]any{"id": r.ID, "severity": r.Severity, "message": r.Message, "requirements": r.Requirements,
		"result": r.Result, "kind": kind, "missing": missing}
}

func projThrow(err error) map[string]any {
	var e *evalrt.Error
	if errors.As(err, &e) {
		return map[string]any{"throw": e.Kind}
	}
	return map[string]any{"throw": "error"}
}

func (c *tsCorpus) testRule(id, rule string, payload any) {
	c.t.Helper()
	c.typedRule(id, rule, c.enc(payload))
}

// typedRule is testRule of a payload already in the typed form.
func (c *tsCorpus) typedRule(id, rule string, typedIn any) {
	c.t.Helper()
	typed := roundTrip(c.t, typedIn)
	in := asMap(goInput(c.t, typed))
	res, err := c.evs[id].TestRule(rule, in)
	var want map[string]any
	if err != nil {
		want = projThrow(err)
	} else {
		want = projRule(res)
	}
	c.line(map[string]any{"b": id, "call": "testRule", "name": rule, "in": typed, "want": want})
}

// jsonRule is testRule on JSON text: Go reads it with UseNumber, the TS
// side with readJSON.
func (c *tsCorpus) jsonRule(id, rule, text string) {
	c.t.Helper()
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var in map[string]any
	require.NoError(c.t, dec.Decode(&in), text)
	res, err := c.evs[id].TestRule(rule, in)
	var want map[string]any
	if err != nil {
		want = projThrow(err)
	} else {
		want = projRule(res)
	}
	c.line(map[string]any{"b": id, "call": "testRule", "name": rule, "json": text, "want": want})
}

func (c *tsCorpus) checkObject(id, obj string, payload any) {
	c.t.Helper()
	c.typedObject(id, obj, c.enc(payload))
}

// typedObject is checkObject of a state already in the typed form.
func (c *tsCorpus) typedObject(id, obj string, typedIn any) {
	c.t.Helper()
	typed := roundTrip(c.t, typedIn)
	in := asMap(goInput(c.t, typed))
	res, err := c.evs[id].CheckObject(obj, in)
	var want map[string]any
	if err != nil {
		want = projThrow(err)
	} else {
		fields := [][]string{}
		for _, f := range res.Fields {
			fields = append(fields, []string{f.Path, f.Kind, f.Constraint})
		}
		rules := []any{}
		for _, r := range res.Rules {
			rules = append(rules, projRule(r))
		}
		want = map[string]any{"ok": res.OK, "truncated": res.Truncated, "fields": fields, "rules": rules}
	}
	c.line(map[string]any{"b": id, "call": "checkObject", "name": obj, "in": typed, "want": want})
}

// fixtures: every rule case and mutations of it, through testRule (every
// rule of the object) and checkObject.
func (c *tsCorpus) fixture(id string, p *model.Project) {
	c.bundle(id, p)
	for _, cx := range p.Contexts {
		for _, o := range cx.Objects {
			c.fixtureObject(id, cx.Name+"."+o.Name, o)
		}
	}
}

// fixtureBase is a rule case's payload, with its rule ("" for the empty
// payload).
type fixtureBase struct {
	pl   map[string]any
	rule string
}

// fixtureObject writes o's lines. Each base is a rule case's payload, with
// its rule: that rule meets the base, its typed mutations and its random
// ones (the typed mostly binding, so the lines compare results, not only
// errors); two other rules at random meet the base itself (mostly absent
// fields: errors), and the empty payload meets every rule once.
func (c *tsCorpus) fixtureObject(id, name string, o *model.Object) {
	bases := []fixtureBase{{pl: map[string]any{}}}
	for _, rl := range o.Rules {
		for _, tc := range rl.Tests {
			bases = append(bases, fixtureBase{model.PayloadOrEmpty(tc.Payload), rl.ID})
		}
	}
	// seen holds each field's values over the cases: a typed mutation sets
	// one or two fields to another case's value, which mostly binds and
	// moves the result between pass and fail.
	seen := map[string][]any{}
	for _, b := range bases {
		for _, k := range sortedKeysOf(b.pl) {
			seen[k] = append(seen[k], b.pl[k])
		}
	}
	for _, b := range bases {
		if b.rule != "" {
			c.typedMutations(id, b, seen)
		}
		others := map[string]bool{}
		for range 2 {
			if len(o.Rules) > 0 {
				others[o.Rules[c.rnd.IntN(len(o.Rules))].ID] = true
			}
		}
		for i, pl := range evalMutations(o, b.pl, c.rnd, 6) {
			c.checkObject(id, name, pl)
			for _, rl := range o.Rules {
				if rl.ID == b.rule || i == 0 && (b.rule == "" || others[rl.ID]) {
					c.testRule(id, rl.ID, pl)
				}
			}
		}
	}
}

// typedMutations tests b's rule on six copies of b's payload, each with one
// or two fields set to a value another case gives them.
func (c *tsCorpus) typedMutations(id string, b fixtureBase, seen map[string][]any) {
	fields := slices.Sorted(maps.Keys(seen))
	if len(fields) == 0 {
		return
	}
	for range 6 {
		m, _ := model.ClonePayload(b.pl).(map[string]any)
		for range 1 + c.rnd.IntN(2) {
			k := fields[c.rnd.IntN(len(fields))]
			m[k] = model.ClonePayload(seen[k][c.rnd.IntN(len(seen[k]))])
		}
		c.testRule(id, b.rule, m)
	}
}

func TestEvalTS_RuntimeAgreesWithGo(t *testing.T) {
	t.Parallel()
	// The eval-ts gate's alone (task eval:ts sets DOMAINFORGE_EVAL_TS=1):
	// task check stays hermetic and does not run it twice.
	if !evalTSRequired() {
		t.Skip("the eval-ts gate's: task eval:ts (DOMAINFORGE_EVAL_TS=1)")
	}
	node := evalTSNode(t)
	dir := t.TempDir()
	c := newTSCorpus(t, dir)
	for _, fx := range evalFixtures(t) {
		id := strings.NewReplacer("/", "-", ".yaml", "").Replace(fx.name)
		c.fixture(id, fx.p)
		c.machines(id, fx.p, 12)
		if fx.name == "eval/machines.yaml" {
			c.machineEdges(id)
		}
		c.flows(id, fx.p, 12)
	}
	for _, fx := range []evalFixture{{"eval/flows.yaml", evalFlowsFixture(t)}, {"tla/locks.yaml", evalLocksFixture(t)}} {
		id := strings.NewReplacer("/", "-", ".yaml", "").Replace(fx.name)
		c.fixture(id, fx.p)
		c.machines(id, fx.p, 4)
		c.flows(id, fx.p, 40)
	}
	c.flowEdges(t, "eval-flows")
	c.fixture("names", projectFrom(t, evalTSHostileNames))
	c.fixture("full", projectFrom(t, evalTSFull))
	c.fixture("minimal", projectFrom(t, evalTSMinimal))
	// No object at all: an empty schemas, and a module tsc still checks
	// (noUnusedLocals: no validator import).
	c.fixture("empty", projectFrom(t, "contexts:\n  - name: E\n"))
	c.minimal(t)
	c.fuzz(t)
	c.edges(t)
	c.fuzzE4(t)
	c.edgesE4(t)
	c.hostile(t)
	c.budget(t)
	c.budgetE3(t)
	c.budgetE4(t)
	c.loads(t)
	c.machineLoads(t)
	c.flowLoads(t)
	c.prims()
	c.regexes(t)
	c.deepest(t)
	c.sorts()
	c.steps(t)
	c.meta()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "corpus.jsonl"), c.buf.Bytes(), 0o644))

	runner, err := filepath.Abs(filepath.Join("..", "..", "scripts", "eval-ts.mjs"))
	require.NoError(t, err)
	cmd := exec.Command(node[0], append(node[1:], runner, dir)...) //nolint:gosec // the test's own runner
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	runErr := cmd.Run()
	log := out.String()
	require.NoError(t, runErr, log)
	lines := strings.Split(strings.TrimSpace(log), "\n")
	var sum struct {
		Compared map[string]int `json:"compared"`
		Diffs    int            `json:"diffs"`
	}
	require.NoError(t, json.Unmarshal([]byte(lines[len(lines)-1]), &sum), log)
	assert.Zero(t, sum.Diffs, log)
	assert.Positive(t, sum.Compared["ts"], "the runner's own checks ran")
	delete(sum.Compared, "ts")
	assert.Equal(t, c.written["checkObject"], sum.Compared["standard"], "every checkObject line went through its object's validator too")
	delete(sum.Compared, "standard")
	assert.Equal(t, c.written, sum.Compared, "every line compared")
	t.Logf("compared %v", sum.Compared)
	t.Logf("outcomes %v", c.outcomes)
	t.Logf("testRule results by bundle %v", c.results)
	// Most testRule lines reach a result (pass or fail), not an error:
	// over the corpus, and over E4's fuzz alone.
	share := func(prefix string) (decided, all int) {
		for b, rs := range c.results {
			if strings.HasPrefix(b, prefix) {
				decided += rs[model.ResultPass] + rs[model.ResultFail]
				for _, n := range rs {
					all += n
				}
			}
		}
		return decided, all
	}
	for _, prefix := range []string{"", "fuzz-e4-"} {
		decided, all := share(prefix)
		assert.GreaterOrEqual(t, 2*decided, all, "at least half the testRule lines of %q pass or fail (%d of %d)", prefix, decided, all)
	}
	for _, o := range []string{"testRule result=pass", "testRule result=fail", "testRule result=error", "testRule result=unsupported",
		"testRule result=prose", "testRule kind=too_costly", "testRule kind=too_large", "testRule kind=bad_value", "testRule kind=overflow",
		"testRule kind=absent", "testRule kind=no_overload", "testRule kind=index", "testRule kind=no_such_key", "testRule kind=divide_by_zero",
		"testRule kind=scale", "testRule kind=range",
		"testRule throw=error", "checkObject ok=true", "checkObject ok=false", "checkObject throw=too_large", "checkObject throw=bad_value",
		"checkObject throw=error", "load ok=true", "load ok=false", "simulate throw=too_costly", "simulate throw=too_large",
		"simulate throw=unsupported", "simulate throw=bad_value", "simulate throw=error", "step throw=bad_value",
		"simulate outcome=fired", "simulate outcome=rejected", "simulate outcome=blocked", "simulate outcome=unknown",
		"simulate reason=fired", "simulate reason=no_transition", "simulate reason=unknown_event", "simulate reason=no_guard_passed",
		"simulate reason=guard_error", "simulate reason=effect_error", "simulate reason=unsupported", "simulate reason=machine_refused",
		"simulate reason=too_large", "simulate rule changes",
		"runFlow status=done", "runFlow status=failed", "runFlow status=stuck", "runFlow status=interrupted",
		"runFlow throw=bad_value", "runFlow throw=too_large", "runFlow throw=unsupported", "runFlow throw=error"} {
		assert.Positive(t, c.outcomes[o], "the corpus holds a line with %s", o)
	}

	c.nodeTests(t, node)
	c.tsc(t, node)
}

// fuzz: random typed expressions (the Go fuzz's generator) over random
// payloads.
func (c *tsCorpus) fuzz(t *testing.T) {
	g := evalExprGen{r: rand.New(rand.NewPCG(54, 2027))}
	for round := range 3 {
		p := projectFrom(t, evalFuzzObject)
		o := p.Contexts[0].Objects[1]
		for i := range 120 {
			o.Rules = append(o.Rules, &model.Rule{ID: fmt.Sprintf("R-%d-%d", round, i), Expression: g.of("bool", 4)})
		}
		id := fmt.Sprintf("fuzz-%d", round)
		c.bundle(id, p)
		for _, rl := range o.Rules {
			for range 6 {
				c.testRule(id, rl.ID, evalFuzzPayload(c.rnd))
			}
		}
		for range 40 {
			c.checkObject(id, "Fz.Thing", evalFuzzPayload(c.rnd))
		}
	}
}

// fuzzE4: random decimal, timestamp and duration expressions (E4's
// generator) over its random payloads, and checkObject on them.
func (c *tsCorpus) fuzzE4(t *testing.T) {
	g := evalE4Gen{evalExprGen{r: rand.New(rand.NewPCG(54, 2029))}}
	for round := range 3 {
		p := projectFrom(t, evalE4Object)
		o := p.Contexts[0].Objects[1]
		for i := range 120 {
			o.Rules = append(o.Rules, &model.Rule{ID: fmt.Sprintf("R-%d-%d", round, i), Expression: g.of("bool", 4)})
		}
		values := evalE4ValueRules(t, p, g, c.rnd, 40, strconv.Itoa(round))
		id := fmt.Sprintf("fuzz-e4-%d", round)
		ev := c.bundle(id, p)
		// The value rules pass in Go (DomainForge's value), so their lines
		// hold the TypeScript runtime to the value too.
		assert.GreaterOrEqual(t, evalE4CheckValues(t, p, ev, values), 30, "value rules compared")
		for _, vc := range values {
			c.testRule(id, vc.rule, vc.payload)
		}
		for _, rl := range o.Rules {
			for range 6 {
				c.testRule(id, rl.ID, evalE4Payload(c.rnd))
			}
		}
		for range 40 {
			c.checkObject(id, "Fz.Thing", evalE4Payload(c.rnd))
		}
	}
}

// edgesE4: the semantics doc's decimal, timestamp and duration edges
// (TestEval_DecimalTimeEdgesAgreeWithCEL's).
func (c *tsCorpus) edgesE4(t *testing.T) {
	p := projectFrom(t, evalE4Object)
	o := p.Contexts[0].Objects[1]
	exprs := evalE4Edges()
	for i, src := range exprs {
		o.Rules = append(o.Rules, &model.Rule{ID: fmt.Sprintf("E-%d", i), Expression: src})
	}
	c.bundle("edges-e4", p)
	for i := range exprs {
		for _, pl := range evalE4EdgePayloads() {
			c.testRule("edges-e4", fmt.Sprintf("E-%d", i), pl)
		}
	}
}

// edges: the semantics doc's edges (TestEval_EdgeCasesAgreeWithCEL's).
func (c *tsCorpus) edges(t *testing.T) {
	p := projectFrom(t, evalFuzzObject)
	o := p.Contexts[0].Objects[1]
	exprs := evalEdgeExprs()
	for i, src := range exprs {
		o.Rules = append(o.Rules, &model.Rule{ID: fmt.Sprintf("E-%d", i), Expression: src})
	}
	c.bundle("edges", p)
	for i := range exprs {
		for _, pl := range evalEdgePayloads() {
			c.testRule("edges", fmt.Sprintf("E-%d", i), pl)
		}
	}
}

// hostile: payloads over the limits, deep, wide, with non-ASCII text at
// the byte limit, and keys JavaScript treats specially.
func (c *tsCorpus) hostile(t *testing.T) {
	deep := func(n int) any {
		var v any = int64(1)
		for range n {
			v = map[string]any{"x": v}
		}
		return v
	}
	wide := make([]any, evalrt.MaxPayloadItems+1)
	for i := range wide {
		wide[i] = int64(i)
	}
	keys := map[string]any{}
	for i := range evalrt.MaxPayloadItems + 1 {
		keys[fmt.Sprintf("k%d", i)] = true
	}
	// Strings at the 64 KiB limit in UTF-8 bytes: 8 for the mapping, the
	// key "s" (1), the string.
	at := func(unit string, extra int) string {
		n := (evalrt.MaxPayloadBytes - 9) / len(unit)
		return strings.Repeat(unit, n) + strings.Repeat("a", (evalrt.MaxPayloadBytes-9)%len(unit)+extra)
	}
	pls := []any{
		map[string]any{"total": deep(30)}, map[string]any{"total": deep(31)}, map[string]any{"total": deep(32)}, map[string]any{"total": deep(33)},
		map[string]any{"xs": wide}, keys, map[string]any{"xs": wide[:evalrt.MaxPayloadItems]},
		map[string]any{"s": at("é", 0)}, map[string]any{"s": at("é", 1)}, map[string]any{"s": at("😀", 0)}, map[string]any{"s": at("😀", 1)},
		map[string]any{"s": at("a", 0)}, map[string]any{"s": at("a", 1)},
		map[string]any{"__proto__": map[string]any{"q": int64(1)}, "constructor": "x", "q": int64(2)},
		map[string]any{"total": map[string]any{"__proto__": int64(1), "amount": int64(2)}},
		map[string]any{"s": "�", "ss": []any{"a�b"}},
	}
	for _, pl := range pls {
		c.checkObject("fuzz-0", "Fz.Thing", pl)
		for _, rl := range []string{"R-0-0", "R-0-1", "R-0-2"} {
			c.testRule("fuzz-0", rl, pl)
		}
	}
	deepJSON := func(n int) string { return strings.Repeat(`{"x":`, n) + "1" + strings.Repeat("}", n) }
	for _, text := range []string{
		`{"q":1,"q":2}`, `{"q":2,"q":"x"}`, `{"s":"\ud800"}`, `{"s":"\udc00\ud800\udc00"}`, `{"s":"a\ud83d\ude00b"}`, `{"q":-0}`, `{"n":-0}`,
		`{"n":1e400}`, `{"q":1e2}`, `{"q":1.0}`, `{"q":9223372036854775808}`, `{"n":0.1}`, `{"xs":[1,2.5]}`, `{"total":` + deepJSON(31) + `}`,
		`{"total":` + deepJSON(32) + `}`, `{"total":` + deepJSON(60) + `}`, `{"self":{"q":1},"q":2}`, `{"\u0071":3}`,
	} {
		for _, rl := range []string{"R-0-0", "R-0-1", "R-0-2", "R-0-3"} {
			c.jsonRule("fuzz-0", rl, text)
		}
	}
	// Which field's error binding reports first: code point order (U+FFFD
	// before an astral code point), not UTF-16's.
	r0, err := c.evs["names"].TestRule("O-1", map[string]any{"\ufffd": "1.55", "😀": "x"})
	require.NoError(t, err)
	require.Equal(t, evalrt.KindScale, r0.Error.Kind, "U+FFFD binds before 😀")
	for _, pl := range []map[string]any{{"\ufffd": "1.55", "😀": "x"}, {"\ufffd": "1.5", "😀": "x"}, {"\ufffd": "x", "😀": "y"}} {
		c.testRule("names", "O-1", pl)
		c.checkObject("names", "Ev.Order", pl)
	}
	// Payloads whose lists share one child: counted once per item, and
	// refused before they are copied.
	repOf := func(k int, child any) any { return map[string]any{"rep": []any{k, child}} }
	for _, zz := range []any{repOf(1024, ""), repOf(1024, "x"), repOf(1024, repOf(1024, "")), repOf(1024, repOf(1024, "x")),
		repOf(8, repOf(8, repOf(8, repOf(8, repOf(8, "xx"))))), repOf(2, repOf(2, repOf(2, repOf(2, repOf(2, repOf(2, map[string]any{"int": "1"}))))))} {
		in := map[string]any{"map": map[string]any{"zz": zz, "q": map[string]any{"int": "1"}}}
		c.typedRule("fuzz-0", "R-0-0", in)
		c.typedObject("fuzz-0", "Fz.Thing", in)
	}
	// A bad value and one over the limits: too_large wins wherever the
	// bad one is (Go counts before it reads), and a bad value alone is
	// bad_value.
	typedDeep := func(n int) any {
		var v any = map[string]any{"int": "1"}
		for range n {
			v = map[string]any{"map": map[string]any{"x": v}}
		}
		return v
	}
	for _, in := range []any{
		map[string]any{"map": map[string]any{"a": map[string]any{"jnum": "abc"}, "s": at("a", 1)}},
		map[string]any{"map": map[string]any{"s": at("a", 1), "z": map[string]any{"jnum": "abc"}}},
		map[string]any{"map": map[string]any{"a": map[string]any{"jnum": "1e99999"}, "total": typedDeep(33)}},
		map[string]any{"map": map[string]any{"a": map[string]any{"jnum": "abc"}, "s": at("a", 0)}},
	} {
		c.typedRule("fuzz-0", "R-0-0", in)
		c.typedObject("fuzz-0", "Fz.Thing", in)
	}
	c.checkObject("fuzz-0", "Fz.Thing", nil)
	c.checkObject("fuzz-0", "Fz.Nope", map[string]any{})
	c.testRule("fuzz-0", "R-nope", map[string]any{})
	c.testRule("fuzz-0", "R-0-0", nil)
}

// budget: an expression whose steps cross the budget at a string length
// found by bisection, run at the boundary and either side of it, with one,
// two and four byte code points (the budget counts UTF-8 bytes), and once
// with || true after it (past the budget the root is too_costly whatever
// absorbs it).
func (c *tsCorpus) budget(t *testing.T) {
	p := projectFrom(t, evalFuzzObject)
	o := p.Contexts[0].Objects[1]
	cat := "((s + s) + (s + s)) + ((s + s) + (s + s))"
	o.Rules = append(o.Rules, &model.Rule{ID: "B-1", Expression: cat + " == ''"}, &model.Rule{ID: "B-2", Expression: "(" + cat + " == '') || true"})
	chain := func(term string, n int) string { return strings.TrimSuffix(strings.Repeat(term+" && ", n), " && ") }
	// Equalities and in, charged per pair: self is the payload, its zz k
	// lists of 8 ints.
	o.Rules = append(o.Rules, &model.Rule{ID: "B-3", Expression: chain("self == self", 150)},
		&model.Rule{ID: "B-4", Expression: chain("self in [self]", 150)},
		&model.Rule{ID: "B-5", Expression: chain("dyn(self) == dyn(self)", 140)},
		&model.Rule{ID: "B-6", Expression: chain("!(self != self)", 140)})
	ev := c.bundle("budget", p)
	zz := func(k int) map[string]any {
		lists := make([]any, k)
		for i := range lists {
			lists[i] = []any{int64(1), int64(2), int64(3), int64(4), int64(5), int64(6), int64(7), int64(i)}
		}
		return map[string]any{"zz": lists, "q": int64(1)}
	}
	for _, rl := range []string{"B-3", "B-4", "B-5", "B-6"} {
		costly := func(k int) bool {
			r, err := ev.TestRule(rl, zz(k))
			require.NoError(t, err)
			require.True(t, r.Result != evalrt.ResultUnsupported, "%s: %v", rl, r.Error)
			return r.Error != nil && r.Error.Kind == evalrt.KindTooCostly
		}
		lo, hi := 1, 900
		require.False(t, costly(lo), rl)
		require.True(t, costly(hi), rl)
		for hi-lo > 1 {
			mid := (lo + hi) / 2
			if costly(mid) {
				hi = mid
			} else {
				lo = mid
			}
		}
		for _, k := range []int{lo - 1, lo, hi, hi + 1} {
			c.testRule("budget", rl, zz(k))
		}
	}
	for _, unit := range []string{"a", "é", "😀"} {
		costly := func(n int) bool {
			r, err := ev.TestRule("B-1", map[string]any{"s": strings.Repeat(unit, n)})
			require.NoError(t, err)
			return r.Error != nil && r.Error.Kind == evalrt.KindTooCostly
		}
		lo, hi := 1, (evalrt.MaxPayloadBytes-16)/len(unit)
		require.False(t, costly(lo))
		require.True(t, costly(hi), unit)
		for hi-lo > 1 {
			mid := (lo + hi) / 2
			if costly(mid) {
				hi = mid
			} else {
				lo = mid
			}
		}
		for _, n := range []int{lo - 1, lo, hi, hi + 1} {
			for _, rl := range []string{"B-1", "B-2"} {
				c.testRule("budget", rl, map[string]any{"s": strings.Repeat(unit, n)})
			}
		}
	}
}

// evalTSFull uses every optional part of the runtime (time, decimal,
// float): its emitted runtime is the runner's for the documents, the
// parsers and the tables.
const evalTSFull = `
contexts:
  - name: Full
    objects:
      - name: Thing
        kind: aggregate
        fields:
          - {name: at, type: datetime}
          - {name: day, type: date}
          - {name: dur, type: duration, enum: [1h30m, 90s]}
          - {name: amount, type: decimal, scale: 2, min: 0}
          - {name: text, type: string}
          - {name: n, type: number}
        rules:
          - {id: F-1, expression: "double(text) > 1.0", tests: [{name: big, expect: pass, payload: {text: "1.5"}}, {name: hex, expect: pass, payload: {text: "0x1p1"}}]}
          - {id: F-2, expression: "amount == 1.5", tests: [{name: eq, expect: pass, payload: {amount: "1.50"}}]}
          - {id: F-3, expression: "has(self.at) && n > 0.0"}
          - {id: F-4, expression: "text.matches('^a') && text.upperAscii() != '' && math.abs(n) >= 0.0 && [n].sum() == n", tests: [{name: a, expect: pass, payload: {text: ab, n: 1}}]}
        machines:
          - name: lifecycle
            field: text
            states: [{name: Open, initial: true}, {name: Done, terminal: true}]
            transitions: [{from: Open, to: Done, event: Close, guard: "n > 0.0", effects: {dur: "duration('1h')"}}]
      - {name: Close, kind: event}
    flows:
      - {name: Shut, steps: [{command: Close, aggregate: Thing, event: Close}]}
`

// evalTSMinimal uses none of the optional parts: its emitted runtime is
// the core alone, which must still read every payload as Go does (a JSON
// number with a fraction and an int past int64 are exact decimals in any
// bundle).
const evalTSMinimal = `
contexts:
  - name: Min
    objects:
      - name: Item
        kind: aggregate
        fields:
          - {name: name, type: string, required: true, max_length: 8}
          - {name: qty, type: integer, min: 0}
          - {name: price, type: number}
          - {name: tags, type: list string}
        rules:
          - {id: M-1, expression: "qty > 0 && size(name) > 0", tests: [{name: ok, expect: pass, payload: {qty: 1, name: a}}]}
          - {id: M-2, expression: "price < 10.0", tests: [{name: cheap, expect: pass, payload: {price: 1.5}}]}
          - {id: M-3, expression: "self.extra == 1"}
`

// minimal: the inputs a minimal module still reads as Go does: JSON
// numbers with a fraction or past int64, decimals, date text, given to
// fields that are none of those and to keys that are no field.
func (c *tsCorpus) minimal(t *testing.T) {
	ins := []any{
		map[string]any{"map": map[string]any{"price": map[string]any{"jnum": "1.5"}, "qty": map[string]any{"jnum": "2.0"}, "name": "a"}},
		map[string]any{"map": map[string]any{"qty": map[string]any{"jnum": "9223372036854775808"}, "name": "a"}},
		map[string]any{"map": map[string]any{"qty": map[string]any{"jnum": "1e2"}, "name": "a"}},
		map[string]any{"map": map[string]any{"qty": map[string]any{"dec": "2"}, "price": map[string]any{"dec": "0.1"}, "name": "a"}},
		map[string]any{"map": map[string]any{"extra": map[string]any{"dec": "1.0"}, "name": "a"}},
		map[string]any{"map": map[string]any{"extra": map[string]any{"jnum": "1"}, "name": "a"}},
		map[string]any{"map": map[string]any{"extra": map[string]any{"jnum": "1.5"}, "name": "a"}},
		map[string]any{"map": map[string]any{"extra": map[string]any{"double": json.Number("1")}, "name": "a"}},
		map[string]any{"map": map[string]any{"extra": "2024-01-02", "name": "2024-01-02T00:00:00Z"}},
		map[string]any{"map": map[string]any{"qty": map[string]any{"jnum": "1e99999"}, "name": "a"}},
		map[string]any{"map": map[string]any{"price": map[string]any{"jnum": "123456789012345678901234567890123456789"}, "name": "a"}},
		map[string]any{"map": map[string]any{"tags": []any{map[string]any{"dec": "1.5"}}, "name": "a"}},
	}
	for _, in := range ins {
		for _, rl := range []string{"M-1", "M-2", "M-3"} {
			c.typedRule("minimal", rl, in)
		}
		c.typedObject("minimal", "Min.Item", in)
	}
	for _, text := range []string{`{"price":1.5,"qty":2.0,"name":"a"}`, `{"extra":1.0}`, `{"qty":18446744073709551616}`, `{"price":1e400}`} {
		for _, rl := range []string{"M-1", "M-2", "M-3"} {
			c.jsonRule("minimal", rl, text)
		}
	}
}

const evalTSHostileNames = `
contexts:
  - name: Ev
    objects:
      - name: __proto__
        kind: aggregate
        fields:
          - {name: __proto__, type: integer, min: 0}
          - {name: constructor, type: string, max_length: 3}
          - {name: toString, type: boolean}
          - {name: "a\"b", type: integer}
          - {name: é, type: list integer}
        rules:
          - {id: Result, expression: "__proto__ > 0"}
          - {id: "R \"1\"", expression: "constructor == 'x'"}
          - {id: résumé, expression: "has(self.toString)"}
          - {id: "1", expression: "toString", tests: [{name: one, expect: pass, payload: {toString: true, é: [1]}}]}
      - name: Order
        kind: aggregate
        fields:
          - {name: "�", type: decimal, scale: 1}
          - {name: "😀", type: integer}
          - {name: "a.b[0]", type: list integer, min: 5}
        rules:
          - {id: O-1, expression: "true"}
      - name: Twin
        kind: value_object
        fields: [{name: q, type: integer}]
  - name: E
    objects:
      - name: "x y"
        kind: value_object
        fields: [{name: q, type: integer}]
      - name: Twin
        kind: value_object
        fields: [{name: q, type: integer}]
`

// loads: documents Go's Load accepts or refuses, by encoding/json's rules
// and the loader's checks, each with Go's verdict.
func (c *tsCorpus) loads(t *testing.T) {
	golden, err := os.ReadFile(filepath.Join("testdata", "eval", "checkout", "bundle.json.golden"))
	require.NoError(t, err)
	g := string(golden)
	head := `{"format":1,"generator":"domainforge","domainforge":"dev","model":"m","fingerprint":"f","objects":[`
	doc := func(objects string) string { return head + objects + "]}" }
	obj := func(rules string) string {
		return `{"name":"C.O","kind":"aggregate","fields":[{"name":"s","type":{"kind":"string"}},{"name":"q","type":{"kind":"int"}}],"rules":[` + rules + `]}`
	}
	rule := func(node string) string {
		return `{"id":"R-1","severity":"error","message":"","requirements":[],"expr":{"src":"x","node":` + node + `}}`
	}
	lit := func(t, v string) string { return rule(`{"k":"lit","t":"` + t + `","v":` + v + `}`) }
	enumTS := func(v string) string {
		return doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"timestamp"},"enum":["x"],"enum_values":[{"t":"timestamp","v":"` + v + `"}]}],"rules":[]}`)
	}
	nest := func(n int, inner string) string {
		return strings.Repeat(`{"k":"call","fn":"-_","ov":["negate_int64"],"args":[`, n) + inner + strings.Repeat(`]}`, n)
	}
	ignored := func(n int) string {
		return strings.Repeat(`{"k":"lit","t":"null","args":[`, n) + `null` + strings.Repeat(`]}`, n)
	}
	zoned := func(fn, z string) string {
		return rule(`{"k":"call","fn":"` + fn + `","ov":["timestamp_to_hours_with_tz"],"zone":` + z + `,"args":[{"k":"lit","t":"string","v":"a"},{"k":"lit","t":"string","v":"UTC"}]}`)
	}
	docs := []string{
		doc(obj(zoned("_==_", `{"off":0}`))), doc(obj(zoned("getHours", `{"off":90000}`))), doc(obj(zoned("getHours", `{"off":3600}`))),
		doc(obj(zoned("getHours", `{"off":0,"err":"bad"}`))), doc(obj(zoned("matches", `{"off":0}`))),
		g, g + " ]", g + " }", g + " x", g + " ,", g + "\n\n", " \t" + g, "\ufeff" + g, "", "null", "[]", "{}",
		strings.Replace(g, `"format":1`, `"format":1.0`, 1), strings.Replace(g, `"format":1`, `"format":1e0`, 1),
		strings.Replace(g, `"format":1`, `"format":"1"`, 1), strings.Replace(g, `"format":1`, `"format":null`, 1),
		strings.Replace(g, `"format":1`, `"FORMAT":1`, 1), strings.Replace(g, `"format":1`, `"format":2,"format":1`, 1),
		strings.Replace(g, `"format":1`, `"format":1,"format":2`, 1), strings.Replace(g, `"format":1`, `"format":-0`, 1),
		strings.Replace(g, `"format":1`, `"format":99999999999999999999`, 1),
		strings.Replace(g, `"generator"`, `"Generator"`, 1), strings.Replace(g, `"generator"`, `"Generator"`, 1),
		strings.Replace(g, `"generator"`, `"generatoR"`, 1), strings.Replace(g, `"model"`, `"zz":1,"model"`, 1),
		strings.ReplaceAll(g, `"kind":"string"`, `"Kind":"string"`), strings.ReplaceAll(g, `"kind":"string"`, `"kınd":"string"`),
		strings.Replace(g, `"src":`, `"ſrc":`, 1), strings.Replace(g, `"requirements":["REQ-001"]`, `"requirements":null`, 1),
		strings.Replace(g, `"requirements":["REQ-001"]`, `"requirements":[null]`, 1), strings.Replace(g, `"requirements":["REQ-001"]`, `"requirements":[1]`, 1),
		strings.Replace(g, `"identity":true`, `"identity":null`, 1), strings.Replace(g, `"identity":true`, `"identity":"true"`, 1),
		strings.Replace(g, `"identity":true`, `"identity":1`, 1), strings.Replace(g, `"name":"Ordering.Customer"`, `"name":null`, 1),
		strings.Replace(g, `"name":"Ordering.Customer"`, `"name":"Ordering.Customer","name":null`, 1),
		strings.Replace(g, `"name":"Ordering.Customer"`, `"name":"\ud800"`, 1), strings.Replace(g, `"name":"Ordering.Customer"`, `"name":"Ordering.Money"`, 1),
		strings.Replace(g, `"fields":[{"name":"id"`, `"fields":[{"name":"id","type":{"kind":"string"}}],"fields":[{"name":"id"`, 1),
		strings.Replace(g, `"fields":[{"name":"id"`, `"fields":[{"name":"zz","type":{"kind":"int"}},{"name":"yy","type":{"kind":"int"}}],"fields":[{"name":"id"`, 1),
		strings.Replace(g, `"fields":[]`, `"fields":[{"type":{"kind":"int"}}],"fields":[{"name":"z"}]`, 1),
		strings.Replace(g, `"fields":[]`, `"fields":[{"name":"a","type":{"kind":"int"}},{"name":"b","type":{"kind":"int"}}],"fields":[],"fields":[{"name":"c"}]`, 1),
		strings.Replace(g, `"fields":[]`, `"fields":[{"name":"a","type":{"kind":"int"}},{"name":"b","type":{"kind":"int"}}],"fields":[{"name":"c"}],"fields":[{"name":"d"},{"name":"e"}]`, 1),
		strings.Replace(g, `"scale":2`, `"scale":2.0`, 1), strings.Replace(g, `"scale":2`, `"scale":null`, 1), strings.Replace(g, `"scale":2`, `"scale":39`, 1),
		strings.Replace(g, `"scale":2`, `"scale":-1`, 1), strings.Replace(g, `"kind":"decimal"`, `"kind":"int"`, 1),
		strings.Replace(g, `{"kind":"string"}`, `{"kind":"string","elem":null}`, 1), strings.Replace(g, `{"kind":"string"}`, `{"kind":"string","elem":{"kind":"int"}}`, 1),
		strings.Replace(g, `"object":"Ordering.Money"`, `"object":"Ordering.Nope"`, 1),
		strings.Replace(g, `"severity":"error"`, `"severity":"fatal"`, 1), strings.Replace(g, `"expect":"pass"`, `"expect":"maybe"`, 1),
		strings.Replace(g, `"payload":{"map":{`, `"payload":{"map":null,"x":{`, 1), strings.Replace(g, `"payload":{"map":{`, `"payload":{"map":{},"map":{`, 1),
		strings.Replace(g, `{"int":"10"}`, `{"int":10}`, 1), strings.Replace(g, `{"int":"10"}`, `{"int":null}`, 1),
		strings.Replace(g, `{"int":"10"}`, `{"double":10}`, 1), strings.Replace(g, `{"int":"10"}`, `{"double":"NaN"}`, 1),
		strings.Replace(g, `{"int":"10"}`, `{"double":1e400}`, 1), strings.Replace(g, `{"int":"10"}`, `{"double":1e-400}`, 1),
		strings.Replace(g, `{"int":"10"}`, `{"dec":"1e999"}`, 1), strings.Replace(g, `{"int":"10"}`, `{"int":"10","int":"x"}`, 1),
		strings.Replace(g, `{"int":"10"}`, `{"int":"x","int":"10"}`, 1), strings.Replace(g, `{"int":"10"}`, `10`, 1),
		strings.Replace(g, `{"int":"10"}`, `{"map":null}`, 1), strings.Replace(g, `{"int":"10"}`, `{"map":[]}`, 1),
		doc(obj(lit("int", `"1"`))), doc(obj(lit("int", `"1.5"`))), doc(obj(lit("int", `"+1"`))), doc(obj(lit("int", `" 1"`))),
		doc(obj(lit("int", `"9223372036854775808"`))), doc(obj(lit("int", `"-9223372036854775808"`))), doc(obj(lit("int", `null`))),
		doc(obj(lit("uint", `"18446744073709551615"`))), doc(obj(lit("uint", `"18446744073709551616"`))), doc(obj(lit("uint", `"+1"`))),
		doc(obj(lit("double", `1e400`))), doc(obj(lit("double", `1e-400`))), doc(obj(lit("double", `-0`))), doc(obj(lit("double", `"NaN"`))),
		doc(obj(lit("double", `"nan"`))), doc(obj(lit("double", `null`))), doc(obj(lit("double", `true`))), doc(obj(lit("double", `[1]`))),
		doc(obj(lit("string", `null`))), doc(obj(lit("string", `"\ud800x"`))), doc(obj(lit("string", `1`))),
		doc(obj(rule(`{"k":"lit","t":"string"}`))), doc(obj(rule(`{"k":"lit","t":"null"}`))), doc(obj(lit("null", `null`))), doc(obj(lit("null", `0`))),
		doc(obj(lit("bool", `true`))), doc(obj(lit("bool", `"true"`))), doc(obj(lit("bool", `null`))), doc(obj(lit("decimal", `"1.5"`))),
		doc(obj(rule(nest(evalrt.MaxDepth-1, `{"k":"var","name":"q"}`)))), doc(obj(rule(nest(evalrt.MaxDepth, `{"k":"var","name":"q"}`)))),
		doc(obj(rule(nest(evalrt.MaxDepth+1, `{"k":"var","name":"q"}`)))), doc(obj(rule(nest(255, `{"k":"var","name":"q"}`)))),
		doc(obj(rule(ignored(400)))), doc(obj(rule(ignored(5000)))), doc(obj(rule(`{"k":"lit","t":"null","args":[{"k":5}]}`))),
		doc(obj(rule(`{"k":"lit","t":"null","args":[{"k":"bogus","zz":1}]}`))), doc(obj(rule(`{"k":"lit","t":"null","args":[` + strings.Repeat("[", 10001) + `]}`))),
		doc(obj(rule(`{"k":"lit","t":"null","v":` + strings.Repeat("[", 9990) + strings.Repeat("]", 9990) + `}`))),
		doc(obj(rule(`{"k":"var","name":"q","k":"lit","t":"bool","v":true}`))), doc(obj(rule(`{"k":"sel","name":"f"}`))),
		doc(obj(rule(`{"k":"sel","name":"f","x":{"k":"var","name":"q"},"x":null}`))),
		doc(obj(rule(`{"k":"call","fn":"_&&_","args":[{"k":"lit","t":"bool","v":true}]}`))), doc(obj(rule(`{"k":"call","fn":"f","args":[]}`))),
		doc(obj(rule(`{"k":"call","fn":"f","ov":["no_such"],"args":[]}`))), doc(obj(rule(`{"k":"call","fn":"f","ov":["no_such",null],"args":[]}`))),
		doc(obj(rule(`{"k":"call","fn":"_+_","ov":["add_int64"],"args":[null,{"k":"var","name":"q"}]}`))),
		doc(obj(rule(`{"k":"map","keys":[{"k":"lit","t":"int","v":"1"}],"args":[]}`))), doc(obj(rule(`{"k":"unsupported"}`))),
		doc(obj(rule(`{"k":"unsupported","why":"x"}`))), doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"expr":{"src":"x","node":{"k":"var","name":"q"},"unsupported":"no"}}`)),
		doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"expr":{"src":"x"}}`)),
		doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"expr":null}`)),
		doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"cases":[{"expect":"pass"}]}`)),
		doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"cases":[{"expect":"pass","payload":null}]}`)),
		doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"cases":[{"expect":"pass","payload":{"map":{"q":5}}}]}`)),
		doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"cases":[{"expect":"pass","payload":{"map":{"q":` + strings.Repeat(`[`, 35) + strings.Repeat(`]`, 35) + `}}}]}`)),
		doc(obj(`{"id":"R-1","severity":"error","message":"","requirements":[],"cases":[{"expect":"pass","payload":{"map":{"q":` + strings.Repeat(`[`, 33) + strings.Repeat(`]`, 33) + `}}}]}`)),
		doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"timestamp","date":true}}],"rules":[]}`),
		doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"int","date":true}}],"rules":[]}`),
		doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"timestamp"},"enum":["x"],"enum_values":[{"t":"timestamp","v":"2024-01-01T1:00:00Z"}]}],"rules":[]}`),
		doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"timestamp"},"enum":["x"],"enum_values":[{"t":"timestamp","v":"2024-01-01"}]}],"rules":[]}`),
		// Timestamp literals as Bind reads them: Go's time.Parse alone takes
		// the one-digit hour, the ',0' fraction and the '+24:00' offset.
		enumTS("2024-01-01T01:00:00,0Z"), enumTS("2024-01-01T01:00:00+24:00"), enumTS("2024-01-01t01:00:00z"),
		enumTS("2024-01-01T01:00:00"), enumTS("2024-01-01T01:00:00.5+05:30"), enumTS("0000-01-01T00:00:00Z"),
		enumTS("2024-1-01T01:00:00Z"), enumTS("9999-12-31T23:59:59.999999999Z"),
		doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"duration"},"enum_values":[{"t":"duration","v":"5"}]}],"rules":[]}`),
		doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"duration"},"enum_values":[{"t":"duration","v":"1h"}]}],"rules":[]}`),
		doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"int"},"constraints":[{"kind":"min","expr":{"src":"x","type_error":"t"}}]}],"rules":[]}`),
		doc(`{"name":"C.O","kind":"x","fields":[{"name":"a","type":{"kind":"int"},"constraints":[{"kind":"other","expr":{"src":"x","type_error":"t"}}]}],"rules":[]}`),
		doc(`{"name":"` + strings.Repeat("é", 512) + `","kind":"x","fields":[],"rules":[]}`), doc(`{"name":"` + strings.Repeat("é", 513) + `","kind":"x","fields":[],"rules":[]}`),
		head + strings.Repeat(" ", evalrt.MaxDocument) + "]}",
	}
	// Random edits of a small document: a character deleted, doubled or
	// replaced, a key's case changed.
	small := doc(obj(`{"id":"R-1","severity":"error","message":"m","requirements":["X"],"expr":{"src":"q > 1","reads":["q"],"node":{"k":"call","fn":"_>_","ov":["greater_int64"],"args":[{"k":"var","name":"q"},{"k":"lit","t":"int","v":"1"}]}},"cases":[{"name":"a","expect":"pass","payload":{"map":{"q":{"int":"2"}}}}]}`))
	alphabet := []string{`"`, "{", "}", "[", "]", ",", ":", "0", "1", "n", "null", " ", "\\", "e", ".", "-", "K", "K"}
	for range 400 {
		b := []rune(small)
		i := c.rnd.IntN(len(b))
		switch c.rnd.IntN(4) {
		case 0:
			b = append(b[:i], b[i+1:]...)
		case 1:
			b = append(b[:i+1], b[i:]...)
		case 2:
			b = append(b[:i], append([]rune(alphabet[c.rnd.IntN(len(alphabet))]), b[i+1:]...)...)
		default:
			b = []rune(strings.Replace(string(b), `"`+[]string{"k", "fn", "ov", "args", "name", "src", "node", "id", "expect"}[c.rnd.IntN(9)]+`"`, `"`+[]string{"K", "FN", "Ov", "aRgs", "NAME", "Src", "nodE", "ID", "Expect"}[c.rnd.IntN(9)]+`"`, 1))
		}
		docs = append(docs, string(b))
	}
	for _, d := range docs {
		want := map[string]any{"ok": false}
		if ev, err := evalrt.Load([]byte(d)); err == nil {
			want = map[string]any{"ok": true, "objects": ev.Objects(), "cases": len(ev.Cases())}
		}
		c.line(map[string]any{"call": "load", "doc": d, "want": want})
	}
}

// prims: the parsers and formatters, on Go's own functions.
func (c *tsCorpus) prims() {
	texts := []string{
		"", "0", "-0", "+0", "1", "+1", "-1", " 1", "1 ", "01", "1_000", "1__0", "_1", "1_", "0x10", "0x1p-2", "0x1", "0X1P+3", "0x.8p1", "0x1.8p1",
		"0x_1p0", "0x1_p0", "1e", "1e+", "1e5", "1E5", "1e-5", "1.e1", ".5", "5.", ".", "-.5e-3", "1e400", "-1e400", "1e-400", "4.9e-324", "2.4e-324",
		"2.5e-324", "1.7976931348623157e308", "1.7976931348623159e308", "inf", "+inf", "-Inf", "INFINITY", "infinity", "infini", "infx", "nan", "NaN",
		"+nan", "-nan", "9223372036854775807", "9223372036854775808", "-9223372036854775808", "-9223372036854775809", "18446744073709551615",
		"18446744073709551616", "t", "T", "TRUE", "True", "tRUE", "yes", "f", "F", "false", "FALSE", "False", "1.50", "10.500", "1e-2", "1e+21", "1e-39",
		"0.00000000000000000000000000000000000001", "123456789012345678901234567890123456789", "12345678901234567890123456789012345678",
		"1e100000", "1e99999", "1e-99999", "1.5e3", "-1.5E-3", "1.2.3", "1e5e5", "--1", "+-1", "1e+-1",
		"2024-01-01", "2024-01-01T10:00:00Z", "2024-01-01T10:00:00.123456789Z", "2024-01-01T10:00:00.1234567891234Z", "2024-01-01T10:00:00,5Z",
		"2024-01-01T10:00:00.Z", "2024-01-01T10:00:00+05:30", "2024-01-01T10:00:00+0530", "2024-01-01T10:00:00-00:00", "2024-01-01T10:00:00+24:60",
		"2024-01-01T10:00:00+25:00", "2024-01-01T10:00:00+05:61", "2024-01-01T1:00:00Z", "2024-01-01T24:00:00Z", "2024-01-01T23:60:00Z",
		"2024-01-01T23:59:60Z", "2024-01-01t10:00:00z", "2024-01-01T10:00:00", "2024-01-01T10:00:00.5", "2024-01-01T10:00", "2024-02-29",
		"2023-02-29", "2024-13-01", "2024-00-01", "2024-01-32", "2024-01-00", "0000-01-01", "9999-12-31T23:59:59.999999999Z", "2024-1-01",
		"20240-01-01", "2024-01-01T10:00:00Zx", "2024-01-01 10:00:00", "２024-01-01", "2024-01-01T10:00:00+05:3a",
		"1h30m", "-2.5s", "300ms", "1us", "1µs", "1μs", "1ns", "1h", "1m", "1s", ".5s", "5.s", ".s", "1", "1x", "1h1", "+1h", "-0", "0s",
		"9223372036854775807ns", "9223372036854775808ns", "-9223372036854775808ns", "-9223372036854775809ns", "2562047h47m16.854775807s",
		"2562047h47m16.854775808s", "1.0000000000000000000000001h", "0.1234567891234567891h", "1h-1m", "1.5.5s", "1hh",
	}
	alphabet := []string{"0", "1", "5", "9", "-", "+", ".", ",", "e", "E", "_", "x", "p", "T", ":", "Z", "h", "m", "s", "µ", "n", "i", "f", "a", " ", "2024-", "01", "10:00"}
	for range 600 {
		var b strings.Builder
		for range 1 + c.rnd.IntN(8) {
			b.WriteString(alphabet[c.rnd.IntN(len(alphabet))])
		}
		texts = append(texts, b.String())
	}
	for _, s := range texts {
		c.prim("dec", s, evalTSDecimal(s))
		c.prim("float", s, evalTSFloat(s))
		c.prim("int", s, evalTSInt(s))
		c.prim("uint", s, evalTSUint(s))
		b, err := strconv.ParseBool(s)
		c.prim("bool", s, map[bool]any{true: b, false: nil}[err == nil])
		c.prim("datetime", s, evalTSTimeOf(model.ParseTime(s)))
		if d, err := time.ParseDuration(s); err == nil {
			c.prim("duration", s, strconv.FormatInt(int64(d), 10))
		} else {
			c.prim("duration", s, nil)
		}
	}
	strs := []string{"", "a", "b", "ab", "é", "\ufffd", "\uffff", "\ue000", "\ud7ff", "😀", "😀a", "a😀", "\U0010ffff", "𐀀", "aé😀\ufffd"}
	for _, a := range strs {
		c.prim("len", a, map[string]any{"bytes": len(a), "runes": utf8.RuneCountInString(a)})
		for _, b := range strs {
			c.prim("cmp", a+"\x00"+b, strings.Compare(a, b))
		}
	}
	floats := []float64{0, math.Copysign(0, -1), 1, -1, 0.1, 1e6, 1e-5, 1e-4, 123456, 1234567, 100000, 999999.5, 1e21, 1e-7, 5e-324, math.MaxFloat64,
		math.NaN(), math.Inf(1), math.Inf(-1), 1 << 53, 1<<53 + 2, 0.30000000000000004, 2.5e-5, 1.5, 9.3e18}
	for range 400 {
		floats = append(floats, math.Float64frombits(c.rnd.Uint64()))
		floats = append(floats, float64(c.rnd.IntN(2000000)-1000000)/math.Pow(10, float64(c.rnd.IntN(12))))
	}
	for _, f := range floats {
		bits := fmt.Sprintf("%016x", math.Float64bits(f))
		c.prim("g", bits, fmt.Sprintf("%g", f))
		if math.IsNaN(f) || math.IsInf(f, 0) {
			c.prim("decfloat", bits, nil)
			continue
		}
		c.prim("decfloat", bits, evalTSDecimal(strconv.FormatFloat(f, 'g', -1, 64)))
	}
}

func (c *tsCorpus) prim(fn, in string, want any) {
	c.line(map[string]any{"call": "prim", "fn": fn, "in": in, "want": want})
}

func evalTSDecimal(s string) any {
	d, err := evalrt.ParseDecimal(s)
	if err != nil {
		return nil
	}
	return d.String()
}

func evalTSFloat(s string) any {
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil
	}
	if math.IsNaN(f) {
		return "NaN" // one NaN is another: its payload bits are no result
	}
	return fmt.Sprintf("%016x", math.Float64bits(f))
}

func evalTSInt(s string) any {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil
	}
	return strconv.FormatInt(n, 10)
}

func evalTSUint(s string) any {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return nil
	}
	return strconv.FormatUint(n, 10)
}

// evalTSTime is the first layout that reads s, as nanoseconds since the
// epoch (past int64's range too: year 0 is readable).
// evalTSTimeOf is a parsed instant's nanoseconds since the epoch as text,
// or nil when it did not parse (model.ParseTime: the strict shapes, years
// 1 to 9999).
func evalTSTimeOf(ts time.Time, err error) any {
	if err != nil {
		return nil
	}
	n := new(big.Int).Mul(big.NewInt(ts.Unix()), big.NewInt(1e9))
	return n.Add(n, big.NewInt(int64(ts.Nanosecond()))).String()
}

// steps: evalrt's step vectors (testdata/steps.golden, its
// TestSteps_VectorsGolden): each node's exact step count and result.
func (c *tsCorpus) steps(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("evalrt", "testdata", "steps.golden"))
	require.NoError(t, err)
	n := 0
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var v struct {
			Node  json.RawMessage `json:"node"`
			Steps int             `json:"steps"`
			Value string          `json:"value"`
		}
		require.NoError(t, json.Unmarshal([]byte(l), &v))
		c.line(map[string]any{"call": "steps", "node": string(v.Node), "want": map[string]any{"steps": v.Steps, "value": v.Value}})
		n++
	}
	require.Positive(t, n)
}

// meta: the overload table and the caps, which must be the same.
func (c *tsCorpus) meta() {
	c.line(map[string]any{"call": "meta", "want": map[string]any{
		"overloads": evalrt.Overloads(), "special": evalrt.Special(),
		"caps": map[string]any{"MaxDocument": evalrt.MaxDocument, "MaxDepth": evalrt.MaxDepth, "MaxNodes": evalrt.MaxNodes,
			"StepBudget": evalrt.StepBudget, "MaxPayloadBytes": evalrt.MaxPayloadBytes, "MaxPayloadItems": evalrt.MaxPayloadItems,
			"MaxIssues": evalrt.MaxIssues, "Format": evalrt.Format},
	}})
}

// nodeTests runs every bundle's emitted eval.test.ts under node --test:
// each case passes, or is skipped exactly when the Go runtime says
// unsupported.
func (c *tsCorpus) nodeTests(t *testing.T, node []string) {
	for _, id := range c.ids {
		ev := c.evs[id]
		unsupported := 0
		for _, cs := range ev.Cases() {
			res, err := ev.TestRule(cs.Rule, cs.Payload)
			require.NoError(t, err)
			if res.Result == evalrt.ResultUnsupported {
				unsupported++
			}
		}
		tests := 2 * len(ev.Cases()) // each case through testRule, and its payload through its object's validator
		for _, o := range ev.Objects() {
			if r, err := ev.CheckObject(o, map[string]any{}); err == nil && r.OK {
				tests++ // its validator passes {} and a Map
			}
		}
		for _, x := range ev.MachineExamples() {
			tests++
			if evalExampleUnsupported(ev, x) {
				unsupported++
			}
		}
		for _, x := range ev.FlowExamples() {
			tests++
			if evalFlowExampleUnsupported(ev, x) {
				unsupported++
			}
		}
		test := filepath.Join(c.dir, "b", id, "ts", "eval.test.ts")
		cmd := exec.Command(node[0], append(node[1:], "--test", "--test-reporter=tap", test)...) //nolint:gosec // the test's own files
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		err := cmd.Run()
		log := out.String()
		require.NoError(t, err, "%s\n%s", id, log)
		count := func(what string) int {
			m := regexp.MustCompile(`(?m)^# ` + what + ` (\d+)$`).FindStringSubmatch(log)
			require.NotNil(t, m, "%s: no %s count\n%s", id, what, log)
			n, _ := strconv.Atoi(m[1])
			return n
		}
		assert.Zero(t, count("fail"), "%s\n%s", id, log)
		if tests == 0 {
			continue // node counts the file as one passing test
		}
		assert.Equal(t, unsupported, count("skipped"), "%s: skipped exactly the unsupported cases\n%s", id, log)
		assert.Equal(t, tests-unsupported, count("pass"), "%s\n%s", id, log)
	}
}

// evalTSShim declares the two node modules eval.test.ts imports, for tsc
// without @types/node (the gate's, not emitted).
const evalTSShim = `declare module "node:test" {
  export function test(name: string, fn: (t: { skip(message?: string): void }) => void | Promise<void>): void;
}
declare module "node:assert/strict" {
  const assert: { equal(actual: unknown, expected: unknown, message?: string): void; ok(value: unknown, message?: string): asserts value; deepEqual(actual: unknown, expected: unknown, message?: string): void };
  export default assert;
}
`

// evalTSRoundTrip is a caller of the checkout bundle's module that gives
// a step's and a simulation's state and states back as input, and reads
// the reasons and outcomes as their literal unions, with no cast: tsc
// checks it with the modules.
const evalTSRoundTrip = `import { runFlow, schemas, simulate, step, type DeliveryReason, type MachineStep, type Reason, type RuleChange, type SchemaIssue, type StandardSchemaV1, type States, type StepReason, type Checked } from "./b/checkout/ts/index.ts";

const first = step("Ordering.Order", {}, "OrderPlaced");
const second = step("Ordering.Order", first.state, "OrderShipped", null, { states: first.states });
const run = simulate({ object: "Ordering.Order", state: second.state, states: second.states, events: [{ name: "OrderDelivered" }] });
const again = simulate({ object: "Ordering.Order", from: run.final, state: run.state, states: run.states, events: [] });
const reason: "fired" | "no_transition" | "unknown_event" | "no_guard_passed" | "guard_error" | "effect_error" | "unsupported" | "machine_refused" | "too_large" | "instance_refused" =
  first.machines[0]?.reason ?? "fired";
const outcome: "fired" | "rejected" | "blocked" | "unknown" = again.steps[0]?.outcome ?? first.outcome;
const result: "pass" | "fail" | "error" | "unsupported" = (run.start_rules[0] as RuleChange | undefined)?.result ?? "pass";
const was: "pass" | "fail" | "error" | "unsupported" | "unchecked" | undefined = run.steps[0]?.rules[0]?.was;
// A switch over a reason is exhaustive: a code the union lacks fails here.
function said(st: MachineStep): Reason {
  switch (st.reason) {
    case "fired":
    case "no_transition":
    case "unknown_event":
    case "no_guard_passed":
    case "guard_error":
    case "effect_error":
    case "unsupported":
    case "machine_refused":
    case "too_large":
    case "instance_refused": // a flow run's: the instance's step did not take the event together
      return st.reason;
  }
}
// A flow run, typed by the model's names: objects by instance, a failure
// path by its when and by its number; its final state goes back to
// runFlow and to step.
const flow = runFlow({
  flow: "Ordering.PlaceOrder",
  objects: { order: { lines: [] }, payment: null },
  failures: { PlaceOrder: "The order has no lines", CapturePayment: 1 },
  payloads: { CapturePayment: { amount: { amount: 10, currency: "EUR" } } },
});
const order = flow.final[0];
const back = order === undefined ? flow : runFlow({ flow: "Ordering.PlaceOrder", objects: { order: order.state } });
const stepped = order === undefined ? first : step("Ordering.Order", order.state, "OrderCancelled", null, { states: order.states });
const status: "done" | "failed" | "stuck" | "interrupted" = back.status;
const stepReason: StepReason = flow.steps[0]?.reason ?? "fired";
const delivered: DeliveryReason | undefined = flow.steps[0]?.failure?.deliveries[0]?.reason;
// The Standard Schema validators: each infers its object's state in and
// Checked<state> out (no field null); a validator is the spec's
// StandardSchemaV1, and its validate is synchronous (a Result, no
// promise), narrowing on issues.
type Same<A, B> = (<T>() => T extends A ? 1 : 2) extends <T>() => T extends B ? 1 : 2 ? true : false;
type Order = States["Ordering.Order"];
const outIsChecked: Same<StandardSchemaV1.InferOutput<(typeof schemas)["Ordering.Order"]>, Checked<Order>> = true;
const inIsState: Same<StandardSchemaV1.InferInput<(typeof schemas)["Ordering.Order"]>, Order> = true;
const paymentIsChecked: Same<StandardSchemaV1.InferOutput<(typeof schemas)["Payments.Payment"]>, Checked<States["Payments.Payment"]>> = true;
const idNotNull: Same<Checked<Order>["id"], string | undefined> = true;
const lineNotNull: Same<NonNullable<Checked<Order>["lines"]>[number]["price"], Checked<States["Ordering.Money"]> | undefined> = true;
const otherKey: Same<Checked<Order>["anything"], unknown> = true;
const spec: StandardSchemaV1<Order, Checked<Order>> = schemas["Ordering.Order"];
const validated = schemas["Ordering.Order"]["~standard"].validate({});
const sync: StandardSchemaV1.Result<Checked<Order>> = validated;
const valid: Checked<Order> | undefined = validated.issues === undefined ? validated.value : undefined;
const asInput: Order | undefined = valid;
const issue: SchemaIssue | undefined = validated.issues?.[0];
export { reason, outcome, result, was, said, status, stepReason, delivered, stepped, outIsChecked, inIsState, paymentIsChecked, idNotNull, lineNotNull, otherKey, spec, sync, valid, asInput, issue };
`

// tsc type-checks every emitted module with the pinned TypeScript
// (DOMAINFORGE_TSC: its lib/tsc.js), strict and erasable syntax only.
func (c *tsCorpus) tsc(t *testing.T, node []string) {
	tsc := os.Getenv("DOMAINFORGE_TSC")
	if tsc == "" {
		if evalTSRequired() {
			t.Fatal("DOMAINFORGE_TSC is required (DOMAINFORGE_EVAL_TS=1): task eval:ts sets it")
		}
		t.Log("no DOMAINFORGE_TSC: tsc is the eval-ts gate's")
		return
	}
	shim := filepath.Join(c.dir, "node-test.d.ts")
	require.NoError(t, os.WriteFile(shim, []byte(evalTSShim), 0o644))
	roundTrip := filepath.Join(c.dir, "roundtrip.ts")
	require.NoError(t, os.WriteFile(roundTrip, []byte(evalTSRoundTrip), 0o644))
	files := []string{shim, roundTrip}
	for _, id := range c.ids {
		ts := filepath.Join(c.dir, "b", id, "ts")
		files = append(files, filepath.Join(ts, "index.ts"), filepath.Join(ts, "eval.test.ts"))
	}
	cfg := map[string]any{"compilerOptions": map[string]any{
		"noEmit": true, "strict": true, "erasableSyntaxOnly": true, "verbatimModuleSyntax": true, "noUnusedLocals": true,
		"noUnusedParameters": true, "target": "es2022", "lib": []string{"es2022"}, "module": "esnext", "moduleResolution": "bundler",
		"allowImportingTsExtensions": true, "types": []string{}, "noUncheckedIndexedAccess": true, "exactOptionalPropertyTypes": true,
		"noPropertyAccessFromIndexSignature": true, "isolatedModules": true, "noImplicitOverride": true, "noImplicitReturns": true, "noFallthroughCasesInSwitch": true,
	}, "files": files}
	data, err := json.Marshal(cfg)
	require.NoError(t, err)
	project := filepath.Join(c.dir, "tsconfig.json")
	require.NoError(t, os.WriteFile(project, data, 0o644))
	args := append(append([]string{}, node[1:]...), tsc, "-p", project)
	cmd := exec.Command(node[0], args...) //nolint:gosec // the pinned tsc
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	require.NoError(t, cmd.Run(), out.String())
	t.Logf("tsc: %d modules type-check", len(files))
}
