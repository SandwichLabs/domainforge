package gen

// A flow's Mermaid sequence diagram for the docs target: participants, steps, failures and interruptions.

import (
	"fmt"
	"strconv"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// seqDiagram is a flow's sequence diagram being built: participants by
// key (actor, the flow, an instance, an aggregate), the lines, and how
// many are messages. It stops as soon as either passes its cap (over):
// nothing after that is built, so a flow whose failures or interruptions
// reach every instance costs at most the caps, not their product.
type seqDiagram struct {
	ids      map[string]string
	ls       []docsLine
	messages int
	over     bool
}

func (q *seqDiagram) part(key, label string, s *Source) string {
	if id, ok := q.ids[key]; ok {
		return id
	}
	if q.over || len(q.ids) >= docsMaxParticipants {
		q.over = true
		return "p1"
	}
	id := "p" + strconv.Itoa(len(q.ids)+1)
	q.ids[key] = id
	q.ls = append(q.ls, docsLine{s, "  participant " + id + " as " + orName(mmdText(label), "?")})
	return id
}

func (q *seqDiagram) instance(name string, s *Source) string { return q.part("inst\x00"+name, name, s) }

func (q *seqDiagram) add(s *Source, text string) {
	if q.over || q.messages >= docsMaxMessages {
		q.over = true
		return
	}
	q.ls = append(q.ls, docsLine{s, text})
	q.messages++
}

// label is model text as a Mermaid label, never empty.
func label(s string) string { return orName(mmdText(s), "?") }

// targets are the participants a step names: its instances, else its
// aggregate.
func (q *seqDiagram) targets(s *model.Step, ss *Source) []string {
	var out []string
	for _, n := range s.Targets() {
		if q.over {
			return out
		}
		out = append(out, q.instance(n, ss))
	}
	if len(out) == 0 && s.Aggregate != "" {
		out = append(out, q.part("agg\x00"+s.Aggregate, s.Aggregate, ss))
	}
	return out
}

// declare names every participant before the first message: actors in
// step order (the flow itself for a step with none), the instances, then
// aggregates and instances no declaration names.
func (q *seqDiagram) declare(g *generator, c *model.Context, f *model.Flow, src *Source) {
	for _, s := range f.Steps {
		if s.Actor != "" {
			q.part("actor\x00"+s.Actor, s.Actor, g.src.step(c, f, s))
		} else {
			q.part("flow", f.Name, src)
		}
	}
	for _, in := range f.Instances {
		if q.over {
			return
		}
		q.part("inst\x00"+in.Name, in.Name+": "+in.Aggregate, src)
	}
	for _, s := range f.Steps {
		ss := g.src.step(c, f, s)
		q.targets(s, ss)
		for _, fl := range s.Failures {
			for _, n := range fl.Targets() {
				if q.over {
					return
				}
				q.instance(n, ss)
			}
		}
	}
	for _, it := range f.Interruptions {
		for _, n := range it.Targets() {
			if q.over {
				return
			}
			q.instance(n, src)
		}
	}
}

func (q *seqDiagram) step(s *model.Step, ss *Source, from string) {
	ts := q.targets(s, ss)
	if len(ts) == 0 {
		q.add(ss, "  Note over "+from+": "+label(s.Command))
	}
	for _, t := range ts {
		if q.over {
			return
		}
		q.add(ss, "  "+from+"->>"+t+": "+label(s.Command))
	}
	switch {
	case s.Event == "" || len(ts) == 0:
	case len(ts) == 1:
		q.add(ss, "  "+ts[0]+"-->>"+from+": "+label(s.Event))
	default:
		q.add(ss, "  Note over "+ts[0]+","+ts[len(ts)-1]+": "+label(s.Event)+" #40;together#41;")
	}
	for _, fl := range s.Failures {
		if q.over {
			return
		}
		q.failure(fl, ts, ss, from)
	}
}

func (q *seqDiagram) failure(fl *model.Failure, ts []string, ss *Source, from string) {
	q.add(ss, "  opt Failure: "+label(fl.When))
	fts := ts
	if n := fl.Targets(); len(n) > 0 {
		fts = nil
		for _, x := range n {
			if q.over {
				return
			}
			fts = append(fts, q.instance(x, ss))
		}
	}
	if fl.Event != "" {
		for _, t := range fts {
			if q.over {
				return
			}
			q.add(ss, "  "+from+"--x"+t+": "+label(fl.Event))
		}
	}
	at := from
	if len(fts) > 0 {
		at = fts[0]
	}
	q.add(ss, "  Note over "+at+": "+label(orName(fl.Compensation, "No compensation")))
	q.add(ss, "  end")
}

func (q *seqDiagram) interruption(f *model.Flow, it *model.Interruption, src *Source) {
	q.add(src, "  opt Interruption #40;any step#41;: "+label(it.When))
	first := "p1"
	note := func(t string) bool {
		if first == "p1" {
			first = t
		}
		if it.Event != "" {
			q.add(src, "  Note over "+t+": "+label(it.Event))
		}
		return !q.over
	}
	if ts := it.Targets(); len(ts) > 0 {
		for _, n := range ts {
			if !note(q.instance(n, src)) {
				return
			}
		}
	} else {
		for _, in := range f.Instances {
			if !note(q.ids["inst\x00"+in.Name]) {
				return
			}
		}
	}
	q.add(src, "  Note over "+first+": "+label(orName(it.Compensation, "No compensation")))
	q.add(src, "  end")
}

func (d *docs) sequence(pg *docsPage, c *model.Context, f *model.Flow, src *Source) {
	if len(f.Steps) == 0 {
		return
	}
	q := d.buildSequence(c, f, src)
	why := ""
	if q.over {
		why = fmt.Sprintf("it has more than the %d participants or %d messages it draws", docsMaxParticipants, docsMaxMessages)
	}
	d.diagram(pg, src, q.ls, why)
}

// buildSequence builds a flow's diagram, stopping at the caps.
func (d *docs) buildSequence(c *model.Context, f *model.Flow, src *Source) *seqDiagram {
	g := d.g
	q := &seqDiagram{ids: map[string]string{}, ls: []docsLine{{src, "sequenceDiagram"}}}
	q.declare(g, c, f, src)
	for _, s := range f.Steps {
		if q.over {
			break
		}
		from := q.ids["flow"]
		if s.Actor != "" {
			from = q.ids["actor\x00"+s.Actor]
		}
		q.step(s, g.src.step(c, f, s), from)
	}
	for _, it := range f.Interruptions {
		if q.over {
			break
		}
		q.interruption(f, it, src)
	}
	return q
}
