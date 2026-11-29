package core

import (
	"context"
	"slices"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// RequirementView is one requirement.
type RequirementView struct {
	ID         string         `json:"id" jsonschema:"its ID: REQ-001"`
	Title      string         `json:"title" jsonschema:"a short title"`
	Status     string         `json:"status" jsonschema:"draft, accepted, done or dropped"`
	Body       string         `json:"body" jsonschema:"the requirement's text"`
	Acceptance []string       `json:"acceptance" jsonschema:"acceptance criteria"`
	ExternalID string         `json:"external_id,omitempty" jsonschema:"the ID another system gives it"`
	Sources    []model.Source `json:"sources,omitempty" jsonschema:"where it comes from: citations and code locations"`
	Shard      string         `json:"shard,omitempty" jsonschema:"the shard of requirements/ it is in (dir layout)"`
	URI        string         `json:"uri" jsonschema:"its meta URI"`
}

// ReqListOut lists requirements.
type ReqListOut struct {
	Requirements []RequirementView `json:"requirements" jsonschema:"requirements, in file order"`
}

// ReqShowOut describes a requirement and the objects that link it.
type ReqShowOut struct {
	RequirementView
	Import   string            `json:"import,omitempty" jsonschema:"the import it belongs to (read-only here); empty for this project's own"`
	LinkedBy []model.Reference `json:"linked_by" jsonschema:"objects that link it"`
}

func reqView(p *model.Project, q *model.Requirement) RequirementView {
	v := RequirementView{ID: q.ID, Title: q.Title, Status: q.Status, Body: q.Body, Acceptance: nonNilStrings(q.Acceptance),
		ExternalID: q.ExternalID, Sources: q.Sources, URI: model.RequirementURI(p, q)}
	if p.RequirementsInDir() {
		v.Shard = q.Shard
	}
	return v
}

// ReqAddIn adds a requirement.
type ReqAddIn struct {
	Title       string   `json:"title" flag:"title" jsonschema:"a short title: Place an order"`
	Body        string   `json:"body,omitempty" flag:"body" jsonschema:"the requirement's text"`
	Status      string   `json:"status,omitempty" flag:"status" jsonschema:"draft (the default), accepted, done or dropped"`
	Acceptance  []string `json:"acceptance,omitempty" flag:"acceptance" jsonschema:"an acceptance criterion (repeat the flag for more)"`
	ExternalID  string   `json:"external_id,omitempty" flag:"external-id" jsonschema:"the ID another system gives it (a tracker, a statute): unique, ignoring case"`
	Shard       *string  `json:"shard,omitempty" flag:"shard" jsonschema:"the shard of requirements/ to add it to (dir layout; default the first shard)"`
	IfNotExists bool     `json:"if_not_exists,omitempty" flag:"if-not-exists" jsonschema:"succeed without changes when a requirement with this title exists"`
	DryRun      bool     `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ReqAdd adds a requirement with the next REQ-nnn ID.
func ReqAdd() Op[ReqAddIn, EditOut] {
	return Op[ReqAddIn, EditOut]{
		Meta: Meta{Name: "req.add", Path: []string{"req", "add"}, Summary: "Add a requirement; it takes the next REQ-nnn ID"},
		Run: func(ctx context.Context, d Deps, in ReqAddIn) (Result[EditOut], error) {
			title := strings.TrimSpace(in.Title)
			if title == "" {
				return Result[EditOut]{}, usage(model.CodeBadValue, "a requirement needs a title", `domainforge req add --title "Place an order"`)
			}
			if err := oneOf("status", in.Status, model.RequirementStatuses()); err != nil {
				return Result[EditOut]{}, err
			}
			var q *model.Requirement
			var notes []contract.Problem
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				if err := checkShardFlag(p, model.RequirementsDir, in.Shard); err != nil {
					return err
				}
				for _, r := range p.Requirements {
					if r.Title == title {
						if in.IfNotExists {
							q = r
							return nil
						}
						return exists("requirement "+r.ID+" ("+title+")", "domainforge req show "+r.ID)
					}
				}
				status := in.Status
				if status == "" {
					status = "draft"
				}
				if err := checkExternalID(p, in.ExternalID, nil); err != nil {
					return err
				}
				q = &model.Requirement{ID: model.NextRequirementID(p), Title: title, Status: status,
					Body: strings.TrimSpace(in.Body), Acceptance: cleanList(in.Acceptance), ExternalID: in.ExternalID}
				notes = placeNew(p, model.RequirementsDir, "requirement "+q.ID, in.Shard, &q.Shard)
				p.Requirements = append(p.Requirements, q)
				return nil
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			r := e.result(in.DryRun, ActionCreated, reqEl(q).ref(e.p), nil,
				[]string{"domainforge req link " + q.ID + " <Context.Object>"})
			r.Problems = append(r.Problems, notes...)
			r.Data.Totals.Info += len(notes)
			return r, nil
		},
	}
}

// ReqListIn filters the requirement list.
type ReqListIn struct {
	Status string `json:"status,omitempty" flag:"status" jsonschema:"only requirements with this status"`
}

// ReqList lists requirements.
func ReqList() Op[ReqListIn, ReqListOut] {
	return Op[ReqListIn, ReqListOut]{
		Meta: Meta{Name: "req.list", Path: []string{"req", "list"}, Summary: "List requirements, optionally of one status", ReadOnly: true},
		Run: func(_ context.Context, d Deps, in ReqListIn) (Result[ReqListOut], error) {
			if err := oneOf("status", in.Status, model.RequirementStatuses()); err != nil {
				return Result[ReqListOut]{}, err
			}
			p, _, err := loadProject(d)
			if err != nil {
				return Result[ReqListOut]{}, err
			}
			out := ReqListOut{Requirements: []RequirementView{}}
			for _, q := range p.Requirements {
				if in.Status == "" || q.Status == in.Status {
					out.Requirements = append(out.Requirements, reqView(p, q))
				}
			}
			return Result[ReqListOut]{Data: out, Next: []string{}}, nil
		},
	}
}

// ReqShowIn names a requirement.
type ReqShowIn struct {
	ID string `json:"id" arg:"id" jsonschema:"the requirement: REQ-001"`
}

// ReqShow describes a requirement and the objects that link it.
func ReqShow() Op[ReqShowIn, ReqShowOut] {
	return Op[ReqShowIn, ReqShowOut]{
		Meta: Meta{Name: "req.show", Path: []string{"req", "show"}, Summary: "Show a requirement and the objects that link it", ReadOnly: true},
		Run: func(_ context.Context, d Deps, in ReqShowIn) (Result[ReqShowOut], error) {
			p, _, err := loadProject(d)
			if err != nil {
				return Result[ReqShowOut]{}, err
			}
			if imp := declaredImport(p, strings.TrimSpace(in.ID)); imp != nil {
				e, _, err := resolveRead(d, p, in.ID, KindRequirement)
				if err != nil {
					return Result[ReqShowOut]{}, err
				}
				return Result[ReqShowOut]{Data: ReqShowOut{RequirementView: reqView(imp.Project, e.req), Import: imp.Name,
					LinkedBy: model.RequirementLinks(p, imp.Name+":"+e.req.ID)}, Next: []string{}}, nil
			}
			q, err := findRequirement(p, in.ID)
			if err != nil {
				return Result[ReqShowOut]{}, err
			}
			return Result[ReqShowOut]{Data: ReqShowOut{RequirementView: reqView(p, q), LinkedBy: model.RequirementLinks(p, q.ID)}, Next: []string{}}, nil
		},
	}
}

// ReqEditIn changes a requirement. Each option is applied only when given.
type ReqEditIn struct {
	ID         string    `json:"id" arg:"id" jsonschema:"the requirement: REQ-001"`
	Title      *string   `json:"title,omitempty" flag:"title" jsonschema:"a short title"`
	Body       *string   `json:"body,omitempty" flag:"body" jsonschema:"the requirement's text; empty clears"`
	Status     *string   `json:"status,omitempty" flag:"status" jsonschema:"draft, accepted, done or dropped"`
	Acceptance *[]string `json:"acceptance,omitempty" flag:"acceptance" jsonschema:"replace the acceptance criteria (an empty one clears)"`
	ExternalID *string   `json:"external_id,omitempty" flag:"external-id" jsonschema:"the ID another system gives it; empty clears"`
	Shard      *string   `json:"shard,omitempty" flag:"shard" jsonschema:"move it to this shard of requirements/ (dir layout)"`
	DryRun     bool      `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ReqEdit changes a requirement's title, body, status or acceptance criteria.
func ReqEdit() Op[ReqEditIn, EditOut] {
	return Op[ReqEditIn, EditOut]{
		Meta: Meta{Name: "req.edit", Path: []string{"req", "edit"}, Summary: "Change a requirement's title, body, status or acceptance criteria"},
		Run: func(ctx context.Context, d Deps, in ReqEditIn) (Result[EditOut], error) {
			if in.Title == nil && in.Body == nil && in.Status == nil && in.Acceptance == nil && in.ExternalID == nil && in.Shard == nil {
				return Result[EditOut]{}, usage(CodeNothingToChange, "give at least one of title, body, status, acceptance, external ID, shard", "")
			}
			if in.Title != nil && strings.TrimSpace(*in.Title) == "" {
				return Result[EditOut]{}, usage(model.CodeBadValue, "a requirement's title cannot be empty", "")
			}
			if in.Status != nil {
				if *in.Status == "" {
					return Result[EditOut]{}, usage(model.CodeBadValue, "a requirement's status cannot be empty", "")
				}
				if err := oneOf("status", *in.Status, model.RequirementStatuses()); err != nil {
					return Result[EditOut]{}, err
				}
			}
			var q *model.Requirement
			e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
				var err error
				if q, err = findRequirement(p, in.ID); err != nil {
					return err
				}
				setPtr(&q.Title, in.Title)
				setPtr(&q.Body, in.Body)
				setPtr(&q.Status, in.Status)
				if in.Acceptance != nil {
					q.Acceptance = cleanList(*in.Acceptance)
				}
				return setReqLabels(p, q, in.ExternalID, in.Shard)
			})
			if err != nil {
				return Result[EditOut]{}, err
			}
			return e.result(in.DryRun, ActionUpdated, reqEl(q).ref(e.p), nil, []string{"domainforge req show " + q.ID}), nil
		},
	}
}

