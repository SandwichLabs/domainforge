package core

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/gen"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// gen enable and gen disable set gen.<target>.enabled in domainforge.yaml
// (the one gen: value the model writes; see model.renderProjectFile), through
// edit like every other write. gen locate is gen trace the other way round:
// every generated line an element is the source of.

// GenToggleIn is the input to gen enable and gen disable.
type GenToggleIn struct {
	Target string `json:"target" arg:"target" jsonschema:"the target: openapi or jsonschema"`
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
				if i >= 0 && (p.Gen[i].Enabled == nil && on || p.Gen[i].Enabled != nil && *p.Gen[i].Enabled == on) {
					return nil // already so
				}
				if i < 0 && on {
					return nil // no entry: enabled by default
				}
				changed = true
				if i < 0 {
					p.Gen = append(p.Gen, &model.GenTarget{Name: name, Enabled: &on})
					slices.SortFunc(p.Gen, func(a, b *model.GenTarget) int { return strings.Compare(a.Name, b.Name) })
					return nil
				}
				p.Gen[i].Enabled = &on
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			// gen: is not part of the model's JSON, so edit cannot tell.
			e.changed = changed
			el := ElementRef{Kind: "target", Label: "target " + name, URI: "", Paths: []string{model.ProjectFile}}
			return e.result(in.DryRun, ActionUpdated, el, nil, []string{"domainforge gen targets"}), nil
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
// or not. It writes nothing.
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
			out, err := gen.Generate(p, cfgs)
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
