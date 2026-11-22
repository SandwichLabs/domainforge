package bridge

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/diagram"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

func orderMachine(t *testing.T) *model.DocMachine {
	t.Helper()
	p, err := model.Load(os.DirFS("../../examples/checkout"))
	require.NoError(t, err)
	for _, c := range model.Export(p).Contexts {
		for _, o := range c.Objects {
			if c.Name == "Ordering" && o.Name == "Order" {
				return o.Machines[0]
			}
		}
	}
	t.Fatal("no Order lifecycle")
	return nil
}

// The wire is the TUI's layout (internal/diagram with the TUI's Unicode
// glyphs), cell for cell.
func TestDiagram_IsTheTUILayout(t *testing.T) {
	m := orderMachine(t)
	b, err := json.Marshal(m)
	require.NoError(t, err)
	res := Diagram(args(string(b)))
	require.Contains(t, res, "layout", res)
	var w layoutWire
	raw, isString := res["layout"].(string)
	require.True(t, isString)
	require.NoError(t, json.Unmarshal([]byte(raw), &w))
	d := diagram.LayoutWith(m, diagram.Glyphs{Guard: "λ", Initial: "▸", Terminal: "◉", Ellipsis: "…"}, textsafe.OneLine, diagram.Options{EdgeCells: true})
	require.Len(t, w.Rows, len(d.Canvas.Rows))
	for y, row := range d.Canvas.Rows {
		var s strings.Builder
		for _, c := range row {
			if c.S == "" {
				s.WriteString(DiagramTail)
			} else {
				s.WriteString(c.S)
			}
		}
		assert.Equal(t, s.String(), w.Rows[y])
		assert.Len(t, w.Roles[y], len(row))
	}
	assert.Len(t, w.Boxes, len(m.States))
	assert.Equal(t, "Draft", w.Boxes[0].Name, "boxes in declaration order")
	assert.Len(t, w.Edges, len(d.Drawn))
	assert.Equal(t, len(m.Transitions), len(w.Edges)+len(w.Other))
	assert.Contains(t, res["layout"], `"heavy"`)
}

func TestDiagram_Refusals(t *testing.T) {
	// Over the length cap: refused before the string is copied.
	big := val(strings.Repeat("x", MaxDiagramJSON+1))
	assert.Equal(t, Reply{"error": "too_large"}, Diagram([]Value{big}))
	assert.Zero(t, big.copied.Load(), "never copied")

	many := &model.DocMachine{Name: "m"}
	for i := range MaxDiagramStates + 1 {
		many.States = append(many.States, &model.DocState{Name: fmt.Sprint("S", i)})
	}
	b, _ := json.Marshal(many)
	assert.Equal(t, Reply{"error": "too_large"}, Diagram(args(string(b))))

	trs := &model.DocMachine{Name: "m", States: []*model.DocState{{Name: "A"}}}
	for range MaxDiagramTransitions + 1 {
		trs.Transitions = append(trs.Transitions, &model.DocTransition{From: "A", To: "A", Event: "E"})
	}
	b, _ = json.Marshal(trs)
	assert.Equal(t, Reply{"error": "too_large"}, Diagram(args(string(b))))

	for _, bad := range []string{"", "[]", "{", `{"states":[null]}`, `{"transitions":[null]}`, `{"states":"x"}`} {
		assert.Contains(t, Diagram(args(bad)), "error", bad)
	}
	assert.Contains(t, Diagram(args()), "error")
	assert.Contains(t, Diagram(args(3.0)), "error")
	// A machine with no states lays out as nothing.
	res := Diagram(args(`{"name":"m"}`))
	require.Contains(t, res, "layout")
	// Hostile names: drawn escaped (textsafe), never raw controls.
	res = Diagram(args(`{"name":"m","states":[{"name":"A\u001b[31m\u202e","initial":true},{"name":"__proto__"}],"transitions":[{"from":"A\u001b[31m\u202e","to":"__proto__","event":"constructor"}]}`))
	require.Contains(t, res, "layout")
	var w layoutWire
	raw, isString := res["layout"].(string)
	require.True(t, isString)
	require.NoError(t, json.Unmarshal([]byte(raw), &w))
	for _, r := range w.Rows {
		assert.NotContains(t, r, "\x1b", "the drawing is escaped")
		assert.NotContains(t, r, "\u202e")
	}
	assert.Contains(t, w.Rows[1], `\u202e`, "a format character shows escaped")
	assert.Equal(t, "A\x1b[31m\u202e", w.Boxes[0].Name, "names stay raw: they are identities")
}

// A machine at the caps (a star: one initial state, every other reached
// on three events, so each path runs the canvas's height) is refused or
// laid out within a few MB, never tens.
func TestDiagram_StarAtTheCapsIsBounded(t *testing.T) {
	tr := true
	m := &model.DocMachine{Name: "m"}
	for i := range MaxDiagramStates - 1 {
		s := &model.DocState{Name: fmt.Sprint("S", i)}
		if i == 0 {
			s.Initial = &tr
		}
		m.States = append(m.States, s)
	}
	for i := 1; i < len(m.States) && len(m.Transitions) < MaxDiagramTransitions-2; i++ {
		for _, ev := range []string{"A", "B", "C"} {
			m.Transitions = append(m.Transitions, &model.DocTransition{From: "S0", To: m.States[i].Name, Event: ev})
		}
	}
	b, err := json.Marshal(m)
	require.NoError(t, err)
	res := Diagram(args(string(b)))
	if res["error"] != nil {
		assert.Equal(t, "too_large", res["error"])
		return
	}
	raw, isString := res["layout"].(string)
	require.True(t, isString)
	assert.Less(t, len(raw), 8<<20, "the reply stays a few MB")
}

// A 150-state chain beside a 150-state column (wide and tall: a canvas far
// over the cap) is refused from its placement, before a canvas is drawn:
// the allocation stays bounded.
func TestDiagram_WideAndTallRefusedBeforeDrawing(t *testing.T) {
	tr := true
	m := &model.DocMachine{Name: "m", States: []*model.DocState{{Name: "S", Initial: &tr}}}
	prev := "S"
	for i := range 150 {
		c, k := fmt.Sprint("C", i), fmt.Sprint("K", i)
		m.States = append(m.States, &model.DocState{Name: c}, &model.DocState{Name: k})
		m.Transitions = append(m.Transitions, &model.DocTransition{From: prev, To: c, Event: "Next"}, &model.DocTransition{From: "S", To: k, Event: fmt.Sprint("E", i%3)})
		prev = c
	}
	b, err := json.Marshal(m)
	require.NoError(t, err)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	res := Diagram(args(string(b)))
	runtime.ReadMemStats(&after)
	assert.Equal(t, "too_large", res["error"])
	assert.Less(t, after.TotalAlloc-before.TotalAlloc, uint64(16<<20), "refused before the canvas is drawn")
}
