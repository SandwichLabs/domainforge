//go:build !js

package store

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOSFiles_RoundTripsAFile(t *testing.T) {
	f, err := Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	require.NoError(t, f.WriteFile("domainforge.yaml", []byte("name: checkout\n")))
	got, err := f.ReadFile("domainforge.yaml")
	require.NoError(t, err)
	assert.Equal(t, "name: checkout\n", string(got))

	require.NoError(t, f.Remove("domainforge.yaml"))
	_, err = f.ReadFile("domainforge.yaml")
	assert.Error(t, err)
}

func TestOSFiles_RefusesToEscapeTheProject(t *testing.T) {
	f, err := Open(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })

	assert.Error(t, f.WriteFile("../escaped.yaml", []byte("x")))
}
