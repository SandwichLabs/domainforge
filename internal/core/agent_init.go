package core

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// The markers around the section agent init owns in AGENTS.md and the
// skill file. Everything outside them is left byte for byte.
const (
	AgentBeginMarker = "<!-- domainforge:begin -->"
	AgentEndMarker   = "<!-- domainforge:end -->"
)

// Files agent init writes, relative to the root it writes at (the work
// tree's root holding the project, else the project directory).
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
	Root   string       `json:"root" jsonschema:"the directory the files are relative to (the work tree's root, else the project directory), relative to the project directory: ., .., ../.., and so on"`
	Files  []FileChange `json:"files" jsonschema:"files written, or that would be, relative to root; empty when nothing changed"`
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
	rel, up, err := agentRoot(d)
	if err != nil {
		return Result[AgentInitOut]{}, err
	}
	var probs []contract.Problem
	if rel != "." {
		probs = oldSections(files, rel)
		proj := realOf(d.RealPath, projectDirOf(d))
		rootFiles, err := d.OpenFiles(filepath.Join(proj, filepath.FromSlash(up)), false)
		if err != nil {
			return Result[AgentInitOut]{}, contract.Fail(contract.ExitUnavailable, model.CodeUnreadable,
				fmt.Sprintf("cannot open %s, the work tree's root: %v", up, err), "")
		}
		defer closeFiles(rootFiles)
		files = rootFiles
	}
	section := agentSection(rel)
	targets := []struct{ name, fresh string }{{AgentsFile, "# Agent instructions\n\n" + section + "\n"}}
	if in.Skill {
		targets = append(targets, struct{ name, fresh string }{SkillFile, skillFrontmatter + section + "\n"})
	}
	ch := &model.Changes{Files: []model.Change{}}
	for _, t := range targets {
		old, err := files.ReadFile(t.name)
		exists := err == nil
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return Result[AgentInitOut]{}, contract.Fail(contract.ExitUnavailable, model.CodeUnreadable,
				fmt.Sprintf("cannot read %s: %v", t.name, err), "")
		}
		data := []byte(t.fresh)
		if exists {
			if data, err = upsertSection(t.name, old, section); err != nil {
				return Result[AgentInitOut]{}, err
			}
			if t.name == SkillFile {
				data = withFrontmatter(data)
			}
		}
		switch {
		case !exists:
			ch.Files = append(ch.Files, model.Change{Op: model.OpCreate, Path: t.name, Data: data})
		case !bytes.Equal(old, data):
			ch.Files = append(ch.Files, model.Change{Op: model.OpUpdate, Path: t.name, Old: old, Data: data})
		}
	}
	out := AgentInitOut{DryRun: in.DryRun, Action: ActionUnchanged, Root: up, MCP: mcpConfigs(rel, realOf(d.RealPath, projectDirOf(d)))}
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
	return Result[AgentInitOut]{Data: out, Problems: probs, Next: next}, nil
}

// agentRoot is where agent init writes (docs/contract.md, Agents): the
// project's path from the work tree's root (rel, "." when the root is the
// project directory) and the root's path from the project (up). Natively
// only, where the project search is wired (Deps.FindProject: never in a
// test that does not set it); elsewhere the root is the project directory.
func agentRoot(d Deps) (rel, up string, err error) {
	if d.OpenFiles == nil || d.FindProject == nil {
		return ".", ".", nil
	}
	proj := realOf(d.RealPath, projectDirOf(d))
	root := workTreeRoot(treeOf(d), proj)
	if root == "" || root == proj {
		return ".", ".", nil
	}
	r, rerr := filepath.Rel(root, proj)
	u, uerr := filepath.Rel(proj, root)
	if rerr != nil || uerr != nil {
		return ".", ".", nil
	}
	rel, up = filepath.ToSlash(r), filepath.ToSlash(u)
	if !model.CleanRelPath(rel, false).OK() || strings.ContainsAny(rel, "`") || strings.IndexFunc(rel, model.HiddenRune) >= 0 {
		return "", "", contract.Fail(contract.ExitUsage, CodeAgentBadDir,
			fmt.Sprintf("the project's path from the work tree's root, %q, cannot be written into the guidance or the MCP snippets", rel),
			"")
	}
	return rel, up, nil
}

