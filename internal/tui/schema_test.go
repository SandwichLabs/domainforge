//go:build !js

package tui

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// The Schema workspace against the checkout subset of schema.org 30.1,
// through the real operations on a temporary copy of the checkout example.

// unmapOrder clears Ordering.Order's mappings (and makes customer a uuid,
// so r has a relation to offer), so the journey maps it from scratch.
func unmapOrder(t *testing.T, h *harness) {
	t.Helper()
	d := h.m.o.Deps
	for _, ref := range []string{"Ordering.Order", "Ordering.Order.customer", "Ordering.Order.lines", "Ordering.Order.status", "Ordering.Order.placedAt"} {
		_, err := core.SchemaUnmap().Run(context.Background(), d, core.SchemaUnmapIn{Target: ref})
		require.NoError(t, err, ref)
	}
	ty := "uuid"
	_, err := core.ObjectFieldEdit().Run(context.Background(), d, core.FieldEditIn{Field: "Ordering.Order.customer", Type: &ty})
	require.NoError(t, err)
	h.press("R")
}

// focusHit moves the search cursor to a term.
func focusHit(h *harness, id string) {
	h.t.Helper()
	h.press("1", "<")
	for range searchLimit {
		if h.m.sch.sel == id {
			return
		}
		h.press("j")
	}
	h.t.Fatalf("%s is not in the results: %v", id, hitIDs(h.m.sch.res))
}

func hitIDs(hs []core.SchemaHit) []string {
	out := make([]string, 0, len(hs))
	for _, h := range hs {
		out = append(out, h.ID)
	}
	return out
}

// mapRow moves the mapping view's cursor to a field.
func mapRow(h *harness, field string) {
	h.t.Helper()
	v := &h.m.sch.mapv
	for i, f := range v.fields {
		if f.Field == field {
			v.row = i
			return
		}
	}
	h.t.Fatalf("no row %s", field)
}

// mappedOrder opens the mapping of Ordering.Order to schema:Order.
func mappedOrder(h *harness) {
	unmapOrder(h.t, h)
	h.selectObject("Ordering", "Order")
	h.press("s")
	focusHit(h, "schema:Order")
	h.press("m")
}

// searchFor types a query into the query line and lets the debounce fire.
func searchFor(h *harness, q string) {
	h.press("g", "s", "/")
	h.typ(q)
	h.send(searchTickMsg{seq: h.m.sch.seq})
	h.press("esc")
}

type schemaCase struct {
	name  string
	w, h  int
	db    int
	opts  []opt
	drive func(h *harness)
}

func schemaGoldenCases() []schemaCase {
	why := func(h *harness) {
		h.selectObject("Ordering", "OrderPlaced")
		h.press("s")
		focusHit(h, "schema:Order")
		h.press("w")
	}
	return []schemaCase{
		{"schema_search_why_120x36", 120, 36, dbHybrid, nil, why},
		{"schema_search_why_80x24", 80, 24, dbHybrid, nil, why},
		{"schema_single_70x20", 70, 20, dbHybrid, nil, why},
		{"schema_hierarchy_120x36", 120, 36, dbHybrid, nil, func(h *harness) {
			searchFor(h, "type: intangible")
			focusHit(h, "schema:Intangible")
			h.press("2", "j")
		}},
		{"schema_hierarchy_80x24", 80, 24, dbHybrid, nil, func(h *harness) {
			searchFor(h, "type: intangible")
			focusHit(h, "schema:Intangible")
			h.press("2", "j")
		}},
		{"schema_properties_80x24", 80, 24, dbHybrid, nil, func(h *harness) {
			searchFor(h, "order")
			focusHit(h, "schema:Order")
			h.press("enter", "]")
		}},
		{"schema_no_db_80x24", 80, 24, dbAbsent, nil, func(h *harness) {
			h.selectObject("Ordering", "Order")
			h.press("s")
		}},
		{"schema_semantic_off_80x24", 80, 24, dbKeyword, nil, func(h *harness) {
			searchFor(h, "purchase order")
		}},
		{"schema_properties_120x36", 120, 36, dbHybrid, nil, func(h *harness) {
			searchFor(h, "order")
			focusHit(h, "schema:Order")
			h.press("enter", "]", "/")
			h.typ("date")
		}},
		{"schema_mapping_120x36", 120, 36, dbHybrid, nil, func(h *harness) {
			mappedOrder(h)
			mapRow(h, "placedAt")
			h.press("space", "j")
			h.send(toastMsg{seq: h.m.toastSeq})
		}},
		{"schema_mapping_80x24", 80, 24, dbHybrid, nil, func(h *harness) {
			mappedOrder(h)
			mapRow(h, "placedAt")
			h.press("space")
			h.send(toastMsg{seq: h.m.toastSeq})
		}},
		{"schema_no_db_120x36", 120, 36, dbAbsent, nil, func(h *harness) {
			h.selectObject("Ordering", "Order")
			h.press("s")
		}},
		{"schema_semantic_off_120x36", 120, 36, dbKeyword, nil, func(h *harness) {
			searchFor(h, "purchase order")
			h.press("?")
		}},
		{"schema_mono_ascii_120x36", 120, 36, dbHybrid, []opt{withTheme(ThemeMono, GlyphsASCII)}, func(h *harness) {
			mappedOrder(h)
			mapRow(h, "placedAt")
			h.press("space")
			h.send(toastMsg{seq: h.m.toastSeq})
		}},
		{"schema_batch_120x36", 120, 36, dbKeyword, nil, batchShown},
		{"schema_batch_80x24", 80, 24, dbKeyword, nil, batchShown},
		{"schema_batch_70x20", 70, 20, dbKeyword, nil, batchShown},
	}
}

