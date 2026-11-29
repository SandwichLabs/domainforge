package main

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"github.com/SandwichLabs/domainforge/internal/core"
)

const corePkg = "github.com/SandwichLabs/domainforge/internal/core"

// op is the generator's view of one operation.
type op struct {
	core.Meta
	GoName string // SchemaSearch: the constructor func in internal/core
	InType string // core.SchemaSearchIn
	In     reflect.Type
	Out    reflect.Type
	Args   []field // positional arguments, in order
	Flags  []field
	// MCPOnly are the inputs only the MCP tool takes (mcp:"only"): no flag,
	// no argument, left out of cliform (docs/contract.md, MCP-only inputs).
	MCPOnly []field
	// Short is Summary rendered for the CLI, and Long the command's help:
	// the summary, then the Arguments block.
	Short, Long string
}

// payloadUsage ends a payload flag's usage: the CLI reads a file or stdin
// for it; the jsonschema text (MCP's description) does not say so.
const payloadUsage = " (@FILE or - reads it from a file or stdin)"

// field is one input struct field bound to the CLI.
type field struct {
	GoName string // Limit
	JSON   string // limit: the MCP argument and input schema property
	Name   string // CLI name: flag name, or the positional's placeholder
	Short  string
	Usage  string
	Kind   string // string, int, bool, float64, strings; for pointers, the element's kind
	// Ptr is set for a pointer field (*string, *bool, *[]string): zero means
	// unset, so the generated command sets it only when the flag is given,
	// and an explicit empty value ("--description ''") clears.
	Ptr bool
	// Split is set for a []string field tagged split:",": the flag takes
	// comma-separated values (--enum a,b). Without it a []string flag is
	// repeatable and never split, so free text can hold commas.
	Split bool
	// File is set for a file:"name" field: the CLI flag takes a path (or -
	// for stdin) and the generated command reads that file into the
	// string field, while MCP takes the content itself.
	File bool
	// Payload is set for a flag tagged payload:"value" or payload:"keyed":
	// the flag takes a payload, and the generated command reads @PATH, @-
	// and - into it (the whole value, or the part after the first = of a
	// keyed NAME=PAYLOAD), while MCP takes the payload itself
	// (docs/contract.md, Payloads from a file).
	Payload string
	// Optional is set for a positional argument whose json tag has
	// omitempty: the command takes it or not ([name] in usage). Optional
	// arguments come after every required one.
	Optional bool
	// Deprecated is set for a flag:"old" field tagged deprecated:"new":
	// an old name kept as an alias of the flag new (docs/contract.md,
	// Checks). The CLI hides it from help; core treats both alike.
	Deprecated string
	// MCPOptional is set for an arg tagged mcp:"optional": optional on MCP
	// (json omitempty), required on the CLI.
	MCPOptional bool
	// MCPOnly is set for a field tagged mcp:"only".
	MCPOnly bool
}

// shorts are the short flags, by flag name: every flag of that name has
// its short form, and no other flag has one (docs/project-format.md, One
// spelling per action). The global flags have -o, -q, -v and -h.
var shorts = map[string]string{"yes": "y", "limit": "n", "depth": "d", "file": "f"}

// repeatUsage and commaUsage end a list flag's usage on the CLI; the
// jsonschema text (MCP's description) says neither.
const (
	repeatUsage = " (repeat the flag)"
	commaUsage  = " (comma-separated)"
)

func describe(ds []core.Describer) ([]op, error) {
	ops, err := describeIn(ds, corePkg)
	if err != nil {
		return nil, err
	}
	if err := checkGroups(ops, core.GroupSummaries()); err != nil {
		return nil, err
	}
	return ops, nil
}

