package model

import (
	"context"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// spec/ models DomainForge itself (see CLAUDE.md). It must stay valid and
// in canonical form: change it with the CLI, then run task test.
func TestSpec_IsValidAndCanonical(t *testing.T) {
	tree := readTree(t, os.DirFS("../../spec"))
	p, err := Load(newMemFS(tree))
	require.NoError(t, err)
	assert.Equal(t, "dev.sandwichlabs.domainforge", p.Namespace)

	for _, pr := range Validate(context.Background(), p, Options{}) {
		// Without a schema database the mappings cannot be checked; CI
		// has none. Anything else is a finding to fix in spec/.
		assert.Equal(t, CodeSchemaUnchecked, pr.Code, "%+v", pr)
	}

	ch, err := Plan(p, newMemFS(tree))
	require.NoError(t, err)
	assert.True(t, ch.Empty(), "spec/ is not in canonical form; run domainforge fmt --project spec: %v", ops(ch))
}
