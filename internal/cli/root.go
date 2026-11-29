// Package cli is the Cobra front end. Operation commands are generated from
// core.Operations into zz_ops_gen.go; this package holds the root command,
// global flags, configuration wiring and rendering.
//
// The command tree is built fresh by newRootCmd for every Run, and commands
// never read package-level mutable state, so tests and the wasm build can run
// it repeatedly in one process.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/SandwichLabs/domainforge/internal/buildinfo"
	"github.com/SandwichLabs/domainforge/internal/cliform"
	"github.com/SandwichLabs/domainforge/internal/config"
	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Options is the platform wiring the entry point (native or wasm) supplies.
type Options struct {
	Build buildinfo.Info
	// Seams builds the schema.org seam and the install seam (db and embed
	// commands) of one environment once configuration is loaded, from one
	// source, so an install through the Assets it returns is seen by the
	// SchemaDB (an MCP session's db_pull reaches its search). It must not
	// touch the disk itself; the SchemaDB opens lazily. Assets is nil where
	// nothing can be installed. If the SchemaDB is an io.Closer, whoever
	// asked for the seams closes it (app.seams).
	Seams func(Env) (core.SchemaDB, core.Assets)
	// OpenFiles opens the project-file seam for a directory: store.Open
	// natively, the request's open project or its others in the
	// playground (bridge.openFiles). Nil means there is no project storage
	// (the TUI refuses to open a session).
	OpenFiles func(dir string) (core.Files, error)
	// MakeDir makes a directory (and its parents) for a project that is
	// created elsewhere (init into a missing directory, project duplicate,
	// the TUI's new project). Nil
	// means directories are never made: the target must exist.
	MakeDir func(dir string) error
	// RealPath is a directory's canonical name (core.Deps.RealPath): links
	// resolved natively; nil is a lexical clean.
	RealPath func(dir string) string
	// Imports builds the import opener allowing roots (import_roots); nil
	// where imports cannot be read.
	Imports func(roots []string) core.ImportOpener
	// Projects builds the list of known projects (the data directory's
	// projects.json natively); nil means there is none (the browser, and
	// tests that do not set one).
	Projects func(Env) core.Projects
	// IDs mints identities for new model elements; nil means the system
	// source. Tests set a seeded one.
	IDs model.IDs
	// CheckCaps caps gen check's options (core.Deps.CheckCaps); nil means
	// the native caps. The playground's bridge sets a browser's.
	CheckCaps *core.CheckCaps
	// Interactive is true when stdin is a terminal.
	Interactive bool
	// StderrTerminal is true when stderr is a terminal: the CLI asks
	// questions there (confirming a removal) only then.
	StderrTerminal bool
	// StdoutTerminal is true when stdout is a terminal. With stdin a
	// terminal too, domainforge without a command opens the TUI.
	StdoutTerminal bool
	// NoConfigFiles skips reading config files (the browser has no disk).
	NoConfigFiles bool
	// Stdin is the MCP server's input, and what a file flag of "-" reads.
	Stdin io.Reader
	// The project search's wiring: core.SearchFS's fields, set together
	// by SetSearch (native main) or one by one (tests). FindProject is the
	// search (SearchFS.Find; nil in the browser and in tests that do not
	// set it: no search); Home, SameDir and the two per-start factories
	// reach core as Deps' bound copies (setup, searchSeams): Trust bound
	// to the project's directory, ReadTrusted to the search's start.
	FindProject func(start string) core.ProjectSearch
	// Home is SearchFS.Home (core.Deps.Home).
	Home string
	// Trust is SearchFS.Trusted, a factory (core.Deps.Trusted is its
	// result); nil trusts everything.
	Trust func(start string) func(path string) bool
	// ReadTrusted is SearchFS.Read, a factory (core.Deps.ReadTrusted is
	// its result). A project found above is read through it, never by
	// path; nil reads through the project's files.
	ReadTrusted func(start string) func(path string) ([]byte, error)
	// SameDir is SearchFS.SameDir (core.Deps.SameDir); nil compares the
	// names.
	SameDir func(a, b string) bool
	// WorkDir is the project directory when --project is not given; empty
	// means the current directory (the browser has none: the playground
	// passes the open project's directory).
	WorkDir string
	// ReadFile opens the file a file flag names; nil means the OS
	// filesystem. The playground's bridge serves the request's files.
	ReadFile func(path string) (io.ReadCloser, error)
	// Refuse, when set, may refuse a command before it runs: it gets the
	// operation's name and whether it is read-only (the playground's
	// read-only tab refuses every write). Its error is rendered like any
	// other.
	Refuse func(op string, readOnly bool) error
	// Results, when set, receives each successful operation's data after
	// it was rendered (the playground's in-process fields, InProcessJSON).
	Results func(op string, data any)
	// Recover turns a panic in a command into the internal-error result
	// (exit 70, the envelope with --json) instead of crashing: the
	// playground's long-lived wasm instance must outlive one bad command.
	Recover bool

	// capture, set by tests, receives each operation's parsed input instead
	// of running it (the cliform round trip).
	capture func(op string, in any)
}