func (tc schemaCase) harness(t *testing.T, extra ...opt) *harness {
	dbOpt, _ := withDB(t, tc.db)
	return newHarness(t, "checkout", tc.w, tc.h, append(append([]opt{dbOpt}, tc.opts...), extra...)...)
}

func (tc schemaCase) frame() frameCase {
	return frameCase{tc.name, func(t *testing.T, extra ...opt) *harness {
		h := tc.harness(t, extra...)
		tc.drive(h)
		return h
	}}
}

func TestGolden_SchemaFrames(t *testing.T) { goldenFrames(t, frames(schemaGoldenCases())) }

func TestASCIIGlyphsAreASCII_Schema(t *testing.T) { asciiFrames(t, frames(schemaGoldenCases())) }

// The key journey: Domain s, pick a type, m, then space, x, r and a in the
// mapping view, and esc back to the object, now mapped, with the files
// written and every step in the log as its command.
func TestSchema_MappingJourney(t *testing.T) {
	// Keyword-only scores: the fake embedder's similarities are too flat to
	// put a suggestion above the accept-all floor.
	o, _ := withDB(t, dbKeyword)
	h := newHarness(t, "checkout", 120, 36, o)
	unmapOrder(t, h)
	h.selectObject("Ordering", "Order")
	h.press("s")
	require.Equal(t, wsSchema, h.m.ws)
	assert.Equal(t, "Ordering.Order", h.m.sch.forRef)
	assert.True(t, strings.HasPrefix(h.m.sch.query.String(), "type: order "), h.m.sch.query.String())
	assert.Contains(t, h.frame(), "for: Ordering.Or")
	assert.Contains(t, h.lastLog(), "domainforge schema search ")
	assert.Contains(t, h.lastLog(), "--scope type")
	assert.NotContains(t, h.lastLog(), "--for", "the TUI searches the database only")

	focusHit(h, "schema:Order")
	h.press("m")
	require.True(t, h.m.sch.mapv.on, "m opened the mapping view")
	assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "schema: schema:Order\n")
	logs := logLines(h)
	assert.Contains(t, logs, "domainforge schema map Ordering.Order schema:Order")
	assert.Contains(t, logs, "domainforge schema suggest Ordering.Order --type schema:Order")
	assert.Less(t, indexOf(logs, "domainforge schema map Ordering.Order schema:Order"),
		indexOf(logs, "domainforge schema suggest Ordering.Order --type schema:Order"), "the object maps first, then the fields are scored")

	// space accepts the focused row's suggestion.
	mapRow(h, "placedAt")
	require.NotNil(t, h.m.sch.mapv.candidate(h.m.sch.mapv.field()))
	want := h.m.sch.mapv.candidate(h.m.sch.mapv.field()).ID
	h.press("space")
	assert.Equal(t, "domainforge schema map Ordering.Order.placedAt "+want, h.lastLog())
	assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "schema: "+want+"\n")
	// space again unmaps it.
	mapRow(h, "placedAt")
	h.press("space")
	assert.Equal(t, "domainforge schema unmap Ordering.Order.placedAt", h.lastLog())
	h.press("space")

	// . marks a field custom, as in Domain's Fields (x does nothing here).
	mapRow(h, "status")
	was := h.lastLog()
	h.press("x")
	assert.Equal(t, was, h.lastLog(), "x is not custom")
	h.press(".")
	assert.Equal(t, "domainforge object field edit Ordering.Order.status --custom", h.lastLog())

	// r relates customer to the object mapped to its expected type.
	mapRow(h, "customer")
	c := h.m.sch.mapv.candidate(h.m.sch.mapv.field())
	require.NotNil(t, c)
	require.Equal(t, "schema:customer", c.ID, "the fixture's best property for customer")
	assert.Equal(t, "ref Customer", h.m.relation("Ordering.Order", h.m.sch.mapv.field(), c))
	assert.Contains(t, h.frame(), "ref Custo")
	h.press("r")
	assert.Equal(t, "domainforge object field edit Ordering.Order.customer --type 'ref Customer'", h.lastLog())

	// a accepts every remaining suggestion above the floor, in one go.
	before := len(h.m.log)
	var expect []string
	for _, f := range h.m.sch.mapv.fields {
		if c := h.m.sch.mapv.candidate(&f); f.Schema == "" && !f.Custom && !f.Identity && c != nil && c.Score >= acceptFloor {
			expect = append(expect, "domainforge schema map Ordering.Order."+f.Field+" "+c.ID)
		}
	}
	require.NotEmpty(t, expect, "something to accept")
	h.press("a")
	assert.Equal(t, expect, logLines(h)[before:], "one map per field, in order")
	assert.Contains(t, h.m.toast, "Mapped ")
	assert.Zero(t, h.m.busy)

	// esc returns to the object in Domain, showing its mapping.
	h.press("esc")
	assert.Equal(t, wsDomain, h.m.ws)
	_, obj := h.m.selObject()
	require.NotNil(t, obj)
	assert.Equal(t, "Order", obj.Name)
	assert.Contains(t, h.frame(), "⇄ schema:Order")
}

