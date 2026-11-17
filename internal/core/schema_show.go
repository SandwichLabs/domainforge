package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// TermRef is a reference to a schema.org term.
type TermRef struct {
	ID    string `json:"id" jsonschema:"schema.org term, e.g. schema:Order"`
	Kind  string `json:"kind" jsonschema:"type, property, enumeration, member or datatype"`
	Label string `json:"label" jsonschema:"human-readable label"`
}

// PropertyRef is a property a type may have, with the types its values take.
type PropertyRef struct {
	ID    string   `json:"id" jsonschema:"schema.org property, e.g. schema:orderedItem"`
	Label string   `json:"label" jsonschema:"human-readable label"`
	Range []string `json:"range" jsonschema:"types the property's values may take"`
}

// InheritedProperties are the properties a type gets from one ancestor.
type InheritedProperties struct {
	From       TermRef       `json:"from" jsonschema:"the ancestor that defines them"`
	Properties []PropertyRef `json:"properties" jsonschema:"properties defined on that ancestor"`
}

// SchemaTerm is the full description of one schema.org term. Lists that do
// not apply to the term's kind are empty, never null.
type SchemaTerm struct {
	TermRef
	Description  string                `json:"description" jsonschema:"schema.org's description, as plain text"`
	Section      string                `json:"section" jsonschema:"core, pending, or the extension that defines it"`
	SupersededBy string                `json:"superseded_by" jsonschema:"the term to use instead, if this one is superseded"`
	Parents      []TermRef             `json:"parents" jsonschema:"supertypes, superproperties, or a member's enumeration"`
	Properties   []PropertyRef         `json:"properties" jsonschema:"types: properties defined directly on this type"`
	Inherited    []InheritedProperties `json:"inherited" jsonschema:"types: properties inherited from each ancestor, nearest first"`
	Members      []TermRef             `json:"members" jsonschema:"enumerations: the allowed values"`
	Domain       []TermRef             `json:"domain" jsonschema:"properties: types that may have this property"`
	Range        []TermRef             `json:"range" jsonschema:"properties: types its values may take"`
}

// SchemaShowIn is the input to schema.show.
type SchemaShowIn struct {
	ID string `json:"id" arg:"id" jsonschema:"schema.org term: schema:Order, Order or https://schema.org/Order"`
}

// SchemaShow describes one schema.org term.
func SchemaShow() Op[SchemaShowIn, SchemaTerm] {
	return Op[SchemaShowIn, SchemaTerm]{
		Meta: Meta{
			Name:     "schema.show",
			Path:     []string{"schema", "show"},
			Tool:     "schema_show",
			Summary:  "Describe a schema.org type, property or enumeration",
			ReadOnly: true,
		},
		Run: runSchemaShow,
	}
}

func runSchemaShow(ctx context.Context, d Deps, in SchemaShowIn) (Result[SchemaTerm], error) {
	id, err := TermID(in.ID)
	if err != nil {
		return Result[SchemaTerm]{}, err
	}
	if d.Schema == nil {
		return Result[SchemaTerm]{}, fmt.Errorf("schema.show: no SchemaDB in Deps")
	}
	term, err := d.Schema.Show(ctx, id)
	if err != nil {
		return Result[SchemaTerm]{}, fmt.Errorf("schema.show: %w", err)
	}
	next := []string{"domainforge schema tree " + term.ID}
	if term.SupersededBy != "" {
		next = append([]string{"domainforge schema show " + term.SupersededBy}, next...)
	}
	return Result[SchemaTerm]{Data: term, Next: next}, nil
}

// TermID normalizes a user-supplied schema.org reference to its CURIE:
// "Order", "schema:Order" and "https://schema.org/Order" all become
// "schema:Order".
func TermID(s string) (string, error) {
	s = strings.TrimSpace(s)
	for _, p := range []string{"https://schema.org/", "http://schema.org/", "schema:"} {
		s = strings.TrimPrefix(s, p)
	}
	if s == "" || strings.ContainsAny(s, " /:") {
		return "", contract.Fail(contract.ExitUsage, "schema.bad_id",
			fmt.Sprintf("%q is not a schema.org term; use a name like schema:Order", s),
			`domainforge schema search "<what you are modelling>"`)
	}
	return "schema:" + s, nil
}

// TermNotFound is the error a SchemaDB returns for an unknown term.
func TermNotFound(id string) error {
	return contract.Fail(contract.ExitNotFound, "schema.not_found",
		id+" is not in the schema.org database",
		`domainforge schema search "`+strings.TrimPrefix(id, "schema:")+`"`)
}
