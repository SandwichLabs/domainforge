//go:build !js

package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Property 3: round trips. export -> apply into the same project changes
// nothing; export -> apply into a freshly initialised project reproduces
// the model files byte for byte, identities included. Both for the example
// projects as they are and after seeded random sequences of edits (the
// operations an agent or the TUI runs), so the property holds for states
// the fixtures never wrote.

// roundTrip checks both round trips of the project in s.
func roundTrip(t *testing.T, s sandbox, trail func() string) {
	t.Helper()
	doc := exportOf(t, s.dir, nil)

	// Into itself: a no-op.
	before := snapshot(t, s.dir)
	r := cliRun(t, s.dir, "apply", map[string]any{"document": doc}, nil)
	checkEnvelope(t, "apply the export into its project", r)
	require.Equal(t, contract.ExitOK, r.code, "%s\n%s", trimmed(r.stdout), trail())
	var out struct {
		Files []json.RawMessage `json:"files"`
	}
	require.NoError(t, json.Unmarshal(decodeEnvelope(t, r.stdout).Data, &out))
	assert.Empty(t, out.Files, "applying a project's own export lists files\n%s", trail())
	assert.Empty(t, describe(before.diff(snapshot(t, s.dir))), "applying a project's own export wrote\n%s", trail())

	// Into an empty project: the same files.
	var d model.Document
	require.NoError(t, json.Unmarshal([]byte(doc), &d))
	fresh := newSandbox(t, "empty")
	in := map[string]any{"name": *d.Project.Name, "namespace": *d.Project.Namespace}
	r = cliRun(t, fresh.dir, "init", in, nil)
	require.Equal(t, contract.ExitOK, r.code, trimmed(r.stdout))
	r = cliRun(t, fresh.dir, "apply", map[string]any{"document": doc}, nil)
	checkEnvelope(t, "apply the export into an empty project", r)
	require.Equal(t, contract.ExitOK, r.code, "%s\n%s", trimmed(r.stdout), trail())
	assert.Equal(t, withoutHandKeys(modelFiles(t, s.dir)), modelFiles(t, fresh.dir), "export -> apply into an empty project differs\n%s", trail())
	assert.JSONEq(t, doc, exportOf(t, fresh.dir, nil), "the new project's export differs\n%s", trail())
}

// withoutHandKeys drops domainforge.yaml's top-level sources: block
// (spec/'s base): it is written only by hand and no document carries it,
// so a project made from an export has none (docs/project-format.md,
// Sources).
func withoutHandKeys(files map[string]string) map[string]string {
	y, ok := files["domainforge.yaml"]
	if !ok {
		return files
	}
	var kept []string
	skip := false
	for _, line := range strings.SplitAfter(y, "\n") {
		if line != "" && line[0] != ' ' && line[0] != '#' {
			skip = strings.HasPrefix(line, "sources:")
		}
		if !skip {
			kept = append(kept, line)
		}
	}
	out := maps.Clone(files)
	out["domainforge.yaml"] = strings.Join(kept, "")
	return out
}

// modelFiles are a project's model files: everything but generated output
// and agent files.
func modelFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for p, v := range snapshot(t, dir) {
		if strings.HasPrefix(p, "gen/") || strings.HasSuffix(p, "/") || !strings.HasSuffix(p, ".yaml") {
			continue
		}
		out[p] = v
	}
	return out
}

func TestProperty_RoundTrip_Examples(t *testing.T) {
	cleanEnv(t)
	for _, project := range []string{"checkout", "spec"} {
		t.Run(project, func(t *testing.T) {
			t.Parallel()
			roundTrip(t, newSandbox(t, project), func() string { return "" })
		})
	}
}