func logLines(h *harness) []string {
	out := make([]string, 0, len(h.m.log))
	for _, e := range h.m.log {
		out = append(out, e.line)
	}
	return out
}

func indexOf(xs []string, x string) int {
	for i, v := range xs {
		if v == x {
			return i
		}
	}
	return -1
}

// Typing fast runs one search: every key restarts the 150 ms debounce, and
// only the last tick counts. The search is keyword first, then hybrid.
func TestSchema_DebounceRunsOneSearch(t *testing.T) {
	o, db := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	h.press("g", "s", "/")
	h.typ("purchase order")
	assert.Zero(t, db.searches.Load(), "nothing runs while typing")
	first := h.m.sch.seq - 3
	h.send(searchTickMsg{seq: first}) // an old tick is void
	assert.Zero(t, db.searches.Load())
	h.send(searchTickMsg{seq: h.m.sch.seq})
	assert.EqualValues(t, 2, db.searches.Load(), "one search: a keyword pass and a hybrid pass")
	h.send(searchTickMsg{seq: h.m.sch.seq - 1})
	assert.EqualValues(t, 2, db.searches.Load())
	assert.Equal(t, "purchase order", h.m.sch.ran)
	assert.NotEmpty(t, h.m.sch.res)
	assert.Equal(t, core.ModeHybrid, h.m.sch.mode)
	n := 0
	for _, l := range logLines(h) {
		if strings.HasPrefix(l, searchLog) {
			n++
		}
	}
	assert.Equal(t, 1, n, "one search in the log")
	assert.Contains(t, h.frame(), "semantic on")
}

// A search superseded before it ran never runs, and its result never
// shows; a read never holds input.
func TestSchema_SupersededSearchIsDropped(t *testing.T) {
	o, db := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	h.press("g", "s", "/")
	h.hold()
	h.typ("order")
	h.send(searchTickMsg{seq: h.m.sch.seq})
	h.typ(" status")
	assert.Empty(t, h.m.keybuf, "a search in flight does not hold the keys")
	h.send(searchTickMsg{seq: h.m.sch.seq})
	h.release()
	assert.Equal(t, "order status", h.m.sch.ran)
	assert.EqualValues(t, 2, db.searches.Load(), "only the second search ran (two passes)")
	assert.Equal(t, "domainforge schema search 'order status' --limit 20 --why", h.lastLog())
}

