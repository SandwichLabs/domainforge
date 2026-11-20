package core

import (
	"strings"

	"github.com/SandwichLabs/domainforge/internal/model"
)

// label helpers, as apply writes them.
func ctxLabel(c *model.Context) string                  { return "context " + c.Name }
func objLabel(c *model.Context, o *model.Object) string { return "object " + c.Name + "." + o.Name }
func fieldLabel(c *model.Context, o *model.Object, f *model.Field) string {
	return "field " + c.Name + "." + o.Name + "." + f.Name
}
func termLabel(t *model.Term) string              { return "term " + t.Name }
func reqLabel(q *model.Requirement) string        { return "requirement " + q.ID }
func relLabel(c *model.Context, to string) string { return "relation " + c.Name + " -> " + to }

// objRef is how a command names an object: Context.Object.
func objRef(c *model.Context, o *model.Object) string { return c.Name + "." + o.Name }

// clean trims a free-text value and drops empty list entries; it returns
// nil for an empty list, so the files leave the key out.
func cleanList(vs []string) []string {
	var out []string
	for _, v := range vs {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// quote quotes a shell argument that needs it (model.QuoteArg).
func quote(s string) string { return model.QuoteArg(s) }

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