// checkMCPOnly checks each operation with MCP-only inputs against the
// CLI-only operation its Meta.MCPOnlyVia names: that one has no tool, and
// a field of the same JSON name and kind for each MCP-only one.
func checkMCPOnly(ops []op) error {
	byName := map[string]op{}
	for _, o := range ops {
		byName[o.Name] = o
	}
	for _, o := range ops {
		hasOptional := slices.ContainsFunc(o.Args, func(a field) bool { return a.MCPOptional })
		if len(o.MCPOnly) == 0 && !hasOptional {
			if o.MCPOnlyVia != "" {
				return fmt.Errorf("operation %q: MCPOnlyVia without an mcp-tagged input", o.Name)
			}
			continue
		}
		if o.Tool == "" {
			return fmt.Errorf("operation %q: mcp-tagged inputs on an operation with no tool", o.Name)
		}
		via, ok := byName[o.MCPOnlyVia]
		switch {
		case o.MCPOnlyVia == "":
			return fmt.Errorf("operation %q: mcp-tagged inputs need Meta.MCPOnlyVia, the CLI-only operation that offers them", o.Name)
		case !ok:
			return fmt.Errorf("operation %q: MCPOnlyVia %q is not an operation", o.Name, o.MCPOnlyVia)
		case via.Tool != "":
			return fmt.Errorf("operation %q: MCPOnlyVia %q has a tool; it must be CLI only", o.Name, o.MCPOnlyVia)
		}
		for _, f := range o.MCPOnly {
			i := slices.IndexFunc(append(slices.Clone(via.Args), via.Flags...), func(g field) bool { return g.JSON == f.JSON })
			all := append(slices.Clone(via.Args), via.Flags...)
			if i < 0 || all[i].Kind != f.Kind {
				return fmt.Errorf("operation %q: the MCP-only input %s has no %s input of that name on %s", o.Name, f.JSON, f.Kind, via.Name)
			}
		}
	}
	return nil
}

// checkGroups fails on a group (a path segment but the last) that has no
// summary: its command would have no help line.
func checkGroups(ops []op, summaries map[string]string) error {
	for _, o := range ops {
		for _, g := range o.Path[:len(o.Path)-1] {
			if summaries[g] == "" {
				return fmt.Errorf("operation %q: the group %q has no summary in core.GroupSummaries", o.Name, g)
			}
		}
	}
	return nil
}

// group is a noun group and its one-line help.
type group struct{ Name, Summary string }