// The keyword pass paints before the hybrid one lands, which keeps the
// cursor on the term the user moved to.
func TestSchema_KeywordFirstThenMerge(t *testing.T) {
	o, _ := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	h.press("g", "s", "/")
	h.typ("purchase order")
	h.press("esc")
	h.hold()
	h.send(searchTickMsg{seq: h.m.sch.seq})
	h.step() // the keyword pass lands; the hybrid pass is held
	require.NotEmpty(t, h.m.sch.res, "keyword results are on screen")
	assert.Equal(t, core.ModeKeyword, h.m.sch.mode)
	assert.True(t, h.m.sch.semantic, "the hybrid pass is on its way")
	assert.Contains(t, h.frame(), "semantic…")
	// Move to a term the hybrid pass also returns.
	hybrid, err := core.SchemaSearch().Run(context.Background(), h.m.o.Deps, core.SchemaSearchIn{Query: "purchase order", Limit: searchLimit})
	require.NoError(t, err)
	target := ""
	for _, kh := range h.m.sch.res[1:] {
		if indexOf(hitIDs(hybrid.Data.Results), kh.ID) > 0 {
			target = kh.ID
			break
		}
	}
	require.NotEmpty(t, target)
	for h.m.sch.sel != target {
		h.press("j")
	}
	sel := h.m.sch.sel
	h.release()
	assert.Equal(t, core.ModeHybrid, h.m.sch.mode)
	assert.Equal(t, sel, h.m.sch.sel, "the cursor stays on the term")
}

// c creates a domain object from the focused type and maps it.
func TestSchema_CreateFromType(t *testing.T) {
	o, _ := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	searchFor(h, "type: invoice bill")
	focusHit(h, "schema:Invoice")
	h.press("c")
	require.NotNil(t, h.m.form)
	assert.Equal(t, "Invoice", h.m.form.fields[1].in.String(), "named after the type")
	h.press("tab", "tab", "left") // Kind: aggregate to the one before it
	kind := h.m.form.fields[2].value()
	h.press("enter")
	require.Nil(t, h.m.form)
	file := "contexts/ordering/objects/invoice.yaml"
	require.True(t, h.exists(file))
	assert.Contains(t, h.read(file), "schema: schema:Invoice\n")
	assert.Contains(t, h.read(file), "kind: "+kind+"\n")
	logs := logLines(h)
	assert.Equal(t, []string{"domainforge object add Ordering.Invoice --kind " + kind, "domainforge schema map Ordering.Invoice schema:Invoice"}, logs[len(logs)-2:])
	assert.Equal(t, "Ordering.Invoice", h.m.sch.forRef, "the new object is what m maps now")
}

// Accept all reports a partial failure: the fields that mapped are
// written, the one that failed keeps its ✖ and its problem.
func TestSchema_AcceptAllPartialFailure(t *testing.T) {
	o, _ := withDB(t, dbKeyword)
	h := newHarness(t, "checkout", 120, 36, o)
	// Fields named like Order's properties score high.
	for _, f := range [][2]string{{"orderNumber", "string"}, {"orderDate", "datetime"}} {
		_, err := core.ObjectFieldAdd().Run(context.Background(), h.m.o.Deps, core.FieldAddIn{Object: "Ordering.Order", Name: f[0], Type: f[1]})
		require.NoError(t, err)
	}
	mappedOrder(h)
	var fields []string
	for _, f := range h.m.sch.mapv.fields {
		if c := h.m.sch.mapv.candidate(&f); f.Schema == "" && !f.Custom && !f.Identity && c != nil && c.Score >= acceptFloor {
			fields = append(fields, f.Field)
		}
	}
	require.GreaterOrEqual(t, len(fields), 2, "the fixture scores two fields above the floor")
	// Rename one of them behind the TUI's back: its map fails.
	gone := fields[0]
	_, err := core.ObjectFieldRename().Run(context.Background(), h.m.o.Deps, core.FieldRenameIn{Field: "Ordering.Order." + gone, NewName: gone + "Renamed"})
	require.NoError(t, err)
	h.press("a")
	assert.Zero(t, h.m.busy)
	assert.Contains(t, h.m.toast, "failed")
	assert.Contains(t, h.m.toast, gone)
	assert.True(t, h.m.opFailed)
	order := h.read("contexts/ordering/objects/order.yaml")
	for _, f := range fields[1:] {
		assert.Contains(t, order, "name: "+f+"\n", f)
	}
	for _, e := range h.m.log {
		switch {
		case strings.HasPrefix(e.line, "domainforge schema map Ordering.Order."+gone+" "):
			assert.True(t, e.failed, "the failed map is marked in the log")
		case strings.HasPrefix(e.line, "domainforge schema map Ordering.Order."):
			assert.False(t, e.failed, e.line)
		}
	}
	assert.Contains(t, h.m.sch.mapv.failed, gone)
	assert.Contains(t, h.frame(), "✖")
}

