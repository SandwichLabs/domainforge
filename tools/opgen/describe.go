package main

import (
	"fmt"
	"reflect"
	"strings"
	"unicode"

	"github.com/SandwichLabs/domainforge/internal/core"
)

const corePkg = "github.com/SandwichLabs/domainforge/internal/core"

// op is the generator's view of one operation.
type op struct {
	core.Meta
	GoName string  // SchemaSearch: the constructor func in internal/core
	InType string  // core.SchemaSearchIn
	Args   []field // positional arguments, in order
	Flags  []field
}

// field is one input struct field bound to the CLI.
type field struct {
	GoName string // Limit
	Name   string // CLI name: flag name, or the positional's placeholder
	Short  string
	Usage  string
	Kind   string // string, int, bool, float64, strings
	// File is set for a file:"name" field: the CLI flag takes a path (or -
	// for stdin) and the generated command reads that file into the
	// string field, while MCP takes the content itself.
	File bool
}

func describe(ds []core.Describer) ([]op, error) { return describeIn(ds, corePkg) }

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
	return ops, nil
}

func describeOne(d core.Descriptor, pkg string) (op, error) {
	o := op{Meta: d.Meta, GoName: goName(d.Name)}
	if d.Name == "" || len(d.Path) == 0 || d.Summary == "" {
		return o, fmt.Errorf("name, path and summary are required")
	}
	if d.In.Kind() != reflect.Struct || d.In.PkgPath() != pkg {
		return o, fmt.Errorf("input must be a struct type declared in internal/core, got %v", d.In)
	}
	o.InType = "core." + d.In.Name()
	for i := range d.In.NumField() {
		f := d.In.Field(i)
		if !f.IsExported() || f.Tag.Get("json") == "-" {
			continue
		}
		fl, isArg, err := describeField(f)
		if err != nil {
			return o, fmt.Errorf("field %s: %w", f.Name, err)
		}
		if isArg {
			o.Args = append(o.Args, fl)
		} else {
			o.Flags = append(o.Flags, fl)
		}
	}
	return o, nil
}

func describeField(f reflect.StructField) (field, bool, error) {
	fl := field{GoName: f.Name, Usage: f.Tag.Get("jsonschema"), Short: f.Tag.Get("short")}
	if fl.Usage == "" {
		return fl, false, fmt.Errorf("missing jsonschema description tag")
	}
	kind, err := kindOf(f.Type)
	if err != nil {
		return fl, false, err
	}
	fl.Kind = kind
	arg, flagName, file := f.Tag.Get("arg"), f.Tag.Get("flag"), f.Tag.Get("file")
	bound := 0
	for _, t := range []string{arg, flagName, file} {
		if t != "" {
			bound++
		}
	}
	switch {
	case bound > 1:
		return fl, false, fmt.Errorf("has more than one of the arg, flag and file tags")
	case file != "":
		if kind != "string" {
			return fl, false, fmt.Errorf("file fields must be strings")
		}
		fl.Name, fl.File = file, true
		fl.Usage = "read " + fl.Usage + " from this file (- for stdin)"
		return fl, false, nil
	case arg != "":
		if kind != "string" {
			return fl, false, fmt.Errorf("positional arguments must be strings")
		}
		fl.Name = arg
		return fl, true, nil
	case flagName != "":
		fl.Name = flagName
		return fl, false, nil
	default:
		// Every input field must be reachable from the CLI, or the CLI and
		// MCP surfaces drift apart.
		return fl, false, fmt.Errorf("needs an arg, flag or file tag (or json:\"-\")")
	}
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