// ReqRmIn removes a requirement.
type ReqRmIn struct {
	ID     string `json:"id" arg:"id" jsonschema:"the requirement: REQ-001"`
	Yes    bool   `json:"yes,omitempty" flag:"yes" short:"y" jsonschema:"confirm the removal"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ReqRm removes a requirement and every object's link to it. Its ID is
// not reused while a higher one exists.
func ReqRm() Op[ReqRmIn, EditOut] {
	return Op[ReqRmIn, EditOut]{
		Meta: Meta{Name: "req.rm", Destructive: true, Path: []string{"req", "rm"}, Summary: "Remove a requirement and the objects' links to it"},
		Run: func(ctx context.Context, d Deps, in ReqRmIn) (Result[EditOut], error) {
			ref := in.ID
			if p, _, err := loadProject(d); err == nil {
				if q, err, ok := externalIDRequirement(p, strings.TrimSpace(in.ID)); ok {
					if err != nil {
						return Result[EditOut]{}, err
					}
					ref = q.ID // the requirement commands read an external ID
				}
			}
			return remove(ctx, d, RmIn{Ref: ref, Kind: KindRequirement, Yes: in.Yes, DryRun: in.DryRun}, "req rm")
		},
	}
}

// ReqLinkIn links a requirement and an object.
type ReqLinkIn struct {
	ID     string `json:"id" arg:"id" jsonschema:"the requirement: REQ-001"`
	Object string `json:"object" arg:"object" jsonschema:"the object: Context.Object"`
	DryRun bool   `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the changes without writing"`
}

