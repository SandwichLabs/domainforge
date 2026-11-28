package core

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"unicode"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// gen enable and gen disable set gen.<target>.enabled in domainforge.yaml
// (see model.renderProjectFile), through
// edit like every other write. gen locate is gen trace the other way round:
// every generated line an element is the source of.

// GenToggleIn is the input to gen enable and gen disable.
type GenToggleIn struct {
	Target string `json:"target" arg:"target" jsonschema:"the target: openapi, jsonschema, tla, docs or eval"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the change to domainforge.yaml without writing it"`
}

// GenEnable makes gen all run a target.
func GenEnable() Op[GenToggleIn, EditOut] { return genToggleOp(true) }

// GenDisable makes gen all skip a target.
func GenDisable() Op[GenToggleIn, EditOut] { return genToggleOp(false) }

func genToggleOp(on bool) Op[GenToggleIn, EditOut] {
	verb, summary := "disable", "Make gen all skip a target (gen.<target>.enabled: false in domainforge.yaml)"
	if on {
		verb, summary = "enable", "Make gen all run a target (gen.<target>.enabled: true in domainforge.yaml)"
	}
	return Op[GenToggleIn, EditOut]{
		Meta: Meta{Name: "gen." + verb, Path: []string{"gen", verb}, Summary: summary},
		Run: func(ctx context.Context, d Deps, in GenToggleIn) (Result[EditOut], error) {
			name := strings.TrimSpace(in.Target)
			if gen.TargetNamed(name) == nil {
				return Result[EditOut]{}, usage(gen.CodeUnknownTarget,
					fmt.Sprintf("there is no target %q; targets: %s", name, strings.Join(gen.TargetNames(), ", ")), "domainforge gen targets")
			}
			changed := false
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				i := slices.IndexFunc(p.Gen, func(t *model.GenTarget) bool { return t.Name == name })
				def := gen.TargetNamed(name).EnabledByDefault()
				if i >= 0 && (p.Gen[i].Enabled == nil && on == def || p.Gen[i].Enabled != nil && *p.Gen[i].Enabled == on) {
					return nil // already so
				}
				if i < 0 && on == def {
					return nil // no entry: the target's default
				}
				changed = true
				_, before := gen.Resolve(p, nil)
				if i < 0 {
					p.Gen = append(p.Gen, &model.GenTarget{Name: name, Enabled: &on})
					slices.SortFunc(p.Gen, func(a, b *model.GenTarget) int { return strings.Compare(a.Name, b.Name) })
				} else {
					p.Gen[i].Enabled = &on
				}
				pruneGenEntry(p, name)
				// Enabling a target that is off by default (tla) makes its
				// output count: refuse one that would overlap another's.
				_, after := gen.Resolve(p, nil)
				if added := newGenProblems(before, after); len(added) > 0 {
					return contract.Problems(contract.ExitUsage, added)
				}
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			// gen: is not part of the model's JSON, so edit cannot tell; a
			// write that only normalised other files changed them.
			e.changed = changed || len(e.files) > 0
			el := ElementRef{Kind: "target", Label: "target " + name, URI: "", Paths: []string{model.ProjectFile}}
			return e.result(in.DryRun, ActionUpdated, el, nil, []string{"domainforge gen targets"}), nil
		},
	}
}

// gen set and gen unset write gen.<target>.output and
// gen.<target>.settings.<key> in domainforge.yaml (model.renderProjectFile
// edits only the keys that change), through edit like every other write.
// A value is checked as gen.Resolve checks it, more strictly (gen.Target
// Check: caps, no hidden characters), an output also against the files
// (no link on its way, no file where a directory must be), and after the
// change gen targets must still work: gen: resolves (two outputs must not
// overlap) and every target generates and plans. A change may leave
// problems a hand edit made, but adds none; so gen unset may remove any
// key the file sets, declared or not, to repair one.

// MaxGenValue is the longest value gen set takes.
const MaxGenValue = gen.MaxValue

// GenSetIn is the input to gen set.
type GenSetIn struct {
	Target string `json:"target" arg:"target" jsonschema:"the target: openapi, jsonschema, tla, docs or eval"`
	Key    string `json:"key" arg:"key" jsonschema:"the setting: output, or one of the target's settings (gen targets lists them)"`
	Value  string `json:"value" arg:"value" jsonschema:"its value: true or false for a yes/no setting, one of the listed values for a choice"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the change to domainforge.yaml without writing it"`
}

