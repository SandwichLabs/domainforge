package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Codes the edit commands add (docs/contract.md).
const (
	CodeExists          = "model.exists"            // add: the element exists (exit 5)
	CodeAmbiguous       = "model.ambiguous"         // a reference names more than one element (exit 2)
	CodeConfirmRequired = "confirm.required"        // a destructive write without yes (exit 2)
	CodeBadReference    = "model.bad_reference"     // a reference that cannot name the kind asked for (exit 2)
	CodeBadValue        = "model.bad_value"         // a flag value outside its vocabulary (exit 2)
	CodeWrongKind       = "schema.wrong_kind"       // schema map: a property for an object, a type for a field (exit 2)
	CodeNothingToChange = "model.nothing_to_change" // edit with no options (exit 2)
	CodePendingFmt      = "model.pending_fmt"       // info: other files await fmt; the edit left them alone
	CodeNormalised      = "model.normalised"        // info: the edit also wrote pending layout changes (a hand rename)
)

// Actions an edit reports.
const (
	ActionCreated   = "created"
	ActionUpdated   = "updated"
	ActionRenamed   = "renamed"
	ActionMoved     = "moved"
	ActionRemoved   = "removed"
	ActionUnchanged = "unchanged"
)

// EditOut is what every CRUD write returns.
type EditOut struct {
	DryRun  bool   `json:"dry_run" jsonschema:"true when nothing was written"`
	Action  string `json:"action" jsonschema:"created, updated, renamed, moved, removed, or unchanged when the change left the model as it was"`
	Element string `json:"element" jsonschema:"the element, as it is named now: object Ordering.Order, field Ordering.Order.total, term Order, requirement REQ-001, context Ordering, relation Ordering -> Payments, machine Ordering.Order#lifecycle, state …#lifecycle/Draft, transition …#lifecycle/Draft:OrderPlaced:Placed, rule R-001, flow Ordering.PlaceOrder, step Ordering.PlaceOrder/PlaceOrder"`
	URI     string `json:"uri" jsonschema:"the element's meta URI (empty for a relation; for a removal, the URI it had)"`
	// ElementRef is Element for programs: its kind, URI and file.
	ElementRef ElementRef `json:"element_ref" jsonschema:"the element, structured: kind, label, URI and the files that hold it"`
	// Also lists other elements the write changed or removed with it, or
	// whose references it rewrote or broke.
	Also     []string     `json:"also" jsonschema:"other elements the write changed or removed with this one, or whose references to it it rewrote (rename, move) or broke (rm)"`
	AlsoRefs []ElementRef `json:"also_refs" jsonschema:"also, structured"`
	Files    []FileChange `json:"files" jsonschema:"files written, or that would be; only the files this change touches"`
	// Totals count every problem the model has after the write, so a front
	// end can update its summary without validating again.
	Totals Totals `json:"totals" jsonschema:"every problem in the model after the write, by severity (problems lists only those this write introduced)"`
}

// ElementRef identifies a model element for programs.
type ElementRef struct {
	Kind  string   `json:"kind" jsonschema:"context, object, field, term, requirement, relation, link, machine, state, transition, rule, flow or step"`
	Label string   `json:"label" jsonschema:"how it is shown: object Ordering.Order"`
	URI   string   `json:"uri" jsonschema:"its meta URI; empty for a relation or link"`
	Paths []string `json:"paths" jsonschema:"the project files that hold it"`
	// Relation is set on also_refs only: what the write did to it.
	Relation string `json:"relation,omitempty" jsonschema:"in also_refs only, what the write did to it: removed (it went with the element: a machine's states and transitions, a flow's steps, a context's objects and flows, a requirement's links), broken (kept, but now pointing at a missing element: rm), rewritten (its reference renamed with the element: rename, object mv), created (made for it: a transition's new event), changed (adjusted to fit: another state no longer initial), linked or unlinked (the requirement req link and unlink tie the object to or untie it from)"`
}

// What a write did to an element it lists in also_refs (ElementRef.Relation).
const (
	RelRemoved   = "removed"
	RelBroken    = "broken"
	RelRewritten = "rewritten"
	RelCreated   = "created"
	RelChanged   = "changed"
	RelLinked    = "linked"
	RelUnlinked  = "unlinked"
)

