// Package core is DomainForge's service layer: the only API front ends call.
//
// Rules (see CLAUDE.md, Architecture):
//   - core never prints, prompts or reads flags or environment variables;
//   - every operation takes a typed input and returns a typed Result or a
//     *contract.Error;
//   - every operation is registered once, in Operations, and the Cobra
//     commands, the MCP tools, the agent describe catalog and cliform are
//     generated from that table by tools/opgen (`task gen`).
//
// core must keep compiling for GOOS=js GOARCH=wasm, so it imports only the
// standard library and internal packages that build for js (no os.Root, no
// MCP SDK, no TUI: task wasm:smoke builds it). Platform-specific behaviour
// (files, schema search, the project search's checks) arrives through the
// seams in Deps.
package core

import (
	"context"
	"log/slog"
	"reflect"
	"sync/atomic"
	"time"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// rulesBudget is the time running a validation's rule cases may take:
// model.ValidateTimeout unless a test shortens it.
func (d Deps) rulesBudget() time.Duration {
	if d.ruleBudget > 0 {
		return d.ruleBudget
	}
	return model.ValidateTimeout
}

// Deps are the platform seams and services an operation may use. Each front
// end builds one Deps and passes it to every operation. The fields come in
// four groups: the build and the log; the platform seams (what each is
// natively, in the browser and in tests: docs/model-internals.md, Core
// seams in detail); the project search's result and its filesystem checks
// (it runs before Deps exist, in cli.app.setup); and, unexported, the
// running operation and the tests' hooks.
type Deps struct {
	// The build and the log.

	Build buildinfo.Info
	Log   *slog.Logger

	// The platform seams.

	// Schema is the schema.org database. It opens lazily, so commands that
	// never search work without one installed.
	Schema SchemaDB
	// Assets installs and reports the database and the embedding model.
	// It is nil where nothing can be installed (the browser).
	Assets Assets
	// Files opens the project directory on first use, so operations that
	// never touch a project (version, schema search) work anywhere. It is
	// nil where the platform has no project storage yet.
	Files func() (Files, error)
	// ProjectDir is the directory Files opens: as the user named it (the
	// current directory or --project), or as the project search found it
	// (a parent's real path); init registers it, and the project commands
	// without a directory act on it. Empty where there is none.
	ProjectDir string
	// OpenFiles opens the project files of another directory, making it
	// first when create is set (project show, duplicate, delete, init into
	// a missing directory, and the TUI's other projects). The caller
	// closes what it returns if it is an io.Closer. It is nil where there
	// is no project storage (the browser).
	OpenFiles func(dir string, create bool) (Files, error)
	// RealPath is a directory's canonical name: absolute, clean and with
	// symbolic links resolved (a missing tail kept as given), so two names
	// of one directory compare equal. Nil is a lexical clean (the browser,
	// and tests that do not set it).
	RealPath func(dir string) string
	// Projects is the user's list of known projects; nil where there is
	// none (the browser).
	Projects Projects
	// Imports opens imported projects read-only (Federation): natively
	// only under import_roots; nil where imports cannot be read (the
	// browser, tests that do not set it).
	Imports ImportOpener
	// Config reads the resolved settings and writes the user config file
	// (the config commands). It is nil where there are no config files
	// (the browser).
	Config ConfigFiles
	// Expressions checks and evaluates rule and guard expressions; nil
	// means CEL (internal/expr), the same natively and in the browser.
	Expressions model.Expressions
	// IDs mints identities (ULIDs) for new model elements; nil means the
	// wall clock and crypto/rand (model.SystemULIDs). Tests set a seeded
	// source so output is deterministic.
	IDs model.IDs
	// CheckCaps are the most gen check may take whatever its options say;
	// nil means DefaultCheckCaps (native). The playground sets a
	// browser's.
	CheckCaps *CheckCaps

	// The project search (docs/project-format.md, Finding the project):
	// what it found, and its checks (SearchFS, bound) for init, agent init
	// and the not-found message. All nil where no search is wired (the
	// browser, most tests).

	// Search is what the project search found when it ran (no --project);
	// nil when it did not. Only the session project's project.not_found
	// reads it.
	Search *ProjectSearch
	// FindProject is the project search (SearchFS.Find, from
	// cli.Options.FindProject): init looks for a project around its
	// directory with it. Nil: no search.
	FindProject func(start string) ProjectSearch
	// Home is the home directory (agent init's walk to the work tree's
	// root stops there); empty where there is none.
	Home string
	// Trusted reports whether an entry (a .git) may decide where agent
	// init writes: its owner is the current user, root or the project's
	// owner (SearchFS.Trusted bound to ProjectDir). Nil trusts everything.
	Trusted func(path string) bool
	// ReadTrusted reads a file the project search judges (a parent's or a
	// nearby subdirectory's domainforge.yaml) through one checked open: no
	// link followed, no FIFO waited on, a regular file whose owner Trusted
	// would accept, at most config.MaxProjectFile (SearchFS.Read bound to
	// the search's start: store.ReadTrusted). Nil reads through the
	// directory's Files (the browser, tests).
	ReadTrusted func(path string) ([]byte, error)
	// SameDir reports whether two directories are one (os.SameFile
	// natively, so a case-folding disk's two spellings of the home
	// directory agree). Nil compares the names.
	SameDir func(a, b string) bool
	// CommandLine renders an operation's input as the arguments that run
	// it (cliform.Args, which imports core): the not-found hint repeats
	// the command that ran. Nil: the hint names the command path only.
	CommandLine func(op string, in any) ([]string, error)

	// The running operation (Envelope sets it).
	running

	// The tests' hooks: each is unset outside tests.

	// generations counts targetPlans' generations, when set (tests: the
	// cost of gen set and gen unset, without timing them).
	generations *atomic.Int64
	// generated, when set (tests), is told the targets of every
	// generation an operation runs: what work it did.
	generated func(targets []string)
	// checkClock, when set (tests), is gen check's clock: its time budget
	// and each check's time cap read it.
	checkClock func() time.Time
	// suggestClock, when set (tests), is batch schema suggest's clock: its
	// time budget reads it.
	suggestClock func() time.Time
	// suggestExpire, when set (tests), is handed the cancel of batch
	// schema suggest's calls' context (the one with the budget's
	// deadline), so a test expires the budget when it chooses rather than
	// when the wall clock does.
	suggestExpire func(context.CancelFunc)
	// importCaps, when set (tests), replaces the imports' caps.
	importCaps *importCaps
	// ruleBudget, when set (tests), bounds running a validation's rule
	// cases in place of model.ValidateTimeout (rulesBudget).
	ruleBudget time.Duration
	// traceBudget, when set (tests), bounds tracing rule results (rule
	// test --trace, report or gate) after the verdicts, apart from
	// ruleBudget.
	traceBudget time.Duration
}

// running is the running operation's command path, name and input, for
// hints that name the command that ran (commandThatRan).
type running struct {
	opPath []string
	opName string
	opIn   any
}

// Files is the project-file seam: the OS directory natively, browser storage
// (OPFS) in the playground. It is model.FS, the shape internal/model reads
// and writes projects through without importing core: names are
// slash-separated and relative to the project root, Open must support
// directories (fs.ReadDir lists contexts/), WriteFile creates missing
// parent directories, WriteNew creates only what is not there, Rename
// replaces its target (atomically where the platform can: model writes a
// temporary file and renames it over the real one), and Remove deletes a
// file or an empty directory.
type Files = model.FS

// SchemaDB is the schema.org seam: the local SQLite database natively, the
// hosted search API in the playground. Unknown terms are a *contract.Error
// with exit code 3; a missing database is exit code 4.
type SchemaDB interface {
	Search(ctx context.Context, q SearchQuery) (SearchResult, error)
	Show(ctx context.Context, id string) (SchemaTerm, error)
	Tree(ctx context.Context, q TreeQuery) (SchemaTreeOut, error)
	// Lookup reports which of ids (CURIEs: schema:Order) the database has,
	// and its schema.org release, in one call. It never downloads: with no
	// database installed it fails with exit 4 at once, so validate and apply
	// never reach the network.
	Lookup(ctx context.Context, ids []string) (TermSet, error)
}

// TermSet is what SchemaDB.Lookup found.
type TermSet struct {
	Version string          // the database's schema.org release, e.g. 30.1
	Found   map[string]bool // the ids it has
	// Kinds is each found id's kind (type, property, enumeration, member,
	// datatype). An implementation may leave it nil; kind checks are then
	// skipped.
	Kinds map[string]string
	// Domains maps each found property to the types it is defined on
	// (schema:domainIncludes), and Ancestors each found type to itself and
	// every supertype. Either may be nil; the domain check is then skipped.
	Domains   map[string][]string
	Ancestors map[string][]string
}

// Meta describes an operation for the generators and for agent describe.
type Meta struct {
	// Name is the stable operation ID, dot-separated: "schema.search".
	// The generator derives the Go constructor from it (SchemaSearch()).
	Name string
	// Path is the CLI command path: {"schema", "search"}.
	Path []string
	// Tool is the MCP tool name; empty means the operation is CLI-only.
	Tool string
	// Summary is a one-line description, used as Cobra Short and MCP
	// tool description.
	Summary string
	// ReadOnly operations never change state.
	ReadOnly bool
	// Destructive operations remove model elements; they need confirmation
	// (a Yes input) and MCP clients are told so.
	Destructive bool
	// NoDiscover operations use the current directory as given and never
	// search its parents for the project (init creates where it is told;
	// version works anywhere): docs/project-format.md, Finding the project.
	NoDiscover bool
	// MCPOnlyVia names the CLI-only operation that offers this one's
	// MCP-only inputs (mcp:"only" fields) on the command line: flow.simulate
	// for machine.simulate (docs/contract.md, MCP-only inputs).
	MCPOnlyVia string
	// Examples are the command lines --help shows (docs/contract.md, Help
	// and usage errors); each runs on the checkout example as written.
	Examples []Example
}

// Example is one command line of an operation's --help.
type Example struct {
	// Args is the command line after "domainforge", shell-quoted.
	Args string `json:"args" jsonschema:"the command line after domainforge, shell-quoted"`
	// Comment says what it shows, in one line.
	Comment string `json:"comment" jsonschema:"what it shows"`
}

// Result is what a successful operation returns.
type Result[Out any] struct {
	Data     Out
	Problems []contract.Problem // warnings alongside a successful result
	Next     []string           // suggested follow-up commands
}

// Op is one entry in the operation table.
type Op[In, Out any] struct {
	Meta
	Run func(ctx context.Context, d Deps, in In) (Result[Out], error)
}

// Descriptor is the reflective view of an Op the generator and tests use.
type Descriptor struct {
	Meta
	In  reflect.Type
	Out reflect.Type
}

// Describe returns the operation's descriptor.
func (o Op[In, Out]) Describe() Descriptor {
	return Descriptor{Meta: o.Meta, In: reflect.TypeFor[In](), Out: reflect.TypeFor[Out]()}
}

// Envelope runs the operation and wraps the outcome in the wire envelope.
// Front ends call this so they all report results identically.
func (o Op[In, Out]) Envelope(ctx context.Context, d Deps, in In) (contract.Envelope[Out], error) {
	d.opPath, d.opName, d.opIn = o.Path, o.Name, in
	res, err := o.Run(ctx, d, in)
	if err != nil {
		return contract.Failure[Out](err), err
	}
	return contract.Success(res.Data, res.Problems, res.Next), nil
}

// Describer is implemented by every Op.
type Describer interface{ Describe() Descriptor }

// PropertyMatcher is the part of the schema.org seam schema suggest needs:
// a type's properties, own and inherited, and how close each is to some
// short texts. The native database implements it; a SchemaDB that does
// not makes suggest fail with db.unavailable.
type PropertyMatcher interface {
	MatchProperties(ctx context.Context, q PropertyQuery) (PropertyMatches, error)
}

// PropertyQuery asks for a type's properties, scored against Texts.
type PropertyQuery struct {
	Type  string   // a type CURIE: schema:Order
	Texts []string // one per field: "placed at: when the order was placed"
}

// PropertyCandidate is one property a type has.
type PropertyCandidate struct {
	ID          string
	Label       string
	Description string
	Range       []string // the types its values take, sorted
	From        string   // the type that defines it: the type itself or an ancestor
}

// PropertyMatches is the answer to a PropertyQuery.
type PropertyMatches struct {
	Type       TermRef
	Properties []PropertyCandidate // own first, then each ancestor's, nearest first
	// Similarity[i][j] is the cosine similarity of Texts[i] and
	// Properties[j], from the embedding server; nil when it is unavailable
	// (Problems then says why).
	Similarity [][]float64
	Problems   []contract.Problem
}
