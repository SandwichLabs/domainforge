//go:build !js

package cli

import (
	"encoding/json"
	"maps"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/diff"
	"github.com/SandwichLabs/domainforge/internal/gen"
)

// writeFixtures calls f for every fixture of every write operation that is
// expected to succeed.
func writeFixtures(t *testing.T, f func(t *testing.T, opName string, fx fixture)) {
	for _, opName := range slices.Sorted(maps.Keys(allFixtures())) {
		op := catalogOp(t, opName)
		if !isWrite(op) {
			continue
		}
		for _, fx := range allFixtures()[opName] {
			if fx.fails {
				continue
			}
			t.Run(fx.name(opName), func(t *testing.T) {
				t.Parallel()
				f(t, opName, fx)
			})
		}
	}
}

// Property 1: a dry run writes nothing, and the files it plans are the
// files the real run writes, byte for byte: the same paths with the same
// operations, and each diff it shows is the diff of the real run's before
// and after. The rest of its data is the real run's too.
func TestProperty_DryRunEqualsTheRealRun(t *testing.T) {
	cleanEnv(t)
	writeFixtures(t, func(t *testing.T, opName string, fx fixture) {
		op := catalogOp(t, opName)
		if !hasProperty(op, "dry_run") {
			t.Skipf("%s has no dry run", opName)
		}
		dry, dryIn := prepared(t, fx)
		dryIn["dry_run"] = true
		dryBefore := snapshot(t, dry.root)
		rd := runFixture(t, dry, opName, fx, dryIn, nil)
		checkEnvelope(t, opName+" dry run", rd)
		require.Equal(t, contract.ExitOK, rd.code, trimmed(rd.stdout))
		assert.Empty(t, describe(dryBefore.diff(snapshot(t, dry.root))), "the dry run wrote")

		real, in := prepared(t, fx)
		before := snapshot(t, real.root)
		rr := runFixture(t, real, opName, fx, in, nil)
		require.Equal(t, contract.ExitOK, rr.code, trimmed(rr.stdout))
		after := snapshot(t, real.root)
		actual := filesOnly(before.diff(after))

		planned := listedFiles(t, decodeEnvelope(t, rd.stdout).Data)
		if fx.writesOutside != "" {
			require.Empty(t, planned)
			for _, c := range actual {
				assert.True(t, fx.outside(c.path), "%s writes only %s, not %s", opName, fx.writesOutside, c.path)
			}
			assert.Equal(t, comparable(t, inSandbox(real, decodeEnvelope(t, rr.stdout).Data)), comparable(t, inSandbox(dry, decodeEnvelope(t, rd.stdout).Data)),
				"the dry run's data differs from the real run's (beyond dry_run)")
			return
		}
		assert.Equal(t, describe(actual), plannedChanges(planned), "the dry run's files are not the files the real run wrote")
		for _, pf := range planned {
			if pf.Diff == "" || pf.Truncated {
				continue
			}
			oldName, newName, oldPath := "a/"+pf.Path, "b/"+pf.Path, pf.Path
			if pf.From != "" {
				oldName, oldPath = "a/"+pf.From, pf.From
			}
			oldData, hadOld := before["proj/"+oldPath]
			newData, hasNew := after["proj/"+pf.Path]
			if !hadOld {
				oldName = "/dev/null"
			}
			if !hasNew {
				newName = "/dev/null"
			}
			context := diff.Context
			if pf.Path == gen.ManifestFile {
				context = core.ManifestContext
			}
			want := diff.ComputeContext(oldName, newName, bytesOrNil(oldData, hadOld), bytesOrNil(newData, hasNew), context).Unified()
			assert.Equal(t, want, pf.Diff, "%s: the dry run's diff is not the real change", pf.Path)
		}
		assert.Equal(t, comparable(t, inSandbox(real, decodeEnvelope(t, rr.stdout).Data)), comparable(t, inSandbox(dry, decodeEnvelope(t, rd.stdout).Data)),
			"the dry run's data differs from the real run's (beyond dry_run, diffs and the order of files)")
		assert.Equal(t, problemSet(t, rr.stdout), problemSet(t, rd.stdout), "the dry run reports other problems than the real run")
		t.Run("files in the same order", func(t *testing.T) {
			knownBug(t, "order "+opName)
			assert.Equal(t, filePaths(listedFiles(t, decodeEnvelope(t, rr.stdout).Data)), filePaths(planned))
		})
	})
}

func filePaths(fs []plannedFile) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Path)
	}
	return out
}

