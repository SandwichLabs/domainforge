// Command tlarun is `task tla:check` (docs/tla-checking.md, `task
// tla:check` and the checker seam): it generates TLA+ for the checkout
// example (tla enabled, decimal_scale 2; byte for byte the Go golden), the
// hostile, condo, effects and locks fixtures (internal/gen/testdata/tla)
// and spec/, in temporary projects, copies the differential module and the
// hand-written specs (docs/specs), then runs every INVARIANT and PROPERTY
// of every .cfg alone, through TLC (an exec of java with an argv, never a
// shell), the Go checker (tools/tlacheck, or TLA_GO_CHECKER) or both, and
// compares what the runs report with scripts/tla-expect.txt, verdicts and
// counts, in the file's order whatever order the runs end in:
//
//   - a parse error, a false ASSUME, a run that explores no state or
//     neither reports its check violated nor finishes its state space, or
//     any TLC error other than a violated invariant or property fails;
//   - every check is listed as "violated" or "holds" with its
//     distinct-state count (and a violated invariant's trace length), and
//     must be exactly that.
//
// Usage: tlarun [-root DIR] [--resolve-scope] [path/to/domainforge]
// (default DIR/dist/domainforge; DIR, the repository, defaults to the
// nearest directory above the working one holding scripts/tla-expect.txt).
// scripts/tla-check.sh builds it into dist/ and runs it with -root;
// `task tla:check`, scripts/gate.sh and CI call that script.
//
// The interface is the environment:
//
//	TLA_CHECKER=tlc|go|both    the checker (default tlc, the oracle)
//	TLA_SCOPE=all|G|H|auto     the modules (H-opfs and H-rest: H in two
//	                           halves, scope.go); auto is G, plus H when the
//	                           change against TLA_BASE (default
//	                           origin/main) touches what H models (hPaths)
//	TLA_JOBS, TLA_XMX          the pool (default half the cores, capped by
//	                           the memory TLA_JOBS JVMs of TLA_XMX need)
//	TLA_GO_WORKERS             the Go checker's -workers (default auto)
//	TLA_GO_CHECKER             a command taking tlacheck's arguments
//	TLA_ACTUAL=FILE            what the runs found, in the file's format
//	TLA_UPDATE=1               rewrite scripts/tla-expect.txt in place to
//	                           what the runs found, comments kept, when
//	                           no run failed (update.go; task tla:update)
//	TLA_REASONS=FILE           the reasons TLA_UPDATE needs for a new,
//	                           gone or flipped check ("CFG NAME  # why")
//	TLA_TIMES=1                print every run's time (TLC's and the Go
//	                           checker's), slowest first, on stderr
//	TLA2TOOLS_JAR              the jar's path; by default the shared cache,
//	                           <user cache dir>/domainforge-tla/<sha256>/,
//	                           seeded from data/tla/tla2tools.jar when that
//	                           has the pinned SHA-256, else downloaded from
//	                           this repository's release tools-v1 (jar.go;
//	                           GH_TOKEN, GITHUB_TOKEN or gh's login)
//
// Exit codes: 0 every run as listed (or java missing under tlc: skipped),
// 1 a failure, 2 a bad setting, 130 interrupted.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Getenv, exec.LookPath, os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// say prints one of the tool's messages, each prefixed "tla:check: "
// (scripts/gate.sh's note greps for it).
func say(w io.Writer, format string, args ...any) {
	fmt.Fprintf(w, "tla:check: "+format+"\n", args...)
}

// parseArgs reads [-root DIR] [--resolve-scope] [BIN], in any order, and
// makes root and bin absolute (a relative BIN is the caller's).
func parseArgs(args []string) (root, bin string, resolveOnly bool, err error) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--resolve-scope":
			resolveOnly = true
		case a == "-root" || a == "--root":
			if i+1 >= len(args) {
				return "", "", false, fmt.Errorf("-root needs a directory")
			}
			i++
			root = args[i]
		case strings.HasPrefix(a, "-") && a != "-":
			return "", "", false, fmt.Errorf("usage: tla-check.sh [--resolve-scope] [path/to/domainforge], not %s", a)
		case bin == "":
			bin = a
		default:
			return "", "", false, fmt.Errorf("usage: tla-check.sh [--resolve-scope] [path/to/domainforge]")
		}
	}
	if root == "" {
		if root, err = findRoot(); err != nil {
			return "", "", false, err
		}
	}
	if root, err = filepath.Abs(root); err != nil {
		return "", "", false, err
	}
	if bin == "" {
		bin = filepath.Join(root, "dist", "domainforge")
	}
	bin, err = filepath.Abs(bin)
	return root, bin, resolveOnly, err
}

