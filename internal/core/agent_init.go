package core

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The markers around the section agent init owns in AGENTS.md and the
// skill file. Everything outside them is left byte for byte.
const (
	AgentBeginMarker = "<!-- domainforge:begin -->"
	AgentEndMarker   = "<!-- domainforge:end -->"
)

// Files agent init writes, relative to the project directory.
const (
	AgentsFile = "AGENTS.md"
	SkillFile  = ".claude/skills/domainforge/SKILL.md"
)

// AgentInitIn is the input to agent init.
type AgentInitIn struct {
	Skill  bool `json:"skill,omitempty" flag:"skill" jsonschema:"also write a Claude Code skill, .claude/skills/domainforge/SKILL.md"`
	DryRun bool `json:"dry_run,omitempty" flag:"dry-run" jsonschema:"show the diff without writing"`
}

// AgentInitOut reports the agent guidance written.
type AgentInitOut struct {
	DryRun bool         `json:"dry_run" jsonschema:"true when nothing was written"`
	Action string       `json:"action" jsonschema:"created, updated, or unchanged when every file was already current"`
	Files  []FileChange `json:"files" jsonschema:"files written, or that would be; empty when nothing changed"`
	MCP    []MCPConfig  `json:"mcp" jsonschema:"how to connect common MCP clients to domainforge mcp (not written anywhere)"`
}

// MCPConfig is how to register the MCP server with one kind of client.
type MCPConfig struct {
	Client  string `json:"client" jsonschema:"the client or config format"`
	Command string `json:"command,omitempty" jsonschema:"a command that registers the server"`
	Config  string `json:"config,omitempty" jsonschema:"a config snippet to merge into the client's file"`
	File    string `json:"file,omitempty" jsonschema:"where the snippet usually goes"`
}

// AgentInit writes DomainForge's agent guidance into the project directory.
func AgentInit() Op[AgentInitIn, AgentInitOut] {
	return Op[AgentInitIn, AgentInitOut]{
		Meta: Meta{Name: "agent.init", Path: []string{"agent", "init"},
			Summary: "Write DomainForge guidance for coding agents into AGENTS.md (and a Claude Code skill)"},
		Run: runAgentInit,
	}
}

func runAgentInit(_ context.Context, d Deps, in AgentInitIn) (Result[AgentInitOut], error) {
	files, err := needFiles(d)
	if err != nil {
		return Result[AgentInitOut]{}, err
	}
	targets := []struct{ name, fresh string }{{AgentsFile, "# Agent instructions\n\n" + agentSection() + "\n"}}
	if in.Skill {
		targets = append(targets, struct{ name, fresh string }{SkillFile, skillFrontmatter + agentSection() + "\n"})
	}
	ch := &model.Changes{Files: []model.Change{}}
	for _, t := range targets {
		old, err := files.ReadFile(t.name)
		exists := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Result[AgentInitOut]{}, contract.Fail(contract.ExitUnavailable, "project.unreadable",
				fmt.Sprintf("cannot read %s: %v", t.name, err), "")
		}
		data := []byte(t.fresh)
		if exists {
			if data, err = upsertSection(t.name, old, agentSection()); err != nil {
				return Result[AgentInitOut]{}, err
			}
		}
		switch {
		case !exists:
			ch.Files = append(ch.Files, model.Change{Op: model.OpCreate, Path: t.name, Data: data})
		case !bytes.Equal(old, data):
			ch.Files = append(ch.Files, model.Change{Op: model.OpUpdate, Path: t.name, Old: old, Data: data})
		}
	}
	out := AgentInitOut{DryRun: in.DryRun, Action: ActionUnchanged, MCP: mcpConfigs()}
	for _, c := range ch.Files {
		if c.Op == model.OpCreate {
			out.Action = ActionCreated
		} else if out.Action == ActionUnchanged {
			out.Action = ActionUpdated
		}
	}
	if out.Files, err = applyChanges(files, ch, in.DryRun); err != nil {
		return Result[AgentInitOut]{}, err
	}
	next := []string{"domainforge agent describe"}
	if in.DryRun {
		cmd := "domainforge agent init"
		if in.Skill {
			cmd += " --skill"
		}
		next = []string{cmd}
	}
	return Result[AgentInitOut]{Data: out, Next: next}, nil
}

