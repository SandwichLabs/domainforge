package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The update mode (TLA_UPDATE=1, `task tla:update`): after a run with no
// failure, scripts/tla-expect.txt is rewritten in place to what the runs
// found, every comment, blank line and line order kept:
//
//   - a line whose numbers moved (same check, same verdict) is rewritten
//     where it stands, its "# reason" kept;
//   - a check that is new, gone, or whose verdict flipped needs a reason:
//     TLA_REASONS=FILE lists one per line as "PROJECT/FILE.cfg NAME  #
//     reason" (NAME "-" for a .cfg with no check). A new line or a flip
//     takes it as its comment (a new line goes after the last line of its
//     .cfg, else of its project, else at the end); a gone line is dropped.
//     Without a reason for each, or with a reason no change uses, nothing
//     is written;
//   - under TLA_CHECKER=go a violated invariant's states= stays as listed
//     (the Go checker's partial count is not TLC's), and a new or flipped
//     violated invariant is refused: run it under tlc or both;
//   - with a scope (TLA_SCOPE=G|H) only the scope's lines are touched.

// expectLine is a line of the expect file: the check line's key (its
// .cfg and check name) and data (blanks made one, comment left out), and
// its comment with the blanks before it; key is "" for a comment or blank.
type expectLine struct {
	raw, key, data, comment string
}

var expectCommentAt = regexp.MustCompile(`[[:space:]]*#.*$`)

func parseExpectLine(raw string) expectLine {
	if expectSkip.MatchString(raw) {
		return expectLine{raw: raw}
	}
	l := expectLine{raw: raw, comment: expectCommentAt.FindString(raw)}
	l.data = strings.TrimSpace(expectBlanks.ReplaceAllString(strings.TrimSuffix(raw, l.comment), " "))
	l.key = checkKey(l.data)
	return l
}

// checkKey is "PROJECT/FILE.cfg NAME" of a result line.
func checkKey(data string) string {
	f := strings.Fields(data)
	if len(f) < 3 {
		return data
	}
	return f[0] + " " + f[2]
}

func verdictOf(data string) string {
	if f := strings.Fields(data); len(f) > 1 {
		return f[1]
	}
	return ""
}

func inScope(key, scope string) bool {
	return scope == "all" || strings.HasPrefix(key, "specs/") == (scope == "H")
}

var statesField = regexp.MustCompile(`states=(\S+)`)

// isViolatedInvariant: only an invariant's line has a depth=.
func isViolatedInvariant(data string) bool {
	return verdictOf(data) == "violated" && strings.Contains(data, " depth=")
}

// readReasons reads TLA_REASONS: key → reason.
func readReasons(path string) (map[string]string, error) {
	reasons := map[string]string{}
	if path == "" {
		return reasons, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("TLA_REASONS: %w", err)
	}
	for i, raw := range lines(data) {
		if expectSkip.MatchString(raw) {
			continue
		}
		key, reason, ok := strings.Cut(raw, "#")
		f := strings.Fields(key)
		reason = strings.TrimSpace(reason)
		if !ok || len(f) != 2 || reason == "" {
			return nil, fmt.Errorf("TLA_REASONS line %d is \"PROJECT/FILE.cfg NAME  # reason\", not %q", i+1, raw)
		}
		reasons[f[0]+" "+f[1]] = reason
	}
	return reasons, nil
}

// planner is one planUpdate: the reasons given, those used and the
// changes refused.
type planner struct {
	checker  string
	reasons  map[string]string
	used     map[string]bool
	problems []string
}

// reason is key's reason, or a problem naming what changed.
func (p *planner) reason(key, what string) (string, bool) {
	r, ok := p.reasons[key]
	if !ok {
		p.problems = append(p.problems, fmt.Sprintf("%s: %s (a reason in TLA_REASONS: %s  # why)", key, what, key))
		return "", false
	}
	p.used[key] = true
	return r, true
}

// goRefuses a new or flipped violated invariant under the Go checker.
func (p *planner) goRefuses(key, data string) bool {
	if p.checker == "go" && isViolatedInvariant(data) {
		p.problems = append(p.problems, fmt.Sprintf("%s: %s: a violated invariant's states= is TLC's (run under TLA_CHECKER=tlc or both)", key, data))
		return true
	}
	return false
}

// line is what listed line l becomes when the runs found a (found: ok):
// itself, a rewrite, or nothing (gone).
func (p *planner) line(l expectLine, a string, found bool) []string {
	switch {
	case !found:
		if _, ok := p.reason(l.key, "listed as "+l.data+", no run found it"); ok {
			return nil
		}
	case verdictOf(a) != verdictOf(l.data):
		if p.goRefuses(l.key, a) {
			break
		}
		if r, ok := p.reason(l.key, "listed as "+l.data+", found "+a); ok {
			return []string{a + "  # " + r}
		}
	case p.checker == "go" && orderFree(a) == orderFree(l.data), a == l.data:
	default:
		if m := statesField.FindStringSubmatch(l.data); m != nil && p.checker == "go" && isViolatedInvariant(a) {
			a = statesField.ReplaceAllLiteralString(a, "states="+m[1])
		}
		return []string{a + l.comment}
	}
	return []string{l.raw}
}