// step runs the held commands once, delivering their messages, and holds
// whatever those return: one hop of an operation chain.
func (h *harness) step() {
	queue := h.held
	h.held = nil
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		switch msg := c().(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		default:
			if _, next := h.m.Update(msg); next != nil {
				h.held = append(h.held, next)
			}
		}
	}
}

// Keys typed while a map write is in flight wait and replay in order: j
// moves to the next row once the write landed, space maps that one.
func TestSchema_TypeAheadDuringAMapWrite(t *testing.T) {
	o, _ := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	mappedOrder(h)
	mapRow(h, "lines")
	first := h.m.sch.mapv.candidate(h.m.sch.mapv.field()).ID
	h.hold()
	h.press("space")
	require.Equal(t, 1, h.m.busy)
	h.press("j", "j", "space")
	assert.Len(t, h.m.keybuf, 3, "held behind the write")
	h.release()
	assert.Empty(t, h.m.keybuf)
	assert.Zero(t, h.m.busy)
	logs := logLines(h)
	require.GreaterOrEqual(t, len(logs), 2)
	assert.Equal(t, "domainforge schema map Ordering.Order.lines "+first, logs[len(logs)-2])
	f := h.m.sch.mapv.field()
	assert.Equal(t, "status", f.Field, "two rows down from lines")
	assert.True(t, strings.HasPrefix(logs[len(logs)-1], "domainforge schema map Ordering.Order.status "), logs[len(logs)-1])
}

// With no database installed, Schema shows the command that installs one
// and never searches (or downloads).
func TestSchema_NoDatabaseNeverSearches(t *testing.T) {
	o, db := withDB(t, dbAbsent)
	h := newHarness(t, "checkout", 120, 36, o)
	h.selectObject("Ordering", "Order")
	h.press("s")
	assert.Equal(t, dbMissing, h.m.sch.status)
	f := h.frame()
	assert.Contains(t, f, "No schema.org database is installed")
	assert.Contains(t, f, "domainforge db pull")
	h.press("/")
	h.typ("x")
	h.send(searchTickMsg{seq: h.m.sch.seq})
	h.press("enter", "m", "c", "o")
	// A term from [3] (the snapshot) must not reach the database either.
	h.press("3", "m", "enter", "]", "2")
	assert.Zero(t, db.searches.Load())
	assert.Zero(t, db.reads.Load(), "no show, tree or suggest")
	assert.False(t, h.m.sch.mapv.on)
}

// Keyword-only: the chip says semantic off, and help gives the fix.
func TestSchema_SemanticOffChip(t *testing.T) {
	o, _ := withDB(t, dbKeyword)
	h := newHarness(t, "checkout", 120, 36, o)
	searchFor(h, "order")
	f := h.frame()
	assert.Contains(t, f, "schema.org 30.1 · semantic off")
	assert.Contains(t, f, "keyword (semantic off)")
	h.press("?")
	help := stripANSI(strings.Join(h.m.helpLines(), "\n"))
	assert.Contains(t, help, "Semantic search is off")
	assert.Contains(t, help, "domainforge embed status")
}

// o opens the term on schema.org through the opener seam; p includes
// pending terms; w expands why.
func TestSchema_OpenPendingWhy(t *testing.T) {
	o, _ := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	searchFor(h, "order")
	focusHit(h, "schema:Order")
	h.press("o")
	assert.Equal(t, []string{"https://schema.org/Order"}, h.opened)
	h.press("p")
	assert.Contains(t, h.lastLog(), "--pending")
	assert.Contains(t, h.frame(), "pending included")
	h.press("w")
	assert.Contains(t, h.frame(), "why: keyword order")
}

