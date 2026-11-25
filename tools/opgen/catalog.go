package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/SandwichLabs/domainforge/internal/core"
)

// catalog is the generated part of agent describe's output.
type catalog struct {
	Operations []core.CatalogOp `json:"operations"`
	Schemas    map[string]any   `json:"schemas"`
}

// renderCatalog writes every operation's CLI binding, input schema (the
// one the MCP SDK infers: jsonschema.ForType) and output schema, as JSON
// for internal/core to embed. Output schemas are shared by type name.
func renderCatalog(ops []op) ([]byte, error) {
	c := catalog{Operations: make([]core.CatalogOp, 0, len(ops)), Schemas: map[string]any{}}
	outTypes := map[string]reflect.Type{}
	for _, o := range ops {
		in, err := jsonschema.ForType(o.In, &jsonschema.ForOptions{})
		if err != nil {
			return nil, fmt.Errorf("operation %s: input schema: %w", o.Name, err)
		}
		outName := o.Out.Name()
		if prev, ok := outTypes[outName]; ok && prev != o.Out {
			return nil, fmt.Errorf("operation %s: output types %v and %v share the name %s", o.Name, prev, o.Out, outName)
		}
		if _, ok := outTypes[outName]; !ok {
			out, err := jsonschema.ForType(o.Out, &jsonschema.ForOptions{})
			if err != nil {
				return nil, fmt.Errorf("operation %s: output schema: %w", o.Name, err)
			}
			outTypes[outName] = o.Out
			c.Schemas[outName] = out
		}
		co := core.CatalogOp{
			Name: o.Name, Command: strings.Join(o.Path, " "), Summary: o.Summary,
			ReadOnly: o.ReadOnly, Destructive: o.Destructive,
			Args: []core.CatalogArg{}, Flags: []core.CatalogFlag{},
			InputSchema: in, OutputType: outName,
		}
		if o.Tool != "" {
			tool := o.Tool
			co.Tool = &tool
		}
		usage := []string{"domainforge", co.Command}
		for _, a := range o.Args {
			co.Args = append(co.Args, core.CatalogArg{Name: a.Name, Property: a.JSON, Optional: a.Optional})
			usage = append(usage, argUsage(a))
		}
		for _, f := range o.Flags {
			typ := map[string]string{"float64": "number"}[f.Kind]
			if typ == "" {
				typ = f.Kind
			}
			co.Flags = append(co.Flags, core.CatalogFlag{
				Name: f.Name, Short: f.Short, Property: f.JSON, Type: typ, Usage: f.Usage,
				Repeatable: f.Kind == "strings" && !f.Split, Comma: f.Split, File: f.File, Deprecated: f.Deprecated,
			})
		}
		if len(o.Flags) > 0 {
			usage = append(usage, "[flags]")
		}
		co.Usage = strings.Join(usage, " ")
		c.Operations = append(c.Operations, co)
	}
	return writeCatalog(c)
}

// writeCatalog writes the catalog with one operation and one schema per
// line: indented JSON passed the repository's 512 KiB file cap
// (scripts/check-blobs.sh), and a line per entry keeps diffs per operation.
func writeCatalog(c catalog) ([]byte, error) {
	compact := func(v any) ([]byte, error) {
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if err := enc.Encode(v); err != nil {
			return nil, err
		}
		return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
	}
	var buf bytes.Buffer
	buf.WriteString("{\n\"operations\": [\n")
	for i, op := range c.Operations {
		line, err := compact(op)
		if err != nil {
			return nil, fmt.Errorf("operation %s: %w", op.Name, err)
		}
		buf.Write(line)
		if i < len(c.Operations)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	buf.WriteString("],\n\"schemas\": {\n")
	names := make([]string, 0, len(c.Schemas))
	for name := range c.Schemas {
		names = append(names, name)
	}
	slices.Sort(names)
	for i, name := range names {
		key, err := compact(name)
		if err != nil {
			return nil, err
		}
		line, err := compact(c.Schemas[name])
		if err != nil {
			return nil, fmt.Errorf("schema %s: %w", name, err)
		}
		buf.Write(key)
		buf.WriteString(": ")
		buf.Write(line)
		if i < len(names)-1 {
			buf.WriteByte(',')
		}
		buf.WriteByte('\n')
	}
	buf.WriteString("}\n}\n")
	if !json.Valid(buf.Bytes()) {
		return nil, fmt.Errorf("catalog: rendered JSON is not valid")
	}
	return buf.Bytes(), nil
}
