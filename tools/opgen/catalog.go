package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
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
				Repeatable: f.Kind == "strings" && !f.Split, Comma: f.Split, File: f.File,
			})
		}
		if len(o.Flags) > 0 {
			usage = append(usage, "[flags]")
		}
		co.Usage = strings.Join(usage, " ")
		c.Operations = append(c.Operations, co)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(c); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
