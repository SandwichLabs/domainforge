package core

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInProcessJSON(t *testing.T) {
	t.Parallel()
	type inner struct {
		Name string `json:"name"`
		Raw  []byte `json:"-" inproc:"raw"`
	}
	type Embedded struct {
		Hidden []byte `json:"-" inproc:"hidden"`
		Shown  string `json:"shown"`
	}
	type outer struct {
		Embedded
		Items  []inner          `json:"items"`
		ByName map[string]inner `json:"by_name"`
		Ptr    *inner           `json:"ptr,omitempty"`
		Skip   []byte           `json:"-"` // no inproc tag: never shown
	}
	v := outer{
		Embedded: Embedded{Hidden: []byte("h"), Shown: "s"},
		Items:    []inner{{Name: "a", Raw: []byte("A")}, {Name: "nil"}, {Name: "empty", Raw: []byte{}}},
		ByName:   map[string]inner{"k": {Name: "k", Raw: []byte("K")}},
		Ptr:      &inner{Name: "p", Raw: []byte("P")},
		Skip:     []byte("secret"),
	}
	b, err := InProcessJSON(v)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"shown": "s", "hidden": "aA==",
		"items": [{"name": "a", "raw": "QQ=="}, {"name": "nil"}, {"name": "empty", "raw": ""}],
		"by_name": {"k": {"name": "k", "raw": "Sw=="}},
		"ptr": {"name": "p", "raw": "UA=="}
	}`, string(b))
	plain, err := json.Marshal(v)
	require.NoError(t, err)
	assert.NotContains(t, string(plain), "raw")
}