// ReqLink links an object to a requirement (the object's requirements:).
// Linking twice changes nothing.
func ReqLink() Op[ReqLinkIn, EditOut] {
	return Op[ReqLinkIn, EditOut]{
		Meta: Meta{Name: "req.link", Path: []string{"req", "link"}, Summary: "Link a requirement to the object that realises it"},
		Run: func(ctx context.Context, d Deps, in ReqLinkIn) (Result[EditOut], error) {
			return reqLink(ctx, d, in, true)
		},
	}
}

// ReqUnlink removes an object's link to a requirement.
func ReqUnlink() Op[ReqLinkIn, EditOut] {
	return Op[ReqLinkIn, EditOut]{
		Meta: Meta{Name: "req.unlink", Path: []string{"req", "unlink"}, Summary: "Remove an object's link to a requirement"},
		Run: func(ctx context.Context, d Deps, in ReqLinkIn) (Result[EditOut], error) {
			return reqLink(ctx, d, in, false)
		},
	}
}

func reqLink(ctx context.Context, d Deps, in ReqLinkIn, link bool) (Result[EditOut], error) {
	var c *model.Context
	var o *model.Object
	var q *model.Requirement
	id := ""              // the link as written: REQ-nnn, or Import:REQ-nnn for an imported one
	var imp *model.Import // the import an imported requirement belongs to
	e, err := edit(ctx, d, editOpts{dryRun: in.DryRun}, func(p *model.Project) error {
		var err error
		if imp = declaredImport(p, strings.TrimSpace(in.ID)); imp != nil {
			// A link to an imported requirement is a local write naming
			// the import; unlinking needs no load of it.
			if link {
				var el element
				if el, _, err = resolveRead(d, p, in.ID, KindRequirement); err != nil {
					return err
				}
				q = el.req
			} else {
				_, rest, _ := model.SplitImport(strings.TrimSpace(in.ID))
				q = &model.Requirement{ID: rest}
			}
			id = imp.Name + ":" + q.ID
		} else {
			if q, err = findRequirement(p, in.ID); err != nil {
				return err
			}
			id = q.ID
		}
		if c, o, err = findObject(p, in.Object); err != nil {
			return err
		}
		has := slices.Contains(o.Requirements, id)
		switch {
		case link && !has:
			o.Requirements = append(o.Requirements, id)
		case !link && has:
			o.Requirements = slices.DeleteFunc(o.Requirements, func(x string) bool { return x == id })
		case !link:
			return notFound("a link from "+objLabel(c, o)+" to "+id, "domainforge req show "+id)
		}
		return nil
	})
	if err != nil {
		return Result[EditOut]{}, err
	}
	rel := RelUnlinked
	if link {
		rel = RelLinked
	}
	other := reqEl(q).ref(e.p)
	if imp != nil {
		other = ElementRef{Kind: KindRequirement, Label: "requirement " + id, Paths: []string{}}
		if imp.Loaded() {
			other.URI = model.RequirementURI(imp.Project, q)
		}
	}
	return e.result(in.DryRun, ActionUpdated, objEl(c, o).ref(e.p), relate(rel, other), []string{"domainforge req show " + id}), nil
}
