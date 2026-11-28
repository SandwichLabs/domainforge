package main

import (
	"context"
	"io"
	"os/exec"
	"slices"
	"strings"
)

// scopeProjects: the projects (directories of the work directory) each
// TLA_SCOPE checks. G is the generated modules, H the hand-written specs.
var scopeProjects = map[string][]string{
	"all":    {"checkout", "hostile", "condo", "effects", "locks", "locks3", "differential", "spec", "specs"},
	"G":      {"checkout", "hostile", "condo", "effects", "locks", "locks3", "differential", "spec"},
	"H":      {"specs"},
	"H-opfs": {"specs"},
	"H-rest": {"specs"},
}

// hOpfs is the .cfg H-opfs checks: OpfsProjects' base model, the largest
// state space (14 whole-space runs, about two thirds of H's time). H-rest
// checks every other .cfg of docs/specs, so a new one is never in
// neither. The two halves keep each run TLC against the Go checker
// (TLA_CHECKER=both) within one gate's limit (scripts/gate.sh's
// tla-h-opfs and tla-h-rest).
const hOpfs = "OpfsProjects.cfg"

// inScope reports whether a run's key (project/module[.variant].cfg, then
// what follows, as the expect file and the job list have it) is in the
// scope: G is every project but specs, H all of specs, H-opfs the .cfg
// hOpfs and H-rest the others.
func inScope(key, scope string) bool {
	specs := strings.HasPrefix(key, "specs/")
	switch scope {
	case "all":
		return true
	case "G":
		return !specs
	case "H":
		return specs
	}
	cfg, _, _ := strings.Cut(strings.TrimPrefix(key, "specs/"), " ")
	return specs && (cfg == hOpfs) == (scope == "H-opfs")
}

// hPaths: what the hand-written specs model (the files they cite: the
// OPFS protocol, the page's and the TUI's session switch), the specs
// themselves, the Go checker and this tool with its wrapper, expect file
// and self-test. A path ending in / is a directory.
var hPaths = []string{
	"docs/specs/", "internal/tlacheck/", "tools/tlacheck/", "tools/tlarun/",
	"web/worker.js", "web/worker-lock.js", "web/opfs.js", "web/session.js", "web/app.js", "web/projects.js", "web/disk.js",
	"internal/tui/model.go", "internal/tui/data.go", "internal/tui/input.go", "internal/tui/projects.go", "internal/tui/session.go",
	"scripts/tla-check.sh", "scripts/tla-expect.txt", "scripts/testdata/tla/",
}

// resolveAuto is TLA_SCOPE=auto: G, or all when the change against base
// (its merge base with HEAD, against the working tree, untracked files
// included) touches a path of hPaths, or when the base cannot be read. It
// says why on stderr.
func resolveAuto(ctx context.Context, root, base string, stderr io.Writer) string {
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = root
		out, err := cmd.Output()
		return string(out), err
	}
	mb, err := git("merge-base", base, "HEAD")
	if err != nil {
		say(stderr, "TLA_SCOPE=auto: cannot find the merge base of %s and HEAD: all", base)
		return "all"
	}
	diff, err := git("diff", "--name-only", strings.TrimSpace(mb), "--")
	if err != nil {
		say(stderr, "TLA_SCOPE=auto: cannot diff against %s: all", base)
		return "all"
	}
	others, err := git("ls-files", "--others", "--exclude-standard")
	if err != nil {
		say(stderr, "TLA_SCOPE=auto: cannot diff against %s: all", base)
		return "all"
	}
	var hit []string
	for _, f := range strings.Split(diff+others, "\n") {
		if f == "" {
			continue
		}
		for _, h := range hPaths {
			if strings.HasSuffix(h, "/") && strings.HasPrefix(f, h) || f == h {
				hit = append(hit, f)
			}
		}
	}
	slices.Sort(hit)
	hit = slices.Compact(hit)
	if len(hit) == 0 {
		say(stderr, "TLA_SCOPE=auto: G only, the change against %s touches nothing H models", base)
		return "G"
	}
	say(stderr, "TLA_SCOPE=auto: H runs too, the change against %s touches %s ", base, strings.Join(hit[:min(3, len(hit))], " "))
	return "all"
}
