package model

import (
	"os"
	"strings"
	"testing"

	"github.com/SandwichLabs/domainforge/internal/model/modeltest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// spec/ models DomainForge itself (see CLAUDE.md). It must stay valid and
// in canonical form: change it with the CLI, then run task test.
func TestSpec_IsValidAndCanonical(t *testing.T) {
	tree := readTree(t, os.DirFS("../../spec"))
	p, err := Load(modeltest.NewMemFS(tree))
	require.NoError(t, err)
	assert.Equal(t, "dev.sandwichlabs.domainforge", p.Namespace)

	var unreachable []string
	for _, pr := range validateNoCEL(p) {
		// Two failure paths are prose no guard can take (REQ-039): a
		// generation blocked by validation errors or a hand edit, and an
		// apply refused for a structural problem; the model has no field
		// for either (Project has no machine at all).
		if pr.Code == CodeFlowFailureUnreach {
			unreachable = append(unreachable, pr.Location)
			continue
		}
		// Without a schema database the mappings cannot be checked; CI
		// has none. Anything else is a finding to fix in spec/.
		assert.Equal(t, CodeSchemaUnchecked, pr.Code, "%+v", pr)
	}
	assert.Equal(t, []string{"contexts/generation/flows/generate-outputs.yaml:5 (GenerateOutputs/Generate)",
		"contexts/modelling/flows/apply-document.yaml:5 (ApplyDocument/Apply)"}, unreachable)

	ch, err := Plan(p, modeltest.NewMemFS(tree))
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "spec/ is not in canonical form; run domainforge fmt --project spec: %v", ops(ch))
}

// Every term, context and object in spec/ says what it is, and so does
// every field description written there: no empty or token text.
func TestSpec_SaysWhatThingsAre(t *testing.T) {
	p, err := Load(modeltest.NewMemFS(readTree(t, os.DirFS("../../spec"))))
	require.NoError(t, err)
	const least = 20
	check := func(what, text string) {
		assert.GreaterOrEqual(t, len(strings.TrimSpace(text)), least, "%s needs a real description, has %q", what, text)
	}
	for _, term := range p.Glossary {
		check("term "+term.Name, term.Definition)
	}
	for _, q := range p.Requirements {
		check(q.ID, q.Body)
	}
	for _, c := range p.Contexts {
		check("context "+c.Name, c.Description)
		for _, o := range c.Objects {
			check("object "+c.Name+"."+o.Name, o.Description)
			for _, f := range o.Fields {
				if f.Description != "" {
					check("field "+c.Name+"."+o.Name+"."+f.Name, f.Description)
				}
			}
		}
	}
}
