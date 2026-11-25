package core

import (
	"context"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// TermView is one glossary term.
type TermView struct {
	Name       string         `json:"name" jsonschema:"the term"`
	Definition string         `json:"definition" jsonschema:"what it means in this domain"`
	Synonyms   []string       `json:"synonyms" jsonschema:"other words for it"`
	Forbidden  []string       `json:"forbidden" jsonschema:"words not to use for it; validate flags objects and fields named so"`
	Sources    []model.Source `json:"sources,omitempty" jsonschema:"where it comes from: citations and code locations"`
	Shard      string         `json:"shard,omitempty" jsonschema:"the shard of glossary/ it is in (dir layout)"`
	URI        string         `json:"uri" jsonschema:"its meta URI"`
}

// TermListOut lists the glossary.
type TermListOut struct {
	Terms []TermView `json:"terms" jsonschema:"every term, in glossary order"`
	// Usage is set with usage: one entry per term, in the same order.
	Usage []TermUsage `json:"usage,omitempty" jsonschema:"with usage: where each term is used, in glossary order"`
}

// TermShowOut describes a term and where the model uses it.
type TermShowOut struct {
	TermView
	Import string `json:"import,omitempty" jsonschema:"the import it belongs to (read-only here); empty for this project's own"`
	// UsedBy lists objects and fields named like the term or a synonym
	// (ignoring case); the glossary links to the model by name.
	UsedBy []string `json:"used_by" jsonschema:"objects and fields named like the term or one of its synonyms (case-insensitive)"`
	// Forbidden uses are objects and fields named like a forbidden word.
	ForbiddenUses []string `json:"forbidden_uses" jsonschema:"objects and fields named like one of its forbidden words"`
}

func termView(p *model.Project, t *model.Term) TermView {
	v := TermView{Name: t.Name, Definition: t.Definition, Synonyms: nonNilStrings(t.Synonyms), Forbidden: nonNilStrings(t.Forbidden), Sources: t.Sources, URI: model.TermURI(p, t)}
	if p.GlossaryInDir() {
		v.Shard = t.Shard
	}
	return v
}

// TermAddIn adds a term.
type TermAddIn struct {
	Name        string   `json:"name" arg:"name" jsonschema:"the term, free text: Order, Line Item"`
	Definition  string   `json:"definition,omitempty" flag:"definition" jsonschema:"what it means in this domain"`
	Synonyms    []string `json:"synonyms,omitempty" flag:"synonym" jsonschema:"another word for it (repeat the flag for more)"`
	Forbidden   []string `json:"forbidden,omitempty" flag:"forbidden" jsonschema:"a word not to use for it (repeat the flag for more)"`
	Shard       *string  `json:"shard,omitempty" flag:"shard" jsonschema:"the shard of glossary/ to add it to (dir layout; default the first shard)"`
	IfNotExists bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when the term already exists"`
	DryRun      bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// TermAdd adds a glossary term.
func TermAdd() Op[TermAddIn, EditOut] {
	return Op[TermAddIn, EditOut]{
		Meta: Meta{Name: "term.add", Path: []string{"term", "add"}, Summary: "Add a term to the glossary"},
		Run: func(ctx context.Context, d Deps, in TermAddIn) (Result[EditOut], error) {
			name := strings.TrimSpace(in.Name)
			if name == "" {
				return Result[EditOut]{}, usage(model.CodeInvalidName, "a glossary term needs a name", "")
			}
			var t *model.Term
			var notes []contract.Problem
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				if err := checkShardFlag(p, model.GlossaryDir, in.Shard); err != nil {
					return err
				}
				if t = model.TermNamed(p, name); t != nil {
					if in.IfNotExists {
						return nil
					}
					return exists("term "+name, "domainforge term show "+quote(name))
				}
				t = &model.Term{Name: name, Definition: strings.TrimSpace(in.Definition), Synonyms: cleanList(in.Synonyms), Forbidden: cleanList(in.Forbidden)}
				notes = placeNew(p, model.GlossaryDir, "term "+name, in.Shard, &t.Shard)
				p.Glossary = append(p.Glossary, t)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			r := e.result(in.DryRun, ActionCreated, termEl(t).ref(e.p), nil, []string{"domainforge term list"})
			r.Problems = append(r.Problems, notes...)
			r.Data.Totals.Info += len(notes)
			return r, nil
		},
	}
}

// TermListIn asks for the glossary, optionally with each term's usage.
type TermListIn struct {
	Usage bool `json:"usage,omitempty" flag:"usage" jsonschema:"also report, per term, the objects and fields named like it or a synonym, and those named like a forbidden word (usage), in one read"`
}

// TermUsage is where the model uses one term (term list --usage).
type TermUsage struct {
	Term          string   `json:"term" jsonschema:"the term"`
	UsedBy        []string `json:"used_by" jsonschema:"objects and fields named like the term or one of its synonyms (case-insensitive)"`
	ForbiddenUses []string `json:"forbidden_uses" jsonschema:"objects and fields named like one of its forbidden words"`
}

// TermList lists the glossary.
func TermList() Op[TermListIn, TermListOut] {
	return Op[TermListIn, TermListOut]{
		Meta: Meta{Name: "term.list", Path: []string{"term", "list"}, Summary: "List the glossary, optionally with where each term is used", ReadOnly: true},
		Run: func(_ context.Context, d Deps, in TermListIn) (Result[TermListOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[TermListOut]{}, err
			}
			out := TermListOut{Terms: []TermView{}}
			var ix nameIndex
			if in.Usage {
				ix = newNameIndex(p)
			}
			for _, t := range p.Glossary {
				out.Terms = append(out.Terms, termView(p, t))
				if in.Usage {
					used, forbidden := ix.uses(t)
					out.Usage = append(out.Usage, TermUsage{Term: t.Name, UsedBy: used, ForbiddenUses: forbidden})
				}
			}
			if in.Usage && out.Usage == nil {
				out.Usage = []TermUsage{}
			}
			return Result[TermListOut]{Data: out, Next: []string{}}, nil
		},
	}
}

// termUses lists the objects and fields named like t or a synonym, and
// those named like a forbidden word.
func termUses(p *model.Project, t *model.Term) (used, forbidden []string) {
	return newNameIndex(p).uses(t)
}

// nameIndex holds every object and field label in model order, and the
// positions of each normalised name, so usage is one pass over the model
// rather than one per term.
type nameIndex struct {
	labels []string
	byName map[string][]int
}

func newNameIndex(p *model.Project) nameIndex {
	ix := nameIndex{byName: map[string][]int{}}
	add := func(name, label string) {
		k := normName(name)
		ix.byName[k] = append(ix.byName[k], len(ix.labels))
		ix.labels = append(ix.labels, label)
	}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			add(o.Name, objLabel(c, o))
			for _, f := range o.Fields {
				add(f.Name, fieldLabel(c, o, f))
			}
		}
	}
	return ix
}

