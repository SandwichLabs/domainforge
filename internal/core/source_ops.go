package core

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// Sources (docs/project-format.md, Sources): citations and code locations
// on an element, changed with source add|set|clear and listed with source
// list. CLI only: agents use model_apply and model_get.

// CodeSourceBadBase is a source base that leaves the git work tree.
const CodeSourceBadBase = "source.bad_base"

// SourceAddIn appends sources to an element.
type SourceAddIn struct {
	Ref         string   `json:"ref" arg:"ref" jsonschema:"the element: Context, Context.Object, Context.Object.field, a term, REQ-nnn, Context.Object#machine, Context.Object#machine/From:Event:To, R-nnn, Context.Flow, Context.Flow/Command or a meta URI"`
	Kind        string   `json:"kind,omitempty" flag:"kind" jsonschema:"narrow the reference to one kind: context, object, field, term, requirement, machine, transition, rule, flow or step"`
	Source      []string `json:"source,omitempty" flag:"source" jsonschema:"a source, a JSON or YAML mapping of ref, path, line, symbol, url and note (repeat the flag for more)"`
	IfNotExists bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"skip each source the element already has (equal but for its note); unchanged when all are there"`
	DryRun      bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// SourceEditIn replaces an element's sources.
type SourceEditIn struct {
	Ref    string   `json:"ref" arg:"ref" jsonschema:"the element: Context, Context.Object, Context.Object.field, a term, REQ-nnn, Context.Object#machine, Context.Object#machine/From:Event:To, R-nnn, Context.Flow, Context.Flow/Command or a meta URI"`
	Kind   string   `json:"kind,omitempty" flag:"kind" jsonschema:"narrow the reference to one kind: context, object, field, term, requirement, machine, transition, rule, flow or step"`
	Source []string `json:"source,omitempty" flag:"source" jsonschema:"a source, a JSON or YAML mapping of ref, path, line, symbol, url and note (repeat the flag for more)"`
	DryRun bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// SourceClearIn removes an element's sources.
type SourceClearIn struct {
	Ref    string `json:"ref" arg:"ref" jsonschema:"the element, as for source add"`
	Kind   string `json:"kind,omitempty" flag:"kind" jsonschema:"narrow the reference to one kind"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// SourceAdd appends sources to an element.
func SourceAdd() Op[SourceAddIn, EditOut] {
	return Op[SourceAddIn, EditOut]{
		Meta: Meta{Name: "source.add", Path: []string{"source", "add"}, Summary: "Add sources (citations, code locations) to an element"},
		Run: func(ctx context.Context, d Deps, in SourceAddIn) (Result[EditOut], error) {
			return sourceEdit(ctx, d, in.Ref, in.Kind, in.Source, in.DryRun, false, false, in.IfNotExists)
		},
	}
}

// SourceSet replaces an element's sources.
func SourceSet() Op[SourceEditIn, EditOut] {
	return Op[SourceEditIn, EditOut]{
		Meta: Meta{Name: "source.set", Path: []string{"source", "set"}, Summary: "Replace an element's sources"},
		Run: func(ctx context.Context, d Deps, in SourceEditIn) (Result[EditOut], error) {
			return sourceEdit(ctx, d, in.Ref, in.Kind, in.Source, in.DryRun, true, false, false)
		},
	}
}

// SourceClear removes every source of an element.
func SourceClear() Op[SourceClearIn, EditOut] {
	return Op[SourceClearIn, EditOut]{
		Meta: Meta{Name: "source.clear", Path: []string{"source", "clear"}, Summary: "Remove every source of an element"},
		Run: func(ctx context.Context, d Deps, in SourceClearIn) (Result[EditOut], error) {
			return sourceEdit(ctx, d, in.Ref, in.Kind, nil, in.DryRun, true, true, false)
		},
	}
}

// parseSources reads --source values, refusing (exit 2) what no command
// may write: text that does not read, an empty source, a bad url, path or
// line, a field over its limit.
func parseSources(texts []string) ([]model.Source, error) {
	if len(texts) > model.MaxSources {
		return nil, usage(model.CodeTooLarge, fmt.Sprintf("%d sources; an element has at most %d", len(texts), model.MaxSources), "")
	}
	out := make([]model.Source, 0, len(texts))
	for i, text := range texts {
		what := fmt.Sprintf("source %d", i+1)
		if len(text) > model.MaxSourceText {
			return nil, usage(model.CodeTooLarge, fmt.Sprintf("%s is %d bytes; at most %d", what, len(text), model.MaxSourceText), "")
		}
		s, probs := model.ParseSource(text)
		if len(probs) > 0 {
			return nil, usage(model.CodePayload, what+" does not read: "+probs[0].Message, `domainforge source add REF --source '{ref: "RFC 9457 §3", url: "https://…"}'`)
		}
		if why := model.SourceTooLong(s); why != "" {
			return nil, usage(model.CodeTooLarge, what+": "+why, "")
		}
		if why := model.SourceFault(s); why != "" {
			return nil, usage(CodeBadValue, what+": "+why, "")
		}
		for _, is := range model.CheckSource(s) {
			if is.Code != model.CodeSourceURLToken {
				return nil, usage(CodeBadValue, what+": "+is.Message, "")
			}
		}
		out = append(out, s)
	}
	return out, nil
}

// sourcesOf is the element's sources, or a usage error for a kind that
// carries none.
func sourcesOf(e element) (*[]model.Source, error) {
	switch e.kind {
	case KindContext:
		return &e.ctx.Sources, nil
	case KindObject:
		return &e.obj.Sources, nil
	case KindField:
		return &e.fld.Sources, nil
	case KindTerm:
		return &e.term.Sources, nil
	case KindRequirement:
		return &e.req.Sources, nil
	case KindMachine:
		return &e.mach.Sources, nil
	case KindTransition:
		return &e.tr.Sources, nil
	case KindRule:
		return &e.rule.Sources, nil
	case KindFlow:
		return &e.flow.Sources, nil
	case KindStep:
		return &e.step.Sources, nil
	}
	return nil, usage(CodeBadValue, "a "+e.kind+" has no sources: cite its machine, context or flow", "")
}

func sourceEdit(ctx context.Context, d Deps, ref, kind string, texts []string, dryRun, replace, clear, ifNotExists bool) (Result[EditOut], error) {
	if !clear && len(texts) == 0 {
		return Result[EditOut]{}, usage(CodeBadValue, "give at least one source (source clear removes them all)", `domainforge source add `+quote(ref)+` --source '{ref: "…"}'`)
	}
	srcs, err := parseSources(texts)
	if err != nil {
		return Result[EditOut]{}, err
	}
	var target element
	e, err := edit(ctx, d, editOpts{dryRun: dryRun}, func(p *model.Project) error {
		var err error
		if target, err = resolve(p, ref, kind); err != nil {
			return err
		}
		dst, err := sourcesOf(target)
		if err != nil {
			return err
		}
		next := srcs
		if !replace {
			next = append([]model.Source{}, (*dst)...)
			for _, s := range srcs {
				if ifNotExists && slices.ContainsFunc(next, func(x model.Source) bool { return model.SameSource(x, s) }) {
					continue
				}
				next = append(next, s)
			}
		}
		if len(next) > model.MaxSources {
			return usage(model.CodeTooLarge, fmt.Sprintf("%s would have %d sources; at most %d", target.label(), len(next), model.MaxSources), "")
		}
		if len(next) == 0 {
			next = nil
		}
		*dst = next
		return nil
	})
	if err != nil {
		return Result[EditOut]{}, err
	}
	return e.result(dryRun, ActionUpdated, target.ref(e.p), nil, []string{"domainforge source list --within " + quote(ref)}), nil
}

// SourceListIn filters the list of sources.
type SourceListIn struct {
	Path   string `json:"path,omitempty" flag:"path" jsonschema:"only sources whose path is this file or directory (a path on this machine, relative to the current directory or absolute; rebased to the source base)"`
	URL    string `json:"url,omitempty" flag:"url" jsonschema:"only sources whose url starts with this"`
	Ref    string `json:"ref,omitempty" flag:"ref" jsonschema:"only sources whose ref contains this (ignoring case)"`
	Within string `json:"within,omitempty" flag:"within" jsonschema:"only sources on this element or inside it (a context, object, machine or flow)"`
}

// SourceRow is one source of one element.
type SourceRow struct {
	Element ElementRef   `json:"element" jsonschema:"the element that holds it"`
	Index   int          `json:"index" jsonschema:"its position in the element's sources, 1 the first"`
	Source  model.Source `json:"source" jsonschema:"the source"`
}

// SourceListOut lists sources.
type SourceListOut struct {
	Sources []SourceRow `json:"sources" jsonschema:"every matching source, in model order"`
	Base    string      `json:"base" jsonschema:"the source base, relative to the project directory (sources.base)"`
	Note    string      `json:"note,omitempty" jsonschema:"why nothing can match, when the path is outside the base"`
}

// SourceList lists every source of the model, filtered.
func SourceList() Op[SourceListIn, SourceListOut] {
	return Op[SourceListIn, SourceListOut]{
		Meta: Meta{Name: "source.list", Path: []string{"source", "list"}, Summary: "List sources: which elements cite a file, a URL or a citation", ReadOnly: true},
		Run: func(_ context.Context, d Deps, in SourceListIn) (Result[SourceListOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[SourceListOut]{}, err
			}
			base := p.SourceBase
			if base == "" {
				base = "."
			}
			out := SourceListOut{Sources: []SourceRow{}, Base: base}
			if err := checkBaseInTree(d, base); err != nil {
				return Result[SourceListOut]{}, err
			}
			var within *element
			if in.Within != "" {
				w, err := resolve(p, in.Within, "")
				if err != nil {
					return Result[SourceListOut]{}, err
				}
				within = &w
			}
			want, matchPath := "", in.Path != ""
			if matchPath {
				rel, ok := rebase(d, base, in.Path)
				if !ok {
					out.Note = fmt.Sprintf("%s is not inside the source base %s, so no source's path can name it", in.Path, base)
					return Result[SourceListOut]{Data: out, Next: []string{}}, nil
				}
				want = rel
			}
			for _, el := range sourceElements(p) {
				if within != nil && !inside(el, *within) {
					continue
				}
				dst, _ := sourcesOf(el)
				for i, s := range *dst {
					if sourceMatches(s, in, matchPath, want) {
						out.Sources = append(out.Sources, SourceRow{Element: el.ref(p), Index: i + 1, Source: s})
					}
				}
			}
			return Result[SourceListOut]{Data: out, Next: []string{}}, nil
		},
	}
}

// sourceMatches applies source list's path, url and ref filters.
func sourceMatches(s model.Source, in SourceListIn, matchPath bool, want string) bool {
	switch {
	case matchPath && !underPath(s.Path, want):
	case in.URL != "" && !strings.HasPrefix(s.URL, in.URL):
	case in.Ref != "" && !strings.Contains(strings.ToLower(s.Ref), strings.ToLower(in.Ref)):
	default:
		return true
	}
	return false
}

// underPath reports whether a source's path is want or lies under it, by
// whole segments ("." is everything).
func underPath(p, want string) bool {
	if p == "" {
		return false
	}
	p = path.Clean(p)
	return want == "." || p == want || strings.HasPrefix(p, want+"/")
}

// rebase turns a path on this machine (relative to the current directory,
// or absolute) into one relative to the source base, clean and with /
// separators; ok is false when it lies outside the base.
func rebase(d Deps, base, given string) (string, bool) {
	baseDir := filepath.Join(projectDirOf(d), filepath.FromSlash(base))
	target := filepath.Clean(given)
	if d.RealPath != nil {
		baseDir, target = d.RealPath(baseDir), d.RealPath(target)
	}
	if filepath.IsAbs(baseDir) != filepath.IsAbs(target) {
		return "", false
	}
	rel, err := filepath.Rel(baseDir, target)
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return "", false
	}
	return rel, true
}