// GenUnsetIn is the input to gen unset.
type GenUnsetIn struct {
	Target string `json:"target" arg:"target" jsonschema:"the target: openapi, jsonschema, tla, docs or eval"`
	Key    string `json:"key" arg:"key" jsonschema:"the setting: output, one of the target's settings (gen targets lists them), or any other key domainforge.yaml sets under the target's settings"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the change to domainforge.yaml without writing it"`
}

// GenSet sets a target's output or one of its settings.
func GenSet() Op[GenSetIn, EditOut] {
	return Op[GenSetIn, EditOut]{
		Meta: Meta{Name: "gen.set", Path: []string{"gen", "set"},
			Summary: "Set a target's output or setting (gen.<target>.output or .settings.<key> in domainforge.yaml)"},
		Run: func(ctx context.Context, d Deps, in GenSetIn) (Result[EditOut], error) {
			t, key, err := genKey(in.Target, in.Key, false)
			if err != nil {
				return Result[EditOut]{}, err
			}
			v := in.Value
			switch {
			case len(v) > MaxGenValue:
				return Result[EditOut]{}, usage(model.CodeTooLarge,
					fmt.Sprintf("a setting's value is at most %d bytes; this one has %d", MaxGenValue, len(v)), "")
			case v == "":
				return Result[EditOut]{}, usage(gen.CodeBadConfig, fmt.Sprintf("%s %s cannot be empty", t.Name, key),
					"domainforge gen unset "+t.Name+" "+key)
			}
			if msg := t.Check(key, v); msg != "" {
				return Result[EditOut]{}, usage(gen.CodeBadConfig, msg, "domainforge gen targets")
			}
			if key == gen.OutputKey {
				files, err := needFiles(d)
				if err != nil {
					return Result[EditOut]{}, err
				}
				if msg := outputOnDisk(files, v, t.Dir); msg != "" {
					return Result[EditOut]{}, usage(gen.CodeBadConfig, fmt.Sprintf("%s output %q %s", t.Name, v, msg), "domainforge gen targets")
				}
			}
			return genWrite(ctx, d, t, key, &v, in.DryRun)
		},
	}
}

// GenUnset returns a target's output or setting to its default.
func GenUnset() Op[GenUnsetIn, EditOut] {
	return Op[GenUnsetIn, EditOut]{
		Meta: Meta{Name: "gen.unset", Path: []string{"gen", "unset"},
			Summary: "Return a target's output or setting to its default (remove it from domainforge.yaml)"},
		Run: func(ctx context.Context, d Deps, in GenUnsetIn) (Result[EditOut], error) {
			t, key, err := genKey(in.Target, in.Key, true)
			if err != nil {
				return Result[EditOut]{}, err
			}
			return genWrite(ctx, d, t, key, nil, in.DryRun)
		},
	}
}

// genKey resolves gen set's and gen unset's target and key; any (unset)
// takes a key the target does not declare too: genWrite then removes it
// if the file sets it. Neither is echoed when it is long or has control
// characters.
func genKey(target, key string, anyKey bool) (*gen.Target, string, error) {
	// settings.<key> names a key as written: only the space before the
	// prefix goes, so a name with edge spaces can be removed.
	raw := strings.TrimLeftFunc(key, unicode.IsSpace)
	name, key := strings.TrimSpace(target), strings.TrimSpace(key)
	t := gen.TargetNamed(name)
	if t == nil {
		return nil, "", usage(gen.CodeUnknownTarget,
			fmt.Sprintf("there is no target %q; targets: %s", shownName(name), strings.Join(gen.TargetNames(), ", ")), "domainforge gen targets")
	}
	if sk, ok := strings.CutPrefix(raw, SettingsPrefix); ok && anyKey && sk != "" && len(sk) <= gen.MaxValue {
		return t, raw, nil // a key of the settings: mapping, whatever it is
	}
	if key == "enabled" {
		msg := "enabled is set by gen enable and gen disable"
		if anyKey {
			msg += " (an enabled: under settings: is removed with gen unset " + t.Name + " " + SettingsPrefix + "enabled)"
		}
		return nil, "", usage(gen.CodeBadConfig, msg, "domainforge gen enable|disable "+t.Name)
	}
	if _, ok := t.Key(key); !ok && (!anyKey || key == "" || len(key) > gen.MaxValue) {
		return nil, "", noKey(t, key)
	}
	return t, key, nil
}

