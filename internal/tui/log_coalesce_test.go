//go:build !js

package tui

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The log coalesces a rerun of the same command only: a key ends on a
// word, so a Sales.Order run does not swallow a later Sales.OrderLine one.
func TestLogLine_CoalescesTheSameCommandOnly(t *testing.T) {
	m := &Model{}
	key := func(ref string) string { return "domainforge flow simulate " + quoteRef(ref) }
	m.logLine("domainforge flow simulate Sales.Order", false, key("Sales.Order"))
	m.logLine("domainforge flow simulate Sales.Order --start order=placed", false, key("Sales.Order"))
	m.logLine("domainforge flow simulate Sales.OrderLine", false, key("Sales.OrderLine"))
	m.logLine("domainforge flow simulate Sales.OrderLine --expect done", false, key("Sales.OrderLine"))
	m.logLine("domainforge gen trace openapi", false, "domainforge gen trace ")
	m.logLine("domainforge gen trace jsonschema", false, "domainforge gen trace ")
	var lines []string
	for _, e := range m.log {
		lines = append(lines, e.line)
	}
	assert.Equal(t, []string{
		"domainforge flow simulate Sales.Order --start order=placed",
		"domainforge flow simulate Sales.OrderLine --expect done",
		"domainforge gen trace jsonschema",
	}, lines)
}