// SetSearch wires the project search from one SearchFS: FindProject
// is s.Find, and Home, Trust, ReadTrusted and SameDir are s's own fields,
// so the entry point names each filesystem check once.
func (o *Options) SetSearch(s core.SearchFS) {
	o.FindProject, o.Home, o.Trust, o.ReadTrusted, o.SameDir = s.Find, s.Home, s.Trusted, s.Read, s.SameDir
}

// Env is what the seam factories in Options receive.
type Env struct {
	Config config.Config
	Log    *slog.Logger
	// Progress writes a human-readable progress line to stderr, unless
	// --quiet is set.
	Progress func(format string, args ...any)
}

// SchemaOnly is a Seams for a platform (or a test) that has a schema
// seam and nothing to install.
func SchemaOnly(schema func(Env) core.SchemaDB) func(Env) (core.SchemaDB, core.Assets) {
	return func(env Env) (core.SchemaDB, core.Assets) { return schema(env), nil }
}

// seams builds the schema and install seams for env from Options.Seams,
// with the func that closes them (the SchemaDB when it is an io.Closer).
// Every front end that needs its own seams (setup, the TUI, a TUI session,
// serve) goes through it, so both always come from one source.
func (a *app) seams(env Env) (core.SchemaDB, core.Assets, func() error) {
	if a.opts.Seams == nil {
		return nil, nil, func() error { return nil }
	}
	db, as := a.opts.Seams(env)
	if c, ok := db.(io.Closer); ok {
		return db, as, c.Close
	}
	return db, as, func() error { return nil }
}

// app is the state one command tree shares. It is built per Run.
type app struct {
	opts Options
	v    *viper.Viper
	cfg  config.Config
	deps core.Deps
	// closeSeams closes the seams setup built into deps (nil before).
	closeSeams func() error
	// yesFlags confirm the operation runOp runs (confirmFlags).
	yesFlags string
	stdout   io.Writer
	stderr   io.Writer

	// global flags that are not config keys
	configFile string
	projectDir string
	dir        string              // the project directory setup resolved
	search     *core.ProjectSearch // what the project search found, when it ran
	start      string              // the directory the search started at (the current one)
	jsonFlag   bool
	quiet      bool
	verbose    bool

	// rendered is set once a result or error has been written, so Run does
	// not write a second one.
	rendered bool
}

// Run executes the CLI with args and returns the process exit code.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer, opts Options) int {
	a := newApp(opts, stdout, stderr)
	a.cfg.Output = sniffOutput(args) // until config loads
	root := newRootCmd(a)
	root.SetArgs(args)
	root.SetIn(opts.Stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)

	err := a.execute(ctx, root)
	if c := cancelled(err); c != nil {
		err = c
	}
	if a.closeSeams != nil {
		if cerr := a.closeSeams(); cerr != nil && a.deps.Log != nil {
			a.deps.Log.Warn("closing the schema database", "err", cerr)
		}
	}
	if err != nil && !a.rendered {
		a.renderError(err)
	}
	return contract.ExitCode(err)
}

// execute runs the tree; with Options.Recover a panic is an untyped error,
// which renders as an internal error and exits 70.
func (a *app) execute(ctx context.Context, root *cobra.Command) (err error) {
	if a.opts.Recover {
		defer func() {
			if p := recover(); p != nil {
				if a.deps.Log != nil {
					a.deps.Log.Debug("panic", "value", fmt.Sprint(p), "stack", string(debug.Stack()))
				}
				err = fmt.Errorf("panic: %v", p)
			}
		}()
	}
	return root.ExecuteContext(ctx)
}

