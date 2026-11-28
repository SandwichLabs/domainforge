package core

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// suggestJob is one object of a batch: unmapped (fields nil: its types
// are ranked) or mapped, with the unmapped, non-custom fields to score.
type suggestJob struct {
	c      *model.Context
	o      *model.Object
	fields []*model.Field
	rows   []SuggestTarget // filled once its call has run
	done   bool
}

func (j *suggestJob) size() int {
	if j.o.Schema == "" {
		return 1
	}
	return len(j.fields)
}

// suggestBatch is schema suggest over every object (all) or one context's:
// one row per unmapped object (its types, as single suggest ranks them)
// and per unmapped, non-custom field of a mapped object (its candidates
// against the object's mapping, as single suggest scores them). An
// unmapped object's fields are not rows: there is no type to score them
// against until it is mapped. The rows are counted, and capped, before
// the database is read; mapped objects of one type share one
// MatchProperties call (at most MaxSuggestTargets texts, under the hosted
// API's cap), and each unmapped object is one Search (the seam has no
// batch search; a Search that fails fails the batch, as it does single
// suggest: it already falls back to keyword on its own). The calls stop when the time budget
// is spent, and the rows they did not reach are counted in one warning.
func suggestBatch(ctx context.Context, d Deps, p *model.Project, in SchemaSuggestIn) (Result[SchemaSuggestOut], error) {
	contexts := p.Contexts
	scope := ""
	if in.Context != "" {
		c, err := findContext(p, in.Context)
		if err != nil {
			return Result[SchemaSuggestOut]{}, err
		}
		contexts, scope = []*model.Context{c}, c.Name
	}
	jobs, total := suggestJobs(contexts)
	if total > MaxSuggestTargets {
		hint := "domainforge schema suggest " + quote(objRef(jobs[0].c, jobs[0].o))
		if scope == "" {
			hint = "domainforge schema suggest --context " + quote(jobs[0].c.Name)
		}
		return Result[SchemaSuggestOut]{}, usage(CodeSuggestTooLarge,
			fmt.Sprintf("the batch has %d rows to suggest, over %d; narrow it to a context or one object", total, MaxSuggestTargets), hint)
	}
	out := SchemaSuggestOut{For: scope, Batch: true, Types: []SchemaHit{}, Fields: []FieldSuggestion{}, Targets: []SuggestTarget{}, Mode: ModeKeyword}
	if len(jobs) == 0 {
		return Result[SchemaSuggestOut]{Data: out, Problems: []contract.Problem{}, Next: []string{}}, nil
	}
	if d.Schema == nil {
		return Result[SchemaSuggestOut]{}, fmt.Errorf("schema.suggest: no SchemaDB in Deps")
	}
	now := time.Now
	if d.suggestClock != nil {
		now = d.suggestClock
	}
	budget := SuggestBudget
	// The budget is a deadline on the calls' context too, so one slow call
	// cannot overrun it; the clock is checked between calls.
	callCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	if d.suggestExpire != nil {
		d.suggestExpire(cancel)
	}
	b := &batchRun{ctx: callCtx, parent: ctx, d: d, r: model.Resolve(p), in: in, now: now, deadline: now().Add(budget)}
	if err := b.matchMapped(jobs); err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	if err := b.rankUnmapped(jobs); err != nil {
		return Result[SchemaSuggestOut]{}, err
	}
	next, left := batchRows(jobs, &out)
	if left > 0 {
		b.probs.add(contract.Problem{
			Code: CodeSuggestUnfinished, Severity: contract.SeverityWarning,
			Message: fmt.Sprintf("the %s budget ran out: %d of %d rows were not suggested", budget, left, total),
			Hint:    "narrow the batch to a context or one object",
		})
	}
	return Result[SchemaSuggestOut]{Data: out, Problems: b.probs.list(), Next: next}, nil
}