// The Domain Fields table's schema.org cell suggests the mapped type's
// properties for the field.
func TestSchema_FieldsCellSuggestsProperties(t *testing.T) {
	o, _ := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	onPlacedAt(h)
	h.m.fieldCol = colSchema
	h.press("e")
	require.NotNil(t, h.m.form)
	fl := h.m.form.fields[0]
	assert.Contains(t, fl.sugg, "schema:orderDate")
	h.press("ctrl+u")
	h.typ("order")
	assert.NotEmpty(t, fl.sugg)
	for _, s := range fl.sugg {
		assert.Contains(t, strings.ToLower(s), "order")
	}
}

// / after browsing [3] makes the search's hit the focused term again.
func TestSchema_QueryRefocusesSearch(t *testing.T) {
	o, _ := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	searchFor(h, "order")
	h.press("3", "<")
	require.NotEqual(t, h.m.sch.sel, h.m.focusTerm())
	h.press("/")
	h.typ(" status")
	h.send(searchTickMsg{seq: h.m.sch.seq})
	h.press("esc")
	assert.Equal(t, h.m.sch.sel, h.m.focusTerm())
}

// Keys typed right after m wait for the mapping table, then replay on it.
func TestSchema_TypeAheadAfterMap(t *testing.T) {
	o, _ := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	unmapOrder(t, h)
	h.selectObject("Ordering", "Order")
	h.press("s")
	focusHit(h, "schema:Order")
	h.hold()
	h.press("m", "j", "space")
	h.release()
	assert.Empty(t, h.m.keybuf)
	require.True(t, h.m.sch.mapv.on)
	second := h.m.sch.mapv.fields[1].Field
	assert.True(t, strings.HasPrefix(h.lastLog(), "domainforge schema map Ordering.Order."+second+" "), h.lastLog())
}

// An unmapped object with an empty query shows suggest's types.
func TestSchema_SuggestedTypesForAnEmptyQuery(t *testing.T) {
	o, _ := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	h.selectObject("Ordering", "OrderPlaced")
	h.press("s", "/", "ctrl+u", "enter")
	assert.True(t, h.m.sch.suggested)
	require.NotEmpty(t, h.m.sch.res)
	assert.Contains(t, h.frame(), "suggested types")
	assert.Equal(t, "domainforge schema suggest Ordering.OrderPlaced", h.lastLog())
}

// The blocker: m right after submitting a new query waits for that query's
// results; it never maps the previous query's top hit.
func TestSchema_MapWaitsForTheNewQuerysResults(t *testing.T) {
	o, _ := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	h.selectObject("Ordering", "OrderCancelled")
	h.press("s")
	before := h.m.sch.sel
	require.NotEqual(t, "schema:Invoice", before)
	h.hold() // reads deferred like writes: nothing lands until release
	h.press("/", "ctrl+u")
	h.typ("type: invoice")
	h.press("enter", "m")
	assert.NotEmpty(t, h.m.keybuf, "m waits for the results")
	h.release()
	assert.Empty(t, h.m.keybuf)
	assert.Contains(t, h.read("contexts/ordering/objects/order-cancelled.yaml"), "schema: schema:Invoice\n")
	assert.Contains(t, logLines(h), "domainforge schema map Ordering.OrderCancelled schema:Invoice")
}

// p then m maps a hit of the search with pending terms included.
func TestSchema_PendingThenMapWaits(t *testing.T) {
	o, _ := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	h.selectObject("Ordering", "OrderCancelled")
	h.press("s")
	h.hold()
	h.press("p", "m")
	h.release()
	logs := logLines(h)
	search := -1
	for i, l := range logs {
		if strings.HasPrefix(l, searchLog) && strings.Contains(l, "--pending") {
			search = i
		}
	}
	require.GreaterOrEqual(t, search, 0)
	assert.True(t, strings.HasPrefix(logs[len(logs)-2], "domainforge schema map Ordering.OrderCancelled ") ||
		strings.HasPrefix(logs[len(logs)-1], "domainforge schema suggest Ordering.OrderCancelled"), logs)
	assert.Greater(t, len(logs)-1, search, "the map came after the search it acts on")
}