// applyChanges shows plain file changes (dry run) or makes them.
func applyChanges(files Files, ch *model.Changes, dryRun bool) ([]FileChange, error) {
	if dryRun || len(ch.Files) == 0 {
		return fileChanges(ch, true), nil
	}
	done, err := model.Apply(files, ch)
	if err != nil {
		return nil, err
	}
	return fileChanges(done, false), nil
}

// upsertSection replaces the marked section in old with section, or
// appends section when old has no markers. Bytes outside the section are
// kept; a file with CRLF line endings gets the section with CRLF too.
func upsertSection(name string, old []byte, section string) ([]byte, error) {
	if bytes.Contains(old, []byte("\r\n")) {
		section = strings.ReplaceAll(section, "\n", "\r\n")
	}
	begins, ends := bytes.Count(old, []byte(AgentBeginMarker)), bytes.Count(old, []byte(AgentEndMarker))
	if begins == 0 && ends == 0 {
		out := bytes.Clone(old)
		switch {
		case len(out) == 0:
		case bytes.HasSuffix(out, []byte("\n\n")), bytes.HasSuffix(out, []byte("\r\n\r\n")):
		case bytes.HasSuffix(out, []byte("\r\n")):
			out = append(out, "\r\n"...)
		case bytes.HasSuffix(out, []byte("\n")):
			out = append(out, '\n')
		default:
			out = append(out, "\n\n"...)
		}
		out = append(out, section...)
		if bytes.Contains(old, []byte("\r\n")) {
			return append(out, "\r\n"...), nil
		}
		return append(out, '\n'), nil
	}
	begin, end := bytes.Index(old, []byte(AgentBeginMarker)), bytes.Index(old, []byte(AgentEndMarker))
	if begins != 1 || ends != 1 || end < begin {
		return nil, contract.Fail(contract.ExitConflict, "agent.bad_markers",
			fmt.Sprintf("%s must hold %s once, followed by %s once (it has %d and %d); fix them by hand, or delete both so the section is appended",
				name, AgentBeginMarker, AgentEndMarker, begins, ends),
			"")
	}
	out := make([]byte, 0, len(old)+len(section))
	out = append(out, old[:begin]...)
	out = append(out, section...)
	return append(out, old[end+len(AgentEndMarker):]...), nil
}

func mcpConfigs() []MCPConfig {
	return []MCPConfig{
		{Client: "Claude Code", Command: "claude mcp add domainforge -- domainforge mcp"},
		{Client: "mcpServers JSON (Claude Desktop, Cursor, Windsurf, and others)", File: "the client's MCP config, e.g. .cursor/mcp.json",
			Config: "{\n  \"mcpServers\": {\n    \"domainforge\": {\n      \"command\": \"domainforge\",\n      \"args\": [\"mcp\"]\n    }\n  }\n}\n"},
		{Client: "VS Code", File: ".vscode/mcp.json",
			Config: "{\n  \"servers\": {\n    \"domainforge\": {\n      \"type\": \"stdio\",\n      \"command\": \"domainforge\",\n      \"args\": [\"mcp\"]\n    }\n  }\n}\n"},
		{Client: "Codex", File: "~/.codex/config.toml",
			Config: "[mcp_servers.domainforge]\ncommand = \"domainforge\"\nargs = [\"mcp\"]\n"},
	}
}

const skillFrontmatter = `---
name: domainforge
description: Model a domain in domain-driven design terms with the domainforge CLI (bounded contexts, aggregates, entities, value objects, events, glossary, requirements), ground it in schema.org, and validate it. Use when creating or changing a DomainForge project (a directory with domainforge.yaml), mapping objects to schema.org, or answering questions about the domain model.
---

`

// agentSection is the marked section agent init writes. It carries no
// version or date, so a second run changes nothing.
func agentSection() string {
	var exits strings.Builder
	for _, e := range ExitCodes() {
		exits.WriteString("| " + strconv.Itoa(e.Code) + " | " + e.Meaning + " |\n")
	}
	return AgentBeginMarker + "\n" + strings.Replace(agentGuide, "{{exit codes}}", exits.String(), 1) + AgentEndMarker
}

