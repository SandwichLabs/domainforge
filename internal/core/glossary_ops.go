package core

import (
	"context"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// TermView is one glossary term.
type TermView struct {
	Name       string   `json:"name" jsonschema:"the term"`
	Definition string   `json:"definition" jsonschema:"what it means in this domain"`
	Synonyms   []string `json:"synonyms" jsonschema:"other words for it"`
	Forbidden  []string `json:"forbidden" jsonschema:"words not to use for it; validate flags objects and fields named so"`
	URI        string   `json:"uri" jsonschema:"its meta URI"`
}

// TermListOut lists the glossary.
type TermListOut struct {
	Terms []TermView `json:"terms" jsonschema:"every term, in glossary order"`
}

// TermShowOut describes a term and where the model uses it.
type TermShowOut struct {
	TermView
	// UsedBy lists objects and fields named like the term or a synonym
	// (ignoring case); the glossary links to the model by name.
	UsedBy []string `json:"used_by" jsonschema:"objects and fields named like the term or one of its synonyms (case-insensitive)"`
	// Forbidden uses are objects and fields named like a forbidden word.
	ForbiddenUses []string `json:"forbidden_uses" jsonschema:"objects and fields named like one of its forbidden words"`
}

func termView(p *model.Project, t *model.Term) TermView {
	return TermView{Name: t.Name, Definition: t.Definition, Synonyms: nonNilStrings(t.Synonyms), Forbidden: nonNilStrings(t.Forbidden), URI: model.TermURI(p, t)}
}

// TermAddIn adds a term.
type TermAddIn struct {
	Name        string   `json:"name" arg:"name" jsonschema:"the term, free text: Order, Line Item"`
	Definition  string   `json:"definition,omitempty" flag:"definition" jsonschema:"what it means in this domain"`
	Synonyms    []string `json:"synonyms,omitempty" flag:"synonym" jsonschema:"another word for it (repeat the flag for more)"`
	Forbidden   []string `json:"forbidden,omitempty" flag:"forbidden" jsonschema:"a word not to use for it (repeat the flag for more)"`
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
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				if t = model.TermNamed(p, name); t != nil {
					if in.IfNotExists {
						return nil
					}
					return exists("term "+name, "domainforge term show "+quote(name))
				}
				t = &model.Term{Name: name, Definition: strings.TrimSpace(in.Definition), Synonyms: cleanList(in.Synonyms), Forbidden: cleanList(in.Forbidden)}
				p.Glossary = append(p.Glossary, t)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionCreated, termLabel(t), model.TermURI(e.p, t), nil, []string{"domainforge term list"}), nil
		},
	}
}

// TermList lists the glossary.
func TermList() Op[EmptyIn, TermListOut] {
	return Op[EmptyIn, TermListOut]{
		Meta: Meta{Name: "term.list", Path: []string{"term", "list"}, Summary: "List the glossary", ReadOnly: true},
		Run: func(_ context.Context, d Deps, _ EmptyIn) (Result[TermListOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[TermListOut]{}, err
			}
			out := TermListOut{Terms: []TermView{}}
			for _, t := range p.Glossary {
				out.Terms = append(out.Terms, termView(p, t))
			}
			return Result[TermListOut]{Data: out, Next: []string{}}, nil
		},
	}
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
			t, err := findTerm(p, in.Term)
			if err != nil {
				return Result[TermShowOut]{}, err
			}
			out := TermShowOut{TermView: termView(p, t), UsedBy: []string{}, ForbiddenUses: []string{}}
			uses := func(words []string) []string {
				out := []string{}
				for _, c := range p.Contexts {
					for _, o := range c.Objects {
						if namedLike(o.Name, words) {
							out = append(out, objLabel(c, o))
						}
						for _, f := range o.Fields {
							if namedLike(f.Name, words) {
								out = append(out, fieldLabel(c, o, f))
							}
						}
					}
				}
				return out
			}
			out.UsedBy = uses(append([]string{t.Name}, t.Synonyms...))
			out.ForbiddenUses = uses(t.Forbidden)
			return Result[TermShowOut]{Data: out, Next: []string{}}, nil
		},
	}
}

// namedLike reports whether an identifier spells one of words, ignoring
// case, spaces and underscores (LineItem is "Line Item").
func namedLike(name string, words []string) bool {
	norm := func(s string) string {
		return strings.ToLower(strings.NewReplacer(" ", "", "_", "", "-", "").Replace(s))
	}
	return slices.ContainsFunc(words, func(w string) bool { return w != "" && norm(w) == norm(name) })
}

// TermEditIn changes a term. Each option is applied only when given.
type TermEditIn struct {
	Term       string    `json:"term" arg:"term" jsonschema:"the term's name"`
	Definition *string   `json:"definition,omitempty" flag:"definition" jsonschema:"what it means; empty clears"`
	Synonyms   *[]string `json:"synonyms,omitempty" flag:"synonym" jsonschema:"replace the synonyms (repeat the flag; --synonym '' clears)"`
	Forbidden  *[]string `json:"forbidden,omitempty" flag:"forbidden" jsonschema:"replace the forbidden words (repeat the flag; --forbidden '' clears)"`
	DryRun     bool      `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// TermEdit changes a term's definition, synonyms or forbidden words.
func TermEdit() Op[TermEditIn, EditOut] {
	return Op[TermEditIn, EditOut]{
		Meta: Meta{Name: "term.edit", Path: []string{"term", "edit"}, Summary: "Change a glossary term's definition, synonyms or forbidden words"},
		Run: func(ctx context.Context, d Deps, in TermEditIn) (Result[EditOut], error) {
			if in.Definition == nil && in.Synonyms == nil && in.Forbidden == nil {
				return Result[EditOut]{}, usage(CodeNothingToChange, "give at least one of --definition, --synonym, --forbidden", "")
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
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, termLabel(t), model.TermURI(e.p, t), nil, []string{"domainforge term show " + quote(t.Name)}), nil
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
		Meta: Meta{Name: "term.rm", Path: []string{"term", "rm"}, Summary: "Remove a glossary term"},
		Run: func(ctx context.Context, d Deps, in TermRmIn) (Result[EditOut], error) {
			return remove(ctx, d, RmIn{Ref: in.Term, Kind: KindTerm, Yes: in.Yes, DryRun: in.DryRun}, "term rm")
		},
	}
}