// TestProperty_RoundTrip_AfterRandomEdits runs seeded sequences of random
// valid edits, then both round trips. A failure prints the seed and the
// commands, which replay it.
func TestProperty_RoundTrip_AfterRandomEdits(t *testing.T) {
	cleanEnv(t)
	seeds := []uint64{1, 2, 3}
	if fullProperties {
		seeds = nil
		for i := range 24 {
			seeds = append(seeds, uint64(i+1))
		}
	}
	for _, project := range []string{"checkout", "spec"} {
		for _, seed := range seeds {
			if project == "spec" && seed > 1 && !fullProperties {
				continue
			}
			t.Run(fmt.Sprintf("%s/seed %d", project, seed), func(t *testing.T) {
				t.Parallel()
				s := newSandbox(t, project)
				ids := seededIDs(byte(seed))
				rng := rand.New(rand.NewPCG(seed, 0x5eed))
				var trail []string
				ok := 0
				show := func() string { return "seed " + fmt.Sprint(seed) + ", edits:\n  " + strings.Join(trail, "\n  ") }
				for i := range 20 {
					opName, in := randomEdit(t, rng, s.dir, i)
					o := &runOpts{ids: ids, config: s.configFile(), schema: allTerms()}
					r := cliRun(t, s.dir, opName, in, o)
					args, _ := cliArgs(t, catalogOp(t, opName), in)
					trail = append(trail, fmt.Sprintf("%s -> exit %d", strings.Join(args, " "), r.code))
					checkEnvelope(t, opName, r)
					require.NotEqual(t, contract.ExitInternal, r.code, show())
					// The edit leaves the project canonical: fmt has nothing to do.
					before := snapshot(t, s.dir)
					f := cliRun(t, s.dir, "fmt", map[string]any{}, o)
					require.Equal(t, contract.ExitOK, f.code, "%s\n%s", trimmed(f.stdout), show())
					require.Empty(t, describe(before.diff(snapshot(t, s.dir))), "fmt after the edits wrote\n%s", show())
					if r.code == contract.ExitOK {
						ok++
					}
				}
				// The generator makes valid edits: most must succeed, or the
				// round trip runs on the untouched example.
				assert.GreaterOrEqual(t, ok, 15, "too few edits succeeded\n%s", show())
				roundTrip(t, s, show)
			})
		}
	}
}

// randomEdit picks a valid edit for the project as it is now, from the
// elements its export lists.
func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func derefBool(b *bool) bool { return b != nil && *b }