func (a *app) progress(format string, args ...any) {
	if !a.quiet {
		_, _ = fmt.Fprintf(a.stderr, format+"\n", args...)
	}
}

func newApp(opts Options, stdout, stderr io.Writer) *app {
	return &app{opts: opts, v: viper.New(), stdout: stdout, stderr: stderr}
}

// globalFlagKeys maps the config keys that global flags set to the flags.
func globalFlagKeys() map[string]string {
	return map[string]string{"output": "output", "no_input": "no-input", "offline": "offline"}
}

func newRootCmd(a *app) *cobra.Command {
	root := &cobra.Command{
		Use:   "domainforge",
		Short: "Model a domain in DDD terms and generate specs from it",
		Long: "DomainForge models a domain in DDD terms, grounds it in schema.org, " +
			"and generates OpenAPI, JSON Schema, TLA+, Markdown docs and an evaluator from it.\n\n" +
			"rm and rename take any element by reference (Context.Object, R-001, Context.Object#machine/State, a meta URI, ...); " +
			"each noun's rm (machine rm, rule rm, ...) is rm narrowed to that noun.",
		Args:              usageArgs(cobra.NoArgs),
		SilenceUsage:      true,
		SilenceErrors:     true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error { return a.setup(cmd) },
		// With no subcommand: the TUI in a terminal (stdin and stdout both
		// TTYs, natively), help otherwise.
		RunE: func(cmd *cobra.Command, _ []string) error {
			if a.opts.Interactive && a.opts.StdoutTerminal {
				return openTUI(a, cmd, "")
			}
			return cmd.Help()
		},
	}
	root.SetFlagErrorFunc(flagError)
	root.SetUsageFunc(func(c *cobra.Command) error {
		_, err := fmt.Fprint(c.OutOrStderr(), usageText(c))
		return err
	})

	pf := root.PersistentFlags()
	pf.StringP("output", "o", "", "output format: text, json or yaml")
	pf.BoolVar(&a.jsonFlag, "json", false, "alias for --output json")
	pf.StringVar(&a.projectDir, "project", "", "project directory (default: current directory)")
	pf.Bool("no-input", false, "never prompt; on by default without a terminal")
	pf.Bool("offline", false, "never touch the network")
	pf.BoolVarP(&a.quiet, "quiet", "q", false, "print only results, no warnings")
	pf.BoolVarP(&a.verbose, "verbose", "v", false, "write debug logs to stderr and list everything in text output")
	pf.StringVar(&a.configFile, "config", "", "user config file (default: ~/.config/domainforge/config.yaml)")
	for key, name := range globalFlagKeys() {
		_ = a.v.BindPFlag(key, pf.Lookup(name))
	}

	addGeneratedCommands(a, root)
	addPlatformCommands(a, root)
	return root
}