// uses is termUses on the index.
func (ix nameIndex) uses(t *model.Term) (used, forbidden []string) {
	pick := func(words []string) []string {
		seen := map[string]bool{}
		var at []int
		for _, w := range words {
			if k := normName(w); w != "" && !seen[k] {
				seen[k] = true
				at = append(at, ix.byName[k]...)
			}
		}
		slices.Sort(at)
		out := make([]string, 0, len(at))
		for _, i := range at {
			out = append(out, ix.labels[i])
		}
		return out
	}
	return pick(append([]string{t.Name}, t.Synonyms...)), pick(t.Forbidden)
}

// normName is how the glossary compares names: case, spaces, underscores
// and hyphens ignored (LineItem is "Line Item").
func normName(s string) string {
	return strings.ToLower(strings.NewReplacer(" ", "", "_", "", "-", "").Replace(s))
}

// TermShowIn names a term.
type TermShowIn struct {
	Term string `json:"term" arg:"term" jsonschema:"the term's name or meta URI"`
}

// TermShow describes a term and the objects and fields named like it.
func TermShow() Op[TermShowIn, TermShowOut] {
	return Op[TermShowIn, TermShowOut]{
		Meta: Meta{Name: "term.show", Path: []string{"term", "show"}, Summary: "Show a glossary term and the objects and fields named like it", ReadOnly: true},
		Run: func(_ context.Context, d Deps, in TermShowIn) (Result[TermShowOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[TermShowOut]{}, err
			}
			e, imp, err := resolveRead(d, p, in.Term, KindTerm)
			if err != nil {
				return Result[TermShowOut]{}, err
			}
			t := e.term
			if imp != nil {
				out := TermShowOut{TermView: termView(imp.Project, t), Import: imp.Name}
				out.UsedBy, out.ForbiddenUses = termUses(p, t)
				return Result[TermShowOut]{Data: out, Next: []string{}}, nil
			}
			out := TermShowOut{TermView: termView(p, t)}
			out.UsedBy, out.ForbiddenUses = termUses(p, t)
			return Result[TermShowOut]{Data: out, Next: []string{}}, nil
		},
	}
}

