package core

import (
	"embed"
	"fmt"
	"slices"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// The templates init starts a project from are apply documents embedded in
// the binary (they build for js too). commerce.yaml is a copy of
// examples/checkout/model.yaml (TestTemplates_CommerceIsTheCheckoutExample
// keeps the one source of truth); the others are written here. Each must
// validate with no errors and generate (TestTemplates_ValidateAndGenerate).

//go:embed templates/*.yaml
var templateFS embed.FS

// TemplateInfo describes a template, for init --help and the TUI.
type TemplateInfo struct {
	Name     string   `json:"name" jsonschema:"the template, as init --template takes it"`
	Title    string   `json:"title" jsonschema:"how it is shown"`
	Summary  string   `json:"summary" jsonschema:"one line on what it is for"`
	Contains []string `json:"contains" jsonschema:"what a project made from it starts with"`
}

var templates = []TemplateInfo{
	{Name: "blank", Title: "Blank", Summary: "An empty project: no contexts, terms or requirements",
		Contains: []string{"domainforge.yaml, an empty glossary and no requirements"}},
	{Name: "crud", Title: "CRUD service", Summary: "One context with one aggregate to create, read, update and delete",
		Contains: []string{"context Catalog", "aggregate Item: id, name, description, createdAt", "requirement REQ-001 Manage items"}},
	{Name: "commerce", Title: "Commerce", Summary: "The checkout example: orders, their lines and payments",
		Contains: []string{"contexts Ordering and Payments", "aggregates Order, Customer and Payment", "an order lifecycle with a guard, two rules with tests",
			"flow PlaceOrder", "3 glossary terms, 2 requirements"}},
	{Name: "booking", Title: "Booking", Summary: "Resources and the bookings made for them, with a guarded lifecycle",
		Contains: []string{"context Booking", "aggregates Resource and Booking", "lifecycle Requested → Confirmed → Cancelled or Completed, the confirm guarded",
			"rule R-001: a booking ends after it starts", "2 glossary terms, 1 requirement"}},
	{Name: "event-sourced", Title: "Event-sourced", Summary: "An aggregate whose lifecycle its domain events drive, and the flow that raises one",
		Contains: []string{"context Accounts", "aggregate Account with six domain events", "lifecycle Open, Frozen, Closed driven by the events (a guarded withdrawal)",
			"rule R-001: the balance is never below zero", "flow WithdrawMoney"}},
}

// ProjectTemplates lists the templates init takes, blank first.
func ProjectTemplates() []TemplateInfo { return slices.Clone(templates) }

// Templates are the names init --template takes.
func Templates() []string {
	out := make([]string, len(templates))
	for i, t := range templates {
		out[i] = t.Name
	}
	return out
}

// templateDocument is a template's apply document without its project:
// section (the new project keeps its own name and namespace); nil for
// blank.
func templateDocument(name string) (*model.Document, error) {
	if name == "" || name == "blank" {
		return nil, nil
	}
	data, err := templateFS.ReadFile("templates/" + name + ".yaml")
	if err != nil {
		return nil, fmt.Errorf("read template %s: %w", name, err)
	}
	doc, err := model.ParseDocument(data)
	if err != nil {
		return nil, fmt.Errorf("parse template %s: %w", name, err)
	}
	doc.Project, doc.Meta = nil, nil
	return doc, nil
}

// TemplateSource is a template's document as embedded, for tests.
func TemplateSource(name string) ([]byte, error) {
	return templateFS.ReadFile("templates/" + name + ".yaml")
}