// relate marks refs with what the write did to them.
func relate(rel string, refs ...ElementRef) []ElementRef {
	for i := range refs {
		refs[i].Relation = rel
	}
	return refs
}

// Totals counts problems by severity.
type Totals struct {
	Errors   int `json:"errors" jsonschema:"error-severity problems"`
	Warnings int `json:"warnings" jsonschema:"warnings"`
	Info     int `json:"info" jsonschema:"informational findings"`
}

// editOpts are the write gates an operation passes to edit.
type editOpts struct {
	dryRun bool
	// destructive writes need yes unless they are a dry run; without it
	// edit fails with confirm.required listing what would break.
	destructive bool
	yes         bool
	// what names the change for the confirm.required message ("removing
	// object Ordering.Order") and confirm is the command that confirms it
	// (its hint). They are called after change, once the reference has
	// resolved.
	what, confirm func() string
	// all is apply's and fmt's mode: no normalisation first, every file
	// that differs is written, and every problem the model has after the
	// change is reported.
	all bool
	// extra, when set, returns problems the change itself found (apply's
	// warnings); they come first, in the result and in a refusal.
	extra func() []contract.Problem
	// renamed, when the change fills it, describes a rename or move, so
	// problems whose wording changes with the name still match.
	renamed *renaming
}

// renaming is what a rename or move changed: the element's identity and
// every spelling of its old and new name.
type renaming struct {
	fragment string
	names    []string
}

// edited is the outcome of a write.
type edited struct {
	p        *model.Project
	files    []FileChange
	problems []contract.Problem
	changed  bool // the change altered the model
	totals   Totals
}