// planUpdate is the expect file's new content from what the runs found
// (actual, in scope), or the changes that need a reason it was not given.
func planUpdate(data []byte, actual []string, scope, checker string, reasons map[string]string) (string, []string) {
	p := &planner{checker: checker, reasons: reasons, used: map[string]bool{}}
	found := map[string]string{}
	for _, a := range actual {
		found[checkKey(a)] = a
	}
	raws := lines(data)
	parsed := make([]expectLine, len(raws))
	listed := map[string]bool{}
	out := make([][]string, len(raws)) // what each line becomes (none: dropped)
	for i, raw := range raws {
		l := parseExpectLine(raw)
		parsed[i], out[i] = l, []string{raw}
		if l.key == "" || !inScope(l.key, scope) {
			continue
		}
		listed[l.key] = true
		a, ok := found[l.key]
		out[i] = p.line(l, a, ok)
	}

	// New checks, after the last line of their .cfg, else of their
	// project, else at the end (actual is sorted, so in order).
	for _, a := range actual {
		key := checkKey(a)
		if listed[key] || p.goRefuses(key, a) {
			continue
		}
		r, ok := p.reason(key, "found "+a+", not listed")
		if !ok {
			continue
		}
		at := anchor(parsed, strings.Fields(a)[0])
		if at < 0 {
			out = append(out, nil)
			at = len(out) - 1
		}
		out[at] = append(out[at], a+"  # "+r)
	}
	for key := range reasons {
		if !p.used[key] {
			p.problems = append(p.problems, fmt.Sprintf("%s: a reason in TLA_REASONS that no change needs", key))
		}
	}
	if len(p.problems) > 0 {
		slices.Sort(p.problems)
		return "", p.problems
	}
	var all []string
	for _, ls := range out {
		all = append(all, ls...)
	}
	return joinLines(all), nil
}

// anchor is the line a new check of cfg goes after: the last of its .cfg,
// else of its project, else the file's last (-1 for an empty file).
func anchor(ls []expectLine, cfg string) int {
	project, _, _ := strings.Cut(cfg, "/")
	if j := lastIndex(ls, cfg+" "); j >= 0 {
		return j
	}
	if j := lastIndex(ls, project+"/"); j >= 0 {
		return j
	}
	return len(ls) - 1
}

// lastIndex is the last check line whose key starts with prefix, or -1.
func lastIndex(ls []expectLine, prefix string) int {
	for i := len(ls) - 1; i >= 0; i-- {
		if ls[i].key != "" && strings.HasPrefix(ls[i].key, prefix) {
			return i
		}
	}
	return -1
}

// update rewrites the expect file to what the runs found (planUpdate), or
// writes nothing when a run failed (ok false) or a change needs a reason
// it was not given, and lists those.
func (r *runner) update(actual []string, ok bool, stdout io.Writer) int {
	if !ok {
		say(r.stderr, "scripts/tla-expect.txt not updated: a run failed (above)")
		return 1
	}
	data, err := os.ReadFile(r.expect)
	if err != nil {
		say(r.stderr, "%v", err)
		return 1
	}
	reasons, err := readReasons(r.reasons)
	if err != nil {
		say(r.stderr, "%v", err)
		return 2
	}
	next, problems := planUpdate(data, actual, r.scope, r.checker, reasons)
	if problems != nil {
		say(r.stderr, "scripts/tla-expect.txt not updated: %d changes need a reason (docs/tla-checking.md, Updating the expect file):", len(problems))
		for _, p := range problems {
			fmt.Fprintln(r.stderr, "  "+p)
		}
		return 1
	}
	if next == string(data) {
		fmt.Fprintln(stdout, "tla:check: scripts/tla-expect.txt is already what the runs found")
		return 0
	}
	tmp, err := os.CreateTemp(filepath.Dir(r.expect), ".tla-expect-*")
	if err == nil {
		_, err = tmp.WriteString(next)
		if cerr := tmp.Close(); err == nil {
			err = cerr
		}
		if err == nil {
			err = os.Rename(tmp.Name(), r.expect)
		}
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}
	if err != nil {
		say(r.stderr, "cannot write scripts/tla-expect.txt: %v", err)
		return 1
	}
	fmt.Fprintln(stdout, "tla:check: scripts/tla-expect.txt updated to what the runs found (review the diff)")
	return 0
}