// SettingsPrefix makes gen unset's key a key of the target's settings:
// mapping as written, whatever it is: settings.enabled or settings.output
// (a hand edit indented one level too deep), or a name with edge spaces.
const SettingsPrefix = "settings."

// noKey is the error for a key t has not got.
func noKey(t *gen.Target, key string) error {
	return usage(gen.CodeBadConfig, fmt.Sprintf("%s has no setting %q; its settings: %s", t.Name, shownName(key), t.KeyNames()),
		"domainforge gen targets")
}

// shownName is a name as an error echoes it: "(not shown)" when it is
// longer than gen.MaxEcho or has hidden characters (model.HiddenRune).
func shownName(s string) string {
	if len(s) > gen.MaxEcho || strings.ContainsFunc(s, model.HiddenRune) {
		return "(not shown)"
	}
	return s
}

// outputOnDisk checks an output against the files: nothing on its way
// may be a symbolic link (the output itself included), a directory on its
// way must not be a file, and the output must be a directory (jsonschema)
// or a file (openapi) when it exists. Each path is described without
// following a link (model.Lstat: the FS's Lstat, else its directory's
// listing), so a link is refused on every FS.
func outputOnDisk(files Files, out string, dir bool) string {
	segs := strings.Split(out, "/")
	for i := range segs {
		p := strings.Join(segs[:i+1], "/")
		info, err := model.Lstat(files, p)
		if errors.Is(err, fs.ErrNotExist) {
			return ""
		}
		last := i == len(segs)-1
		switch {
		case err != nil:
			return fmt.Sprintf("cannot be checked: %s does not read (%v)", p, err)
		case info.Mode()&fs.ModeSymlink != 0:
			return "has a symbolic link on its way (" + p + "); generated files are written only in real directories"
		case !last && !info.IsDir():
			return "is inside " + p + ", which is a file"
		case last && dir && !info.IsDir():
			return "is a file; this target writes a directory"
		case last && !dir && info.IsDir():
			return "is a directory; this target writes a file"
		}
	}
	return ""
}

// genWrite sets key of t to *v, or removes it (nil), in domainforge.yaml.
func genWrite(ctx context.Context, d Deps, t *gen.Target, key string, v *string, dryRun bool) (Result[EditOut], error) {
	files, err := needFiles(d)
	if err != nil {
		return Result[EditOut]{}, err
	}
	changed := false
	var bools []string
	for _, s := range t.Keys() {
		if s.Kind() == gen.KindBool {
			bools = append(bools, s.Key)
		}
	}
	e, err := edit(ctx, d, editOpts{dryRun: dryRun}, func(p *model.Project) error {
		_, before := gen.Resolve(p, nil)
		was := model.Clone(&model.Project{Gen: p.Gen}).Gen // gen: before the change
		i := slices.IndexFunc(p.Gen, func(g *model.GenTarget) bool { return g.Name == t.Name })
		if sk, ok := strings.CutPrefix(key, SettingsPrefix); ok && v == nil {
			if i < 0 || !hasKey(p.Gen[i].Settings, sk) {
				return noKey(t, key)
			}
			delete(p.Gen[i].Settings, sk)
			changed = true
			pruneGenEntry(p, t.Name)
			return genChangeProblems(d, p, files, before, was)
		}
		_, declared := t.Key(key)
		if !declared && (i < 0 || !hasKey(p.Gen[i].Settings, key)) {
			return noKey(t, key) // unset: not a setting, and not in the file
		}
		if i < 0 {
			if v == nil {
				return nil // nothing set: the default already
			}
			p.Gen = append(p.Gen, &model.GenTarget{Name: t.Name})
			slices.SortFunc(p.Gen, func(a, b *model.GenTarget) int { return strings.Compare(a.Name, b.Name) })
			i = slices.IndexFunc(p.Gen, func(g *model.GenTarget) bool { return g.Name == t.Name })
		}
		p.Gen[i].BoolKeys = bools
		if changed = setGenKey(p.Gen[i], key, v); !changed {
			return nil
		}
		pruneGenEntry(p, t.Name)
		return genChangeProblems(d, p, files, before, was)
	})
	if err != nil {
		return Result[EditOut]{}, err
	}
	// gen: is not part of the model's JSON, so edit cannot tell; a write
	// that only normalised other files (a pending move) changed them.
	e.changed = changed || len(e.files) > 0
	el := ElementRef{Kind: "setting", Label: "setting " + t.Name + "." + key, URI: "", Paths: []string{model.ProjectFile}}
	return e.result(dryRun, ActionUpdated, el, nil, []string{"domainforge gen targets", "domainforge gen diff"}), nil
}