// left/right then space on a mapped field remaps it (after asking); it
// unmaps only when the shown property is the mapping.
func TestSchema_RemapWithAnotherCandidate(t *testing.T) {
	o, _ := withDB(t, dbKeyword)
	h := newHarness(t, "checkout", 120, 36, o)
	mappedOrder(h)
	field := ""
	for _, f := range h.m.sch.mapv.fields {
		if len(f.Candidates) > 1 && !f.Custom {
			field = f.Field
			break
		}
	}
	require.NotEmpty(t, field, "a field with two candidates")
	mapRow(h, field)
	h.press("space")
	f := h.m.sch.mapv.field()
	require.NotEmpty(t, f.Schema)
	first := f.Schema
	h.press("right")
	other := h.m.sch.mapv.candidate(h.m.sch.mapv.field()).ID
	require.NotEqual(t, first, other)
	h.press("space")
	require.NotNil(t, h.m.confirm, "remapping asks")
	h.press("tab", "enter")
	assert.Equal(t, "domainforge schema map Ordering.Order."+field+" "+other, h.lastLog())
	assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "schema: "+other+"\n")
	mapRow(h, field)
	h.press("space")
	assert.Equal(t, "domainforge schema unmap Ordering.Order."+field, h.lastLog())
}

// A write never waits behind a slow search: searches read only the
// database and take no lock.
func TestSchema_WriteNotDelayedBySlowSearch(t *testing.T) {
	o, db := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	h.press("g", "s", "/")
	h.typ("order")
	h.press("esc")
	db.gate = make(chan struct{})
	h.hold()
	h.send(searchTickMsg{seq: h.m.sch.seq})
	held := h.held
	h.held, h.holding = nil, false
	searching := make(chan struct{})
	go func() { // the search, stuck on its embeddings server
		var run func(tea.Cmd)
		run = func(c tea.Cmd) {
			if c == nil {
				return
			}
			if b, ok := c().(tea.BatchMsg); ok {
				for _, x := range b {
					run(x)
				}
			}
		}
		for _, c := range held {
			run(c)
		}
		close(searching)
	}()
	for db.searches.Load() == 0 {
		runtime.Gosched()
	}
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		h.press("g", "d")
		h.selectObject("Ordering", "Order")
		h.press("enter", ">", ".") // Fields: placedAt custom
	}()
	select {
	case <-wrote:
	case <-time.After(10 * time.Second):
		t.Fatal("the write waited for the search")
	}
	assert.Contains(t, h.read("contexts/ordering/objects/order.yaml"), "custom: true")
	close(db.gate)
	<-searching
}

// The pre-filled query: with semantic search on, the name and the
// description; keyword-only, the name and the glossary's synonyms.
func TestSchema_Prefill(t *testing.T) {
	for _, tc := range []struct {
		db   int
		want string
	}{
		{dbHybrid, "type: order A customer's purchase of one or more products."},
		{dbKeyword, "type: order purchase"},
	} {
		o, _ := withDB(t, tc.db)
		h := newHarness(t, "checkout", 120, 36, o)
		h.selectObject("Ordering", "Order")
		h.press("s")
		assert.Equal(t, tc.want, h.m.sch.query.String())
	}
}

// for: follows its object by identity: a rename in Domain keeps Schema on
// it.
func TestSchema_ForFollowsARename(t *testing.T) {
	o, _ := withDB(t, dbHybrid)
	h := newHarness(t, "checkout", 120, 36, o)
	h.selectObject("Ordering", "OrderCancelled")
	h.press("s", "g", "d")
	_, err := core.ObjectRename().Run(context.Background(), h.m.o.Deps, core.ObjectRenameIn{Object: "Ordering.OrderCancelled", NewName: "OrderVoided"})
	require.NoError(t, err)
	h.press("R")
	assert.Equal(t, "Ordering.OrderVoided", h.m.sch.forRef)
}

// The search says how many pending terms it left out.
func TestSchema_PendingHiddenInFooter(t *testing.T) {
	h := newHarness(t, "checkout", 120, 36)
	h.press("g", "s")
	h.m.sch.res = []core.SchemaHit{{ID: "schema:Order", Label: "Order", Kind: "type"}}
	h.m.sch.probs = []contract.Problem{{Code: "search.pending_hidden", Message: "2 pending terms (proposals) would rank here but are left out"}}
	assert.Equal(t, 2, h.m.pendingHidden())
	assert.Contains(t, h.frame(), "2 pending hidden (p)")
}

// batchShown is the batch suggest view of every context, Order unmapped.
func batchShown(h *harness) {
	unmapOrder(h.t, h)
	h.press("g", "s", "b", "enter", "j")
}
