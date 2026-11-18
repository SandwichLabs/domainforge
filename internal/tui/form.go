//go:build !js

package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// input is a one-line text input. It is drawn by the TUI itself (no blink
// timer), so frames are deterministic.
type input struct {
	val []rune
	pos int
}

func newInput(s string) input { r := []rune(s); return input{val: r, pos: len(r)} }

func (in *input) String() string { return string(in.val) }

func (in *input) set(s string) { in.val = []rune(s); in.pos = len(in.val) }

func (in *input) insert(s string) {
	s = oneLine(strings.NewReplacer("\r\n", " ", "\n", " ", "\t", " ").Replace(s))
	r := []rune(s)
	in.val = append(in.val[:in.pos], append(r, in.val[in.pos:]...)...)
	in.pos += len(r)
}

// handle edits the input for k and reports whether it used the key.
func (in *input) handle(k tea.KeyPressMsg) bool {
	switch k.String() {
	case "left", "ctrl+b":
		in.pos = max(in.pos-1, 0)
	case "right", "ctrl+f":
		in.pos = min(in.pos+1, len(in.val))
	case "home", "ctrl+a":
		in.pos = 0
	case "end", "ctrl+e":
		in.pos = len(in.val)
	case "backspace", "ctrl+h":
		if in.pos > 0 {
			in.val = append(in.val[:in.pos-1], in.val[in.pos:]...)
			in.pos--
		}
	case "delete", "ctrl+d":
		if in.pos < len(in.val) {
			in.val = append(in.val[:in.pos], in.val[in.pos+1:]...)
		}
	case "ctrl+u":
		in.val, in.pos = append([]rune{}, in.val[in.pos:]...), 0
	case "ctrl+k":
		in.val = in.val[:in.pos]
	case "ctrl+w":
		i := in.pos
		for i > 0 && in.val[i-1] == ' ' {
			i--
		}
		for i > 0 && in.val[i-1] != ' ' {
			i--
		}
		in.val = append(in.val[:i], in.val[in.pos:]...)
		in.pos = i
	case "space":
		in.insert(" ")
	default:
		if k.Text == "" || k.Mod&(tea.ModCtrl|tea.ModAlt) != 0 {
			return false
		}
		in.insert(k.Text)
	}
	return true
}

// view draws the input in w cells; a focused one shows its cursor as a
// reversed cell and scrolls to keep it visible.
func (in *input) view(st styles, focused bool, w int) string {
	if w <= 0 {
		return ""
	}
	start := 0
	if in.pos >= w {
		start = in.pos - w + 1
	}
	vis := in.val[start:]
	if len(vis) > w {
		vis = vis[:w]
	}
	if !focused {
		return fit(st.text.Render(oneLine(string(vis))), w, "")
	}
	c := in.pos - start
	before := string(vis[:min(c, len(vis))])
	cur := " "
	after := ""
	if c < len(vis) {
		cur = string(vis[c])
		after = string(vis[c+1:])
	}
	cursor := st.cursor.Reverse(true)
	return fit(st.text.Render(before)+cursor.Render(cur)+st.text.Render(after), w, "")
}

// formField is one field of an inline form: free text, or a choice among
// fixed values (a picker: typing filters them).
type formField struct {
	label   string
	in      input
	choices []string
	choice  int // index into filtered()
	// complete suggests values for a text field from what is typed (the
	// Type cell); up and down pick one.
	complete func(string) []string
	sugg     []string
	suggIdx  int
	// toggle is a yes/no field: space flips it.
	toggle bool
	on     bool
}

func (f *formField) filtered() []string {
	q := strings.ToLower(f.in.String())
	if q == "" {
		return f.choices
	}
	var out []string
	for _, c := range f.choices {
		if strings.Contains(strings.ToLower(c), q) {
			out = append(out, c)
		}
	}
	return out
}

func (f *formField) value() string {
	switch {
	case f.toggle:
		if f.on {
			return "true"
		}
		return "false"
	case f.choices != nil:
		fl := f.filtered()
		if f.choice < len(fl) {
			return fl[f.choice]
		}
		return ""
	}
	return strings.TrimSpace(f.in.String())
}