// groupsOf lists the groups ops' paths make, sorted by name, with their
// summaries.
func groupsOf(ops []op) []group {
	summaries := core.GroupSummaries()
	seen := map[string]bool{}
	var out []group
	for _, o := range ops {
		for _, g := range o.Path[:len(o.Path)-1] {
			if !seen[g] {
				seen[g] = true
				out = append(out, group{g, summaries[g]})
			}
		}
	}
	slices.SortFunc(out, func(a, b group) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// describeIn is describe with the package input types must live in; tests
// pass their own so the tag checks can be exercised.
func describeIn(ds []core.Describer, pkg string) ([]op, error) {
	ops := make([]op, 0, len(ds))
	seenName := map[string]bool{}
	seenPath := map[string]bool{}
	seenTool := map[string]bool{}
	for _, d := range ds {
		desc := d.Describe()
		o, err := describeOne(desc, pkg)
		if err != nil {
			return nil, fmt.Errorf("operation %q: %w", desc.Name, err)
		}
		path := strings.Join(o.Path, " ")
		switch {
		case seenName[o.Name]:
			return nil, fmt.Errorf("duplicate operation name %q", o.Name)
		case seenPath[path]:
			return nil, fmt.Errorf("duplicate command path %q", path)
		case o.Tool != "" && seenTool[o.Tool]:
			return nil, fmt.Errorf("duplicate tool name %q", o.Tool)
		}
		seenName[o.Name], seenPath[path] = true, true
		if o.Tool != "" {
			seenTool[o.Tool] = true
		}
		ops = append(ops, o)
	}
	if err := checkMCPOnly(ops); err != nil {
		return nil, err
	}
	return ops, nil
}

func describeOne(d core.Descriptor, pkg string) (op, error) {
	o := op{Meta: d.Meta, GoName: goName(d.Name), In: d.In, Out: d.Out}
	if d.Name == "" || len(d.Path) == 0 || d.Summary == "" {
		return o, fmt.Errorf("name, path and summary are required")
	}
	if d.ReadOnly && d.Destructive {
		return o, fmt.Errorf("an operation cannot be both read-only and destructive")
	}
	if d.In.Kind() != reflect.Struct || d.In.PkgPath() != pkg {
		return o, fmt.Errorf("input must be a struct type declared in internal/core, got %v", d.In)
	}
	o.InType = "core." + d.In.Name()
	if f, ok := d.In.FieldByName("Yes"); ok && f.Type.Kind() == reflect.Bool && !d.Destructive {
		// A Yes input means a confirmation, which only removals ask for.
		return o, fmt.Errorf("an operation with a Yes input must be marked Destructive")
	}
	for i := range d.In.NumField() {
		f := d.In.Field(i)
		if !f.IsExported() || f.Tag.Get("json") == "-" {
			continue
		}
		fl, isArg, err := describeField(f)
		if err != nil {
			return o, fmt.Errorf("field %s: %w", f.Name, err)
		}
		switch {
		case fl.MCPOnly:
			o.MCPOnly = append(o.MCPOnly, fl)
			continue
		case isArg:
			if n := len(o.Args); n > 0 && o.Args[n-1].Optional && !fl.Optional {
				return o, fmt.Errorf("field %s: a required positional argument cannot follow an optional one", f.Name)
			}
			o.Args = append(o.Args, fl)
		default:
			o.Flags = append(o.Flags, fl)
		}
	}
	if err := renderText(&o, d); err != nil {
		return o, err
	}
	o.Long = longHelp(o)
	if err := checkExamples(d); err != nil {
		return o, err
	}
	for _, f := range o.Flags {
		if f.Deprecated != "" && !slices.ContainsFunc(o.Flags, func(g field) bool { return g.Name == f.Deprecated && g.Deprecated == "" }) {
			return o, fmt.Errorf("flag --%s is deprecated for --%s, which the operation does not have", f.Name, f.Deprecated)
		}
	}
	return o, nil
}

// renderText renders the summary and each input's text for the CLI, with
// the usage suffixes the CLI alone shows, and checks that both front ends
// can render them (docs/contract.md, Tool descriptions).
func renderText(o *op, d core.Descriptor) error {
	var err error
	if o.Short, err = core.RenderText(d.Summary, d.In, core.FrontCLI); err != nil {
		return fmt.Errorf("summary: %w", err)
	}
	if _, err := core.RenderText(d.Summary, d.In, core.FrontMCP); err != nil {
		return fmt.Errorf("summary: %w", err)
	}
	for _, list := range [][]field{o.Args, o.Flags} {
		for i := range list {
			if err := cliUsage(&list[i], d.In); err != nil {
				return err
			}
		}
	}
	for _, f := range o.MCPOnly {
		if _, err := core.RenderText(f.Usage, d.In, core.FrontMCP); err != nil {
			return fmt.Errorf("field %s: %w", f.GoName, err)
		}
	}
	return nil
}

// cliUsage renders f's usage for the CLI and adds what the CLI alone says:
// a file flag's path, a list's repetition, a payload's @FILE.
func cliUsage(f *field, in reflect.Type) error {
	if _, err := core.RenderText(f.Usage, in, core.FrontMCP); err != nil {
		return fmt.Errorf("field %s: %w", f.GoName, err)
	}
	usage, err := core.RenderText(f.Usage, in, core.FrontCLI)
	if err != nil {
		return fmt.Errorf("field %s: %w", f.GoName, err)
	}
	switch {
	case f.File:
		usage = "read " + usage + " from this file (- for stdin)"
	case f.Kind == "strings" && f.Split:
		usage += commaUsage
	case f.Kind == "strings":
		usage += repeatUsage
	}
	if f.Payload != "" {
		usage += payloadUsage
	}
	f.Usage = usage
	return nil
}

// longHelp is the command's help: the summary, then the Arguments block.
func longHelp(o op) string {
	if len(o.Args) == 0 {
		return o.Short
	}
	w := 0
	for _, a := range o.Args {
		w = max(w, len(argUsage(a)))
	}
	var b strings.Builder
	b.WriteString(o.Short + "\n\nArguments:")
	for _, a := range o.Args {
		fmt.Fprintf(&b, "\n  %-*s  %s", w, argUsage(a), a.Usage)
	}
	return b.String()
}

// checkExamples checks that each example runs the operation's own command
// and has a one-line comment.
func checkExamples(d core.Descriptor) error {
	for _, e := range d.Examples {
		if strings.TrimSpace(e.Args) == "" || strings.TrimSpace(e.Comment) == "" || strings.ContainsAny(e.Comment, "\n") {
			return fmt.Errorf("an example needs a command line and a one-line comment")
		}
		if !strings.HasPrefix(e.Args, strings.Join(d.Path, " ")) {
			return fmt.Errorf("example %q does not run %s", e.Args, strings.Join(d.Path, " "))
		}
	}
	return nil
}

func describeField(f reflect.StructField) (field, bool, error) {
	jsonName, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if jsonName == "" {
		jsonName = f.Name
	}
	fl := field{GoName: f.Name, JSON: jsonName, Usage: f.Tag.Get("jsonschema")}
	if fl.Usage == "" {
		return fl, false, fmt.Errorf("missing jsonschema description tag")
	}
	if f.Tag.Get("short") != "" {
		return fl, false, fmt.Errorf("short flags are not tagged: opgen gives them by flag name (shorts)")
	}
	typ := f.Type
	if typ.Kind() == reflect.Pointer {
		fl.Ptr, typ = true, typ.Elem()
	}
	kind, err := kindOf(typ)
	if err != nil {
		return fl, false, err
	}
	fl.Kind = kind
	if fl.Ptr && kind != "string" && kind != "bool" && kind != "strings" {
		return fl, false, fmt.Errorf("pointer fields must be *string, *bool or *[]string")
	}
	if _, opts, _ := strings.Cut(f.Tag.Get("json"), ","); fl.Ptr && !strings.Contains(opts, "omitempty") {
		// Without omitempty MCP would require it, and "unset" could not be said.
		return fl, false, fmt.Errorf("pointer fields must be json omitempty (optional)")
	}
	switch split := f.Tag.Get("split"); {
	case split == ",":
		if kind != "strings" {
			return fl, false, fmt.Errorf("only []string fields can be split")
		}
		fl.Split = true
	case split != "":
		return fl, false, fmt.Errorf("split must be \",\"")
	}
	if f.Tag.Get("payload") != "" && f.Tag.Get("flag") == "" {
		return fl, false, fmt.Errorf("only a flag can take a payload")
	}
	arg, flagName, file := f.Tag.Get("arg"), f.Tag.Get("flag"), f.Tag.Get("file")
	if only, err := mcpTag(f); only || err != nil {
		fl.MCPOnly = only
		return fl, false, err
	}
	bound := 0
	for _, t := range []string{arg, flagName, file} {
		if t != "" {
			bound++
		}
	}
	switch {
	case bound > 1:
		return fl, false, fmt.Errorf("has more than one of the arg, flag and file tags")
	case f.Tag.Get("deprecated") != "" && flagName == "":
		return fl, false, fmt.Errorf("only a flag can be deprecated")
	case fl.Ptr && arg != "":
		return fl, false, fmt.Errorf("positional arguments cannot be pointers")
	case file != "":
		if kind != "string" || fl.Ptr {
			return fl, false, fmt.Errorf("file fields must be strings")
		}
		fl.Name, fl.File, fl.Short = file, true, shorts[file]
		return fl, false, nil
	case arg != "":
		fl.Name = arg
		return fl, true, argField(&fl, f)
	case flagName != "":
		fl.Name, fl.Deprecated, fl.Short = flagName, f.Tag.Get("deprecated"), shorts[flagName]
		return fl, false, flagPayload(&fl, f)
	default:
		// Every input field must be reachable from the CLI, or the CLI and
		// MCP surfaces drift apart.
		return fl, false, fmt.Errorf("needs an arg, flag or file tag (or json:\"-\")")
	}
}

// argField checks a positional argument: a string, optional with json
// omitempty, and required on the CLI when tagged mcp:"optional".
func argField(fl *field, f reflect.StructField) error {
	if fl.Kind != "string" {
		return fmt.Errorf("positional arguments must be strings")
	}
	_, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
	fl.Optional = strings.Contains(opts, "omitempty")
	if f.Tag.Get("mcp") == "optional" {
		if !fl.Optional {
			return fmt.Errorf("an mcp:\"optional\" arg must be json omitempty (optional on MCP)")
		}
		fl.Optional, fl.MCPOptional = false, true
	}
	return nil
}

// flagPayload checks a flag's payload tag (docs/contract.md, Payloads from
// a file) and sets it.
func flagPayload(fl *field, f reflect.StructField) error {
	switch pl := f.Tag.Get("payload"); {
	case pl == "":
	case pl != "value" && pl != "keyed":
		return fmt.Errorf("payload must be \"value\" or \"keyed\"")
	case fl.Kind != "string" && fl.Kind != "strings":
		return fmt.Errorf("payload fields must be strings")
	case pl == "keyed" && fl.Kind != "strings":
		return fmt.Errorf("a keyed payload field must be a []string (NAME=PAYLOAD, repeated)")
	case fl.Split:
		return fmt.Errorf("a payload field cannot be split")
	default:
		fl.Payload = pl
	}
	return nil
}

// mcpTag checks f's mcp tag: only (an MCP-only input, bound to nothing
// else) or optional (an arg optional on MCP alone). It reports whether f
// is MCP-only.
func mcpTag(f reflect.StructField) (bool, error) {
	arg := f.Tag.Get("arg")
	switch f.Tag.Get("mcp") {
	case "":
		return false, nil
	case "only":
		for _, t := range []string{"arg", "flag", "file", "payload", "deprecated"} {
			if f.Tag.Get(t) != "" {
				return false, fmt.Errorf("an mcp:\"only\" input has no arg, flag, file, payload or deprecated tag")
			}
		}
		return true, nil
	case "optional":
		if arg == "" {
			return false, fmt.Errorf("only an arg can be mcp:\"optional\"")
		}
		return false, nil
	}
	return false, fmt.Errorf("mcp must be \"only\" or \"optional\"")
}

func kindOf(t reflect.Type) (string, error) {
	switch t.Kind() {
	case reflect.String:
		return "string", nil
	case reflect.Int:
		return "int", nil
	case reflect.Bool:
		return "bool", nil
	case reflect.Float64:
		return "float64", nil
	case reflect.Slice:
		if t.Elem().Kind() == reflect.String {
			return "strings", nil
		}
	}
	return "", fmt.Errorf("unsupported field type %v", t)
}

// goName turns "schema.search" or "object.field-add" into SchemaSearch /
// ObjectFieldAdd, the name of the Op constructor in internal/core.
func goName(name string) string {
	var b strings.Builder
	for _, part := range strings.FieldsFunc(name, func(r rune) bool { return r == '.' || r == '-' || r == '_' }) {
		if up, ok := initialisms[part]; ok {
			b.WriteString(up)
			continue
		}
		r := []rune(part)
		r[0] = unicode.ToUpper(r[0])
		b.WriteString(string(r))
	}
	return b.String()
}

// initialisms keep Go's casing convention: db.status is DBStatus, not DbStatus.
var initialisms = map[string]string{"db": "DB", "id": "ID", "mcp": "MCP", "api": "API", "url": "URL"}
