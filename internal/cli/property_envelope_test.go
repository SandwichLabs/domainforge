//go:build !js

package cli

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Property 7: envelope invariants. checkEnvelope runs on every envelope the
// property tests see (every fixture, every hostile input, both sides of
// every parity case), and TestProperty_Envelopes runs every fixture and
// the failures every operation can be pushed into.

// docExits maps each problem code docs/contract.md gives an exit code for
// (in a table row, or in Problems' list of each area's codes) to the exit
// codes it allows.
var docExits = sync.OnceValue(func() map[string][]int {
	path := filepath.Join(filepath.Dir(exampleDir), "..", "docs", "contract.md")
	data, err := os.ReadFile(path)
	if err != nil {
		panic(err)
	}
	group := regexp.MustCompile("((?:`[a-z0-9_.]+`(?:, | and | or )?)+) \\(exit (\\d)([^)]*)\\)")
	code := regexp.MustCompile("`([a-z0-9_.]+)`")
	more := regexp.MustCompile(`exit (\d)`)
	out := map[string][]int{}
	problems := false // in ## Problems, whose areas list their codes
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.HasPrefix(line, "## ") {
			problems = line == "## Problems"
		}
		if !strings.HasPrefix(line, "|") && (!problems || !strings.HasPrefix(line, "- ")) {
			continue
		}
		for _, m := range group.FindAllStringSubmatch(line, -1) {
			exits := []int{atoi(m[2])}
			for _, x := range more.FindAllStringSubmatch(m[3], -1) {
				exits = append(exits, atoi(x[1]))
			}
			for _, c := range code.FindAllStringSubmatch(m[1], -1) {
				for _, e := range exits {
					if !slices.Contains(out[c[1]], e) {
						out[c[1]] = append(out[c[1]], e)
					}
				}
			}
		}
	}
	return out
})

func atoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		panic(err)
	}
	return n
}