func randomEdit(t *testing.T, rng *rand.Rand, dir string, step int) (string, map[string]any) { //nolint:gocognit // one flat case per kind of edit
	t.Helper()
	var d model.Document
	require.NoError(t, json.Unmarshal([]byte(exportOf(t, dir, nil)), &d))
	type obj struct{ ctx, name string }
	var ctxs []string
	var objs []obj
	var fields []string
	var flows []string
	type writable struct{ tr, field string } // a transition and a field an effect may set
	var effects []writable
	var texts []obj // an object and a text field of it (a with: value)
	for _, c := range d.Contexts {
		ctxs = append(ctxs, c.Name)
		for _, o := range c.Objects {
			objs = append(objs, obj{c.Name, o.Name})
			status := map[string]bool{}
			for _, m := range o.Machines {
				status[deref(m.Field)] = true
			}
			var free []string
			for _, f := range o.Fields {
				fields = append(fields, c.Name+"."+o.Name+"."+f.Name)
				if !status[f.Name] && !derefBool(f.Identity) {
					free = append(free, f.Name)
					if t := deref(f.Type); t == "string" || t == "text" {
						texts = append(texts, obj{c.Name + "." + o.Name, f.Name})
					}
				}
			}
			for _, m := range o.Machines {
				for _, tr := range m.Transitions {
					for _, f := range free {
						effects = append(effects, writable{c.Name + "." + o.Name + "#" + m.Name + "/" + tr.From + ":" + tr.Event + ":" + tr.To, f})
					}
				}
			}
		}
		for _, f := range c.Flows {
			flows = append(flows, c.Name+"."+f.Name)
		}
	}
	var terms, reqs []string
	for _, g := range d.Glossary {
		terms = append(terms, g.Name)
	}
	for _, r := range d.Requirements {
		reqs = append(reqs, r.ID)
	}
	pick := func(xs []string) string { return xs[rng.IntN(len(xs))] }
	pickObj := func() obj { return objs[rng.IntN(len(objs))] }
	name := func(prefix string) string { return fmt.Sprintf("%s%d", prefix, step) }
	kinds := []string{"aggregate", "value_object", "event"}
	types := []string{"string", "text", "integer", "decimal", "boolean", "date", "datetime", "uuid", "email"}

	for {
		switch rng.IntN(25) {
		case 0:
			return "context.add", map[string]any{"name": name("Area"), "description": "Added at random."}
		case 1:
			return "object.add", map[string]any{"object": pick(ctxs) + "." + name("Thing"), "kind": kinds[rng.IntN(len(kinds))]}
		case 2:
			if len(objs) == 0 {
				continue
			}
			o := pickObj()
			typ := types[rng.IntN(len(types))]
			if rng.IntN(4) == 0 {
				target := pickObj()
				typ = "ref " + target.ctx + "." + target.name
			}
			return "object.field.add", map[string]any{"object": o.ctx + "." + o.name, "name": name("field"), "type": typ, "required": rng.IntN(2) == 0}
		case 3:
			return "term.add", map[string]any{"name": name("Word"), "definition": "A word."}
		case 4:
			return "req.add", map[string]any{"title": "Requirement " + name("n"), "status": "draft"}
		case 5:
			if len(objs) == 0 {
				continue
			}
			o := pickObj()
			return "rename", map[string]any{"ref": o.ctx + "." + o.name, "new_name": name("Renamed"), "kind": "object"}
		case 6:
			if len(fields) == 0 {
				continue
			}
			return "rm", map[string]any{"ref": pick(fields), "kind": "field", "yes": true}
		case 7:
			if len(objs) == 0 || len(ctxs) < 2 {
				continue
			}
			o := pickObj()
			to := pick(ctxs)
			if to == o.ctx {
				continue
			}
			return "object.mv", map[string]any{"object": o.ctx + "." + o.name, "context": to}
		case 8:
			if len(fields) == 0 {
				continue
			}
			return "object.field.edit", map[string]any{"field": pick(fields), "description": "Edited at random.", "required": rng.IntN(2) == 0}
		case 9:
			if len(ctxs) < 2 {
				continue
			}
			a, b := pick(ctxs), pick(ctxs)
			if a == b {
				continue
			}
			return "context.relate", map[string]any{"from": a, "to": b, "kind": "partnership"}
		case 10:
			if len(reqs) == 0 || len(objs) == 0 {
				continue
			}
			o := pickObj()
			return "req.link", map[string]any{"id": pick(reqs), "object": o.ctx + "." + o.name}
		case 11:
			return "rename", map[string]any{"ref": pick(ctxs), "new_name": name("Region"), "kind": "context"}
		case 12:
			if len(objs) == 0 {
				continue
			}
			o := pickObj()
			return "rule.add", map[string]any{"object": o.ctx + "." + o.name, "expression": "true", "message": "Always holds."}
		case 13:
			return "flow.add", map[string]any{"flow": pick(ctxs) + "." + name("Flow"), "description": "A flow."}
		case 14:
			if len(flows) == 0 {
				continue
			}
			return "flow.step.add", map[string]any{"flow": pick(flows), "command": name("Do"), "actor": "Someone"}
		case 15:
			if len(objs) < 4 {
				continue
			}
			o := pickObj()
			return "rm", map[string]any{"ref": o.ctx + "." + o.name, "kind": "object", "yes": true}
		case 16:
			if len(terms) == 0 {
				continue
			}
			return "rename", map[string]any{"ref": pick(terms), "new_name": name("Term"), "kind": "term"}
		case 17:
			if len(fields) < 2 {
				continue
			}
			f, g := pick(fields), pick(fields)
			i, j := strings.LastIndexByte(f, '.'), strings.LastIndexByte(g, '.')
			if f == g || f[:i] != g[:j] {
				continue
			}
			return "object.field.reorder", map[string]any{"field": f, "after": g[j+1:]}
		case 18:
			if len(ctxs) < 3 {
				continue
			}
			return "rm", map[string]any{"ref": pick(ctxs), "kind": "context", "yes": true}
		case 19:
			if len(fields) == 0 {
				continue
			}
			return "rename", map[string]any{"ref": pick(fields), "new_name": name("renamed"), "kind": "field"}
		case 20:
			if len(fields) == 0 {
				continue
			}
			return "object.field.edit", map[string]any{"field": pick(fields), "type": types[rng.IntN(len(types))]}
		case 21:
			if len(terms) == 0 {
				continue
			}
			return "term.edit", map[string]any{"term": pick(terms), "definition": "Redefined.", "synonyms": []any{name("Alias")}}
		case 22:
			if len(reqs) == 0 {
				continue
			}
			statuses := []string{"draft", "accepted", "done", "dropped"}
			return "req.edit", map[string]any{"id": pick(reqs), "status": statuses[rng.IntN(len(statuses))], "body": "Changed."}
		case 23:
			if len(effects) == 0 {
				continue
			}
			e := effects[rng.IntN(len(effects))]
			return "machine.transition.edit", map[string]any{"transition": e.tr, "effect": []any{e.field + "=" + e.field}}
		case 24:
			if len(flows) == 0 || len(texts) == 0 {
				continue
			}
			x := texts[rng.IntN(len(texts))]
			return "flow.instance.add", map[string]any{"flow": pick(flows), "name": name("inst"), "aggregate": x.ctx, "with": []any{x.name + `="x"`}}
		}
	}
}
