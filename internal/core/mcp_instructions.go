package core

// The MCP server's instructions (docs/contract.md, Server instructions):
// what an agent needs to find the loop from the tool list alone, built
// from the parts agent init's guide is (the references, the field types),
// spelled for MCP.

import (
	"sort"
	"strings"
)

// MaxInstructions caps the instructions' bytes: a small model reads them
// with the tool list before the user speaks.
const MaxInstructions = 4 << 10

// MCPApplyExample is the apply document the instructions show. A test
// applies it to a new project, so it stays valid.
const MCPApplyExample = `contexts:
  - name: Ordering
    objects:
      - name: Order
        kind: aggregate
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: quantity, type: integer, min: 1}
        rules:
          - {id: R-001, expression: quantity <= 99, message: At most 99., tests: [{expect: fail, payload: {quantity: 100}}]}
`

// MCPInstructions is the text the MCP server sends on initialize.
func MCPInstructions() string {
	var b strings.Builder
	b.WriteString("DomainForge models a domain (bounded contexts, aggregates, entities, value objects, events, a glossary, " +
		"requirements, state machines, CEL rules and flows) as YAML, and generates OpenAPI, JSON Schema and more from it.\n\n" +
		"The loop:\n" +
		"1. model_get reads the whole model as one document.\n" +
		"2. Write a document with only what changes; model_apply with dry_run: true shows the diffs and problems, then model_apply without it writes.\n" +
		"3. validate lists every problem in the model.\n" +
		"4. generate is a dry run of the generated files unless write: true, which writes them. generate takes no dry_run and validate no check (validate fails on any error unless report: true).\n" +
		"model_apply adds and changes, never removes; model_rm (with yes: true) removes, model_rename renames, or moves an object (new name Context.Name).\n\n" +
		"The apply document has the shape model_get returns; elements match by meta: identity, else by name. For example:\n```yaml\n" +
		MCPApplyExample + "```\n\n")
	b.WriteString(guideRefs)
	b.WriteString("Field types:\n" + guideFieldTypes())
	b.WriteString("Results: branch on ok and problem codes (isError is ok false), never on message. " +
		"A problem's hint and a result's next are CLI commands; as tools: " + CLITools() + ". " +
		"An add or edit command (and object field reorder) is model_apply with the same change as a document, " +
		"rm is model_rm, object mv and rename are model_rename, and a show or list is model_get.\n\n" +
		"Grounding in schema.org, one object per request, the objects others hold first: " +
		"schema_suggest with object ranks types (schema_show reads one); schema_suggest with object and type scores its fields; " +
		"schema_map with target: Context.Object, term: the type, field: [\"f=property\", ...] and dry_run: true, then without; " +
		"schema_unmap with target and custom: true where nothing fits; then validate.\n\n" +
		"Simulation: rule_test runs a rule's cases, or an expression on a payload; machine_simulate steps a lifecycle through events, " +
		"and with flow (no machine) runs a flow's steps.\n\n" +
		"Full output schemas: domainforge agent describe --json (CLI).\n")
	return b.String()
}

// CLITools maps each command that has a tool to it, from the operation
// table (Meta.Tool), and the commands whose inputs a tool takes only on MCP
// (Meta.MCPOnlyVia) to that tool.
func CLITools() string {
	var pairs []string
	for _, d := range Operations() {
		m := d.Describe().Meta
		cmd := strings.Join(m.Path, " ")
		switch {
		case m.Tool != "" && cmd != m.Tool:
			pairs = append(pairs, cmd+" → "+m.Tool)
		case m.Tool != "":
			pairs = append(pairs, cmd)
		}
		if m.MCPOnlyVia != "" {
			pairs = append(pairs, strings.ReplaceAll(m.MCPOnlyVia, ".", " ")+" → "+m.Tool+" (flow, no machine)")
		}
	}
	// gen all writes every enabled target: generate with no target, writing.
	pairs = append(pairs, "gen all → generate (write: true)")
	sort.Strings(pairs)
	return strings.Join(pairs, ", ")
}