// form is an inline form in the main pane (or a row of the Fields table):
// enter advances and commits on the last field, tab and shift+tab move,
// esc cancels.
type form struct {
	id     int  // set when it opens (Model.adopt)
	create bool // it adds an element (no file to watch, "enter create")
	// watch is the file the form edits and watchStamp its stamp when the
	// form opened: submitting after it changed on disk asks first.
	watch        string
	watchStamp   string
	key          string // the element's detail key, to fill watch when it loads
	projectStamp string // the snapshot's whole-project stamp, when watch is unknown
	overwriteOK  bool
	title        string
	fields       []*formField
	cur          int
	row          bool // drawn as a table row (new field) or one cell (cell edit)
	rowIdx       int  // the edited row, for a cell edit; -1 for a new row
	// sentence draws the form on one line (label value label value), in
	// place of the row at names (Lifecycle's add rows).
	sentence bool
	at       string
	col      int // the edited column, for a cell edit
	err      string
	busy     bool
	hint     string
	submit   func(m *Model, vals []string) tea.Cmd
}

func (f *form) field() *formField { return f.fields[f.cur] }

func (f *form) values() []string {
	out := make([]string, len(f.fields))
	for i, fl := range f.fields {
		out[i] = fl.value()
	}
	return out
}

// handle runs one key in the form. It returns the command to run and
// whether the form is done (submitted or cancelled).
func (f *form) handle(m *Model, k tea.KeyPressMsg) (tea.Cmd, bool) {
	if f.busy {
		return nil, false
	}
	switch k.String() {
	case "esc":
		return nil, true
	case "tab":
		f.move(1)
		return nil, false
	case "shift+tab":
		f.move(-1)
		return nil, false
	case "enter":
		if fl := f.field(); fl.choices != nil && fl.value() == "" {
			f.err = "pick one of the choices (type to filter, " + m.g.updown + " to move)"
			return nil, false
		}
		if f.cur < len(f.fields)-1 && !f.row {
			f.move(1)
			return nil, false
		}
		for _, fl := range f.fields {
			if fl.choices != nil && fl.value() == "" {
				f.err = fl.label + ": pick one of the choices"
				return nil, false
			}
		}
		f.err, f.busy = "", true
		return f.submit(m, f.values()), false
	case "up", "down":
		f.pick(k.String() == "up")
		return nil, false
	}
	f.edit(k)
	return nil, false
}

// pick moves through a choice field's values or a text field's
// suggestions, or between fields.
func (f *form) pick(up bool) {
	fl := f.field()
	d := 1
	if up {
		d = -1
	}
	switch {
	case fl.choices != nil:
		if n := len(fl.filtered()); n > 0 {
			fl.choice = (fl.choice + d + n) % n
		}
	case len(fl.sugg) > 0:
		fl.suggIdx = (fl.suggIdx + d + len(fl.sugg) + 1) % (len(fl.sugg) + 1)
		if fl.suggIdx > 0 {
			fl.in.set(fl.sugg[fl.suggIdx-1])
		}
	case !f.row:
		f.move(d)
	}
}

// edit changes the focused field's value.
func (f *form) edit(k tea.KeyPressMsg) {
	fl := f.field()
	s := k.String()
	switch {
	case fl.toggle:
		switch {
		case s == "space":
			fl.on = !fl.on
		case k.Text == "y" || k.Text == "Y":
			fl.on = true
		case k.Text == "n" || k.Text == "N":
			fl.on = false
		}
		return
	case fl.choices != nil && fl.in.String() == "" && (s == "left" || s == "right"):
		if n := len(fl.choices); n > 0 {
			d := 1
			if s == "left" {
				d = -1
			}
			fl.choice = (fl.choice + d + n) % n
		}
		return
	}
	if fl.in.handle(k) {
		if fl.choices != nil {
			fl.choice = 0
		}
		if fl.complete != nil {
			fl.sugg, fl.suggIdx = fl.complete(fl.in.String()), 0
		}
	}
}

func (f *form) move(d int) {
	f.cur = (f.cur + d + len(f.fields)) % len(f.fields)
}

// paste inserts pasted text into the focused field.
func (f *form) paste(s string) {
	if fl := f.field(); !fl.toggle {
		fl.in.insert(s)
		if fl.complete != nil {
			fl.sugg, fl.suggIdx = fl.complete(fl.in.String()), 0
		}
	}
}

