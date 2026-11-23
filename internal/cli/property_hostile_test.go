//go:build !js

package cli

import (
	"fmt"
	"maps"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// Property 5: hostile input never hangs, panics, exits 70 or allocates
// without bound. Every string and list property of every operation (from
// the catalog) is fed a corpus: control characters, NUL, invalid UTF-8,
// huge strings, and, for properties that take a document, payload or
// expression, bombs and deep nesting past the documented caps. Each run is
// measured by the bytes it allocates (runtime.MemStats), not by time; the
// subtests run one at a time so the measure is the run's own.

type hostile struct {
	name string
	val  string
}

// genericCorpus goes to every string property (built once).
var genericCorpus = sync.OnceValue(func() []hostile {
	return []hostile{
		{"control characters", "a\x00b\x01c\x7f\r\n\x1b[2J\x1b]0;title\x07"},
		{"invalid UTF-8", "\xff\xfe\xfdOrder\xc3\x28"},
		{"bidi and zero width", "\u202eredrO\u200b\ufeff"},
		{"1 MiB", strings.Repeat("A", 1<<20)},
		{"path traversal", "../../outside/keep.txt"},
		{"flag lookalike", "--yes"},
		{"reference soup", strings.Repeat("Ordering.Order.", 4096) + "#/:->"},
	}
})

// structuredCorpus goes to properties that take a document, payload,
// expression or pattern.
var structuredCorpus = sync.OnceValue(func() []hostile {
	deepJSON := strings.Repeat("[", 100_000) + strings.Repeat("]", 100_000)
	deepYAML := strings.Repeat("{a: ", 50_000) + "1" + strings.Repeat("}", 50_000)
	var laughs strings.Builder
	laughs.WriteString("a: &a lol\n")
	for i := range 20 {
		fmt.Fprintf(&laughs, "b%d: &b%d [", i, i)
		for j := range 10 {
			if j > 0 {
				laughs.WriteString(", ")
			}
			if i == 0 {
				laughs.WriteString("*a")
			} else {
				fmt.Fprintf(&laughs, "*b%d", i-1)
			}
		}
		laughs.WriteString("]\n")
	}
	var wide strings.Builder
	wide.WriteString("{")
	for i := range 200_000 {
		if i > 0 {
			wide.WriteString(",")
		}
		fmt.Fprintf(&wide, `"k%d":%d`, i, i)
	}
	wide.WriteString("}")
	return []hostile{
		{"deep JSON", deepJSON},
		{"deep YAML", deepYAML},
		{"alias bomb", laughs.String()},
		{"200k keys", wide.String()},
		{"payload cap+1", `{"s": "` + strings.Repeat("x", 64<<10) + `"}`},
		{"deep CEL", strings.Repeat("(", 10_000) + "1" + strings.Repeat(")", 10_000)},
		{"wide CEL", strings.Repeat("1 + ", 100_000) + "1"},
		{"regex bomb", "((a{1000}){1000}){1000}"},
		{"document cap+1", strings.Repeat("#", 16<<20+1)},
	}
})

// takesStructure reports whether a property is parsed as a document,
// payload, expression or pattern, from its description in the catalog.
func takesStructure(op core.CatalogOp, prop string) bool {
	s, _ := op.InputSchema.(map[string]any)
	ps, _ := s["properties"].(map[string]any)
	p, _ := ps[prop].(map[string]any)
	d, _ := p["description"].(string)
	for _, w := range []string{"JSON", "YAML", "CEL", "expression", "payload", "regular expression", "document", "FIELD="} {
		if strings.Contains(d, w) {
			return true
		}
	}
	return false
}

// fieldPrefix is a field name and = for a property that takes FIELD=EXPR
// or FIELD=VALUE (an effect, a with: value), else "".
func fieldPrefix(op core.CatalogOp, prop string) string {
	s, _ := op.InputSchema.(map[string]any)
	ps, _ := s["properties"].(map[string]any)
	p, _ := ps[prop].(map[string]any)
	d, _ := p["description"].(string)
	switch {
	case strings.Contains(d, "FIELD=EXPR"):
		return "total="
	case strings.Contains(d, "FIELD=VALUE"):
		return "lines="
	}
	return ""
}

// isFileProperty reports whether a property is a file flag's (a document).
func isFileProperty(op core.CatalogOp, prop string) bool {
	for _, f := range op.Flags {
		if f.Property == prop {
			return f.File
		}
	}
	return false
}

// hostileBugs are the minimised hostile-input bugs (see the s10b report):
// a failure is skipped only when every violation it has matches one, by
// the property it was fed to and what went wrong.
var hostileBugs = []struct {
	props []string // the input properties it shows on; empty: any
	what  string   // a substring of the violation
	why   string
}{}

func hostileKnownBug(op, prop string, bad []string) string {
	if len(bad) == 0 {
		return ""
	}
	var why []string
	for _, b := range bad {
		matched := false
		for _, k := range hostileBugs {
			if (len(k.props) == 0 || slices.Contains(k.props, prop)) && strings.Contains(b, k.what) {
				matched = true
				if !slices.Contains(why, k.why) {
					why = append(why, k.why)
				}
			}
		}
		if !matched {
			return ""
		}
	}
	return strings.Join(why, "; ")
}

// allocBudget is how many bytes a hostile run may allocate: a multiple of
// the operation's run on its fixture, plus a multiple of the input.
func allocBudget(baseline uint64, input int) uint64 {
	return 8*baseline + 64*uint64(input) + 64<<20
}

// measure runs f and returns the bytes it allocated, and a panic's value.
func measure(f func()) (alloc uint64, panicked any) {
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	func() {
		defer func() { panicked = recover() }()
		f()
	}()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc, panicked
}

// measuring lets a run measure its allocations alone (Lock) or beside its
// siblings (RLock).
var measuring sync.RWMutex

func TestProperty_HostileInput(t *testing.T) {
	cleanEnv(t)
	structured := 0
	for _, op := range catalog().Operations {
		if _, exempt := exemptOps[op.Name]; exempt {
			continue
		}
		fx := allFixtures()[op.Name][0]
		props := properties(op)
		var targets []string
		for _, p := range slices.Sorted(maps.Keys(props)) {
			if props[p] == "string" || props[p] == "array" {
				targets = append(targets, p)
			}
		}
		if len(targets) == 0 {
			continue
		}
		for _, p := range targets {
			if takesStructure(op, p) {
				structured++
			}
		}
		t.Run(op.Name, func(t *testing.T) {
			t.Parallel()
			s, in := prepared(t, fx)
			// The baseline is measured alone: a shared measure would only
			// raise the budget.
			measuring.Lock()
			baseline, _ := measure(func() { runFixture(t, s, op.Name, fx, in, nil) })
			measuring.Unlock()
			for k, p := range targets {
				// By default each property gets the two small generic entries
				// (control characters, invalid UTF-8), one more generic one, and, if it
				// takes a document, payload or expression, two structured
				// ones, rotating by position and operation so every entry
				// reaches many operations across the table; the multi-MiB
				// structured entries go only to documents (file flags), whose
				// cap they test. DF_PROPERTY=full gives every entry to every
				// property.
				g := genericCorpus()
				corpus := slices.Clone(g)
				if !fullProperties {
					corpus = []hostile{g[0], g[1], g[2+(k+len(op.Name))%(len(g)-2)]}
				}
				if takesStructure(op, p) {
					sc := structuredCorpus()
					for i, h := range sc {
						rot := (i+k+len(op.Name))%len(sc) < 2
						if fullProperties || (isFileProperty(op, p) && len(h.val) >= 1<<20) || (rot && len(h.val) < 1<<20) {
							corpus = append(corpus, h)
						}
					}
				}
				for _, h := range corpus {
					t.Run(p+"/"+h.name, func(t *testing.T) {
						t.Parallel()
						// A FIELD=… argument (an effect, a with: value) gets a
						// real field before it, so the corpus reaches the
						// expression or payload parser past the split.
						raw := fieldPrefix(op, p) + h.val
						val := any(raw)
						if props[p] == "array" {
							val = []any{raw}
						}
						// Runs share the process, so a run's measure while
						// its siblings run is an upper bound: over budget, it
						// is measured again alone.
						run := func(exclusive bool) (sandbox, result, uint64) {
							if exclusive {
								measuring.Lock()
								defer measuring.Unlock()
							} else {
								measuring.RLock()
								defer measuring.RUnlock()
							}
							s, in := prepared(t, fx)
							in[p] = val
							var r result
							done := make(chan struct{})
							var alloc uint64
							var pv any
							go func() {
								defer close(done)
								alloc, pv = measure(func() { r = runFixture(t, s, op.Name, fx, in, nil) })
							}()
							select {
							case <-done:
							case <-time.After(5 * time.Minute): // a hang guard, not a timing assertion
								t.Fatalf("%s %s=%s did not return", op.Name, p, h.name)
							}
							if pv != nil {
								t.Fatalf("panic: %v", pv)
							}
							return s, r, alloc
						}
						budget := allocBudget(baseline, len(h.val))
						s, r, alloc := run(false)
						if alloc > budget {
							s, r, alloc = run(true)
						}
						// The checks allocate too (a large envelope decoded), so
						// they hold the measure like a run: an exclusive
						// measure elsewhere waits for them.
						bad := func() []string {
							measuring.RLock()
							defer measuring.RUnlock()
							outside := tree{"keep.txt": "outside\n"} // as newSandbox leaves it
							bad := envelopeProblems(r.stdout, r.code)
							if alloc > budget {
								bad = append(bad, fmt.Sprintf("allocated %d MiB for a %d KiB input (baseline %d KiB, budget %d MiB)",
									alloc>>20, len(h.val)>>10, baseline>>10, budget>>20))
							}
							if d := describe(outside.diff(snapshot(t, s.root+"/outside"))); len(d) > 0 {
								bad = append(bad, "a file outside the project changed: "+strings.Join(d, ", "))
							}
							return bad
						}()
						if why := hostileKnownBug(op.Name, p, bad); why != "" {
							t.Skip("BUG: " + why + " — see report")
						}
						for _, b := range bad {
							t.Error(b)
						}
					})
				}
			}
		})
	}
	assert.Positive(t, structured, "no property takes a document, payload or expression: the catalog descriptions changed")
}