// setup loads configuration and builds Deps before any command runs.
func (a *app) setup(cmd *cobra.Command) error {
	if a.jsonFlag {
		a.v.Set("output", config.OutputJSON)
	}
	dir := a.projectDir
	if dir == "" {
		dir = a.opts.WorkDir
	}
	if dir == "" {
		if wd, err := os.Getwd(); err == nil {
			dir = wd
		}
	}
	a.search = nil
	a.start = dir
	if a.projectDir == "" && a.opts.FindProject != nil && cmd.Annotations["no_discover"] != "true" {
		s := a.opts.FindProject(dir)
		a.search = &s
		if s.Dir != "" {
			dir = s.Dir
		}
	}
	a.dir = dir
	src := config.Sources{
		UserFile:    a.configFile,
		ProjectDir:  dir,
		ReadProject: a.readProject(dir),
		Interactive: a.opts.Interactive,
		NoFiles:     a.opts.NoConfigFiles,
	}
	cfg, err := config.Load(a.v, src)
	var store *configStore
	if !a.opts.NoConfigFiles {
		store = &configStore{src: src, flags: a.changedFlags(cmd)}
	}
	switch {
	case err == nil:
	case isConfigCommand(cmd) && store != nil:
		// The config commands are how a broken config file is found and
		// fixed, so they run anyway and report the error. A bad flag or
		// variable is still a usage error: only the files are forgiven.
		store.loadErr = err
		noFiles := src
		noFiles.NoFiles = true
		if cfg, err = config.Load(withFlags(store.flags), noFiles); err != nil {
			return err
		}
	default:
		return err
	}
	a.cfg = cfg
	if a.opts.Refuse != nil {
		if op := cmd.Annotations["operation"]; op != "" {
			if err := a.opts.Refuse(op, cmd.Annotations["read_only"] == "true"); err != nil {
				return err
			}
		}
	}

	level := slog.LevelError
	if a.verbose {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(a.stderr, &slog.HandlerOptions{Level: level}))
	a.deps = core.Deps{Build: a.opts.Build, IDs: a.opts.IDs, Log: log, ProjectDir: dir, RealPath: a.opts.RealPath, CheckCaps: a.opts.CheckCaps,
		Search: a.search, Home: a.opts.Home, FindProject: a.opts.FindProject, SameDir: a.opts.SameDir, CommandLine: cliform.Args}
	a.searchSeams(&a.deps, dir)
	if store != nil {
		a.deps.Config = store
	}
	if store != nil && store.loadErr != nil {
		log.Debug("configured despite a config error", "command", cmd.CommandPath(), "error", store.loadErr)
		return nil
	}
	env := Env{Config: cfg, Log: log, Progress: a.progress}
	a.deps.Schema, a.deps.Assets, a.closeSeams = a.seams(env)
	if a.opts.Projects != nil {
		a.deps.Projects = a.opts.Projects(env)
	}
	if a.opts.Imports != nil {
		a.deps.Imports = a.opts.Imports(cfg.ImportRootList())
	}
	if a.opts.OpenFiles != nil {
		a.deps.OpenFiles = a.openFiles
		a.deps.Files = sync.OnceValues(func() (core.Files, error) { return a.sessionFiles(dir) })
	}
	log.Debug("configured", "command", cmd.CommandPath(), "output", cfg.Output)
	return nil
}

// searchSeams sets the project search's trust seams on d for the
// project in dir: Trusted bound to dir (who may own what decides there),
// ReadTrusted to the search's start (it reads only what the search is
// about: a found parent's file, the not-found look one level down). Setup
// and the TUI's sessionDeps (another project: another dir) share it.
func (a *app) searchSeams(d *core.Deps, dir string) {
	if a.opts.Trust != nil {
		d.Trusted = a.opts.Trust(dir)
	}
	if a.opts.ReadTrusted != nil {
		d.ReadTrusted = a.opts.ReadTrusted(a.start)
	}
}

// readProject reads dir's domainforge.yaml for the config layer through
// the project's files, as the model loads it (config.Sources.ReadProject);
// nil where there is no project storage (config then reads the OS).
func (a *app) readProject(dir string) config.ProjectRead {
	if a.opts.OpenFiles == nil || dir == "" {
		return nil
	}
	if read := a.foundAbove(dir); read != nil {
		// The project the search found in a parent: the bytes it judged,
		// then the same checked read (never a path open).
		seed := a.search.Data
		return func() ([]byte, bool, error) {
			if seed != nil {
				data := seed
				seed = nil
				return data, true, nil
			}
			data, err := read()
			if errors.Is(err, fs.ErrNotExist) {
				return nil, false, nil
			}
			if err != nil {
				return nil, true, err
			}
			return data, true, nil
		}
	}
	return func() ([]byte, bool, error) {
		files, err := a.opts.OpenFiles(dir)
		if err != nil {
			return nil, false, nil // no directory: no project file
		}
		defer func() {
			if c, ok := files.(io.Closer); ok {
				_ = c.Close()
			}
		}()
		return config.ReadProjectFS(files)
	}
}

// foundAbove is the checked read of dir's domainforge.yaml when dir is
// the project the search found in a parent (nil otherwise): config, the
// model's load and a write's check read that file through it, so what
// the search judged is what they read, and nothing opens it by path
// (docs/project-format.md, Finding the project).
func (a *app) foundAbove(dir string) func() ([]byte, error) {
	s := a.search
	if s == nil || !s.Above || s.Dir == "" || dir != s.Dir || a.opts.ReadTrusted == nil {
		return nil
	}
	read := a.opts.ReadTrusted(a.start)
	name := filepath.Join(dir, model.ProjectFile)
	return func() ([]byte, error) { return read(name) }
}

// pin routes files' reads of domainforge.yaml through foundAbove's read
// when files are the found parent's (store.OSFiles.Pin), the first read
// returning the bytes the search judged (seed; nil starts with a read).
func (a *app) pin(files core.Files, dir string, seed []byte) core.Files {
	read := a.foundAbove(dir)
	p, ok := files.(interface {
		Pin(name string, seed []byte, read func() ([]byte, error))
	})
	if read == nil || !ok {
		return files
	}
	p.Pin(model.ProjectFile, seed, read)
	return files
}

