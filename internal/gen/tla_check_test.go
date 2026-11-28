package gen

import (
	"bufio"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/tlacheck"
)

// tlaProjects are the generated modules scripts/tla-check.sh checks (scope
// G of issue #50), by project: file name to contents.
func tlaProjects(t *testing.T) map[string]map[string][]byte {
	t.Helper()
	out := map[string]map[string][]byte{}
	fromDir := func(dir string) map[string][]byte {
		files := map[string][]byte{}
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		for _, e := range entries {
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			require.NoError(t, err)
			files[e.Name()] = data
		}
		return files
	}
	fromGen := func(o *Output) map[string][]byte {
		files := map[string][]byte{}
		for _, f := range o.Files {
			if f.Target == TargetTLA {
				files[filepath.Base(f.Path)] = f.Data
			}
		}
		return files
	}
	out["checkout"] = fromDir(filepath.Join("testdata", "tla", "checkout"))
	out["differential"] = fromDir(filepath.Join("testdata", "tla", "differential"))
	for _, fx := range []struct{ name, settingScale, runs string }{{"hostile", "1", ""}, {"condo", "", ""}, {"effects", "", ""}, {"locks", "", "2"}, {"locks3", "", "3"}} {
		data, err := os.ReadFile(filepath.Join("testdata", "tla", fx.name+".yaml"))
		require.NoError(t, err)
		p := projectFrom(t, string(data))
		gt := &model.GenTarget{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{}}
		if fx.settingScale != "" {
			gt.Settings["decimal_scale"] = fx.settingScale
		}
		if fx.runs != "" {
			gt.Settings["runs"] = fx.runs // as tla-check.sh sets it
		}
		p.Gen = []*model.GenTarget{gt}
		out[fx.name] = fromGen(generate(t, p, nil))
	}
	sp, err := model.Load(os.DirFS(filepath.Join("..", "..", "spec")))
	require.NoError(t, err)
	// As tla-check.sh: two tabs (runs 2), set in the copy.
	sp.Gen = []*model.GenTarget{{Name: TargetTLA, Enabled: new(true), Settings: map[string]string{"runs": "2"}}}
	out["spec"] = fromGen(generate(t, sp, nil))
	return out
}

func reader(files map[string][]byte) tlacheck.Reader {
	return func(name string) ([]byte, error) {
		if data, ok := files[name+".tla"]; ok {
			return data, nil
		}
		return nil, fmt.Errorf("no module %s: %w", name, fs.ErrNotExist)
	}
}

// Every module the tla target generates for tla:check's projects is inside
// the Go checker's subset: it loads, resolves and has its checks accepted,
// with no construct refused (a refusal is tla.unsupported, by name).
func TestTLA_GeneratedModulesStayInTheGoCheckersSubset(t *testing.T) {
	t.Parallel()
	n := 0
	for proj, files := range tlaProjects(t) {
		for name := range files {
			if !strings.HasSuffix(name, ".tla") {
				continue
			}
			n++
			_, err := tlacheck.Load(strings.TrimSuffix(name, ".tla"), reader(files), tlacheck.Limits{})
			require.NoError(t, err, "%s/%s", proj, name)
		}
	}
	assert.Equal(t, 64, n, "checkout 4, differential 3, hostile 18, condo 1, effects 16, locks 6, locks3 3, spec 13")
}

// expectLine is a line of scripts/tla-expect.txt: "PROJECT/FILE.cfg
// VERDICT NAME states=N [depth=D]".
type expectLine struct {
	verdict, states, depth string
}

func readExpect(t *testing.T) map[string]expectLine {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "..", "scripts", "tla-expect.txt"))
	require.NoError(t, err)
	defer f.Close()
	out := map[string]expectLine{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		e := expectLine{verdict: fields[1], states: strings.TrimPrefix(fields[3], "states=")}
		if len(fields) > 4 {
			e.depth = strings.TrimPrefix(fields[4], "depth=")
		}
		out[fields[0]+" "+fields[2]] = e
	}
	require.NoError(t, sc.Err())
	return out
}