// edit is the one load, mutate, validate, gate, plan and write pipeline the
// writes share (all but init):
//
//  1. load the project and normalise it in memory (identities for elements
//     without one, meta URIs refreshed): the "before" state, validated;
//  2. run change on it; an error stops here and writes nothing, and so
//     does a name or pattern over the model's limits (model.Oversized:
//     exit 1, before the work that grows with them);
//  3. refresh meta URIs (so a rename is not a hand rename) and give new
//     elements identities (placeholders on a dry run);
//  4. validate again: a structural error refuses the write (exit 1, every
//     problem listed); semantic errors ride along;
//  5. plan the files (a conflict with the disk is exit 5 here, before any
//     confirmation), keeping only those whose outcome differs from the
//     plan of the "before" state: an edit writes the files its own change
//     touches, and pending normalisation elsewhere (hand edits, missing
//     identities, stale names) is left to fmt, with one model.pending_fmt
//     info problem saying so;
//  6. a destructive change without yes is refused (exit 2,
//     confirm.required) with the problems it would introduce, so an agent
//     sees what breaks before confirming; dry runs need no yes;
//  7. write, or return the diffs on a dry run.
//
// The problems returned are those the change introduces: after it, not
// before (see problemKey). validate reports everything. With opts.all
// (apply, fmt) there is no normalisation, every differing file is written
// and every problem is returned.
func edit(ctx context.Context, d Deps, opts editOpts, change func(p *model.Project) error) (*edited, error) {
	p, files, err := loadProject(d)
	if err != nil {
		return nil, err
	}
	var base *model.Project
	var before []contract.Problem
	onDisk := model.Identities(p) // the identities the files hold now
	// Structural problems the files already have; a write must not add any.
	onDiskProblems := model.Validate(ctx, p, model.Options{})
	onDiskBlocking := blockingKeys(onDiskProblems)
	// A copied file's elements give up the identities they copied now,
	// while their meta URIs still say which element is the copy.
	model.ReleaseCopiedIDs(p)
	// The before and after validations share rule case outcomes: a case
	// the change left alone runs once, and the two agree on it (not run
	// included, when the time budget runs out).
	cases := model.NewCaseMemo()
	if !opts.all {
		model.RefreshURIs(p)
		if err := model.AssignIDs(p, idSource(d)); err != nil {
			return nil, err
		}
		base = model.Clone(p)
		before = validateWith(ctx, d, base, cases)
	}
	if err := change(p); err != nil {
		return nil, err
	}
	// An overlong name or pattern is refused before the work that grows
	// with it (identities, URIs, resolution, plans), with the problems
	// validation would report.
	if model.Oversized(p) {
		probs := model.BlockingProblems(p)
		if opts.extra != nil {
			probs = append(opts.extra(), probs...)
		}
		return nil, &contract.Error{Exit: contract.ExitInvalid, Problems: probs}
	}
	model.RefreshURIs(p)
	if err := model.AssignIDs(p, idSource(d)); err != nil {
		return nil, err
	}
	after := validateWith(ctx, d, p, cases)
	if opts.extra != nil {
		after = append(opts.extra(), after...)
	}
	if model.BlocksWrite(after) {
		return nil, &contract.Error{Exit: contract.ExitInvalid, Problems: after}
	}
	introduced := after
	if !opts.all {
		introduced = newProblems(before, after, opts.renamed)
	}
	ch, err := model.Plan(p, files)
	if err != nil {
		return nil, err
	}
	switch {
	case base != nil:
		var info []contract.Problem
		if ch, info, err = narrowPlan(files, ch, base, onDiskProblems); err != nil {
			return nil, err
		}
		introduced = append(introduced, info...)
		if err := checkWrite(files, ch, onDisk, model.Identities(base), model.Identities(p), onDiskBlocking); err != nil {
			return nil, err
		}
	default:
		// apply and fmt: no element may disappear (they never remove one)
		// and no structural problem may appear.
		if err := checkWrite(files, ch, onDisk, nil, nil, onDiskBlocking); err != nil {
			return nil, err
		}
	}
	if what := ""; opts.destructive && !opts.yes && !opts.dryRun {
		if what = opts.what(); what == "" {
			goto confirmed // the change turned out to break nothing by nature (a relation)
		}
		msg := what + " needs confirmation: confirm the removal to go ahead"
		if n := len(introduced); n > 0 {
			msg += fmt.Sprintf("; it would leave %d %s, listed after this one", n, plural(n, "problem", "problems"))
		} else {
			msg += "; it leaves no problems behind"
		}
		probs := append([]contract.Problem{{
			Code: CodeConfirmRequired, Severity: contract.SeverityError, Message: msg, Hint: opts.confirm(),
		}}, introduced...)
		return nil, &contract.Error{Exit: contract.ExitUsage, Problems: probs}
	}
confirmed:
	// Before the write: Commit settles URIs and refs in p.
	changed := base == nil || !sameModel(base, p)
	changes, err := write(p, files, ch, opts.dryRun)
	if err != nil {
		return nil, err
	}
	e := &edited{p: p, files: changes, problems: introduced, changed: changed}
	e.totals.Errors, e.totals.Warnings, e.totals.Info = countSeverities(after)
	return e, nil
}

// narrowPlan narrows an edit's plan to the files its change touches, when
// the pending normalisation of base is content-only (model.Narrow), and
// returns the info problem that says what it left out or wrote besides.
// The normalised base may not plan at all: the project has a structural
// problem (a reserved or invalid name, two files for one name) that this
// edit may be the fix for. Then nothing is narrowed: the changed model,
// already gated on its own problems, is written whole. A copied file (a
// duplicate identity) is not narrowed either: its fix moves an identity
// between files.
func narrowPlan(files Files, ch *model.Changes, base *model.Project, onDisk []contract.Problem) (*model.Changes, []contract.Problem, error) {
	baseCh, err := model.Plan(base, files)
	if err != nil {
		if contract.ExitCode(err) != contract.ExitInvalid {
			return nil, nil, err
		}
		return ch, nil, nil
	}
	out, incidental, narrowed := model.Narrow(ch, baseCh)
	if hasDuplicateIDs(onDisk) {
		out, narrowed = ch, false
	}
	n := len(incidental)
	switch {
	case n == 0:
		return out, nil, nil
	case narrowed:
		return out, []contract.Problem{{
			Code: CodePendingFmt, Severity: contract.SeverityInfo,
			Message: fmt.Sprintf("%d other %s would change on a full write (hand edits, missing identities or stale names); this edit leaves %s alone",
				n, plural(n, "file", "files"), plural(n, "it", "them")),
			Hint: "domainforge fmt",
		}}, nil
	}
	return out, []contract.Problem{{
		Code: CodeNormalised, Severity: contract.SeverityInfo,
		Message: fmt.Sprintf("the project had changes by hand that move files or identities (a rename, a copied or added file), so this edit also wrote them, as fmt would: %s %s",
			plural(n, "file", "files"), strings.Join(incidental, ", ")),
	}}, nil
}

