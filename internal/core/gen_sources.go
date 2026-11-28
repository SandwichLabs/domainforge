package core

import (
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// CodeSourcesLeftOut is the one note of a run that left sources out of
// its output because none of their keys is in source_keys (info;
// docs/generation.md, Which keys).
const CodeSourcesLeftOut = "gen.sources_left_out"

// sourceTarget is a running target with source_keys.
type sourceTarget struct {
	name string
	keys map[string]bool
	set  bool // source_keys comes from the file or the run, not the default
}

// sourceTargets are the running targets that take source_keys.
func sourceTargets(run []*gen.Config) []sourceTarget {
	var ts []sourceTarget
	for _, c := range run {
		if _, ok := c.Target.Key("source_keys"); !ok {
			continue
		}
		t := sourceTarget{name: c.Target.Name, keys: map[string]bool{}}
		for _, k := range strings.Split(c.Get("source_keys"), ",") {
			t.keys[strings.TrimSpace(k)] = true
		}
		for _, v := range c.Settings {
			t.set = t.set || (v.Key == "source_keys" && v.Source != "default")
		}
		ts = append(ts, t)
	}
	return ts
}

// objectSources are the sources every target with source_keys writes:
// each object's own, its fields', machines', transitions' and expression
// rules'.
func objectSources(p *model.Project) [][]model.Source {
	var out [][]model.Source
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			out = append(out, o.Sources)
			for _, f := range o.Fields {
				out = append(out, f.Sources)
			}
			for _, m := range o.Machines {
				out = append(out, m.Sources)
				for _, tr := range m.Transitions {
					out = append(out, tr.Sources)
				}
			}
			for _, r := range o.Rules {
				if r.Expression != "" {
					out = append(out, r.Sources)
				}
			}
		}
	}
	return out
}

// citedKeys are the keys a source cites (a note is not one); nil for a
// note alone, a remark rather than a citation.
func citedKeys(s model.Source) map[string]bool {
	has := map[string]bool{}
	for k, v := range map[string]bool{"ref": s.Ref != "", "path": s.Path != "", "line": s.Line != nil,
		"symbol": s.Symbol != "", "url": model.SourceURLOK(s.URL)} {
		if v {
			has[k] = true
		}
	}
	if len(has) == 0 {
		return nil
	}
	return has
}

// keeps reports whether t writes any of a source's cited keys.
func (t sourceTarget) keeps(has map[string]bool) bool {
	for k := range has {
		if t.keys[k] {
			return true
		}
	}
	return false
}

// sourcesLeftOut is the run's gen.sources_left_out, or nil: it counts the
// objects' sources that some running target with source_keys leaves out
// whole, each once (docs/generation.md, Which keys).
func sourcesLeftOut(p *model.Project, run []*gen.Config) *contract.Problem {
	ts := sourceTargets(run)
	if len(ts) == 0 {
		return nil
	}
	n := 0
	hit := map[string]bool{}
	for _, srcs := range objectSources(p) {
		for _, s := range srcs {
			has := citedKeys(s)
			if has == nil {
				continue
			}
			out := false
			for _, t := range ts {
				if !t.keeps(has) {
					out, hit[t.name] = true, true
				}
			}
			if out {
				n++
			}
		}
	}
	if n == 0 {
		return nil
	}
	return &contract.Problem{Code: CodeSourcesLeftOut, Severity: contract.SeverityInfo,
		Message: leftOutMessage(n, ts, hit), Location: model.ProjectFile}
}

// leftOutMessage counts and names: by default, or the keys the file
// chose for each target that left one out.
func leftOutMessage(n int, ts []sourceTarget, hit map[string]bool) string {
	var names, keys []string
	set := false
	for _, t := range ts {
		if !hit[t.name] {
			continue
		}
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
	what := fmt.Sprintf("%d %s left out of %s", n, textsafe.Plural(n, "source is", "sources are"), andList(names))
	if set {
		return what + ": they have none of the keys source_keys chooses (" + strings.Join(keys, "; ") + ")"
	}
	return what + " by default (published documents carry ref and url only)"
}

// andList is "a", "a and b", "a, b and c".
func andList(xs []string) string {
	if len(xs) < 2 {
		return strings.Join(xs, "")
	}
	return strings.Join(xs[:len(xs)-1], ", ") + " and " + xs[len(xs)-1]
}
