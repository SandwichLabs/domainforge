package bridge

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/SandwichLabs/domainforge/internal/diagram"
	"github.com/SandwichLabs/domainforge/internal/model"
	"github.com/SandwichLabs/domainforge/internal/textsafe"
)

// Caps on a diagram request: the machine's JSON (checked on its length in
// UTF-16 units before it is copied), its states and transitions (the
// track order is quadratic in a channel's edges), the canvas and the
// drawn transitions' cells together (each edge's path can run the
// canvas's height), so the reply stays a few MB.
const (
	MaxDiagramJSON        = 1 << 20
	MaxDiagramStates      = 300
	MaxDiagramTransitions = 1000
	MaxDiagramCells       = 1 << 20
	MaxDiagramEdgeCells   = 1 << 17
)

// DiagramGlyphs are the TUI's Unicode glyphs, so the page draws the TUI's
// layout cell for cell.
var DiagramGlyphs = diagram.Glyphs{Guard: "λ", Initial: "▸", Terminal: "◉", Ellipsis: "…"}

// DiagramTail is a wide rune's tail cell in a row string.
const DiagramTail = "\x00"

// layoutWire is a laid-out machine as the page reads it: rows of cells
// (one code point each, a wide rune's tail DiagramTail), each row's roles
// (one character per cell, '0' + role), the boxes, the drawn transitions
// with the cells they take when focused, the others, and the
// light-to-heavy glyphs a focused box is drawn with.
type layoutWire struct {
	Rows   []string    `json:"rows"`
	Roles  []string    `json:"roles"`
	Boxes  []boxWire   `json:"boxes"`
	Edges  []edgeWire  `json:"edges"`
	Other  []otherWire `json:"other"`
	Width  int         `json:"width"`
	Height int         `json:"height"`
	Heavy  [][2]string `json:"heavy"`
}

type boxWire struct {
	Name string `json:"name"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
	W    int    `json:"w"`
	H    int    `json:"h"`
}

type edgeWire struct {
	Key   string   `json:"key"`
	Row   int      `json:"row"`
	X     int      `json:"x"`
	Cells [][3]any `json:"cells"` // [x, y, rune]: the cells it takes when it is the focus
}

type otherWire struct {
	Key  string `json:"key"`
	Kind string `json:"kind"`
}

// layoutOf is mach's layout as the wire has it, with no focus (the page
// draws the focus); an error for a machine over the caps.
func layoutOf(mach *model.DocMachine) (layoutWire, error) {
	if len(mach.States) > MaxDiagramStates || len(mach.Transitions) > MaxDiagramTransitions {
		return layoutWire{}, fmt.Errorf("too_large")
	}
	// The caps are checked as the layout goes: the canvas's size from the
	// placement before anything is drawn, the recorded cells while edges
	// are drawn; either stops it at once.
	d := diagram.LayoutWith(mach, DiagramGlyphs, textsafe.OneLine, diagram.Options{EdgeCells: true, MaxCells: MaxDiagramCells, MaxEdgeCells: MaxDiagramEdgeCells})
	if d.TooLarge {
		return layoutWire{}, fmt.Errorf("too_large")
	}
	w := layoutWire{Rows: []string{}, Roles: []string{}, Boxes: []boxWire{}, Edges: []edgeWire{}, Other: []otherWire{}, Heavy: [][2]string{}}
	w.Width, w.Height = d.Canvas.Width(), len(d.Canvas.Rows)
	for _, row := range d.Canvas.Rows {
		var s, r strings.Builder
		for _, c := range row {
			if c.S == "" {
				s.WriteString(DiagramTail)
			} else {
				s.WriteString(c.S)
			}
			r.WriteByte('0' + c.Role)
		}
		w.Rows, w.Roles = append(w.Rows, s.String()), append(w.Roles, r.String())
	}
	// Boxes in declaration order (the map has none).
	for _, s := range mach.States {
		if b, ok := d.Boxes[s.Name]; ok && !containsBox(w.Boxes, s.Name) {
			w.Boxes = append(w.Boxes, boxWire{s.Name, b.X, b.Y, b.W, b.H})
		}
	}
	keys := append([]string(nil), d.Drawn...)
	sort.Strings(keys)

	for _, k := range keys {
		cells := make([][3]any, 0, len(d.EdgeCells[k]))
		for _, c := range d.EdgeCells[k] {
			cells = append(cells, [3]any{c.X, c.Y, c.S})
		}
		w.Edges = append(w.Edges, edgeWire{Key: k, Row: d.EdgeRow[k], X: d.EdgeX[k], Cells: cells})
	}
	for _, o := range d.Other {
		w.Other = append(w.Other, otherWire{diagram.TrKey(o.Tr), o.Kind})
	}
	heavy := diagram.BoxHeavy(false)
	for _, k := range sortedKeys(heavy) {
		w.Heavy = append(w.Heavy, [2]string{k, heavy[k]})
	}
	return w, nil
}

func containsBox(bs []boxWire, name string) bool {
	for _, b := range bs {
		if b.Name == name {
			return true
		}
	}
	return false
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Diagram is the Flows workspace's layout (internal/diagram, the TUI's)
// for the page: diagram(machineJSON) is {layout} (the wire's JSON, which
// the page parses) or {error}: "too_large" over the caps (checked on the
// length before the string is copied), a message for anything that is
// not a machine. Pure, so the worker answers it outside its queue; a
// panic is an error result (it runs in the glue's callback).
func Diagram(args []Value) (res Reply) {
	defer func() {
		if p := recover(); p != nil {
			res = Reply{"error": fmt.Sprintf("internal: %v", p)}
		}
	}()
	if len(args) == 0 || args[0].Type() != TypeString {
		return Reply{"error": "diagram needs the machine as JSON"}
	}
	if args[0].Len() > MaxDiagramJSON {
		return Reply{"error": "too_large"}
	}
	var mach model.DocMachine
	if err := json.Unmarshal([]byte(args[0].String()), &mach); err != nil {
		return Reply{"error": "not a machine: " + err.Error()}
	}
	for _, s := range mach.States {
		if s == nil {
			return Reply{"error": "not a machine: a state is null"}
		}
	}
	for _, t := range mach.Transitions {
		if t == nil {
			return Reply{"error": "not a machine: a transition is null"}
		}
	}
	w, err := layoutOf(&mach)
	if err != nil {
		return Reply{"error": err.Error()}
	}
	b, err := json.Marshal(w)
	if err != nil {
		return Reply{"error": "internal: " + err.Error()}
	}
	return Reply{"layout": string(b)}
}
