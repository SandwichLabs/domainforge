package core

import (
	"context"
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
	Action  string `json:"action" jsonschema:"created, updated, renamed, moved, removed, or unchanged when the project already matched"`
	Element string `json:"element" jsonschema:"the element, as it is named now: object Ordering.Order, field Ordering.Order.total, term Order, requirement REQ-001, context Ordering, relation Ordering -> Payments"`
	URI     string `json:"uri" jsonschema:"the element's meta URI (empty for a relation; for a removal, the URI it had)"`
	// Also lists other elements the write changed or removed with it.
	Also  []string     `json:"also" jsonschema:"other elements the write changed or removed with this one (an object's fields, a requirement's links, rewritten references)"`
	Files []FileChange `json:"files" jsonschema:"files written, or that would be; empty when nothing changed"`
}

// editOpts are the write gates an operation passes to edit.
type editOpts struct {
	dryRun bool
	// destructive writes need yes unless they are a dry run; without it
	// edit fails with confirm.required listing what would break.
	destructive bool
	yes         bool
	// what names the change for the confirm.required message ("removing
	// object Ordering.Order") and confirm is the command to run with --yes.
	// They are called after change, once the reference has resolved.
	what, confirm func() string
	// all reports every problem the model has after the change, as apply
	// does, instead of only those the change introduces.
	all bool
	// extra, when set, returns problems the change itself found (apply's
	// warnings); they come first, in the result and in a refusal.
	extra func() []contract.Problem
	// byIdentity matches problems before and after by code and element
	// identity only, ignoring the message: for renames and moves, whose
	// messages change with the names. Other edits match the message too,
	// so a field re-typed from one unknown type to another reports it.
	byIdentity bool
}

// edited is the outcome of a write.
type edited struct {
	p        *model.Project
	files    []FileChange
	problems []contract.Problem
}

// edit is the one load, mutate, validate, gate, plan and write pipeline the
// CRUD commands share:
//
//  1. load the project and validate it as it is;
//  2. run change on it (in memory); an error stops here and writes nothing;
//  3. refresh meta URIs (so a rename is not a hand rename) and give new
//     elements identities (placeholders on a dry run);
//  4. validate again: a structural error refuses the write (exit 1, every
//     problem listed); semantic errors ride along;
//  5. a destructive change without yes is refused (exit 2,
//     confirm.required) with the problems it would introduce, so an agent
//     sees what breaks before confirming; dry runs need no yes;
//  6. plan the files and write them, or return their diffs on a dry run.
//
// The problems returned are the ones this change introduces: those after it
// that were not there before (see problemKey), unless
// opts.all asks for all of them. validate reports everything.
func edit(ctx context.Context, d Deps, opts editOpts, change func(p *model.Project) error) (*edited, error) {
	p, files, err := loadProject(d)
	if err != nil {
		return nil, err
	}
	var before map[string]int
	if !opts.all {
		before = problemKeys(validateProject(ctx, d, p), opts.byIdentity)
	}
	if err := change(p); err != nil {
		return nil, err
	}
	model.RefreshURIs(p)
	if err := model.AssignIDs(p, idSource(d)); err != nil {
		return nil, err
	}
	after := validateProject(ctx, d, p)
	if opts.extra != nil {
		after = append(opts.extra(), after...)
	}
	if model.BlocksWrite(after) {
		return nil, &contract.Error{Exit: contract.ExitInvalid, Problems: after}
	}
	introduced := []contract.Problem{}
	for _, pr := range after {
		if k := problemKey(pr, opts.byIdentity); before[k] > 0 && !opts.all {
			before[k]--
			continue
		}
		introduced = append(introduced, pr)
	}
	if opts.destructive && !opts.yes && !opts.dryRun {
		msg := opts.what() + " needs confirmation: pass --yes (yes: true over MCP)"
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
	ch, err := model.Plan(p, files)
	if err != nil {
		return nil, err
	}
	changes, err := write(p, files, ch, opts.dryRun)
	if err != nil {
		return nil, err
	}
	return &edited{p: p, files: changes, problems: introduced}, nil
}

// problemKey identifies a problem across a change: its code, element URI
// and message; byIdentity drops the message and the URI's path, keeping
// the element's identity (its fragment), so a problem whose words change
// with a rename is still the same problem. Problems about no element with
// an identity always keep their message.
func problemKey(p contract.Problem, byIdentity bool) string {
	if f := model.Fragment(p.URI); byIdentity && f != "" {
		return p.Code + "\x00#" + f
	}
	return p.Code + "\x00" + p.URI + "\x00" + p.Message
}

// problemKeys counts problems by key.
func problemKeys(ps []contract.Problem, byIdentity bool) map[string]int {
	out := make(map[string]int, len(ps))
	for _, p := range ps {
		out[problemKey(p, byIdentity)]++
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

// result builds the EditOut and Result of a write.
func (e *edited) result(dryRun bool, action, element, uri string, also []string, next []string) Result[EditOut] {
	if also == nil {
		also = []string{}
	}
	if len(e.files) == 0 && action != ActionRemoved {
		action = ActionUnchanged
	}
	if next == nil {
		next = []string{}
	}
	return Result[EditOut]{
		Data:     EditOut{DryRun: dryRun, Action: action, Element: element, URI: uri, Also: also, Files: e.files},
		Problems: e.problems,
		Next:     next,
	}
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
	return contract.Fail(contract.ExitConflict, CodeExists, what+" already exists; pass --if-not-exists to accept that", hint)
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