func projectDirOf(d Deps) string {
	if d.ProjectDir == "" {
		return "."
	}
	return d.ProjectDir
}

// checkBaseInTree refuses a source base that leaves the git work tree
// holding the project (the nearest directory above it with a .git; the
// project directory itself when there is none). Natively only: it needs
// RealPath and OpenFiles.
func checkBaseInTree(d Deps, base string) error {
	if d.RealPath == nil || d.OpenFiles == nil || !strings.HasPrefix(base, "..") {
		return nil
	}
	proj := d.RealPath(projectDirOf(d))
	top, inGit := proj, false
	for dir, i := proj, 0; i < 64; dir, i = filepath.Dir(dir), i+1 {
		if hasGit(d, dir) {
			top, inGit = dir, true
			break
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	resolved := d.RealPath(filepath.Join(proj, filepath.FromSlash(base)))
	rel, err := filepath.Rel(top, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(filepath.ToSlash(rel), "../") {
		if !inGit {
			// The hint stays empty: sources: is written by hand, and the
			// advice is no one command (docs/contract.md, Project model).
			return contract.Fail(contract.ExitUsage, CodeSourceBadBase,
				fmt.Sprintf("sources.base %s leaves %s: the project is in no git work tree, so the base must be inside the project directory; set sources.base to a directory inside it, or put the project in a git work tree that also holds %s", base, top, base), "")
		}
		return contract.Fail(contract.ExitUsage, CodeSourceBadBase,
			fmt.Sprintf("sources.base %s leaves %s (the git work tree holding the project, or the project directory when there is none)", base, top), "")
	}
	return nil
}

func hasGit(d Deps, dir string) bool {
	files, err := d.OpenFiles(dir, false)
	if err != nil {
		return false
	}
	defer closeFiles(files)
	_, err = fs.Stat(files, ".git")
	return err == nil
}

func closeFiles(f Files) {
	if c, ok := f.(interface{ Close() error }); ok {
		_ = c.Close()
	}
}

// sourceElements lists every element that carries sources, in model
// order (as model.SourceHolders).
func sourceElements(p *model.Project) []element {
	var out []element
	for _, q := range p.Requirements {
		out = append(out, element{kind: KindRequirement, req: q})
	}
	for _, t := range p.Glossary {
		out = append(out, element{kind: KindTerm, term: t})
	}
	for _, c := range p.Contexts {
		out = append(out, element{kind: KindContext, ctx: c})
		for _, o := range c.Objects {
			out = append(out, element{kind: KindObject, ctx: c, obj: o})
			for _, f := range o.Fields {
				out = append(out, element{kind: KindField, ctx: c, obj: o, fld: f})
			}
			for _, m := range o.Machines {
				out = append(out, element{kind: KindMachine, ctx: c, obj: o, mach: m})
				for _, t := range m.Transitions {
					out = append(out, element{kind: KindTransition, ctx: c, obj: o, mach: m, tr: t})
				}
			}
			for _, r := range o.Rules {
				out = append(out, element{kind: KindRule, ctx: c, obj: o, rule: r})
			}
		}
		for _, f := range c.Flows {
			out = append(out, element{kind: KindFlow, ctx: c, flow: f})
			for _, s := range f.Steps {
				out = append(out, element{kind: KindStep, ctx: c, flow: f, step: s})
			}
		}
	}
	return out
}

// inside reports whether el is w or lies inside it.
func inside(el, w element) bool {
	switch w.kind {
	case KindContext:
		return el.ctx == w.ctx
	case KindObject:
		return el.obj == w.obj
	case KindMachine:
		return el.mach == w.mach
	case KindFlow:
		return el.flow == w.flow
	case KindField:
		return el.fld == w.fld && el.kind == KindField
	case KindTransition:
		return el.tr == w.tr && el.kind == KindTransition
	case KindRule:
		return el.rule == w.rule && el.kind == KindRule
	case KindStep:
		return el.step == w.step && el.kind == KindStep
	case KindTerm:
		return el.term == w.term && el.kind == KindTerm
	case KindRequirement:
		return el.req == w.req && el.kind == KindRequirement
	}
	return false
}