const agentGuide = "## DomainForge\n\n" +
	"This repository models its domain with [DomainForge](https://github.com/SandwichLabs/domainforge): " +
	"bounded contexts, aggregates, entities, value objects and events, a glossary and requirements, " +
	"kept as YAML under the directory holding `domainforge.yaml`. Objects and fields can be mapped to " +
	"schema.org terms; OpenAPI and JSON Schema are generated from the model. " +
	"Change the model through `domainforge`, not by editing its YAML by hand.\n\n" +
	"### Start with these commands\n\n" +
	"- `domainforge agent describe --json`: every command, its flags, input and output JSON Schemas, and the exit codes (`--op 'object add'` for one).\n" +
	"- `domainforge schema search \"<noun>\" --json`: schema.org types and properties for a concept.\n" +
	"- `domainforge apply -f model.yaml --dry-run --json`: what a model document would change, as diffs; drop `--dry-run` to write.\n" +
	"- `domainforge validate --json`: every problem in the model; exit 1 on errors.\n" +
	"- `domainforge export --json`: the whole model as one document, with identities.\n\n" +
	"### The loop\n\n" +
	"1. `domainforge agent describe --json` once, to learn the commands.\n" +
	"2. `domainforge export` to read the current model (or `domainforge init <Name> --namespace <reverse.dns>` in an empty directory).\n" +
	"3. For each new noun, `domainforge schema search \"<noun>\"`; map it only where a term genuinely fits, else leave it custom.\n" +
	"4. Write a document with the changes and run `domainforge apply -f <file> --dry-run --json`.\n" +
	"5. Fix every problem it reports (each has a `code`, a `location` and usually a `hint` with the fixing command).\n" +
	"6. `domainforge apply -f <file> --json`, then `domainforge validate --json` until it reports no errors.\n\n" +
	"### The apply document\n\n" +
	"A partial document is a patch: elements are matched by identity (the `meta:` URIs `export` writes), else by name. " +
	"`apply` adds and updates, and never deletes; elements the document leaves out are reported, not removed. " +
	"Remove and rename with `domainforge rm <ref>` and `domainforge rename <ref> <new>`.\n\n" +
	"```yaml\n" + AgentExample + "```\n\n" +
	"References: `Context`, `Context.Object`, `Context.Object.field`, a glossary term, `REQ-nnn`, `From -> To` for a relation.\n\n" +
	"### Exit codes\n\n" +
	"| Code | Meaning |\n" +
	"|---|---|\n" +
	"{{exit codes}}\n" +
	"### Never block\n\n" +
	"- Pass `--json` and branch on `ok`, problem `code`s and the exit code, never on message text.\n" +
	"- Pass `--no-input`: nothing prompts (it is the default without a terminal).\n" +
	"- Removals need `--yes`; without it nothing is removed and the error lists what would break.\n" +
	"- Every write takes `--dry-run`, which returns the same result with unified diffs and writes nothing.\n" +
	"- Adds take `--if-not-exists`, so retries are safe.\n" +
	"- Over MCP (`domainforge mcp`) the same operations are tools: `model_get`, `model_apply`, `validate`, `schema_search`, `model_rm`, `model_rename` and more.\n"

// AgentExample is the apply document the guidance shows. A test applies it
// to a new project, so it stays valid.
const AgentExample = `glossary:
  - {name: Order, definition: A customer's request to buy products., forbidden: [Basket]}
requirements:
  - {id: REQ-001, title: Place an order, status: accepted}
contexts:
  - name: Ordering
    description: Taking and tracking customer orders.
    objects:
      - name: Order
        kind: aggregate          # aggregate | entity | value_object | event | service
        schema: schema:Order
        requirements: [REQ-001]
        fields:
          - {name: id, type: uuid, identity: true}
          - {name: placedAt, type: datetime, schema: schema:orderDate}
          - {name: lines, type: list OrderLine, required: true}
      - name: OrderLine
        kind: entity
        aggregate: Order
        fields:
          - {name: sku, type: string, required: true}
          - {name: quantity, type: integer}
# Field types: string, text, integer, number, decimal, boolean, date, datetime,
# duration, uuid, uri, email; another object by name (embeds it); ref X (holds
# X's ID); list T.
`