// oldSections reports an earlier run's marked sections in the project
// directory, now that agent init writes at the root: they are left alone.
func oldSections(files Files, rel string) []contract.Problem {
	var out []contract.Problem
	for _, name := range []string{AgentsFile, SkillFile} {
		data, err := fs.ReadFile(files, name)
		if err != nil || !bytes.Contains(data, []byte(AgentBeginMarker)) {
			continue
		}
		out = append(out, contract.Problem{
			Code: CodeAgentOldSection, Severity: contract.SeverityInfo, Location: name,
			Message: fmt.Sprintf("%s/%s still holds the section an earlier agent init wrote there; agents read the one at the repository root now, so remove it by hand", rel, name),
		})
	}
	return out
}

// applyChanges shows plain file changes (dry run) or makes them. Both list
// the files in path order, as Plan and model.Apply do, so a dry run lists
// what the real run does in the same order.
func applyChanges(files Files, ch *model.Changes, dryRun bool) ([]FileChange, error) {
	slices.SortFunc(ch.Files, func(a, b model.Change) int { return strings.Compare(a.Path, b.Path) })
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
// appends section when old has no markers. A marker counts only on a line
// of its own outside fenced code blocks, so a file that quotes them in an
// example is safe. Bytes outside the section are kept; a file with CRLF
// line endings gets the section with CRLF too. Files that are not UTF-8
// text (UTF-16, binary) are refused.
func upsertSection(name string, old []byte, section string) ([]byte, error) {
	if !utf8.Valid(old) || bytes.IndexByte(old, 0) >= 0 {
		return nil, contract.Fail(contract.ExitConflict, CodeAgentNotText,
			name+" is not UTF-8 text (it may be UTF-16); convert it to UTF-8 and run agent init again", "")
	}
	crlf := bytes.Contains(old, []byte("\r\n"))
	if crlf {
		section = strings.ReplaceAll(section, "\n", "\r\n")
	}
	begins, ends, unclosed := markerLines(old)
	if len(begins) == 0 && len(ends) == 0 {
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
		if crlf {
			return append(out, "\r\n"...), nil
		}
		return append(out, '\n'), nil
	}
	if len(begins) != 1 || len(ends) != 1 || ends[0][0] < begins[0][1] {
		msg := fmt.Sprintf("%s must hold %s once, followed by %s once, each on a line of its own outside code blocks (it has %d and %d); fix them by hand, or delete both so the section is appended",
			name, AgentBeginMarker, AgentEndMarker, len(begins), len(ends))
		if unclosed || len(begins)+len(ends) == 1 {
			msg += "; markers inside a code fence do not count, so check for a code fence (``` or ~~~) that is never closed"
		}
		return nil, contract.Fail(contract.ExitConflict, CodeAgentBadMarkers, msg, "")
	}
	out := make([]byte, 0, len(old)+len(section))
	out = append(out, old[:begins[0][0]]...)
	out = append(out, section...)
	return append(out, old[ends[0][1]:]...), nil
}

// markerLines finds the begin and end marker lines outside fenced code
// blocks, as [start, end) byte offsets of the marker line's text (without
// its line ending).
func markerLines(data []byte) (begins, ends [][2]int, unclosed bool) {
	fence := ""
	for off := 0; off < len(data); {
		next := bytes.IndexByte(data[off:], '\n')
		lineEnd := len(data)
		if next >= 0 {
			lineEnd = off + next
		}
		text := strings.TrimRight(string(data[off:lineEnd]), "\r")
		trimmed := strings.TrimSpace(text)
		switch {
		case fence != "":
			if strings.HasPrefix(trimmed, fence) && strings.Trim(trimmed, fence[:1]) == "" {
				fence = ""
			}
		case (strings.HasPrefix(trimmed, "```") && !strings.Contains(strings.TrimLeft(trimmed, "`"), "`")) ||
			strings.HasPrefix(trimmed, "~~~"):
			// CommonMark: a backtick fence's info string has no backtick,
			// so "```x``` is handy" is inline code, not a fence.
			n := len(trimmed) - len(strings.TrimLeft(trimmed, trimmed[:1]))
			fence = strings.Repeat(trimmed[:1], n)
		case trimmed == AgentBeginMarker:
			begins = append(begins, [2]int{off, off + len(text)})
		case trimmed == AgentEndMarker:
			ends = append(ends, [2]int{off, off + len(text)})
		}
		if next < 0 {
			break
		}
		off = lineEnd + 1
	}
	return begins, ends, fence != ""
}

// withFrontmatter adds the skill's frontmatter to an existing SKILL.md
// that has none: Claude Code needs it to load the skill.
func withFrontmatter(data []byte) []byte {
	body := bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if bytes.HasPrefix(body, []byte("---\n")) || bytes.HasPrefix(body, []byte("---\r\n")) {
		return data
	}
	fm := skillFrontmatter
	if bytes.Contains(data, []byte("\r\n")) {
		fm = strings.ReplaceAll(fm, "\n", "\r\n")
	}
	return append([]byte(fm), body...)
}

// mcpConfigs are the MCP client snippets for a project at rel from the
// root ("." adds no --project), whose real path is abs. Codex's config is
// global (~/.codex/config.toml), so its --project is abs, never rel: a
// relative one would name a different directory in every other session.
func mcpConfigs(rel, abs string) []MCPConfig {
	cmd, args, desktop := "", `"mcp"`, "the client's MCP config, e.g. .cursor/mcp.json"
	codexArgs, codexFile := args, "~/.codex/config.toml"
	if rel != "." {
		q, _ := json.Marshal(rel)
		cmd, args = " --project "+textsafe.ShellQuote(rel), `"mcp", "--project", `+string(q)
		desktop += "; give --project as an absolute path to a client that starts the server elsewhere, as Claude Desktop does"
		qa, _ := json.Marshal(abs)
		codexArgs = `"mcp", "--project", ` + string(qa)
		codexFile += "; global, so --project is the project's absolute path"
	}
	return []MCPConfig{
		{Client: "Claude Code", Command: "claude mcp add domainforge -- domainforge mcp" + cmd},
		{Client: "mcpServers JSON (Claude Desktop, Cursor, Windsurf, and others)", File: desktop,
			Config: "{\n  \"mcpServers\": {\n    \"domainforge\": {\n      \"command\": \"domainforge\",\n      \"args\": [" + args + "]\n    }\n  }\n}\n"},
		{Client: "VS Code", File: ".vscode/mcp.json",
			Config: "{\n  \"servers\": {\n    \"domainforge\": {\n      \"type\": \"stdio\",\n      \"command\": \"domainforge\",\n      \"args\": [" + args + "]\n    }\n  }\n}\n"},
		{Client: "Codex", File: codexFile,
			Config: "[mcp_servers.domainforge]\ncommand = \"domainforge\"\nargs = [" + codexArgs + "]\n"},
	}
}

const skillFrontmatter = `---
name: domainforge
description: Model a domain in domain-driven design terms with the domainforge CLI (bounded contexts, aggregates, entities, value objects, events, lifecycles, rules, flows, glossary, requirements), ground it in schema.org, and validate it. Use when creating or changing a DomainForge project (a directory with domainforge.yaml), mapping objects to schema.org, or answering questions about the domain model.
---

`

// agentSection is the marked section agent init writes. It carries no
// version or date, so a second run changes nothing.
func agentSection(rel string) string {
	var exits strings.Builder
	for _, e := range ExitCodes() {
		exits.WriteString("| " + strconv.Itoa(e.Code) + " | " + e.Meaning + " |\n")
	}
	where := ""
	if rel != "." {
		q := textsafe.ShellQuote(rel)
		where = "The DomainForge project is in `" + rel + "/`: run `domainforge` from there, or pass `--project " + q +
			"` from here (the commands below leave it out). Start the MCP server with `--project " + q + "` too.\n\n"
	}
	guide := guideIntro + where + guideCLI + guideRefs + "### Field types\n\n" + guideFieldTypes() +
		guideBehaviour + exits.String() + "\n" + guideNeverBlock
	return AgentBeginMarker + "\n" + guide + AgentEndMarker
}

// guideFieldTypes is the field types' list: the primitives, then the rest.
func guideFieldTypes() string {
	prims := make([]string, 0, len(model.Primitives()))
	for _, p := range model.Primitives() {
		prims = append(prims, "`"+p+"`")
	}
	return "- A primitive: " + strings.Join(prims, ", ") + ".\n" + guideFieldTypesRest
}

// The guide agent init writes, in named parts that MCPInstructions reuses
// (docs/contract.md, Server instructions); agentSection joins them.
const guideIntro = "## DomainForge\n\n" +
	"This repository models its domain with [DomainForge](https://github.com/SandwichLabs/domainforge): " +
	"bounded contexts, aggregates, entities, value objects and events, a glossary and requirements, " +
	"state machines (an aggregate's lifecycle), business rules in CEL with sample payloads, and flows (use cases as steps), " +
	"kept as YAML under the directory holding `domainforge.yaml`. Objects and fields can be mapped to " +
	"schema.org terms, and OpenAPI 3.1 and JSON Schema 2020-12 are generated from the model into `gen/`. " +
	"Change the model through `domainforge`, not by editing its YAML by hand.\n\n"

// guideCLI is the commands, the loop, grounding and the apply document,
// spelled for the CLI.
const guideCLI = "### Start with these commands\n\n" +
	"- `domainforge agent describe --json`: every command, its flags, input and output JSON Schemas, and the exit codes (`--op 'object add'` for one).\n" +
	"- `domainforge schema search \"<noun>\" --json`: schema.org types and properties for a concept.\n" +
	"- `domainforge apply -f model.yaml --dry-run --json`: what a model document would change, as diffs; drop `--dry-run` to write.\n" +
	"- `domainforge validate --json`: every problem in the model; exit 1 on errors.\n" +
	"- `domainforge export --json`: the whole model as one document, with identities.\n\n" +
	"### The loop\n\n" +
	"1. `domainforge agent describe --json` once, to learn the commands.\n" +
	"2. `domainforge export` to read the current model (or `domainforge init <Name> --namespace <reverse.dns>` in an empty directory).\n" +
	"3. For each new object, find its schema.org type and its fields' properties (below); map only where a term genuinely fits, else mark the field custom.\n" +
	"4. Write a document with the changes and run `domainforge apply -f <file> --dry-run --json`.\n" +
	"5. Fix every problem it reports (each has a `code`, a `location` and usually a `hint` with the fixing command).\n" +
	"6. `domainforge apply -f <file> --json`, then `domainforge validate --json` until it reports no errors.\n\n" +
	"### Grounding in schema.org\n\n" +
	"Mapping needs the schema.org database (`domainforge db status`); semantic ranking also needs an embedding server (`domainforge embed status`), else results are keyword only and weaker. One object at a time:\n\n" +
	"1. `domainforge schema suggest Ctx.Object --json` (MCP: `schema_suggest` with `object`) ranks types for an unmapped object. The scores are a ranking, not an answer: read the candidates' labels, and `domainforge schema show <type>` (MCP: `schema_show`) for the one you pick. `domainforge schema suggest --all --json` (MCP: `schema_suggest` with `all: true`) lists every unmapped object, and every unmapped field of an object already mapped, at once: an unmapped object's fields are not listed until the object is mapped.\n" +
	"2. `domainforge schema suggest Ctx.Object --type <type> --json` (MCP: `schema_suggest` with `type`) scores each field against that type's properties, its own and inherited. Map the objects it holds first: a field that holds another object scores better once that object is mapped.\n" +
	"3. Write the type and the fields in one call: `domainforge schema map Ctx.Object <type> --field f=<property> --field g=<property> --dry-run --json` (MCP: `schema_map` with `field: [\"f=<property>\", ...]` and `dry_run: true`; a call without `dry_run: true` writes). Read the diff, then run it again without the dry run.\n" +
	"4. A field nothing fits (an internal code, a count the type has no property for) is custom: `domainforge schema unmap Ctx.Object.field --custom` (MCP: `schema_unmap` with `custom: true`). An identity field is often an internal key: map it only to an identifier property that means the same thing.\n" +
	"5. `domainforge validate --json`: `schema.out_of_domain` means a property is not defined on the object's type or its supertypes; `model.schema_unknown` a term the database does not have.\n\n" +
	"Check each pick against what the field means, not only its score: a property's range should hold what the field holds, properties every Thing has (`subjectOf`, `disambiguatingDescription`) often score well without meaning the field, and `next` proposes the best score, not a reviewed choice. " +
	"A new object can carry its mappings in the apply document that adds it (`schema:` on the object and on each field, `custom: true` on a field). `schema suggest` scores only objects already in the model (`model.not_found` otherwise): for a new one, find the type with `domainforge schema search \"<what it is>\" --scope type` (MCP: `schema_search` with `scope`) and its properties with `schema show`, or add it unmapped first and suggest after.\n\n" +
	"### The apply document\n\n" +
	"A partial document is a patch: elements are matched by identity (the `meta:` URIs `export` writes), else by name. " +
	"`apply` adds and updates, and never deletes; elements the document leaves out are reported, not removed. " +
	"Remove and rename with `domainforge rm <ref>` and `domainforge rename <ref> <new>`.\n\n" +
	"```yaml\n" + AgentExample + "```\n\n"

// guideRefs is the reference grammar.
const guideRefs = "References: `Context`, `Context.Object`, `Context.Object.field`, a glossary term, `REQ-nnn`, `From -> To` for a relation, " +
	"`Context.Object#lifecycle` for a state machine (`/State`, or `/From:Event:To` for a transition), `R-nnn` for a rule, " +
	"`Context.Flow` for a flow (`/Command` for a step).\n\n"

// guideFieldTypesRest follows the primitives in the field types' list.
const guideFieldTypesRest = "- An object's name embeds it: a value object, or one of the aggregate's own entities.\n" +
	"- `ref X` holds X's identity, not a copy: use it for another aggregate.\n" +
	"- `list T` is a list of any of these (`list ref Order` too).\n" +
	"- A bare name resolves in the field's own context; `Context.Name` names an object in another context. " +
	"Cross-context references are allowed (usually `ref Payments.Payment`).\n" +
	"- A type may name an object you have not created yet: the write succeeds, reports `model.unknown_type` with a hint, and the reference resolves once the object exists.\n\n"

// guideBehaviour is lifecycles, rules, flows, generation, relations and
// the exit-code table's head.
const guideBehaviour = "### Lifecycles, rules and flows\n\n" +
	"- A machine lives in its object (`machines:`), bound to a status field; one state is `initial`, end states are `terminal`. " +
	"Each transition is `from`, `to` and the `event` object that fires it, with an optional `guard` and `command` (the verb that asks for it, `cancel`: it names the generated `POST /orders/{id}/cancel`), " +
	"and `effects`: fields it sets as it fires (`effects: {attempts: attempts + 1}`), CEL over the guard's variables, all evaluated on the object before the transition; never a status or identity field.\n" +
	"- Rules live in their object (`rules:`): an `id` (R-nnn), a CEL `expression` over the object's fields by name (and `self`), " +
	"a `message`, and `tests`: sample payloads that should `pass` or `fail`. A guard also sees `event`, the event's payload.\n" +
	"- Field constraints (`min`, `max`, `min_length`, `max_length`, `pattern`, `format`) sit on the field.\n" +
	"- `domainforge rule test R-001 --json` runs a rule's cases (MCP: `rule_test`); " +
	"`domainforge machine simulate Ctx.Object --event Name --event 'Name={…}' --json` steps a lifecycle (MCP: `machine_simulate`): each step lists what its effects changed and the rules that fail after it. " +
	"`validate` reports unreachable states, dead ends, ill-typed expressions and failing cases.\n" +
	"- Flows are a context's use cases (`flows:`): steps with `command`, `actor`, `aggregate`, `event` and `policy`, and `failures` per step; " +
	"`instances` name the aggregates a flow drives, each with a `start` state and `with:` field values it starts with.\n\n" +
	"### Generated output\n\n" +
	"- `gen/` is generated and read-only: `domainforge gen all` writes `gen/openapi.yaml` and `gen/schemas/<Object>.json`; never edit them, change the model and generate again.\n" +
	"- `domainforge gen run --json` shows what generating would change (MCP: `generate`, a dry run unless `write` is true). A model with validation errors is not generated (`gen.blocked`, exit 1); a file edited by hand is replaced only with `--yes`.\n" +
	"- Problems `gen.rule_extension` and `gen.rule_docs` name rules the schemas cannot enforce: write a rule as a field constraint to make it a JSON Schema keyword.\n" +
	"- `domainforge gen trace gen/openapi.yaml:42 --json` names the model element a generated line comes from, with its file and line (MCP: `trace`).\n\n" +
	"### Context relations\n\n" +
	"`domainforge context relate From To --kind K --role R`: the role is From's side. In `customer_supplier` the downstream side is the customer. " +
	"Declaring the other side on To is optional; if both sides declare the relation, the kinds must agree and the roles be one upstream and one downstream (`model.relation_mismatch` otherwise).\n\n" +
	"### Exit codes\n\n" +
	"| Code | Meaning |\n" +
	"|---|---|\n"

// guideNeverBlock ends the guide.
const guideNeverBlock = "### Never block\n\n" +
	"- Pass `--json` and branch on `ok`, problem `code`s and the exit code, never on message text.\n" +
	"- Pass `--no-input`: nothing prompts (it is the default without a terminal).\n" +
	"- Removals need `--yes`; without it nothing is removed and the error lists what would break.\n" +
	"- Every write except the downloads (`db pull`, `embed pull`) takes `--dry-run`, which returns the same result (with unified diffs for model files) and writes nothing; `gen run` is a dry run unless `--write`.\n" +
	"- Adds take `--if-not-exists`, so retries are safe.\n" +
	"- Over MCP (`domainforge mcp`) the model operations are tools: `model_get`, `model_apply`, `validate`, `schema_search`, `schema_suggest`, `schema_map`, `schema_unmap`, `model_rm`, `model_rename`, `rule_test`, `machine_simulate`, `generate`, `trace` and more.\n"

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
          - {name: status, type: string, enum: [placed, paid]}
        machines:
          - name: lifecycle
            field: status
            states: [{name: Placed, initial: true}, {name: Paid, terminal: true}]
            transitions:
              - {from: Placed, to: Paid, event: OrderPaid}
        rules:
          - id: R-001
            expression: size(lines) > 0
            message: An order has at least one line.
            tests: [{expect: fail, payload: {lines: []}}]
      - name: OrderLine
        kind: entity
        aggregate: Order
        fields:
          - {name: sku, type: string, required: true}
          - {name: quantity, type: integer, min: 1, max: 99}
      - {name: OrderPaid, kind: event}
`