// render draws a stacked form in w cells.
func (f *form) render(st styles, g glyphs, w int) []string {
	lw := 0
	for _, fl := range f.fields {
		lw = max(lw, width(fl.label))
	}
	lines := []string{st.bold.Render(oneLine(f.title)), ""}
	for i, fl := range f.fields {
		focused := i == f.cur
		label := st.muted.Render(fit(fl.label, lw, ""))
		if focused {
			label = st.accent.Render(fit(fl.label, lw, ""))
		}
		lines = append(lines, label+"  "+fl.view(st, g, focused, w-lw-2))
		if focused {
			lines = append(lines, fl.extra(st, g, lw+2, w)...)
		}
	}
	lines = append(lines, "")
	if f.err != "" {
		for i, l := range wrap(f.err, w-2) {
			lead := g.errG + " "
			if i > 0 {
				lead = pad(width(lead))
			}
			lines = append(lines, st.er.Render(lead+l))
		}
	}
	hint := f.hint
	if hint == "" {
		verb := "save"
		if f.create {
			verb = "create"
		}
		hint = "enter next " + g.dot + " tab/shift+tab move " + g.dot + " esc cancel"
		if f.cur == len(f.fields)-1 {
			hint = "enter " + verb + " " + g.dot + " tab/shift+tab move " + g.dot + " esc cancel"
		}
	}
	if f.busy {
		hint = "working" + g.ellipsis
	}
	return append(lines, st.muted.Render(g.text(hint)))
}

// view draws the field's value.
func (fl *formField) view(st styles, g glyphs, focused bool, w int) string {
	switch {
	case fl.toggle:
		box := "[ ]"
		if fl.on {
			box = "[" + g.check + "]"
		}
		if focused {
			return st.accent.Render(box) + st.muted.Render("  space toggles")
		}
		return st.text.Render(box)
	case fl.choices != nil:
		v := fl.value()
		if v == "" {
			v = st.muted.Render("no match")
		}
		if !focused {
			return st.text.Render(v)
		}
		q := ""
		if fl.in.String() != "" {
			q = st.muted.Render("  /" + oneLine(fl.in.String()))
		}
		return st.accent.Render(g.lchoice+" ") + st.bold.Render(oneLine(v)) + st.accent.Render(" "+g.rchoice) + q
	}
	return fl.in.view(st, focused, w)
}

// extra draws a focused field's choices or suggestions under it.
func (fl *formField) extra(st styles, g glyphs, indent, w int) []string {
	var opts []string
	var cur int
	switch {
	case fl.choices != nil:
		opts, cur = fl.filtered(), fl.choice
	case len(fl.sugg) > 0:
		opts, cur = fl.sugg, fl.suggIdx-1
	default:
		return nil
	}
	if len(opts) <= 1 && fl.choices != nil {
		return nil
	}
	parts := make([]string, 0, len(opts))
	for i, o := range opts {
		if i == cur {
			parts = append(parts, st.activeTab.Render(oneLine(o)))
		} else {
			parts = append(parts, st.muted.Render(oneLine(o)))
		}
	}
	line := strings.Join(parts, st.muted.Render(" "+g.dot+" "))
	return []string{pad(indent) + ansi.Truncate(line, w-indent, g.ellipsis)}
}

// confirmBox is the confirm dialog: small, centered, naming the
// consequence, defaulting to Cancel.
type confirmBox struct {
	id     int
	title  string
	lines  []string
	action string // the confirm button: Delete
	yes    bool   // the confirm button has focus
	run    func(m *Model) tea.Cmd
}

func (c *confirmBox) render(st styles, g glyphs, maxW int) []string {
	w := min(max(width(c.title)+6, 64), maxW)
	var body []string
	for _, l := range c.lines {
		body = append(body, wrap(l, w-4)...)
	}
	cancel, act := "[ Cancel ]", "[ "+c.action+" ]"
	if c.yes {
		act, cancel = st.activeTab.Render(act), st.muted.Render(cancel)
	} else {
		cancel, act = st.activeTab.Render(cancel), st.er.Render(act)
	}
	body = append(body, "", cancel+"  "+act, st.muted.Render("tab switch "+g.dot+" enter choose "+g.dot+" esc cancel"))
	lines := make([]string, 0, len(body))
	for _, l := range body {
		lines = append(lines, " "+l)
	}
	return dialog(st, g, c.title, lines, w)
}
