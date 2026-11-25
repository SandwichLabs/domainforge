package goldentest

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMaskLines(t *testing.T) {
	cases := []struct{ in, want string }{
		{"contexts/ordering/objects/order.yaml:54: bad", "contexts/ordering/objects/order.yaml:<n>: bad"},
		{"order.yaml:30:5", "order.yaml:<n>:5"},
		{`"file": "gen/openapi.yaml:301"`, `"file": "gen/openapi.yaml:<n>"`},
		{`    "line": 301,`, `    "line": <n>,`},
		{"@@ -30,5 +31,6 @@ x", "@@ -<n>,5 +<n>,6 @@ x"},
		{"@@ -1 +1 @@", "@@ -<n> +<n> @@"},
		{`"diff": "--- a/x.yaml\n+++ b/x.yaml\n@@ -26,62 +26,6 @@\n"`, `"diff": "--- a/x.yaml\n+++ b/x.yaml\n@@ -<n>,62 +<n>,6 @@\n"`},
		// Kept: CEL positions, ports, counts, a column alone.
		{"undefined field (line 1, column 7)", "undefined field (line 1, column 7)"},
		{"http://127.0.0.1:8765/", "http://127.0.0.1:8765/"},
		{`"column": 13`, `"column": 13`},
		{"3 lines", "3 lines"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, MaskLines(c.in), c.in)
		assert.Equal(t, c.want, MaskLines(MaskLines(c.in)), "idempotent: %s", c.in)
	}
}