// TermEditIn changes a term. Each option is applied only when given.
type TermEditIn struct {
	Term       string    `json:"term" arg:"term" jsonschema:"the term's name"`
	Definition *string   `json:"definition,omitempty" flag:"definition" jsonschema:"what it means; empty clears"`
	Synonyms   *[]string `json:"synonyms,omitempty" flag:"synonym" jsonschema:"replace the synonyms (an empty one clears)"`
	Forbidden  *[]string `json:"forbidden,omitempty" flag:"forbidden" jsonschema:"replace the forbidden words (an empty one clears)"`
	Shard      *string   `json:"shard,omitempty" flag:"shard" jsonschema:"move it to this shard of glossary/ (dir layout)"`
	DryRun     bool      `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// TermEdit changes a term's definition, synonyms or forbidden words.
func TermEdit() Op[TermEditIn, EditOut] {
	return Op[TermEditIn, EditOut]{
		Meta: Meta{Name: "term.edit", Path: []string{"term", "edit"}, Summary: "Change a glossary term's definition, synonyms or forbidden words"},
		Run: func(ctx context.Context, d Deps, in TermEditIn) (Result[EditOut], error) {
			if in.Definition == nil && in.Synonyms == nil && in.Forbidden == nil && in.Shard == nil {
				return Result[EditOut]{}, usage(CodeNothingToChange, "give at least one of definition, synonyms, forbidden, shard", "")
			}
			var t *model.Term
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if t, err = findTerm(p, in.Term); err != nil {
					return err
				}
				setPtr(&t.Definition, in.Definition)
				if in.Synonyms != nil {
					t.Synonyms = cleanList(*in.Synonyms)
				}
				if in.Forbidden != nil {
					t.Forbidden = cleanList(*in.Forbidden)
				}
				if err := checkShardFlag(p, model.GlossaryDir, in.Shard); err != nil {
					return err
				}
				setPtr(&t.Shard, in.Shard)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, termEl(t).ref(e.p), nil, []string{"domainforge term show " + quote(t.Name)}), nil
		},
	}
}

// TermRenameIn renames a term.
type TermRenameIn struct {
	Term    string `json:"term" arg:"term" jsonschema:"the term's name"`
	NewName string `json:"new_name" arg:"new-name" jsonschema:"its new name"`
	DryRun  bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// TermRename renames a term, keeping its identity.
func TermRename() Op[TermRenameIn, EditOut] {
	return Op[TermRenameIn, EditOut]{
		Meta: Meta{Name: "term.rename", Path: []string{"term", "rename"}, Summary: "Rename a glossary term, keeping its identity"},
		Run: func(ctx context.Context, d Deps, in TermRenameIn) (Result[EditOut], error) {
			return renameAs(ctx, d, RenameIn{Ref: in.Term, NewName: in.NewName, Kind: KindTerm, DryRun: in.DryRun}, "term rename")
		},
	}
}

// TermRmIn removes a term.
type TermRmIn struct {
	Term   string `json:"term" arg:"term" jsonschema:"the term's name"`
	Yes    bool   `json:"yes,omitempty" flag:"yes" short:"y" jsonschema:"confirm the removal"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// TermRm removes a glossary term.
func TermRm() Op[TermRmIn, EditOut] {
	return Op[TermRmIn, EditOut]{
		Meta: Meta{Name: "term.rm", Destructive: true, Path: []string{"term", "rm"}, Summary: "Remove a glossary term"},
		Run: func(ctx context.Context, d Deps, in TermRmIn) (Result[EditOut], error) {
			return remove(ctx, d, RmIn{Ref: in.Term, Kind: KindTerm, Yes: in.Yes, DryRun: in.DryRun}, "term rm")
		},
	}
}
