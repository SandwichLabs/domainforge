//go:build !js

package tui

import (
	"slices"
	"sort"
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
	case "ctrl+w", "alt+backspace":
		i := in.wordBack()
		in.val = append(in.val[:i], in.val[in.pos:]...)
		in.pos = i
	case "alt+left", "alt+b":
		in.pos = in.wordBack()
	case "alt+right", "alt+f":
		i := in.pos
		for i < len(in.val) && in.val[i] == ' ' {
			i++
		}
		for i < len(in.val) && in.val[i] != ' ' {
			i++
		}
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

// wordBack is where the word before the cursor starts.
func (in *input) wordBack() int {
	i := in.pos
	for i > 0 && in.val[i-1] == ' ' {
		i--
	}
	for i > 0 && in.val[i-1] != ' ' {
		i--
	}
	return i
}

// view draws the input in w cells; a focused one shows its cursor as a
// reversed cell and scrolls to keep it visible.
func (in *input) view(st styles, focused bool, w int) string {
	if w <= 0 {
		return ""
	}
	start, end := in.span(focused, w)
	vis := in.val[start:end]
	if !focused {
		return fit(st.text.Render(oneLine(string(vis))), w, "")
	}
	c := in.pos - start
	// Every piece goes through oneLine: a value from the model (a hand-
	// written definition, a source) may hold escapes and controls, which
	// must never reach the terminal.
	before := oneLine(string(vis[:min(c, len(vis))]))
	cur := " "
	after := ""
	if c < len(vis) {
		if cur = oneLine(string(vis[c])); cur == "" {
			cur = " " // a control character: the cursor cell stays visible
		}
		after = oneLine(string(vis[c+1:]))
	}
	cursor := st.cursor.Reverse(true)
	return fit(st.text.Render(before)+cursor.Render(cur)+st.text.Render(after), w, "")
}

// span is the part of the value shown in w cells: from the start, or,
// focused, scrolled so the cursor and as much before it as fits show (a
// long value is seen whole by moving the cursor through it), measured in
// cells (a wide character takes two).
func (in *input) span(focused bool, w int) (start, end int) {
	cw := func(r rune) int { return max(width(string(r)), 1) }
	if focused {
		// Back from the cursor until the text before it and the cursor's
		// cell fill w.
		used := 1
		if in.pos < len(in.val) {
			used = cw(in.val[in.pos])
		}
		start = in.pos
		for start > 0 && used+cw(in.val[start-1]) <= w {
			start--
			used += cw(in.val[start])
		}
	}
	end, used := start, 0
	for end < len(in.val) && used+cw(in.val[end]) <= w {
		used += cw(in.val[end])
		end++
	}
	return start, end
}

// formField is one field of an inline form: free text, or a choice among
// fixed values (a picker: typing filters them).
type formField struct {
	label   string
	in      input
	choices []string
	choice  int // index into options(); -1 is nothing chosen
	// unset: the choice starts empty (-1) and clearing the filter empties
	// it again, so a value is only ever one the user picked.
	unset bool
	// create makes the choice a picker that can make a new element: it
	// names what (event), the choices are matched fuzzily, and the options
	// end with a "+ create new <create> <typed>" row while the typed text
	// names none of them. Only that row, chosen explicitly, creates.
	create string
	// complete suggests values for a text field from what is typed (the
	// Type cell); up and down pick one.
	complete func(string) []string
	sugg     []string
	suggIdx  int
	// tokens makes complete a completion of the word before the cursor
	// (an expression's field path): it gets the text up to the cursor,
	// and up and down replace that word, not the whole value; typedTok is
	// the word as typed, which picking past the last suggestion restores.
	tokens   bool
	typedTok string
	// toggle is a yes/no field: space flips it.
	toggle bool
	on     bool
	// check type-checks the text as an expression as it is typed
	// (exprcheck.go); its result shows under the form.
	check *exprCheck
	// optional lets a choice field be left empty (nothing chosen is "").
	optional bool
	// readOnly shows a value that cannot be edited here (an effect on a
	// key that is not a field name): drawn muted, skipped by tab, never
	// changed by a key or a paste.
	readOnly bool
	// sub is a muted line under the field in a stacked form, focused or
	// not: what the value goes with (a run's instance starts with its
	// with: values). Plain text, made one line and cut where drawn.
	sub string
}

func (f *formField) filtered() []string {
	q := strings.ToLower(f.in.String())
	if q == "" {
		return f.choices
	}
	var out []string
	if f.create != "" {
		// Fuzzy, best first; ties keep the given order (recent first).
		type hit struct {
			s     string
			score int
		}
		var hits []hit
		for _, c := range f.choices {
			if sc, ok := fuzzy(q, c); ok {
				hits = append(hits, hit{c, sc})
			}
		}
		sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
		for _, h := range hits {
			out = append(out, h.s)
		}
		return out
	}
	for _, c := range f.choices {
		if strings.Contains(strings.ToLower(c), q) {
			out = append(out, c)
		}
	}
	return out
}

// typed is a picker's typed text, trimmed.
func (f *formField) typed() string { return strings.TrimSpace(f.in.String()) }

// createRow is the index of a picker's "+ create new" row in options(),
// or -1 when it has none: nothing is typed, or the text names a choice.
func (f *formField) createRow() int {
	q := f.typed()
	if f.create == "" || q == "" || slices.Contains(f.choices, q) {
		return -1
	}
	return len(f.filtered())
}

// options are what up and down move through: the filtered choices, then
// a picker's create row.
func (f *formField) options() int {
	n := len(f.filtered())
	if f.createRow() >= 0 {
		n++
	}
	return n
}

// creating reports whether a picker's create row is the one chosen.
func (f *formField) creating() bool { return f.choice >= 0 && f.choice == f.createRow() }

// resetChoice chooses the first match after the filter changed: none for
// an unset field with no filter, and none for a picker with no match (its
// create row is never chosen for the user).
func (f *formField) resetChoice() {
	f.choice = 0
	if (f.unset && f.in.String() == "") || (f.create != "" && len(f.filtered()) == 0) {
		f.choice = -1
	}
}

// missing is why a choice field without a value cannot be submitted.
func (f *formField) missing(g glyphs) string {
	if f.create != "" {
		if f.typed() != "" && len(f.filtered()) == 0 {
			return "no such " + f.create + " " + g.dash + " choose + create new " + f.create + " (" + g.updown + ")"
		}
		return "pick an " + f.create + ", or type a new one's name and choose + create new"
	}
	return "pick one of the choices (type to filter, " + g.updown + " to move)"
}

func (f *formField) value() string {
	switch {
	case f.toggle:
		if f.on {
			return "true"
		}
		return "false"
	case f.choices != nil:
		if f.creating() {
			return f.typed()
		}
		fl := f.filtered()
		if f.choice >= 0 && f.choice < len(fl) {
			if f.optional && fl[f.choice] == noneChoice {
				return ""
			}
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
	// anyChange: the form edits an element of another workspace than
	// Domain (Flows), whose file the Domain selection does not name: any
	// change to the project since it opened counts as a change on disk.
	anyChange bool
	title     string
	fields    []*formField
	cur       int
	row       bool // drawn as a table row (new field) or one cell (cell edit)
	rowIdx    int  // the edited row, for a cell edit; -1 for a new row
	// sentence draws the form on one line (label value label value), in
	// place of the row at names (Lifecycle's add rows).
	sentence bool
	at       string
	// checkInline draws each checked field's result under it rather than
	// all of them under the form (several expressions: whose is whose).
	checkInline bool
	col         int // the edited column, for a cell edit
	err         string
	busy        bool
	hint        string
	// note, when set, is a line under the fields computed from their
	// values (the new project's directory, resolved).
	note   func(vals []string) string
	submit func(m *Model, vals []string) tea.Cmd
	// grow, when set, runs after each key or paste the form takes (not
	// one that closes it): a form whose rows depend on what is filled in
	// (the effects editor's add row) adds them there.
	grow func(f *form)
	// saveAt, when set, says enter saves from the focused field though
	// fields follow it (they are an empty add row).
	saveAt func(f *form) bool
}

// submits reports whether enter on the focused field submits the form
// rather than moving to the next field.
func (f *form) submits() bool {
	return f.row || f.cur == len(f.fields)-1 || (f.saveAt != nil && f.saveAt(f))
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
	cmd, done := f.handleKey(m, k)
	if !done && f.grow != nil {
		f.grow(f)
	}
	return cmd, done
}

func (f *form) handleKey(m *Model, k tea.KeyPressMsg) (tea.Cmd, bool) {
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
		if fl := f.field(); fl.choices != nil && !fl.optional && fl.value() == "" {
			f.err = fl.missing(m.g)
			return nil, false
		}
		if !f.submits() {
			f.move(1)
			return nil, false
		}
		for i, fl := range f.fields {
			if fl.choices != nil && !fl.optional && fl.value() == "" {
				f.cur, f.err = i, fl.label+": "+fl.missing(m.g)
				return nil, false
			}
		}
		f.err, f.busy = "", true
		return f.submit(m, f.values()), false
	case "up", "down":
		fl := f.field()
		was, text := fl.value(), fl.in.String()
		f.pick(k.String() == "up")
		if fl.check != nil && fl.in.String() != text {
			return m.exprChanged(f, fl), false
		}
		return f.recheck(m, was), false
	}
	was := f.field().value()
	if f.edit(k) && f.field().check != nil {
		return m.exprChanged(f, f.field()), false
	}
	return f.recheck(m, was), false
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
		fl.choice = step(fl.choice, d, fl.options())
	case len(fl.sugg) > 0:
		fl.suggIdx = (fl.suggIdx + d + len(fl.sugg) + 1) % (len(fl.sugg) + 1)
		switch {
		case fl.tokens && fl.suggIdx > 0:
			fl.in.replaceToken(fl.sugg[fl.suggIdx-1])
		case fl.tokens:
			fl.in.replaceToken(fl.typedTok)
		case fl.suggIdx > 0:
			fl.in.set(fl.sugg[fl.suggIdx-1])
		}
	case fl.tokens:
		// An expression field: up and down only pick completions, and do
		// nothing without them (tab, shift+tab and enter move on).
	case !f.row:
		f.move(d)
	}
}

// edit changes the focused field's value; it reports whether the text
// changed.
func (f *form) edit(k tea.KeyPressMsg) bool {
	fl := f.field()
	s := k.String()
	switch {
	case fl.readOnly:
		return false
	case fl.toggle:
		switch {
		case s == "space":
			fl.on = !fl.on
		case k.Text == "y" || k.Text == "Y":
			fl.on = true
		case k.Text == "n" || k.Text == "N":
			fl.on = false
		}
		return false
	case fl.choices != nil && fl.in.String() == "" && (s == "left" || s == "right"):
		d := 1
		if s == "left" {
			d = -1
		}
		fl.choice = step(fl.choice, d, len(fl.choices))
		return false
	}
	was := fl.in.String()
	if fl.in.handle(k) {
		if fl.choices != nil {
			fl.resetChoice()
		}
		fl.suggest()
	}
	return fl.in.String() != was
}

// suggest refreshes a text field's suggestions after an edit.
func (fl *formField) suggest() {
	switch {
	case fl.complete == nil:
	case fl.tokens:
		fl.typedTok = string(fl.in.val[fl.in.tokenStart():fl.in.pos])
		fl.sugg, fl.suggIdx = fl.complete(string(fl.in.val[:fl.in.pos])), 0
	default:
		fl.sugg, fl.suggIdx = fl.complete(fl.in.String()), 0
	}
}

// step moves a choice by d over n options, wrapping; from nothing chosen
// (-1) forward is the first and back the last.
func step(cur, d, n int) int {
	switch {
	case n == 0:
		return -1
	case cur < 0 && d > 0:
		return 0
	case cur < 0:
		return n - 1
	}
	return (cur + d + n) % n
}

// move focuses the next (d 1) or previous (d -1) field that is not
// read-only, wrapping.
func (f *form) move(d int) {
	n := len(f.fields)
	for range n {
		f.cur = (f.cur + d + n) % n
		if !f.fields[f.cur].readOnly {
			return
		}
	}
}

// paste inserts pasted text into the focused field; a checked field's
// check follows.
func (f *form) paste(m *Model, s string) tea.Cmd {
	defer func() {
		if f.grow != nil {
			f.grow(f)
		}
	}()
	fl := f.field()
	if !fl.toggle && !fl.readOnly {
		fl.in.insert(s)
		if fl.choices != nil {
			fl.resetChoice()
		}
		fl.suggest()
		if fl.check != nil {
			return m.exprChanged(f, fl)
		}
	}
	return nil
}

// recheck re-runs the form's checks after another field's value changed
// (a guard's event): the result shown was for the old one.
func (f *form) recheck(m *Model, was string) tea.Cmd {
	if f.field().check != nil || f.field().value() == was {
		return nil
	}
	var cmds []tea.Cmd
	for _, fl := range f.fields {
		if fl.check != nil && !fl.check.fixed {
			cmds = append(cmds, m.exprChanged(f, fl))
		}
	}
	return tea.Batch(cmds...)
}

// checkLines are the lines of the form's checked fields' results.
func (f *form) checkLines(st styles, g glyphs, indent string, w int) []string {
	var out []string
	for _, fl := range f.fields {
		if l := fl.checkLine(st, g); l != "" {
			out = append(out, indent+fitStyled(l, w, g.ellipsis))
		}
	}
	return out
}

// render draws a stacked form in w cells.
func (f *form) render(st styles, g glyphs, w int) []string { return f.renderIn(st, g, w, 0) }

// renderIn draws a stacked form in w cells and, when h > 0, at most h
// lines: past it the fields scroll to keep the focused one in view, and
// the title, the lines under the fields, the error and the hint stay.
func (f *form) renderIn(st styles, g glyphs, w, h int) []string {
	lw := 0
	for _, fl := range f.fields {
		lw = max(lw, width(fl.label))
	}
	head := []string{st.bold.Render(oneLine(f.title)), ""}
	var body []string
	focusFrom, focusTo := 0, 0
	for i, fl := range f.fields {
		focused := i == f.cur
		label := st.muted.Render(fit(fl.label, lw, ""))
		if focused {
			label = st.accent.Render(fit(fl.label, lw, ""))
			focusFrom = len(body)
		}
		body = append(body, label+"  "+fl.view(st, g, focused, w-lw-2))
		if fl.sub != "" {
			body = append(body, pad(lw+2)+st.muted.Render(fitStyled(oneLine(fl.sub), max(w-lw-2, 1), g.ellipsis)))
		}
		if focused {
			body = append(body, fl.extra(st, g, lw+2, w)...)
		}
		if f.checkInline {
			if l := fl.checkLine(st, g); l != "" {
				body = append(body, pad(lw+2)+fitStyled(l, w-lw-2, g.ellipsis))
			}
		}
		if focused {
			focusTo = len(body)
		}
	}
	var tail []string
	if !f.checkInline {
		tail = append(tail, f.checkLines(st, g, pad(lw+2), w-lw-2)...)
	}
	if f.note != nil {
		if n := f.note(f.values()); n != "" {
			tail = append(tail, pad(lw+2)+st.muted.Render(fit(oneLine(n), max(w-lw-2, 1), g.ellipsis)))
		}
	}
	tail = append(tail, "")
	if f.err != "" {
		for i, l := range wrap(f.err, w-2) {
			lead := g.errG + " "
			if i > 0 {
				lead = pad(width(lead))
			}
			tail = append(tail, st.er.Render(lead+l))
		}
	}
	hint := f.hintText(g)
	tail = append(tail, st.muted.Render(g.text(hint)))
	if room := h - len(head) - len(tail); h > 0 && len(body) > room {
		body = windowLines(body, focusFrom, focusTo, max(room, 1), st.muted.Render(g.ellipsis))
	}
	lines := append(head, body...)
	return append(lines, tail...)
}

// hintText is the line at the foot of a stacked form: its own hint, else
// what enter does on the focused field; working while it submits.
func (f *form) hintText(g glyphs) string {
	if f.busy {
		return "working" + g.ellipsis
	}
	if f.hint != "" {
		return f.hint
	}
	verb := "save"
	if f.create {
		verb = "create"
	}
	if f.submits() {
		return "enter " + verb + " " + g.dot + " tab/shift+tab move " + g.dot + " esc cancel"
	}
	return "enter next " + g.dot + " tab/shift+tab move " + g.dot + " esc cancel"
}

// windowLines cuts lines to n, keeping from..to (the focused field) in
// view and marking a cut end with more (a line of its own, so the focused
// field is never under it).
func windowLines(lines []string, from, to, n int, more string) []string {
	if len(lines) <= n {
		return lines
	}
	if n < 3 {
		// No room for marks: the focused field's first lines.
		return lines[from:min(from+n, len(lines))]
	}
	start := max(to-(n-1), 0)
	if start > 0 && start+1 > from {
		start = max(from-1, 0)
	}
	start = min(start, len(lines)-n)
	out := slices.Clone(lines[start : start+n])
	if start > 0 {
		out[0] = more
	}
	if start+n < len(lines) && n > 1 {
		out[n-1] = more
	}
	return out
}

// view draws the field's value.
func (fl *formField) view(st styles, g glyphs, focused bool, w int) string {
	switch {
	case fl.readOnly:
		tail := "  (read-only)"
		return st.muted.Render(truncRight(oneLine(fl.in.String()), max(w-width(tail), 1), g.ellipsis) + tail)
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
		v := oneLine(fl.value())
		switch {
		case v == "" && fl.in.String() == "":
			v = st.muted.Render("choose" + g.ellipsis)
		case v == "":
			v = st.muted.Render("no match")
		case fl.creating():
			v = st.bold.Render(v) + st.muted.Render(" (new "+fl.create+")")
		default:
			v = st.bold.Render(v)
		}
		if !focused {
			return st.text.Render(v)
		}
		q := ""
		if fl.in.String() != "" && !fl.creating() {
			q = st.muted.Render("  /" + oneLine(fl.in.String()))
		}
		return st.accent.Render(g.lchoice+" ") + v + st.accent.Render(" "+g.rchoice) + q
	}
	if fl.check != nil {
		return fl.in.viewExpr(st, focused, w)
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
	var out []string
	if len(opts) > 1 || (fl.choices != nil && fl.choice < 0 && len(opts) > 0) || fl.choices == nil {
		// The chosen option is kept in view: the list starts early enough.
		first, upto := 0, min(cur, len(opts)-1)
		for first < upto && width(strings.Join(opts[first:upto+1], " "+g.dot+" ")) > w-indent-2 {
			first++
		}
		parts := make([]string, 0, len(opts))
		if first > 0 {
			parts = append(parts, st.muted.Render(g.ellipsis))
		}
		for i, o := range opts[first:] {
			if i+first == cur {
				parts = append(parts, st.activeTab.Render(oneLine(o)))
			} else {
				parts = append(parts, st.muted.Render(oneLine(o)))
			}
		}
		line := strings.Join(parts, st.muted.Render(" "+g.dot+" "))
		out = append(out, pad(indent)+ansi.Truncate(line, w-indent, g.ellipsis))
	}
	// A picker's create row is the last, on a line of its own so it is
	// never cut off.
	if r := fl.createRow(); r >= 0 {
		row := "+ create new " + fl.create + " " + oneLine(fl.typed())
		if fl.choice == r {
			row = st.activeTab.Render(row)
		} else {
			row = st.accent.Render(row)
		}
		out = append(out, pad(indent)+ansi.Truncate(row, w-indent, g.ellipsis))
	}
	return out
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
	// options make it a choice: Cancel, then each option, Cancel focused
	// first; choose gets the button chosen (0 is Cancel).
	options []string
	pick    int
	choose  func(m *Model, i int) tea.Cmd
}

func (c *confirmBox) render(st styles, g glyphs, maxW int) []string {
	w := min(max(width(c.title)+6, 64), maxW)
	var body []string
	for _, l := range c.lines {
		body = append(body, wrap(l, w-4)...)
	}
	if len(c.options) > 0 {
		var buttons []string
		for i, o := range append([]string{"Cancel"}, c.options...) {
			b := "[ " + o + " ]"
			if i == c.pick {
				buttons = append(buttons, st.activeTab.Render(b))
			} else {
				buttons = append(buttons, st.muted.Render(b))
			}
		}
		row := strings.Join(buttons, "  ")
		if width(row) > w-4 {
			body = append(body, "")
			body = append(body, buttons...)
		} else {
			body = append(body, "", row)
		}
		body = append(body, st.muted.Render("tab switch "+g.dot+" enter choose "+g.dot+" esc cancel"))
	} else {
		cancel, act := "[ Cancel ]", "[ "+c.action+" ]"
		if c.yes {
			act, cancel = st.activeTab.Render(act), st.muted.Render(cancel)
		} else {
			cancel, act = st.activeTab.Render(cancel), st.er.Render(act)
		}
		body = append(body, "", cancel+"  "+act, st.muted.Render("tab switch "+g.dot+" enter choose "+g.dot+" esc cancel"))
	}
	lines := make([]string, 0, len(body))
	for _, l := range body {
		lines = append(lines, " "+l)
	}
	return dialog(st, g, c.title, lines, w)
}