// suggestJobs are the batch's objects in model order, and its row count.
func suggestJobs(contexts []*model.Context) ([]*suggestJob, int) {
	var jobs []*suggestJob
	total := 0
	for _, c := range contexts {
		for _, o := range c.Objects {
			j := &suggestJob{c: c, o: o}
			if o.Schema != "" {
				for _, f := range o.Fields {
					if f.Schema == "" && !f.Custom {
						j.fields = append(j.fields, f)
					}
				}
				if len(j.fields) == 0 {
					continue
				}
			}
			jobs = append(jobs, j)
			total += j.size()
		}
	}
	return jobs, total
}

// batchRun is one batch's calls: their budget and their problems.
type batchRun struct {
	ctx      context.Context // the calls': the caller's, with the budget's deadline
	parent   context.Context // the caller's: its cancel fails the batch
	d        Deps
	r        *model.Resolution
	in       SchemaSuggestIn
	now      func() time.Time
	deadline time.Time
	stopped  bool
	probs    problemSet
}

// spent reports whether the budget is spent (and stays so once it is):
// by the clock, or by the calls' deadline.
func (b *batchRun) spent() bool {
	b.stopped = b.stopped || !b.now().Before(b.deadline) || (b.ctx.Err() != nil && b.parent.Err() == nil)
	return b.stopped
}

// failed is what a call's error does to the batch: the caller's cancel
// and any other error fail it; the budget's deadline only stops it (the
// call's job is not done, and its rows are counted as left).
func (b *batchRun) failed(err error) error {
	if err := b.parent.Err(); err != nil {
		return err
	}
	if b.ctx.Err() != nil {
		b.stopped = true
		return nil
	}
	return err
}

// matchMapped scores the mapped objects' fields, grouped by type in model
// order, one MatchProperties call per type.
func (b *batchRun) matchMapped(jobs []*suggestJob) error {
	var types []string
	byType := map[string][]*suggestJob{}
	for _, j := range jobs {
		if j.o.Schema != "" {
			if _, ok := byType[j.o.Schema]; !ok {
				types = append(types, j.o.Schema)
			}
			byType[j.o.Schema] = append(byType[j.o.Schema], j)
		}
	}
	if len(types) == 0 {
		return nil
	}
	matcher, err := propertyMatcher(b.d)
	if err != nil {
		return err
	}
	limit := cmp.Or(b.in.Limit, defaultFieldCandidates)
	for _, typ := range types {
		if err := b.parent.Err(); err != nil {
			return err
		}
		if b.spent() {
			return nil
		}
		if err := matchType(b.ctx, matcher, b.r, typ, byType[typ], limit, &b.probs); err != nil {
			if err := b.failed(err); err != nil || b.stopped {
				return err
			}
		}
	}
	return nil
}

// rankUnmapped ranks types for the unmapped objects, one Search each.
func (b *batchRun) rankUnmapped(jobs []*suggestJob) error {
	for _, j := range jobs {
		if j.o.Schema != "" {
			continue
		}
		if err := b.parent.Err(); err != nil {
			return err
		}
		if b.spent() {
			return nil
		}
		hits, mode, ps, err := rankTypes(b.ctx, b.d, j.o, b.in.Limit)
		if err != nil {
			if err := b.failed(err); err != nil || b.stopped {
				return err
			}
		}
		b.probs.add(ps...)
		ref := objRef(j.c, j.o)
		j.rows = []SuggestTarget{{Target: ref, Kind: "object", Object: ref, Mode: mode, Types: hits, Candidates: []PropertySuggestion{}}}
		j.done = true
	}
	return nil
}

// batchRows puts the jobs' rows in out in model order, with the batch's
// mode, and returns next and the rows the budget left out.
func batchRows(jobs []*suggestJob, out *SchemaSuggestOut) ([]string, int) {
	left, hybrid := 0, true
	next := []string{}
	for _, j := range jobs {
		if !j.done {
			left += j.size()
			continue
		}
		for _, row := range j.rows {
			out.Targets = append(out.Targets, row)
			hybrid = hybrid && row.Mode == ModeHybrid
			if len(next) >= maxSuggestNext {
				continue
			}
			switch {
			case row.Kind == "object" && len(row.Types) > 0:
				next = append(next, "domainforge schema map "+quote(row.Target)+" "+row.Types[0].ID)
			case row.Kind == "field" && proposeField("", false, row.Identity, row.Candidates):
				next = append(next, "domainforge schema map "+quote(row.Target)+" "+row.Candidates[0].ID)
			}
		}
	}
	if hybrid && len(out.Targets) > 0 {
		out.Mode = ModeHybrid
	}
	return next, left
}