// run is the command: getenv reads the TLA_* settings, lookPath finds java.
func run(ctx context.Context, args []string, getenv func(string) string, lookPath func(string) (string, error), stdout, stderr io.Writer) int {
	root, bin, resolveOnly, err := parseArgs(args)
	if err != nil {
		say(stderr, "%v", err)
		return 2
	}

	checker := or(getenv("TLA_CHECKER"), "tlc")
	switch checker {
	case "tlc", "go", "both":
	default:
		say(stderr, "TLA_CHECKER is tlc, go or both, not %s", checker)
		return 2
	}
	scope := or(getenv("TLA_SCOPE"), "all")
	if resolveOnly {
		scope = "auto"
	}
	if scope == "auto" {
		scope = resolveAuto(ctx, root, or(getenv("TLA_BASE"), "origin/main"), stderr)
		if resolveOnly {
			fmt.Fprintln(stdout, scope)
			return 0
		}
	}
	projects, ok := scopeProjects[scope]
	if !ok {
		say(stderr, "TLA_SCOPE is all, G, H, H-opfs, H-rest or auto, not %s", scope)
		return 2
	}

	java := []string{"java"}
	if checker != "go" {
		if _, err := lookPath(java[0]); err != nil {
			if checker == "tlc" {
				fmt.Fprintln(stdout, "tla:check: skipped: java is not installed (TLC needs Java 11 or later)")
				return 0
			}
			say(stderr, "TLA_CHECKER=both needs java (TLC needs Java 11 or later)")
			return 1
		}
	}

	xmx := or(getenv("TLA_XMX"), "1g")
	xmxMiB, ok := parseXmx(xmx)
	if !ok {
		say(stderr, "TLA_XMX is a size in m or g (as java's -Xmx), not %s", xmx)
		return 2
	}
	jobs, ok := poolSize(getenv("TLA_JOBS"), checker, xmxMiB)
	if !ok {
		say(stderr, "TLA_JOBS is a positive number, not %s", getenv("TLA_JOBS"))
		return 2
	}

	var jar string
	if checker != "go" {
		cache, err := jarCache(getenv, jarSHA256)
		if err == nil {
			jar, err = resolveJar(ctx, jarSHA256, getenv("TLA2TOOLS_JAR"), cache, root, defaultJarSource(getenv), stdout)
		}
		if err != nil {
			say(stderr, "%v", err)
			return exitFor(ctx, 1)
		}
	}

	work, err := os.MkdirTemp("", "tla-check-")
	if err != nil {
		say(stderr, "cannot make the work directory: %v", err)
		return 1
	}
	defer os.RemoveAll(work)

	r := &runner{
		root:      root,
		expect:    filepath.Join(root, "scripts", "tla-expect.txt"),
		jar:       jar,
		checker:   checker,
		scope:     scope,
		pool:      jobs,
		xmx:       xmx,
		goWorkers: or(getenv("TLA_GO_WORKERS"), "auto"),
		java:      java,
		work:      work,
		env:       childEnv(os.Environ(), work),
		actual:    getenv("TLA_ACTUAL"),
		updating:  getenv("TLA_UPDATE") == "1",
		reasons:   getenv("TLA_REASONS"),
		times:     getenv("TLA_TIMES") == "1",
		timeout:   runTimeout,
		stderr:    stderr,
	}
	if c := getenv("TLA_GO_CHECKER"); c != "" {
		r.goCheck = strings.Fields(c)
	} else if checker != "tlc" {
		exe := filepath.Join(work, "tlacheck")
		if out, err := r.command(ctx, root, "go", "build", "-o", exe, "./tools/tlacheck").CombinedOutput(); err != nil {
			say(stderr, "cannot build tools/tlacheck:")
			_, _ = stderr.Write(out)
			return exitFor(ctx, 1)
		}
		r.goCheck = []string{exe}
	}
	if err := r.prepare(ctx, bin); err != nil {
		return exitFor(ctx, 1)
	}
	if !r.selfTest(ctx) {
		return exitFor(ctx, 1)
	}
	code := r.checkAll(ctx, projects, stdout)
	return exitFor(ctx, code)
}

// exitFor is 130 once the run was interrupted, whatever failed since.
func exitFor(ctx context.Context, code int) int {
	if ctx.Err() != nil {
		return 130
	}
	return code
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// findRoot is the nearest directory at or above the working one holding
// scripts/tla-expect.txt.
func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "scripts", "tla-expect.txt")); err == nil {
			return dir, nil
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", fmt.Errorf("no scripts/tla-expect.txt at or above the working directory (pass -root)")
		}
		dir = up
	}
}

// childEnv is the environment of every command the tool runs: the
// configuration and data directories in the work directory, and no
// DOMAINFORGE_* setting of the caller's.
func childEnv(environ []string, work string) []string {
	env := make([]string, 0, len(environ)+2)
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "DOMAINFORGE_") || k == "XDG_CONFIG_HOME" || k == "XDG_DATA_HOME" || k == "TLA_RUN_LABEL" {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "XDG_CONFIG_HOME="+filepath.Join(work, "config"), "XDG_DATA_HOME="+filepath.Join(work, "data"))
}
