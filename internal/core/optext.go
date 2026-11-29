package core

// The text of the operation table, rendered per front end
// (docs/contract.md, Tool descriptions): an input's jsonschema text and
// Meta.Summary are written for neither the CLI nor MCP, and name another
// input as {{json_name}}; {{cli: …}} and {{mcp: …}} hold text one front
// end alone shows. opgen renders it for --help and the catalog, and the
// MCP server for its tool list, through the same function.

import (
	"fmt"
	"reflect"
	"strings"
)

// Front is a front end that shows the operation table's text.
type Front int

const (
	// FrontCLI is the command line: --help, the catalog's flag usages.
	FrontCLI Front = iota
	// FrontMCP is the MCP tool list: descriptions and input schemas.
	FrontMCP
)

// spelling is how each front end names one input field.
type spelling struct {
	cli, mcp string
	mcpOnly  bool
}

// inputSpellings maps each input field of in by its JSON name to its
// spellings: --flag or <arg> on the CLI, the JSON name on MCP.
func inputSpellings(in reflect.Type) map[string]spelling {
	out := map[string]spelling{}
	if in == nil || in.Kind() != reflect.Struct {
		return out
	}
	for i := range in.NumField() {
		f := in.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		s := spelling{mcp: name, mcpOnly: f.Tag.Get("mcp") == "only"}
		switch {
		case f.Tag.Get("arg") != "":
			s.cli = "<" + f.Tag.Get("arg") + ">"
		case f.Tag.Get("flag") != "":
			s.cli = "--" + f.Tag.Get("flag")
		case f.Tag.Get("file") != "":
			s.cli = "--" + f.Tag.Get("file")
		}
		out[name] = s
	}
	return out
}

// RenderText renders text's markup for front, taking the inputs it names
// from in (an operation's input struct type). It fails on markup it cannot
// read, on a name in has no input for and, for the CLI, on an MCP-only
// input named outside {{mcp: …}}.
func RenderText(text string, in reflect.Type, front Front) (string, error) {
	if !strings.Contains(text, "{{") {
		return text, nil
	}
	names := inputSpellings(in)
	var b strings.Builder
	rest := text
	for {
		i := strings.Index(rest, "{{")
		if i < 0 {
			b.WriteString(rest)
			return b.String(), nil
		}
		b.WriteString(rest[:i])
		rest = rest[i+2:]
		j := strings.Index(rest, "}}")
		if j < 0 {
			return "", fmt.Errorf("text %q: {{ with no }}", text)
		}
		mark := rest[:j]
		rest = rest[j+2:]
		if strings.Contains(mark, "{{") {
			return "", fmt.Errorf("text %q: {{ inside {{…}} (markup cannot nest)", text)
		}
		if only, body, ok := strings.Cut(mark, ":"); ok && (only == "cli" || only == "mcp") {
			if (only == "cli") != (front == FrontCLI) {
				continue
			}
			// The text is one front end's, so it spells inputs its way
			// itself (interrupt_at inside {{mcp: …}}); markup cannot nest.
			b.WriteString(body)
			continue
		}
		s, ok := names[mark]
		if !ok {
			return "", fmt.Errorf("text %q: {{%s}} names no input of %v", text, mark, in)
		}
		if front == FrontMCP {
			b.WriteString(s.mcp)
			continue
		}
		if s.mcpOnly {
			return "", fmt.Errorf("text %q: {{%s}} is an MCP-only input, which the CLI does not show: put it in {{mcp: …}}", text, mark)
		}
		b.WriteString(s.cli)
	}
}

// MustRenderText is RenderText for text opgen has already checked.
func MustRenderText(text string, in reflect.Type, front Front) string {
	out, err := RenderText(text, in, front)
	if err != nil {
		panic(err)
	}
	return out
}
