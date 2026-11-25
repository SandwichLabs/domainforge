package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/SandwichLabs/domainforge/internal/diff"
)

// tla2tools.jar of the TLA+ v1.8.0 release (TLC2 2026.11.19, rev bc1b506).
const (
	jarURL    = "https://github.com/tlaplus/tlaplus/releases/download/v1.8.0/tla2tools.jar"
	jarSHA256 = "fdffef247f563ef6edbfd44958d2a82db79e7564e07cb673262d896353fa6713"
)

// runTimeout caps every checker run and every generation step, as the
// shell script's `timeout 600`.
const runTimeout = 600 * time.Second

// command is an exec of name with an argv (never a shell) in dir, with
// the children's environment, killed when ctx ends.
func (r *runner) command(ctx context.Context, dir, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = slices.Clip(r.env)
	if name == "go" {
		cmd.Env = append(cmd.Env, "CGO_ENABLED=0")
	}
	cmd.WaitDelay = 5 * time.Second
	return cmd
}

// ensureJar checks the jar against its pinned SHA-256 and downloads it
// when it is missing or differs.
func ensureJar(ctx context.Context, jar string, stdout io.Writer) error {
	if sum, err := fileSHA256(jar); err == nil && sum == jarSHA256 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(jar), 0o755); err != nil {
		return fmt.Errorf("cannot download tla2tools.jar: %w", err)
	}
	fmt.Fprintf(stdout, "tla:check: downloading %s\n", jarURL)
	tmp, err := os.CreateTemp(filepath.Dir(jar), "tla2tools.")
	if err != nil {
		return fmt.Errorf("cannot download tla2tools.jar: %w", err)
	}
	defer os.Remove(tmp.Name())
	var got error
	for range 4 {
		if got = download(ctx, tmp); got == nil {
			break
		}
		if ctx.Err() != nil {
			break
		}
	}
	if err := tmp.Close(); got == nil {
		got = err
	}
	if got != nil {
		return fmt.Errorf("cannot download tla2tools.jar")
	}
	if sum, err := fileSHA256(tmp.Name()); err != nil || sum != jarSHA256 {
		return fmt.Errorf("tla2tools.jar does not have the pinned SHA-256 %s", jarSHA256)
	}
	return os.Rename(tmp.Name(), jar)
}

func download(ctx context.Context, f *os.File) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jarURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", jarURL, resp.Status)
	}
	// The jar is about 6 MiB: 64 MiB is a cap, not a guess.
	_, err = io.Copy(f, io.LimitReader(resp.Body, 64<<20))
	return err
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// parseXmx reads TLA_XMX (a size in m or g, as java's -Xmx) as MiB.
func parseXmx(s string) (int, bool) {
	if len(s) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(s[:len(s)-1])
	if err != nil || n < 0 {
		return 0, false
	}
	switch s[len(s)-1] {
	case 'g', 'G':
		return n * 1024, true
	case 'm', 'M':
		return n, true
	}
	return 0, false
}

// poolSize is TLA_JOBS, or half the cores capped (but for the Go checker
// alone) by the memory that many JVMs of xmx MiB heap, plus about 512 MiB
// off-heap and JVM overhead each, need of what is available.
func poolSize(env, checker string, xmxMiB int) (int, bool) {
	if env != "" {
		n, err := strconv.Atoi(env)
		if err != nil || n < 1 || strings.TrimLeft(env, "0123456789") != "" {
			return 0, false
		}
		return n, true
	}
	jobs := max(runtime.NumCPU()/2, 1)
	if checker != "go" {
		if avail, ok := memAvailableMiB(); ok {
			jobs = min(jobs, max(avail/(xmxMiB+512), 1))
		}
	}
	return jobs, true
}

func memAvailableMiB() (int, bool) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, false
	}
	for line := range strings.Lines(string(data)) {
		if rest, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			kb, err := strconv.Atoi(strings.TrimSuffix(strings.TrimSpace(rest), " kB"))
			if err != nil {
				return 0, false
			}
			return kb / 1024, true
		}
	}
	return 0, false
}

