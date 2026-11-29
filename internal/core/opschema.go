package core

// The JSON Schemas of the operation table, shared by opgen (the agent
// describe catalog) and the MCP server, so the two cannot differ
// (docs/contract.md, Tool descriptions and Output schemas).

import (
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"
)

// InputSchema is the JSON Schema MCP serves for the input type in: the one
// the SDK would infer, with each property's description rendered for MCP
// and the deprecated fields (old flag names) left out.
func InputSchema(in reflect.Type) (*jsonschema.Schema, error) {
	s, err := jsonschema.ForType(in, &jsonschema.ForOptions{})
	if err != nil {
		return nil, err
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
		if f.Tag.Get("deprecated") != "" {
			delete(s.Properties, name)
			s.Required = slices.DeleteFunc(s.Required, func(r string) bool { return r == name })
			continue
		}
		p := s.Properties[name]
		if p == nil {
			continue
		}
		if p.Description, err = RenderText(p.Description, in, FrontMCP); err != nil {
			return nil, fmt.Errorf("field %s: %w", f.Name, err)
		}
	}
	return s, nil
}

// OutputCutDepth is how far below data an MCP output schema keeps its
// properties: data's properties keep theirs, and those are cut.
const OutputCutDepth = 2

// CutSchema returns a copy of s whose properties more than depth levels
// down (an array's items at the array's level) are only their description:
// a part cut so accepts any value, null included, so the SDK's check of a
// tool's output against its schema never fails on it.
func CutSchema(s *jsonschema.Schema, depth int) *jsonschema.Schema {
	if s == nil {
		return nil
	}
	if depth <= 0 {
		return &jsonschema.Schema{Description: s.Description}
	}
	c := *s
	if s.Properties != nil {
		c.Properties = make(map[string]*jsonschema.Schema, len(s.Properties))
		for k, v := range s.Properties {
			c.Properties[k] = CutSchema(v, depth-1)
		}
	}
	if s.Items != nil {
		c.Items = CutSchema(s.Items, depth)
	}
	if s.AdditionalProperties != nil && s.AdditionalProperties.Properties != nil {
		c.AdditionalProperties = CutSchema(s.AdditionalProperties, depth-1)
	}
	return &c
}

// CutEnvelopeSchema cuts an envelope's output schema: ok, problems and next
// whole, data cut at OutputCutDepth.
func CutEnvelopeSchema(env *jsonschema.Schema) *jsonschema.Schema {
	c := *env
	c.Properties = make(map[string]*jsonschema.Schema, len(env.Properties))
	for k, v := range env.Properties {
		c.Properties[k] = v
	}
	if d, ok := env.Properties["data"]; ok {
		c.Properties["data"] = CutSchema(d, OutputCutDepth)
	}
	return &c
}

// NoOutputSchema lists the tools that advertise no output schema: an agent
// reads their data and does not branch on its fields.
func NoOutputSchema(tool string) bool {
	switch tool {
	case "version", "db_status", "db_pull", "embed_status", "embed_pull", "model_fmt":
		return true
	}
	return false
}