var problemCodeRE = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)*$`)

// envelopeProblems are what checkEnvelope found, for a caller that wants
// them without failing (the hostile-input test reports in bulk).
func envelopeProblems(stdout string, code int) []string {
	var bad []string
	add := func(s string) { bad = append(bad, s) }
	if code == contract.ExitInternal {
		add("exit 70 (internal): " + trimmed(stdout))
	} else if code < 0 || code > contract.ExitConflict {
		add("exit " + strconv.Itoa(code) + " is outside the contract")
	}
	var env rawEnvelope
	dec := json.NewDecoder(strings.NewReader(stdout))
	if err := dec.Decode(&env); err != nil {
		return append(bad, "stdout is not a JSON envelope: "+trimmed(stdout))
	}
	if _, err := dec.Token(); err != io.EOF {
		add("stdout holds more than one JSON value")
	}
	if env.OK == nil {
		return append(bad, "no ok field")
	}
	isNull := func(r json.RawMessage) bool { return len(r) == 0 || string(r) == "null" }
	isArray := func(r json.RawMessage) bool { return len(r) > 0 && r[0] == '[' }
	if !isArray(env.Problems) {
		add("problems is not an array: " + string(env.Problems))
	}
	if !isArray(env.Next) {
		add("next is not an array: " + string(env.Next))
	}
	if *env.OK == isNull(env.Data) {
		add("data must be null exactly when ok is false")
	}
	if *env.OK && code != contract.ExitOK {
		add("ok is true but the exit code is " + strconv.Itoa(code))
	}
	if !*env.OK && code == contract.ExitOK {
		add("ok is false but the exit code is 0")
	}
	var probs []contract.Problem
	_ = json.Unmarshal(env.Problems, &probs)
	var next []string
	_ = json.Unmarshal(env.Next, &next)
	firstErr, pbad := problemFaults(probs)
	bad = append(bad, pbad...)
	for _, n := range next {
		if msg := badCommand(n); msg != "" {
			add("next " + msg)
		}
	}
	if !*env.OK {
		if firstErr == "" {
			add("a failure without an error problem")
		} else if exits, ok := docExits()[firstErr]; ok && code != contract.ExitInternal && !slices.Contains(exits, code) &&
			// An edit that would leave a structural error is refused with
			// exit 1 listing it (docs/project-format.md, Edits: Gating).
			(code != contract.ExitInvalid || !model.Structural(firstErr)) {
			add("problem " + firstErr + " exits " + strconv.Itoa(code) + "; docs/contract.md says " + fmtInts(exits))
		}
	}
	return bad
}

// problemFaults checks each problem's fields and hint, and returns the
// first error's code.
func problemFaults(probs []contract.Problem) (firstErr string, bad []string) {
	for _, p := range probs {
		if !problemCodeRE.MatchString(p.Code) {
			bad = append(bad, "problem code "+strconv.Quote(p.Code)+" is not dot-separated lower snake case")
		}
		switch p.Severity {
		case contract.SeverityError, contract.SeverityWarning, contract.SeverityInfo:
		default:
			bad = append(bad, "problem "+p.Code+" has severity "+strconv.Quote(string(p.Severity)))
		}
		if strings.TrimSpace(p.Message) == "" {
			bad = append(bad, "problem "+p.Code+" has no message")
		}
		if p.Severity == contract.SeverityError && firstErr == "" {
			firstErr = p.Code
		}
		if msg := badCommand(p.Hint); msg != "" {
			bad = append(bad, "problem "+p.Code+" hint "+msg)
		}
	}
	return firstErr, bad
}

// checkEnvelope asserts the envelope invariants of a --json run.
func checkEnvelope(t testing.TB, what string, r result) {
	t.Helper()
	for _, b := range envelopeProblems(r.stdout, r.code) {
		t.Errorf("%s: %s", what, b)
	}
}

func fmtInts(xs []int) string {
	var s []string
	for _, x := range xs {
		s = append(s, strconv.Itoa(x))
	}
	return "exit " + strings.Join(s, " or ")
}

func trimmed(s string) string {
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}

// badCommand checks that a hint or next step that names a domainforge
// command names one that exists; it returns what is wrong, or "".
func badCommand(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "domainforge ") && s != "domainforge" {
		return ""
	}
	var words []string
	for _, w := range strings.Fields(s)[1:] {
		if strings.HasPrefix(w, "-") || strings.ContainsAny(w, "'\"<>[]{}./:#=") || w != strings.ToLower(w) {
			break
		}
		words = append(words, w)
	}
	root := newRootCmd(newApp(Options{}, io.Discard, io.Discard))
	cmd, rest, err := root.Find(words)
	if err != nil {
		return strconv.Quote(s) + " names no command: " + err.Error()
	}
	if cmd == root && len(words) > 0 {
		return strconv.Quote(s) + " names no command"
	}
	// A group (schema, gen) takes no arguments: a word left over is an
	// unknown subcommand.
	if len(rest) > 0 && cmd.HasSubCommands() && cmd.Annotations["operation"] == "" {
		return strconv.Quote(s) + " names no command (" + strings.Join(rest, " ") + ")"
	}
	return ""
}

func TestProperty_DocExitsParsed(t *testing.T) {
	t.Parallel()
	// The table parse must find the codes this suite leans on, or it checks
	// nothing.
	for code, want := range map[string]int{
		"model.not_found": contract.ExitNotFound, "model.exists": contract.ExitConflict,
		"confirm.required": contract.ExitUsage, "apply.too_large": contract.ExitUsage,
		"project.exists": contract.ExitConflict, "model.too_large": contract.ExitUsage,
	} {
		assert.Contains(t, docExits()[code], want, code)
	}
}

func TestProperty_BadCommandDetectsUnknownCommands(t *testing.T) {
	t.Parallel()
	assert.Empty(t, badCommand("domainforge fmt"))
	assert.Empty(t, badCommand("domainforge object add Ordering.X --kind entity"))
	assert.Empty(t, badCommand("domainforge --help"))
	assert.Empty(t, badCommand("domainforge rm 'A -> B' --yes"))
	assert.NotEmpty(t, badCommand("domainforge bogus"))
	assert.NotEmpty(t, badCommand("domainforge schema bogus"))
}

// TestProperty_EveryOperationHasAFixture keeps the fixture table complete:
// every operation has a fixture or an exemption, and neither names an
// operation that is gone.
func TestProperty_EveryOperationHasAFixture(t *testing.T) {
	t.Parallel()
	names := map[string]bool{}
	for _, d := range core.Operations() {
		name := d.Describe().Name
		names[name] = true
		_, has := fixtures[name]
		_, exempt := exemptOps[name]
		assert.True(t, has != exempt, "%s needs exactly one of a fixture (property_test.go fixtures) or an exemption", name)
	}
	for name := range fixtures {
		assert.True(t, names[name], "fixture for unknown operation %s", name)
	}
	for name := range exemptOps {
		assert.True(t, names[name], "exemption for unknown operation %s", name)
	}
	assert.Len(t, catalog().Operations, len(names), "the catalog is stale: task gen")
}

// TestProperty_EveryKindHasASample keeps kindSamples complete.
func TestProperty_EveryKindHasASample(t *testing.T) {
	t.Parallel()
	for _, k := range core.ElementKinds() {
		_, ok := kindSamples[k]
		assert.True(t, ok, "kind %s has no sample in kindSamples", k)
	}
	assert.Len(t, kindSamples, len(core.ElementKinds()))
}

// TestProperty_Envelopes runs every fixture once and checks its envelope;
// a write fixture must succeed and change something (or the properties
// that use it would pass on nothing), and together the write fixtures
// must touch every element kind.
func TestProperty_Envelopes(t *testing.T) {
	cleanEnv(t)
	var mu sync.Mutex
	kinds := map[string]bool{}
	ran, total := 0, 0
	t.Run("fixtures", func(t *testing.T) {
		for opName, fs := range allFixtures() {
			op := catalogOp(t, opName)
			for _, f := range fs {
				total++
				t.Run(f.name(opName), func(t *testing.T) {
					t.Parallel()
					mu.Lock()
					ran++
					mu.Unlock()
					s, in := prepared(t, f)
					before := snapshot(t, s.root)
					r := runFixture(t, s, opName, f, in, nil)
					checkEnvelope(t, opName, r)
					if f.fails {
						assert.NotEqual(t, contract.ExitOK, r.code, "a fixture marked fails succeeded: %s", r.stdout)
						return
					}
					require.Equal(t, contract.ExitOK, r.code, "fixture failed: %s", trimmed(r.stdout))
					if isWrite(op) {
						assert.NotEmpty(t, before.diff(snapshot(t, s.root)), "a write fixture that writes nothing tests nothing")
						var data struct {
							ElementRef struct{ Kind string } `json:"element_ref"`
						}
						_ = json.Unmarshal(decodeEnvelope(t, r.stdout).Data, &data)
						mu.Lock()
						kinds[data.ElementRef.Kind] = true
						mu.Unlock()
					}
				})
			}
		}
	})
	if ran < total {
		return // a -run filter: the kind coverage needs every fixture
	}
	for _, k := range core.ElementKinds() {
		assert.True(t, kinds[k], "no write fixture touches a %s", k)
	}
}

// TestProperty_FailureEnvelopes pushes every operation into the failures
// any input can reach: no project, a missing required input, a reference
// to nothing, and checks each envelope.
func TestProperty_FailureEnvelopes(t *testing.T) {
	cleanEnv(t)
	for _, op := range catalog().Operations {
		if _, exempt := exemptOps[op.Name]; exempt {
			continue
		}
		t.Run(op.Name, func(t *testing.T) {
			t.Parallel()
			// No project at all.
			empty := newSandbox(t, "empty")
			f := allFixtures()[op.Name][0]
			if f.inFn == nil {
				in := f.input(t, empty.dir)
				r := runFixture(t, empty, op.Name, f, in, nil)
				checkEnvelope(t, op.Name+" without a project", r)
			}
			// Each required string input names nothing.
			for _, req := range required(op) {
				if properties(op)[req] != "string" {
					continue
				}
				s, in := prepared(t, f)
				in[req] = "Nowhere.Nothing.nothing"
				r := runFixture(t, s, op.Name, f, in, nil)
				checkEnvelope(t, op.Name+" "+req+" names nothing", r)
				// And missing: still an envelope; a missing positional
				// argument is a usage error.
				delete(in, req)
				r = runFixture(t, s, op.Name, f, in, nil)
				checkEnvelope(t, op.Name+" without "+req, r)
				if slices.ContainsFunc(op.Args, func(a core.CatalogArg) bool { return a.Property == req }) {
					assert.Equal(t, contract.ExitUsage, r.code, "%s without %s: %s", op.Name, req, trimmed(r.stdout))
				}
			}
		})
	}
}