// prepare writes the projects into the work directory: the checkout
// example (which must generate the Go golden), the fixtures, spec/, the
// differential module and docs/specs. A failure is reported on stderr.
func (r *runner) prepare(ctx context.Context, bin string) error {
	w := func(p string) string { return filepath.Join(r.work, p) }
	src := func(p string) string { return filepath.Join(r.root, filepath.FromSlash(p)) }
	type step struct {
		dir  string
		args []string
	}
	run := func(steps ...step) error {
		for _, s := range steps {
			sctx, cancel := context.WithTimeout(ctx, r.timeout)
			out, err := r.command(sctx, r.root, bin, append([]string{"--project", s.dir}, s.args...)...).CombinedOutput()
			cancel()
			if err != nil {
				say(r.stderr, "failed: domainforge --project %s %s", s.dir, strings.Join(s.args, " "))
				_, _ = r.stderr.Write(out)
				return err
			}
		}
		return nil
	}
	fixture := func(name, project, ns, yaml string, extra ...step) error {
		if err := os.Mkdir(w(name), 0o755); err != nil {
			say(r.stderr, "%v", err)
			return err
		}
		steps := []step{
			{w(name), []string{"init", project, "--namespace", ns}},
			{w(name), []string{"apply", "-f", src("internal/gen/testdata/tla/" + yaml)}},
		}
		return run(append(steps, extra...)...)
	}

	// The checkout example with tla enabled (it is off in the example), its
	// decimals in cents: the output must be the Go golden byte for byte.
	if err := copyTree(src("examples/checkout"), w("checkout")); err != nil {
		say(r.stderr, "%v", err)
		return err
	}
	if err := run(
		step{w("checkout"), []string{"gen", "enable", "tla"}},
		step{w("checkout"), []string{"gen", "set", "tla", "decimal_scale", "2"}},
		step{w("checkout"), []string{"gen", "all"}},
	); err != nil {
		return err
	}
	if d, err := diffTrees(src("internal/gen/testdata/tla/checkout"), w("checkout/gen/tla")); err != nil || d != "" {
		say(r.stderr, "the checkout example's TLA+ is not internal/gen/testdata/tla/checkout (go test ./internal/gen -update):")
		if err != nil {
			fmt.Fprintln(r.stderr, err)
		}
		_, _ = io.WriteString(r.stderr, d)
		return fmt.Errorf("golden")
	}
	// The hostile fixture; the pilot's wide aggregate (condo.yaml, issue
	// #59); the effects fixture; the locks fixtures at runs 2 and 3
	// (docs/generation.md, Locks in several runs).
	for _, f := range []struct {
		name, project, ns, yaml string
		extra                   [][]string
	}{
		{"hostile", "Hostile", "com.example.hostile", "hostile.yaml", [][]string{{"gen", "enable", "tla"}, {"gen", "set", "tla", "decimal_scale", "1"}, {"gen", "tla"}}},
		{"condo", "Condo", "com.example.condo", "condo.yaml", [][]string{{"gen", "enable", "tla"}, {"gen", "tla"}}},
		{"effects", "Fx", "com.example.fx", "effects.yaml", [][]string{{"gen", "tla"}}},
		{"locks", "Lk", "com.example.lk", "locks.yaml", [][]string{{"gen", "set", "tla", "runs", "2"}, {"gen", "tla"}}},
		{"locks3", "Lk3", "com.example.lk3", "locks3.yaml", [][]string{{"gen", "set", "tla", "runs", "3"}, {"gen", "tla"}}},
	} {
		var extra []step
		for _, a := range f.extra {
			extra = append(extra, step{w(f.name), a})
		}
		if err := fixture(f.name, f.project, f.ns, f.yaml, extra...); err != nil {
			return err
		}
	}
	// spec/, generated in a copy at runs 2 (REQ-039 G3; gen: is no part of
	// the export round trip spec/ keeps, and spec/ commits no output).
	if err := copyTree(src("spec"), w("spec")); err != nil {
		say(r.stderr, "%v", err)
		return err
	}
	if err := run(
		step{w("spec"), []string{"gen", "set", "tla", "runs", "2"}},
		step{w("spec"), []string{"gen", "tla"}},
	); err != nil {
		return err
	}
	// docs/specs/, the hand-written specs, and the differential module
	// (CEL's own results as ASSUMEs; written by a Go test, not regenerated).
	for _, c := range []struct{ dst, glob string }{
		{"specs/gen/tla", "docs/specs/*.tla"},
		{"specs/gen/tla", "docs/specs/*.cfg"},
		{"differential/gen/tla", "internal/gen/testdata/tla/differential/*"},
	} {
		if err := copyGlob(src(c.glob), w(c.dst)); err != nil {
			say(r.stderr, "%v", err)
			return err
		}
	}
	return nil
}

// copyTree copies src to dst: directories, regular files, and links as
// links (never followed).
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(to, 0o755)
		case d.Type()&fs.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(target, to)
		case d.Type().IsRegular():
			return copyFile(p, to)
		}
		return nil
	})
}

// copyGlob copies the regular files pattern matches into the directory
// dst, made if missing.
func copyGlob(pattern, dst string) error {
	files, err := filepath.Glob(pattern)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		if fi, err := os.Lstat(f); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if err := copyFile(f, filepath.Join(dst, filepath.Base(f))); err != nil {
			return err
		}
	}
	return nil
}

// copyFile copies a regular file to a new path (O_EXCL: never over a
// file or through a link).
func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fi.Mode().Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// diffTrees compares two directories as diff -r does: "" when they hold
// the same files with the same bytes, else what differs.
func diffTrees(a, b string) (string, error) {
	files := func(root string) (map[string][]byte, error) {
		m := map[string][]byte{}
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(p)
			m[filepath.ToSlash(rel)] = data
			return err
		})
		return m, err
	}
	fa, err := files(a)
	if err != nil {
		return "", err
	}
	fb, err := files(b)
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(fa)+len(fb))
	for n := range fa {
		names = append(names, n)
	}
	for n := range fb {
		if _, ok := fa[n]; !ok {
			names = append(names, n)
		}
	}
	slices.Sort(names)
	var out bytes.Buffer
	for _, n := range names {
		da, inA := fa[n]
		db, inB := fb[n]
		switch {
		case !inB:
			fmt.Fprintf(&out, "Only in %s: %s\n", a, n)
		case !inA:
			fmt.Fprintf(&out, "Only in %s: %s\n", b, n)
		case !bytes.Equal(da, db):
			out.WriteString(diff.Compute(filepath.Join(a, n), filepath.Join(b, n), da, db).Unified())
		}
	}
	return out.String(), nil
}