func hasKey(m map[string]string, k string) bool { _, ok := m[k]; return ok }

// pruneGenEntry clears a target entry's enabled when it equals the
// target's default and the entry holds nothing else, so the file loses
// the entry (docs/generation.md, Output and settings): gen disable tla
// after gen enable tla leaves no gen: behind.
func pruneGenEntry(p *model.Project, name string) {
	i := slices.IndexFunc(p.Gen, func(g *model.GenTarget) bool { return g.Name == name })
	t := gen.TargetNamed(name)
	if i < 0 || t == nil {
		return
	}
	g := p.Gen[i]
	if g.Enabled != nil && *g.Enabled == t.EnabledByDefault() && g.Output == "" && len(g.Settings) == 0 {
		g.Enabled, g.PruneEnabled = nil, true
	}
}

// setGenKey sets key of g to *v, or removes it (nil): the output, else a
// setting (a settings key named output, which no target has, when only
// it is set); it reports whether anything changed.
func setGenKey(g *model.GenTarget, key string, v *string) bool {
	if key == gen.OutputKey && (v != nil || g.Output != "" || !hasKey(g.Settings, key)) {
		want := ""
		if v != nil {
			want = *v
		}
		if g.Output == want {
			return false
		}
		g.Output = want
		return true
	}
	old, set := g.Settings[key]
	switch {
	case v == nil && !set, v != nil && set && old == *v:
		return false
	case v == nil:
		delete(g.Settings, key)
	default:
		if g.Settings == nil {
			g.Settings = map[string]string{}
		}
		g.Settings[key] = *v
	}
	return true
}

// genChangeProblems refuses a gen: change that adds problems: Resolve's
// (before is its error on the project before the change), then, when gen:
// resolves, what gen targets would fail on. Generating is the costly part:
// it runs only for a real change that resolves, and the "before" plan
// (gen: as it was, was) only when the change's own plan fails, to tell a
// failure it adds from one the project had.
func genChangeProblems(d Deps, p *model.Project, files Files, before error, was []*model.GenTarget) error {
	_, after := gen.Resolve(p, nil)
	if added := newGenProblems(before, after); len(added) > 0 {
		return contract.Problems(contract.ExitUsage, added)
	}
	if after != nil {
		return nil
	}
	afterPlan := planTargets(d, p, files)
	if afterPlan == nil {
		return nil
	}
	now := p.Gen
	p.Gen = was
	beforePlan := planTargets(d, p, files)
	p.Gen = now
	added := newGenProblems(beforePlan, afterPlan)
	if len(added) == 0 {
		return nil
	}
	probs := make([]contract.Problem, len(added))
	for j, pr := range added {
		probs[j] = contract.Problem{Code: gen.CodeBadConfig, Severity: contract.SeverityError, Location: pr.Location,
			Message: "with this change gen targets would fail: " + pr.Message, Hint: "domainforge gen targets"}
	}
	return contract.Problems(contract.ExitUsage, probs)
}

// planTargets is what gen targets does with p: resolve, generate and plan
// every target against the files; nil when it works.
func planTargets(d Deps, p *model.Project, files Files) error {
	_, _, _, err := targetPlans(d, p, files)
	return err
}