// maxSuggestNext bounds a batch's next: the first proposals, in row order.
const maxSuggestNext = 10

// matchType scores the objects mapped to typ with one MatchProperties
// call: the texts of every object's fields, in order, and each object's
// rows of similarities by its offset into them. A mapping the database
// does not have (schema.not_found) or that is not a type
// (schema.wrong_kind) is a warning on each of its objects (validate
// reports it too), and they get no rows; any other error (a failed pull,
// the hosted API's refusal, a bad stored id) fails the batch, as it fails
// single suggest, so the first one ends it.
func matchType(ctx context.Context, matcher PropertyMatcher, r *model.Resolution, typ string, jobs []*suggestJob, limit int, probs *problemSet) error {
	id, err := TermID(typ)
	var m PropertyMatches
	if err == nil {
		var texts []string
		for _, j := range jobs {
			texts = append(texts, fieldTexts(j.fields)...)
		}
		m, err = matcher.MatchProperties(ctx, PropertyQuery{Type: id, Texts: texts})
		if err == nil {
			err = checkMatchedType(m, id, objRef(jobs[0].c, jobs[0].o))
		}
	}
	if err != nil {
		if !foldable(err) {
			return err
		}
		for _, j := range jobs {
			ref := objRef(j.c, j.o)
			for _, pr := range contract.ProblemsOf(err) {
				pr.Severity = contract.SeverityWarning
				pr.Message = ref + " is mapped to " + typ + ": " + pr.Message
				pr.Hint = "domainforge schema map " + quote(ref) + " <a type>"
				probs.add(pr)
			}
			j.done = true
			j.rows = nil
		}
		return nil
	}
	probs.add(m.Problems...)
	off := 0
	for _, j := range jobs {
		var sims [][]float64
		if m.Similarity != nil {
			sims = m.Similarity[off : off+len(j.fields)]
		}
		off += len(j.fields)
		ref := objRef(j.c, j.o)
		for _, fs := range scoreFields(r, j.o, m, sims, j.fields, limit) {
			j.rows = append(j.rows, SuggestTarget{
				Target: ref + "." + fs.Field, Kind: "field", Object: ref, Type: m.Type.ID, FieldType: fs.Type,
				Identity: fs.Identity, Mode: matchMode(m), Types: []SchemaHit{}, Candidates: fs.Candidates,
			})
		}
		j.done = true
	}
	return nil
}

// foldable reports whether a type's error is about the mapping itself:
// only schema.not_found and schema.wrong_kind, alone.
func foldable(err error) bool {
	ps := contract.ProblemsOf(err)
	if len(ps) == 0 {
		return false
	}
	for _, p := range ps {
		if p.Code != CodeSchemaNotFound && p.Code != CodeWrongKind {
			return false
		}
	}
	return true
}

// problemSet keeps problems in order, each said once (a warning every
// call repeats, such as search.semantic_disabled, comes back once).
type problemSet struct {
	seen map[string]bool
	ps   []contract.Problem
}

func (s *problemSet) add(ps ...contract.Problem) {
	for _, p := range ps {
		k := p.Code + "\x00" + p.Message + "\x00" + p.Location
		if s.seen == nil {
			s.seen = map[string]bool{}
		}
		if !s.seen[k] {
			s.seen[k] = true
			s.ps = append(s.ps, p)
		}
	}
}

func (s *problemSet) list() []contract.Problem {
	if s.ps == nil {
		return []contract.Problem{}
	}
	return s.ps
}
