package model

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

func TestMapFS_IsAnFS(t *testing.T) {
	m := mapFS{
		"domainforge.yaml":                  []byte("project: x\n"),
		"glossary.yaml":                     nil,
		"contexts/ordering/context.yaml":    []byte("name: Ordering\n"),
		"contexts/ordering/objects/a.yaml":  []byte("name: A\n"),
		"contexts/ordering/objects/b.yaml":  []byte("name: B\n"),
		"contexts/shipping/flows/ship.yaml": []byte("name: Ship\n"),
	}
	require.NoError(t, fstest.TestFS(m, "domainforge.yaml", "glossary.yaml", "contexts/ordering/context.yaml",
		"contexts/ordering/objects/a.yaml", "contexts/ordering/objects/b.yaml", "contexts/shipping/flows/ship.yaml"))
	require.NoError(t, fstest.TestFS(mapFS{}))
}