// oneCheck is a .cfg with only the check named (as tla-check.sh splits it).
func oneCheck(cfg, kind, name string) string {
	var b strings.Builder
	for l := range strings.SplitSeq(cfg, "\n") {
		if strings.HasPrefix(l, "INVARIANT ") || strings.HasPrefix(l, "PROPERTY ") {
			continue
		}
		b.WriteString(l + "\n")
		if l == "SPECIFICATION Spec" {
			b.WriteString(kind + " " + name + "\n")
		}
	}
	return b.String()
}

// The Go checker on every check of every generated module, each run alone,
// against what TLC reported (scripts/tla-expect.txt), with no Java: every
// verdict, every whole state space's distinct-state count (a check that
// holds, a .cfg with no check, a violated property) and every violated
// invariant's depth. A violated invariant's states= is how far TLC's BFS
// got, which depends on its successor order: recorded there, not compared
// (issue #50, exit criterion 1). Each check also runs on several workers,
// with the same result. tla-check.sh with TLA_CHECKER=both runs the same
// against TLC itself.
func TestTLA_GoCheckerAgreesWithTLC(t *testing.T) {
	t.Parallel()
	expect := readExpect(t)
	type job struct {
		key, proj, cfgName, kind, name string
		files                          map[string][]byte
	}
	var jobs []job
	for proj, files := range tlaProjects(t) {
		for cfgName, data := range files {
			if !strings.HasSuffix(cfgName, ".cfg") {
				continue
			}
			n := 0
			for l := range strings.SplitSeq(string(data), "\n") {
				if k, name, ok := strings.Cut(l, " "); ok && (k == "INVARIANT" || k == "PROPERTY") {
					jobs = append(jobs, job{proj + "/" + cfgName + " " + name, proj, cfgName, k, name, files})
					n++
				}
			}
			if n == 0 {
				jobs = append(jobs, job{proj + "/" + cfgName + " -", proj, cfgName, "", "-", files})
			}
		}
	}
	seen := map[string]bool{}
	for _, j := range jobs {
		seen[j.key] = true
	}
	for key := range expect {
		if !strings.HasPrefix(key, "specs/") {
			assert.True(t, seen[key], "%s is listed but was not checked", key)
		}
	}
	slices.SortFunc(jobs, func(a, b job) int { return strings.Compare(a.key, b.key) })
	for _, j := range jobs {
		t.Run(j.key, func(t *testing.T) {
			t.Parallel()
			want, ok := expect[j.key]
			require.True(t, ok, "%s is not in scripts/tla-expect.txt", j.key)
			module, _, _ := strings.Cut(j.cfgName, ".")
			sp, err := tlacheck.Load(module, reader(j.files), tlacheck.Limits{})
			require.NoError(t, err)
			src := string(j.files[j.cfgName])
			if j.kind != "" {
				src = oneCheck(src, j.kind, j.name)
			}
			cfg, err := tlacheck.ParseConfig(j.cfgName, []byte(src), tlacheck.Limits{})
			require.NoError(t, err)
			res, err := tlacheck.Check(sp, cfg, tlacheck.Options{})
			require.NoError(t, err)
			// On several workers the result is the same, partial count
			// and trace included (each BFS level merged in one order).
			par, err := tlacheck.Check(sp, cfg, tlacheck.Options{Workers: 3})
			require.NoError(t, err)
			one, many := *res, *par
			one.Workers, many.Workers, one.Memory, many.Memory = 0, 0, 0, 0
			assert.Equal(t, one, many, "the same on 3 workers")
			got := expectLine{verdict: string(res.Verdict), states: fmt.Sprint(res.Distinct)}
			if j.kind == "" {
				got.verdict = "finishes"
			}
			if res.Initial {
				got.states = "-"
			}
			if res.Verdict == tlacheck.Violated && res.Kind == "invariant" {
				got.depth = fmt.Sprint(res.Depth)
				if want.states != "-" {
					got.states = want.states // order-dependent: not compared
				}
				require.Len(t, res.Trace, res.Depth, "the trace is the shortest counterexample")
			}
			assert.Equal(t, want, got)
			if res.Verdict == tlacheck.Violated {
				assert.Equal(t, j.name, res.Check)
			}
		})
	}
}
