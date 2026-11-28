package gen

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/gen/evalrt"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The T2 corpus's writer (TestEvalTS_RuntimeAgreesWithGo, eval_ts_test.go):
// the bundles, the encoding of inputs and results as JSON lines, and the
// fixtures' and mutations' calls.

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