// checkWrite is the safety net under every edit: the planned write is
// loaded in memory first, and refused (model.conflict, hint fmt) when
//   - an element the files held is gone, though the change kept it;
//   - an element the change removed is still there;
//   - it has a structural problem (a duplicate name or identity, a file
//     that does not read) the files did not have.
//
// kept nil means every element is kept (apply, fmt), and before nil skips
// the removal check.
func checkWrite(files Files, ch *model.Changes, onDisk, before, kept map[string]string, onDiskBlocking map[string]bool) error {
	sim, err := ch.Simulate(files)
	if err != nil {
		return refuseWrite("the files would not read back: " + firstMessage(err))
	}
	have := model.Identities(sim)
	var lost, stays []string
	for id, label := range onDisk {
		if _, ok := kept[id]; ok || kept == nil {
			if _, ok := have[id]; !ok {
				lost = append(lost, label)
			}
		}
	}
	for id, label := range before {
		if _, ok := kept[id]; !ok {
			if _, ok := have[id]; ok {
				stays = append(stays, label)
			}
		}
	}
	slices.Sort(lost)
	slices.Sort(stays)
	switch {
	case len(lost) > 0:
		return refuseWrite("this edit would lose " + strings.Join(lost, ", "))
	case len(stays) > 0:
		return refuseWrite("this edit would leave " + strings.Join(stays, ", ") + " in place although the edit removes them")
	}
	for k := range blockingKeys(model.Validate(context.Background(), sim, model.Options{})) {
		if !onDiskBlocking[k] {
			_, msg, _ := strings.Cut(k, "\x00")
			return refuseWrite("the files would have a problem they do not have now: " + msg)
		}
	}
	return nil
}

// hasDuplicateIDs reports whether two elements share an identity (a copied
// file): its fix moves an identity between files, which narrowing cannot
// follow.
func hasDuplicateIDs(ps []contract.Problem) bool {
	return slices.ContainsFunc(ps, func(p contract.Problem) bool { return p.Code == model.CodeDuplicateID })
}

func refuseWrite(why string) error {
	return contract.Fail(contract.ExitConflict, model.CodeConflict,
		why+"; the project has changes by hand that this edit cannot combine with; nothing was written",
		"domainforge fmt")
}

// blockingKeys are the structural problems (and duplicate identities)
// among ps, by code and message.
func blockingKeys(ps []contract.Problem) map[string]bool {
	out := map[string]bool{}
	for _, p := range ps {
		if (p.Severity == contract.SeverityError && model.Structural(p.Code)) || p.Code == model.CodeDuplicateID {
			out[p.Code+"\x00"+p.Message] = true
		}
	}
	return out
}

func firstMessage(err error) string {
	if ps := contract.ProblemsOf(err); len(ps) > 0 {
		return ps[0].Message
	}
	return err.Error()
}

// sameModel compares two projects as their JSON: names, values, identities
// and URIs, not positions.
func sameModel(a, b *model.Project) bool {
	// Both through Clone, which writes empty lists where a loaded project
	// may have nil ones.
	x, errA := json.Marshal(model.Clone(a))
	y, errB := json.Marshal(model.Clone(b))
	return errA == nil && errB == nil && bytes.Equal(x, y)
}