// targetPlans resolves, generates and plans every target alone, as gen
// targets reports them, and the targets whose run fails.
func targetPlans(d Deps, p *model.Project, files Files) ([]*gen.Config, []*gen.Plan, []string, error) {
	cfgs, err := gen.Resolve(p, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	if d.generations != nil {
		d.generations.Add(1)
	}
	// A target that is off unless enabled, and is not, is not generated
	// unless it has files on disk (the manifest lists them): then gen
	// targets reports it as it is, disabled, with its files and whether
	// they are stale; otherwise with none.
	man := gen.ReadManifest(files)
	skip := func(c *gen.Config) bool { return c.Idle() && man.Hash(c.Target.Name) == "" }
	out, err := d.generate(p, slices.DeleteFunc(slices.Clone(cfgs), skip))
	if err != nil {
		return nil, nil, nil, err
	}
	var pls []*gen.Plan
	for _, c := range cfgs {
		if skip(c) {
			pls = append(pls, &gen.Plan{})
			continue
		}
		pl, err := gen.PlanRun(files, p, out, []string{c.Target.Name})
		if err != nil {
			return nil, nil, nil, err
		}
		pls = append(pls, pl)
	}
	return cfgs, pls, out.Failed, nil
}

// newGenProblems are the problems of after (a gen.Resolve error) that
// before did not have.
func newGenProblems(before, after error) []contract.Problem {
	if after == nil {
		return nil
	}
	was := contract.ProblemsOf(before)
	if before == nil {
		was = nil
	}
	var out []contract.Problem
	for _, p := range contract.ProblemsOf(after) {
		if !slices.ContainsFunc(was, func(q contract.Problem) bool { return q.Code == p.Code && q.Message == p.Message }) {
			out = append(out, p)
		}
	}
	return out
}

// GenSettingInfo is one key of a target as domainforge.yaml has it.
type GenSettingInfo struct {
	Key      string   `json:"key" jsonschema:"output, a setting, or a key the file sets that the target does not have"`
	Value    string   `json:"value" jsonschema:"its value: what the file sets, else the default"`
	Source   string   `json:"source" jsonschema:"default or project (domainforge.yaml)"`
	Kind     string   `json:"kind" jsonschema:"path (the output), bool, enum (one of values), url or string; empty for a key the target does not have"`
	Values   []string `json:"values" jsonschema:"the values a choice takes; empty for any other kind"`
	Doc      string   `json:"doc" jsonschema:"what it does"`
	Declared bool     `json:"declared" jsonschema:"false for a key the file sets that the target does not have (gen unset removes it)"`
	Problem  string   `json:"problem,omitempty" jsonschema:"why the value does not resolve; absent when it does"`
}

// GenTargetSettings is one target's keys.
type GenTargetSettings struct {
	Name    string           `json:"name" jsonschema:"the target"`
	Summary string           `json:"summary" jsonschema:"what it generates"`
	Enabled bool             `json:"enabled" jsonschema:"whether gen all runs it (gen enable, gen disable)"`
	Keys    []GenSettingInfo `json:"keys" jsonschema:"output, then its settings, then keys the file sets that it does not have (at most 64 of those)"`
	Problem string           `json:"problem,omitempty" jsonschema:"how many keys the file sets that the target does not have, with the settings it does have; absent when none"`
}

// GenSettingsOut is every target's keys.
type GenSettingsOut struct {
	Targets []GenTargetSettings `json:"targets" jsonschema:"every target, in the order gen all runs them"`
}

// GenSettings lists every target's keys as domainforge.yaml sets them,
// each with its problem: unlike gen targets it works when gen: does not
// resolve (the problems are returned as data, exit 0), so the section can
// be repaired with gen set and gen unset. It generates nothing.
func GenSettings() Op[EmptyIn, GenSettingsOut] {
	return Op[EmptyIn, GenSettingsOut]{
		Meta: Meta{Name: "gen.settings", Path: []string{"gen", "settings"}, ReadOnly: true,
			Summary: "List each target's output and settings as domainforge.yaml sets them, with what is wrong; works when gen: does not resolve"},
		Run: func(_ context.Context, d Deps, _ EmptyIn) (Result[GenSettingsOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[GenSettingsOut]{}, err
			}
			views, probs := gen.Inspect(p)
			res := GenSettingsOut{Targets: []GenTargetSettings{}}
			for _, v := range views {
				ts := GenTargetSettings{Name: v.Target.Name, Summary: v.Target.Summary, Enabled: v.Enabled, Keys: []GenSettingInfo{},
					Problem: v.Problem}
				for _, k := range v.Keys {
					info := GenSettingInfo{Key: k.Key, Value: k.Value, Source: k.Source, Doc: k.Doc, Declared: k.Declared,
						Values: []string{}, Problem: k.Problem}
					if k.Declared {
						info.Kind = k.Kind()
						if info.Kind == gen.KindEnum {
							info.Values = slices.Clone(k.Values)
						}
					}
					ts.Keys = append(ts.Keys, info)
				}
				res.Targets = append(res.Targets, ts)
			}
			return Result[GenSettingsOut]{Data: res, Problems: probs, Next: []string{"domainforge gen targets"}}, nil
		},
	}
}

// GenLocateIn is the input to gen locate.
type GenLocateIn struct {
	Element string `json:"element" arg:"element" jsonschema:"the element: Context, Context.Object, Context.Object.field, Context.Object#machine[/State], R-nnn or a meta URI"`
}

// GenLocation is a run of generated lines that come from the element or
// from an element inside it.
type GenLocation struct {
	File    string `json:"file" jsonschema:"the generated file"`
	Target  string `json:"target" jsonschema:"the target that generates it"`
	From    int    `json:"from" jsonschema:"first line"`
	To      int    `json:"to" jsonschema:"last line"`
	Pointer string `json:"pointer" jsonschema:"the JSON pointer of the value on the first line"`
	Kind    string `json:"kind" jsonschema:"the kind of the element the lines come from directly"`
	Label   string `json:"label" jsonschema:"that element: the one asked for, or one inside it (a field of the object)"`
	Direct  bool   `json:"direct" jsonschema:"true when the lines come from the element itself rather than one inside it"`
	Text    string `json:"text" jsonschema:"the first line, as the model generates it now"`
}

// GenLocateOut is where an element ends up in the generated files.
type GenLocateOut struct {
	Element   ElementRef    `json:"element" jsonschema:"the element asked for"`
	Locations []GenLocation `json:"locations" jsonschema:"every run of lines from it, by file (in path order) then line; empty when no target generates anything from it"`
}

// GenLocate lists every generated line that traces to an element (or to an
// element inside it), from a generation in memory of every target, enabled
// or not (a target that is off by default, tla, only when enabled). It
// writes nothing.
func GenLocate() Op[GenLocateIn, GenLocateOut] {
	return Op[GenLocateIn, GenLocateOut]{
		Meta: Meta{Name: "gen.locate", Path: []string{"gen", "locate"}, ReadOnly: true,
			Summary: "List the generated lines an element is the source of (gen trace the other way round)"},
		Run: func(_ context.Context, d Deps, in GenLocateIn) (Result[GenLocateOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[GenLocateOut]{}, err
			}
			el, err := resolve(p, in.Element, "")
			if err != nil {
				return Result[GenLocateOut]{}, err
			}
			cfgs, err := gen.Resolve(p, nil)
			if err != nil {
				return Result[GenLocateOut]{}, err
			}
			// A target that is off unless enabled (tla) counts only when
			// domainforge.yaml enables it: a project that never asked for
			// it would otherwise see lines of files it never generates.
			cfgs = slices.DeleteFunc(cfgs, (*gen.Config).Idle)
			out, err := d.generate(p, cfgs)
			if err != nil {
				return Result[GenLocateOut]{}, err
			}
			ref := el.ref(p)
			want := model.Fragment(ref.URI)
			res := GenLocateOut{Element: ref, Locations: []GenLocation{}}
			files := slices.Clone(out.Files)
			slices.SortFunc(files, func(a, b *gen.File) int { return strings.Compare(a.Path, b.Path) })
			for _, f := range files {
				lines := strings.Split(string(f.Data), "\n")
				var cur *gen.Source
				for n := 1; n <= f.Lines(); n++ {
					ptr, s, _ := f.Line(n)
					if !within(s, want) {
						cur = nil
						continue
					}
					if k := len(res.Locations); cur == s && k > 0 {
						res.Locations[k-1].To = n
						continue
					}
					cur = s
					text := ""
					if n <= len(lines) {
						text = lines[n-1]
					}
					res.Locations = append(res.Locations, GenLocation{File: f.Path, Target: f.Target, From: n, To: n, Pointer: ptr,
						Kind: s.Kind, Label: s.Label, Direct: want != "" && model.Fragment(s.URI) == want, Text: text})
				}
			}
			next := []string{}
			if len(res.Locations) > 0 {
				l := res.Locations[0]
				next = append(next, fmt.Sprintf("domainforge gen trace %s:%d", l.File, l.From))
			}
			return Result[GenLocateOut]{Data: res, Next: next}, nil
		},
	}
}

// within reports whether s or an element enclosing it has the identity want.
func within(s *gen.Source, want string) bool {
	if want == "" {
		return false
	}
	for _, c := range s.Chain() {
		if model.Fragment(c.URI) == want {
			return true
		}
	}
	return false
}
