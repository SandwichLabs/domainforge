package diagram

import (
	"math/rand/v2"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

var uni = Glyphs{Guard: "λ", Initial: "▸", Terminal: "◉", Ellipsis: "…"}

// checkoutMachines are the checkout example's machines, as export has them.
func checkoutMachines(t *testing.T) []*model.DocMachine {
	t.Helper()
	p, err := model.Load(os.DirFS("../../examples/checkout"))
	require.NoError(t, err)
	var out []*model.DocMachine
	for _, c := range model.Export(p).Contexts {
		for _, o := range c.Objects {
			out = append(out, o.Machines...)
		}
	}
	require.NotEmpty(t, out)
	return out
}

// randomMachine is a machine with n states and m transitions, some
// guarded, loops and back edges included.
func randomMachine(r *rand.Rand, n, m int) *model.DocMachine {
	mc := &model.DocMachine{Name: "lifecycle"}
	tr, g := true, "self.x > 0"
	for i := range n {
		s := &model.DocState{Name: "S" + strconv.Itoa(i)}
		if i == 0 || r.IntN(8) == 0 {
			s.Initial = &tr
		}
		if r.IntN(6) == 0 {
			s.Terminal = &tr
		}
		mc.States = append(mc.States, s)
	}
	for range m {
		t := &model.DocTransition{From: "S" + strconv.Itoa(r.IntN(n)), To: "S" + strconv.Itoa(r.IntN(n)), Event: "E" + strconv.Itoa(r.IntN(7))}
		if r.IntN(3) == 0 {
			t.Guard = &g
		}
		mc.Transitions = append(mc.Transitions, t)
	}
	return mc
}

func machines(t *testing.T) []*model.DocMachine {
	ms := checkoutMachines(t)
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 40 {
		ms = append(ms, randomMachine(r, 2+i%9, i%17))
	}
	return ms
}

// overlay is the page's focus drawing (web/flows-view.js): the layout with
// no focus, the focused box's border mapped light to heavy and its name in
// RoleFocus, then the focused transition's cells written over it.
func overlay(base Diagram, state, tr string) Canvas {
	var cv Canvas
	for _, row := range base.Canvas.Rows {
		cv.Rows = append(cv.Rows, append([]Cell(nil), row...))
	}
	if b, ok := base.Boxes[state]; ok {
		heavy := BoxHeavy(false)
		for y := b.Y; y < b.Y+b.H; y++ {
			for x := b.X; x < b.X+b.W; x++ {
				c := cv.At(x, y)
				border := y == b.Y || y == b.Y+b.H-1 || x == b.X || x == b.X+b.W-1
				switch {
				case border:
					if h, ok := heavy[c.S]; ok {
						c.S = h
					}
					c.Role = RoleFocus
				case c.Role != RoleNone:
					c.Role = RoleFocus // the name
				}
			}
		}
	}
	for _, c := range base.EdgeCells[tr] {
		*cv.At(c.X, c.Y) = Cell{S: c.S, Role: RoleFocus}
	}
	return cv
}

// The focus the page draws over the layout with no focus is the TUI's
// focused layout, cell for cell: so the bridge sends one layout per
// machine and snapshot, and j/k never ask again.
func TestLayout_FocusOverlayIsTheFocusedLayout(t *testing.T) {
	for i, mc := range machines(t) {
		base := LayoutWith(mc, uni, textsafe.OneLine, Options{EdgeCells: true})
		for _, s := range mc.States {
			want := Layout(mc, uni, textsafe.OneLine, s.Name, "")
			require.Equal(t, want.Canvas.Rows, overlay(base, s.Name, "").Rows, "machine %d, state %s", i, s.Name)
		}
		for _, k := range base.Drawn {
			want := Layout(mc, uni, textsafe.OneLine, "", k)
			require.Equal(t, want.Canvas.Rows, overlay(base, "", k).Rows, "machine %d, transition %s", i, k)
			if len(mc.States) > 0 {
				s := mc.States[0].Name
				want = Layout(mc, uni, textsafe.OneLine, s, k)
				require.Equal(t, want.Canvas.Rows, overlay(base, s, k).Rows, "machine %d, %s and %s", i, s, k)
			}
		}
	}
}

// Every transition is drawn or listed, once; every state has a box.
func TestLayout_EveryElementPlaced(t *testing.T) {
	for _, mc := range machines(t) {
		d := Layout(mc, uni, textsafe.OneLine, "", "")
		names := map[string]bool{}
		for _, s := range mc.States {
			names[s.Name] = true
		}
		assert.Len(t, d.Boxes, len(names))
		keys := map[string]bool{}
		for _, tr := range mc.Transitions {
			if names[tr.From] && names[tr.To] {
				keys[TrKey(tr)] = true
			}
		}
		assert.Equal(t, len(keys), len(d.Drawn)+len(d.Other))
	}
}

// The checkout Order lifecycle's layout, pinned: the TUI's golden frames
// draw the same canvas.
func TestLayout_CheckoutOrder(t *testing.T) {
	var order *model.DocMachine
	p, err := model.Load(os.DirFS("../../examples/checkout"))
	require.NoError(t, err)
	for _, c := range model.Export(p).Contexts {
		for _, o := range c.Objects {
			if c.Name == "Ordering" && o.Name == "Order" {
				order = o.Machines[0]
			}
		}
	}
	require.NotNil(t, order)
	d := Layout(order, uni, textsafe.OneLine, "", "")
	assert.Equal(t, Rect{0, 0, 11, 4}, d.Boxes["Draft"], "two ports on its right side")
	assert.Equal(t, 0, d.Boxes["Placed"].Y)
	assert.Greater(t, d.Boxes["Placed"].X, d.Boxes["Draft"].X, "Placed is in the next layer")
	assert.Contains(t, d.Drawn, "Draft:OrderPlaced:Placed")
}

// The TUI does not pay for the playground's focus cells.
func TestLayout_EdgeCellsAreOptIn(t *testing.T) {
	for _, mc := range checkoutMachines(t) {
		assert.Empty(t, Layout(mc, uni, textsafe.OneLine, "", "").EdgeCells)
		assert.NotEmpty(t, LayoutWith(mc, uni, textsafe.OneLine, Options{EdgeCells: true}).EdgeCells)
	}
}

// The extent the placement gives is the canvas drawn.
func TestLayout_ExtentIsTheCanvas(t *testing.T) {
	for _, mc := range machines(t) {
		d := Layout(mc, uni, textsafe.OneLine, "", "")
		over := LayoutWith(mc, uni, textsafe.OneLine, Options{MaxCells: 1})
		if len(mc.States) == 0 {
			continue
		}
		require.True(t, over.TooLarge)
		assert.Equal(t, d.Canvas.Width(), over.Width)
		assert.Equal(t, len(d.Canvas.Rows), over.Height)
		assert.Empty(t, over.Canvas.Rows, "nothing drawn")
	}
}
