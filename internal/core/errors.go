package core

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// ErrUntrusted and ErrNotRegular are a checked read's refusals
// (Deps.ReadTrusted, FindIn.Read): the file's owner is not a trusted one,
// or it is not a regular file (a symbolic link, a FIFO, a device, a
// directory).
var (
	ErrUntrusted  = errors.New("is not owned by you, root or the owner of the current directory")
	ErrNotRegular = errors.New("is not a regular file")
)

// Problem codes of the operations here (the rest are beside their ops and
// in model).
const (
	CodeConfigUnsupportedFile = "config.unsupported_file"   // config set on a user config file that is not .yaml or .yml (exit 2)
	CodeConfigWriteFailed     = "config.write_failed"       // config set: the user config file did not write (exit 4)
	CodeConfigUnavailable     = "config.unavailable"        // no config files on this platform (the browser) (exit 4)
	CodeConfigOverridden      = "config.overridden"         // warning: a value set is overridden by a higher layer
	CodeProjectBadDir         = "project.bad_dir"           // no project directory given (exit 2)
	CodeProjectBadName        = "project.bad_name"          // an empty, multi-line or overlong project name (exit 2)
	CodeProjectBadNamespace   = "project.bad_namespace"     // a namespace that is not reverse-DNS (exit 2)
	CodeProjectBadVersion     = "project.bad_version"       // a schema.org release that is not digits and dots (exit 2)
	CodeProjectUnavailable    = "project.unavailable"       // no project storage on this platform (exit 4)
	CodeProjectExists         = "project.exists"            // init or duplicate into a directory that holds a project (exit 5)
	CodeProjectNested         = "project.nested"            // duplicate into or around its source, or init inside another project's contexts/, gen/ or outputs (exit 2)
	CodeProjectLinkedDir      = "project.linked_dir"        // a directory to make under a symbolic link: init, duplicate (exit 5)
	CodeSearchEmptyQuery      = "schema.search.empty_query" // schema search with no query (exit 2)
	CodeSearchBadLimit        = "schema.search.bad_limit"   // a limit out of range (exit 2)
	CodeSearchBadMode         = "schema.search.bad_mode"    // a search mode that is not one (exit 2)
	CodeSearchBadScope        = "schema.search.bad_scope"   // a search scope that is not one (exit 2)
	CodeSearchBadSub          = "schema.search.bad_sub"     // a sub filter that is not a CURIE (exit 2)
	CodeSearchConflict        = "schema.search.conflict"    // a query prefix and an option that disagree (exit 2)
	CodeSchemaBadID           = "schema.bad_id"             // a schema.org id that is not a term name (exit 2)
	CodeSchemaNotFound        = "schema.not_found"          // a term the database does not have (exit 3)
	CodeSemanticDisabled      = "search.semantic_disabled"  // warning: a search ran keyword-only, and why
	CodePendingHidden         = "search.pending_hidden"     // info: pending terms left out of a search (the TUI reads it)
	CodeFileNotFound          = "file.not_found"            // a file a command names that does not exist (assets, the CLI's file flags; exit 3)
	CodeTreeBadDepth          = "schema.tree.bad_depth"     // a tree depth out of range (exit 2)
	CodeInitBadTemplate       = "init.bad_template"         // init with a template that is not one (exit 2)
	CodeInitDefaultNamespace  = "init.default_namespace"    // info: init chose the namespace
	CodeFileUnreadable        = "file.unreadable"           // a file that does not read: object show --source, a CLI file flag (exit 4)
	CodeDBUnavailable         = "db.unavailable"            // no schema.org database (exit 4)
	CodeAssetsUnavailable     = "assets.unavailable"        // databases and models cannot be installed here (exit 4)
	CodeApplyTooLarge         = "apply.too_large"           // an apply document over MaxDocumentBytes (exit 2)
	CodeApplyNoDocument       = "apply.no_document"         // apply with no document (exit 2)
	CodeAgentUnknownOperation = "agent.unknown_operation"   // agent describe of an operation that is not one (exit 3)
	CodeAgentNotText          = "agent.not_text"            // agent init over a file that is not text (exit 5)
	CodeAgentBadMarkers       = "agent.bad_markers"         // agent init over a file whose markers do not pair (exit 5)
	CodeAgentBadDir           = "agent.bad_dir"             // the project's path from the root cannot go into the guidance (exit 2)
	CodeAgentOldSection       = "agent.old_section"         // an earlier run's section left in the project directory (info)
)

// CheckFailure is a check that did not pass (a command's check: gen run,
// apply, validate, rule typecheck, flow simulate; rule test of every rule;
// docs/contract.md, Checks): Err is what the envelope reports (exit 1, data null), and
// Report the result the check made, for a front end in process to show
// (the CLI's text output prints it). Report is never part of the envelope.
type CheckFailure struct {
	Err    *contract.Error
	Report any
}

func (f *CheckFailure) Error() string { return f.Err.Error() }
func (f *CheckFailure) Unwrap() error { return f.Err }

// checkFailed is a failed check with its findings first, then the other
// problems the run had.
func checkFailed(report any, findings, others []contract.Problem) error {
	return &CheckFailure{Err: contract.Problems(contract.ExitInvalid, append(findings, others...)), Report: report}
}

// usage is a usage error (exit 2) with one problem.
func usage(code, msg, hint string) error { return contract.Fail(contract.ExitUsage, code, msg, hint) }

// exists is the error for adding an element that is already there.
func exists(what, hint string) error {
	return contract.Fail(contract.ExitConflict, model.CodeExists, what+" already exists", hint)
}

// notFound is the error for a reference to nothing.
func notFound(what, hint string) error {
	return notFoundMsg(what+" is not in this project", hint)
}

// notFoundMsg is model.not_found with its message whole.
func notFoundMsg(msg, hint string) error {
	return contract.Fail(contract.ExitNotFound, model.CodeNotFound, msg, hint)
}

// isProblem reports whether err carries a problem with the given code.
func isProblem(err error, code string) bool {
	var ce *contract.Error
	return errors.As(err, &ce) && slices.ContainsFunc(ce.Problems, func(p contract.Problem) bool { return p.Code == code })
}

// oneOf checks a value against its vocabulary; empty is allowed.
func oneOf(what, v string, allowed []string) error {
	if v == "" || slices.Contains(allowed, v) {
		return nil
	}
	return usage(model.CodeBadValue, fmt.Sprintf("%s %q is not one of %s", what, v, strings.Join(allowed, ", ")), "")
}