// noteFound writes the found-project note (a progress line) when the
// project search found the project above the current directory.
func (a *app) noteFound() {
	s := a.search
	if s == nil || !s.Above {
		return
	}
	from := s.Start
	if a.opts.RealPath != nil {
		from = a.opts.RealPath(from)
	}
	rel, err := filepath.Rel(from, s.Dir)
	if err != nil {
		rel = s.Dir
	}
	a.progress("using the project in %s (found above the current directory)", filepath.ToSlash(rel))
}

// sessionFiles is core.Deps.Files: the project's files, with the found
// parent's domainforge.yaml pinned to the bytes the search judged.
func (a *app) sessionFiles(dir string) (core.Files, error) {
	a.noteFound()
	files, err := a.projectFiles(dir)
	if err != nil {
		return nil, err
	}
	var seed []byte
	if a.search != nil {
		seed = a.search.Data
	}
	return a.pin(files, dir, seed), nil
}

// projectFiles opens the project directory for core.Deps.Files.
func (a *app) projectFiles(dir string) (core.Files, error) {
	if err := linkedDotDot(dir); err != nil {
		return nil, err
	}
	files, err := a.opts.OpenFiles(dir)
	var ce *contract.Error
	if errors.As(err, &ce) {
		// The backend said what is wrong (the browser's: too large,
		// unreadable, not found): keep it.
		return nil, ce
	}
	if err != nil {
		if lerr := linkedMissing(dir); lerr != nil {
			return nil, lerr
		}
		// The directory itself is missing or unreadable: init would not
		// help, so there is no hint.
		return nil, contract.Fail(contract.ExitNotFound, model.CodeProjectNotFound,
			"cannot open project directory "+dir+": "+err.Error(), "")
	}
	return files, nil
}

// openFiles is core.Deps.OpenFiles: the files of dir, made first with
// create; the directories made are removed again on a failed write
// (madeFiles, core.DirMaker).
func (a *app) openFiles(dir string, create bool) (core.Files, error) {
	if err := linkedDotDot(dir); err != nil {
		return nil, err
	}
	if !create || a.opts.MakeDir == nil {
		files, err := a.opts.OpenFiles(dir)
		if err != nil {
			if lerr := linkedMissing(dir); lerr != nil {
				return nil, lerr
			}
			return files, err
		}
		return a.pin(files, dir, nil), nil
	}
	abs, made, err := makeDir(a.opts.MakeDir, dir)
	if err != nil {
		return nil, fmt.Errorf("make the directory: %w", err)
	}
	files, err := a.opts.OpenFiles(abs) // the path it made, not dir again
	if err != nil {
		removeMade(made)
		return nil, err
	}
	return madeFiles{Files: files, made: made}, nil
}

// linkedDotDot refuses a directory whose ".." would leave a symbolic link
// (resolveDir): the OS would open what the name does not say.
func linkedDotDot(dir string) error {
	if !hasDotDot(dir) {
		return nil
	}
	if _, err := resolveDir(dir); isLinked(err) {
		return err
	}
	return nil
}

// usageArgs makes an argument validator's errors usage errors (exit 2).
func usageArgs(v cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := v(cmd, args); err != nil {
			return argsError(cmd, args, err)
		}
		return nil
	}
}

// group returns the command at path under root, creating any missing group
// commands. Generated code uses it to place operations in the noun tree.
func group(root *cobra.Command, path ...string) *cobra.Command {
	cur := root
	for _, name := range path {
		var next *cobra.Command
		for _, c := range cur.Commands() {
			if c.Name() == name {
				next = c
				break
			}
		}
		if next == nil {
			next = &cobra.Command{
				Use:   name,
				Short: groupSummary(name),
				// An unknown verb is a usage error, not a silent help screen.
				Args: usageArgs(cobra.NoArgs),
				RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
			}
			cur.AddCommand(next)
		}
		cur = next
	}
	return cur
}

// withFlags is a fresh Viper with the command line's config keys set.
func withFlags(flags map[string]string) *viper.Viper {
	v := viper.New()
	for k, val := range flags {
		v.Set(k, val)
	}
	return v
}
