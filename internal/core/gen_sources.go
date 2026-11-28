package core

import (
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// CodeSourcesLeftOut is the one note of a run that left sources out of
// its output because none of their keys is in source_keys (info;
// docs/generation.md, Which keys).
const CodeSourcesLeftOut = "gen.sources_left_out"

// sourcesLeftOut is the run's gen.sources_left_out, or nil: it counts the
// sources of the objects (the object, its fields, machines, transitions
// and rules with an expression, which every target with source_keys
// writes) that some running target with source_keys leaves out whole,
// each once. A source with only a note is never counted.
func sourcesLeftOut(p *model.Project, run []*gen.Config) *contract.Problem {
	type target struct {
		name string
		keys map[string]bool
		set  bool // source_keys comes from the file or the run, not the default
	}
	var ts []target
	for _, c := range run {
		if _, ok := c.Target.Key("source_keys"); !ok {
			continue
		}
		t := target{name: c.Target.Name, keys: map[string]bool{}}
		for _, k := range strings.Split(c.Get("source_keys"), ",") {
			t.keys[strings.TrimSpace(k)] = true
		}
		for _, v := range c.Settings {
			if v.Key == "source_keys" && v.Source != "default" {
				t.set = true
			}
		}
		ts = append(ts, t)
	}
	if len(ts) == 0 {
		return nil
	}
	n := 0
	hit := map[string]bool{}
	count := func(srcs []model.Source) {
		for _, s := range srcs {
			has := map[string]bool{"ref": s.Ref != "", "path": s.Path != "", "line": s.Line != nil,
				"symbol": s.Symbol != "", "url": model.SourceURLOK(s.URL)}
			cited := false
			for _, v := range has {
				cited = cited || v
			}
			if !cited {
				continue // a note alone is a remark, not a citation
			}
			out := false
			for _, t := range ts {
				kept := false
				for k, v := range has {
					kept = kept || (v && t.keys[k])
				}
				if !kept {
					out, hit[t.name] = true, true
				}
			}
			if out {
				n++
			}
		}
	}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			count(o.Sources)
			for _, f := range o.Fields {
				count(f.Sources)
			}
			for _, m := range o.Machines {
				count(m.Sources)
				for _, tr := range m.Transitions {
					count(tr.Sources)
				}
			}
			for _, r := range o.Rules {
				if r.Expression != "" {
					count(r.Sources)
				}
			}
		}
	}
	if n == 0 {
		return nil
	}
	var names, keys []string
	set := false
	for _, t := range ts {
		if hit[t.name] {
			names = append(names, t.name)
			var ks []string
			for _, k := range model.SourceKeys() {
				if t.keys[k] {
					ks = append(ks, k)
				}
			}
			keys = append(keys, t.name+": "+strings.Join(ks, ", "))
			set = set || t.set
		}
	}
	what := fmt.Sprintf("%d %s left out of %s", n, plural(n, "source is", "sources are"), andList(names))
	msg := what + " by default (published documents carry ref and url only)"
	if set {
		msg = what + ": they have none of the keys source_keys chooses (" + strings.Join(keys, "; ") + ")"
	}
	return &contract.Problem{Code: CodeSourcesLeftOut, Severity: contract.SeverityInfo, Message: msg, Location: model.ProjectFile}
}

// andList is "a", "a and b", "a, b and c".
func andList(xs []string) string {
	if len(xs) < 2 {
		return strings.Join(xs, "")
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}