// Property 2: a write repeated changes nothing (adds with if_not_exists,
// so they succeed); after any write fmt changes nothing, and gen all run
// twice changes nothing the second time.
func TestProperty_SecondRunChangesNothing(t *testing.T) {
	cleanEnv(t)
	writeFixtures(t, func(t *testing.T, opName string, fx fixture) {
		op := catalogOp(t, opName)
		s, in := prepared(t, fx)
		r := runFixture(t, s, opName, fx, in, nil)
		require.Equal(t, contract.ExitOK, r.code, trimmed(r.stdout))

		if hasProperty(op, "if_not_exists") {
			in["if_not_exists"] = true
		}
		once := snapshot(t, s.root)
		r = runFixture(t, s, opName, fx, in, seededIDs(11))
		checkEnvelope(t, opName+" again", r)
		assert.Empty(t, describe(once.diff(snapshot(t, s.root))), "the second run wrote: %s", trimmed(r.stdout))
		if hasProperty(op, "if_not_exists") {
			assert.Equal(t, contract.ExitOK, r.code, "an add with if_not_exists of what it just added: %s", trimmed(r.stdout))
		}
		if r.code == contract.ExitOK {
			var data struct {
				Action *string `json:"action"`
			}
			_ = json.Unmarshal(decodeEnvelope(t, r.stdout).Data, &data)
			if data.Action != nil {
				assert.Equal(t, "unchanged", *data.Action, "a second run that changes nothing must say unchanged")
			}
		}

		f := cliRun(t, s.dir, "fmt", map[string]any{}, &runOpts{config: s.configFile()})
		checkEnvelope(t, "fmt after "+opName, f)
		assert.Empty(t, describe(once.diff(snapshot(t, s.root))), "fmt after %s wrote: %s", opName, trimmed(f.stdout))

		g := cliRun(t, s.dir, "gen.all", map[string]any{"yes": true}, &runOpts{config: s.configFile()})
		checkEnvelope(t, "gen all after "+opName, g)
		genned := snapshot(t, s.root)
		g = cliRun(t, s.dir, "gen.all", map[string]any{}, &runOpts{config: s.configFile()})
		checkEnvelope(t, "gen all again after "+opName, g)
		assert.Empty(t, describe(genned.diff(snapshot(t, s.root))), "gen all twice: the second wrote: %s", trimmed(g.stdout))
		for _, pf := range listedFiles(t, decodeEnvelope(t, g.stdout).Data) {
			if pf.Status != "" {
				// stale: left alone outside where its target writes now.
				assert.Contains(t, []string{"unchanged", "stale"}, pf.Status, "gen all twice: %s", pf.Path)
			}
		}
	})
}

// plannedChanges is a result's file list as changes to the sandbox tree.
func plannedChanges(fs []plannedFile) []string {
	var out []string
	add := func(s string) {
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	for _, f := range fs {
		p := "proj/" + f.Path
		switch {
		case f.Op == "create" || f.Status == "new":
			add("+ " + p)
		case f.Op == "delete" || f.Status == "removed":
			add("- " + p)
		case f.Op == "update" || f.Status == "changed":
			add("~ " + p)
		case f.Op == "move":
			add("- proj/" + f.From)
			add("+ " + p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i][2:] < out[j][2:] })
	return out
}

func bytesOrNil(s string, ok bool) []byte {
	if !ok {
		return nil
	}
	return []byte(s)
}

// comparable is a result's data without what a dry run is allowed to
// differ in: dry_run itself and the diffs.
func comparable(t *testing.T, data json.RawMessage) any {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal(data, &v))
	var strip func(v any) any
	strip = func(v any) any {
		switch x := v.(type) {
		case map[string]any:
			for _, k := range []string{"dry_run", "diff", "truncated"} {
				delete(x, k)
			}
			for k, e := range x {
				x[k] = strip(e)
			}
		case []any:
			for i, e := range x {
				x[i] = strip(e)
			}
			sort.SliceStable(x, func(i, j int) bool { return pathOf(x[i]) < pathOf(x[j]) })
		}
		return v
	}
	return strip(v)
}

// inSandbox writes the sandbox's directory in data as <sandbox>: a dry run
// and a real run each have their own (project duplicate and delete name
// their directories, config set its file).
func inSandbox(s sandbox, data json.RawMessage) json.RawMessage {
	root, err := json.Marshal(s.root)
	if err != nil {
		return data
	}
	return json.RawMessage(strings.ReplaceAll(string(data), strings.Trim(string(root), `"`), "<sandbox>"))
}

func pathOf(v any) string {
	m, _ := v.(map[string]any)
	p, _ := m["path"].(string)
	return p
}

// problemSet is an envelope's problems as code and message lines.
func problemSet(t *testing.T, stdout string) []string {
	t.Helper()
	var ps []contract.Problem
	require.NoError(t, json.Unmarshal(decodeEnvelope(t, stdout).Problems, &ps))
	var out []string
	for _, p := range ps {
		out = append(out, string(p.Severity)+" "+p.Code+": "+strings.TrimSpace(p.Message))
	}
	sort.Strings(out)
	return out
}