// newProblems are the problems in after that are not in before, matched
// by code, element URI and message, as many times as each occurs. For a
// rename or move, the renamed element's problems match by code and
// identity with its old and new names blanked out of the message, so a
// problem that only changes its wording is not new; problems about its
// name itself (glossary.*, model.invalid_name) are always reported.
func newProblems(before, after []contract.Problem, r *renaming) []contract.Problem {
	key := func(p contract.Problem) string {
		if r != nil {
			msg := p.Message
			for _, n := range r.names {
				msg = strings.ReplaceAll(msg, n, "\x01")
			}
			return p.Code + "\x00#" + model.Fragment(p.URI) + "\x00" + msg
		}
		return p.Code + "\x00" + p.URI + "\x00" + p.Message
	}
	// The rule.unchecked that counts the cases the time budget did not
	// reach: a change of the count is not a new problem.
	plainKey := key
	key = func(p contract.Problem) string {
		if p.Code == model.CodeRuleUnchecked && strings.HasSuffix(p.Message, model.BudgetRanOut) {
			return p.Code + "\x00" + model.BudgetRanOut
		}
		return plainKey(p)
	}
	seen := map[string]int{}
	for _, p := range before {
		seen[key(p)]++
	}
	out := []contract.Problem{}
	for _, p := range after {
		nameSubject := strings.HasPrefix(p.Code, "glossary.") || p.Code == model.CodeInvalidName
		if k := key(p); seen[k] > 0 && !(r != nil && nameSubject && model.Fragment(p.URI) == r.fragment) {
			seen[k]--
			continue
		}
		out = append(out, p)
	}
	return out
}

// conflictOnDuplicate turns a rename or move onto a name that is taken
// (model.duplicate_name, exit 1 from the model helpers) into a conflict
// with existing state, exit 5: the command was fine, the project is not.
func conflictOnDuplicate(err error) error {
	var ce *contract.Error
	if errors.As(err, &ce) && ce.Exit == contract.ExitInvalid &&
		slices.ContainsFunc(ce.Problems, func(p contract.Problem) bool { return p.Code == model.CodeDuplicateName }) {
		ce.Exit = contract.ExitConflict
	}
	return err
}

// result builds the EditOut and Result of a write. The action is
// unchanged when the change left the model as it was.
func (e *edited) result(dryRun bool, action string, el ElementRef, also []ElementRef, next []string) Result[EditOut] {
	if !e.changed && action != ActionRemoved {
		action = ActionUnchanged
	}
	if next == nil {
		next = []string{}
	}
	out := EditOut{
		DryRun: dryRun, Action: action, Element: el.Label, URI: el.URI, ElementRef: el,
		Also: []string{}, AlsoRefs: []ElementRef{}, Files: e.files, Totals: e.totals,
	}
	for _, a := range also {
		out.Also = append(out.Also, a.Label)
		out.AlsoRefs = append(out.AlsoRefs, a)
	}
	return Result[EditOut]{Data: out, Problems: e.problems, Next: next}
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// usage is a usage error (exit 2) with one problem.
func usage(code, msg, hint string) error { return contract.Fail(contract.ExitUsage, code, msg, hint) }

// exists is the error for adding an element that is already there.
func exists(what, hint string) error {
	return contract.Fail(contract.ExitConflict, CodeExists, what+" already exists", hint)
}

// notFound is the error for a reference to nothing.
func notFound(what, hint string) error {
	return contract.Fail(contract.ExitNotFound, model.CodeNotFound, what+" is not in this project", hint)
}

// label helpers, as apply writes them.
func ctxLabel(c *model.Context) string                  { return "context " + c.Name }
func objLabel(c *model.Context, o *model.Object) string { return "object " + c.Name + "." + o.Name }
func fieldLabel(c *model.Context, o *model.Object, f *model.Field) string {
	return "field " + c.Name + "." + o.Name + "." + f.Name
}
func termLabel(t *model.Term) string              { return "term " + t.Name }
func reqLabel(q *model.Requirement) string        { return "requirement " + q.ID }
func relLabel(c *model.Context, to string) string { return "relation " + c.Name + " -> " + to }

// objRef is how a command names an object: Context.Object.
func objRef(c *model.Context, o *model.Object) string { return c.Name + "." + o.Name }

// clean trims a free-text value and drops empty list entries; it returns
// nil for an empty list, so the files leave the key out.
func cleanList(vs []string) []string {
	var out []string
	for _, v := range vs {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// oneOf checks a value against its vocabulary; empty is allowed.
func oneOf(what, v string, allowed []string) error {
	if v == "" || slices.Contains(allowed, v) {
		return nil
	}
	return usage(CodeBadValue, fmt.Sprintf("%s %q is not one of %s", what, v, strings.Join(allowed, ", ")), "")
}
