//go:build !js

package tui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// The Schema workspace: search schema.org, see why a term matched, browse
// its hierarchy and properties, and map the object Schema was opened for
// (s in Domain) to a type and its fields to properties.
//
// Searches, shows and suggestions are reads (readOp): they never hold
// input, so typing goes on while they run. A search is debounced (150 ms,
// through the Tick seam), runs keyword-only first and then hybrid, and
// every new query cancels the one in flight; results of an older
// generation are dropped. Writes (map, unmap, custom, relate, create) are
// runOp like everywhere else, so the busy rule holds them.

// Schema panels; focusMain is the main pane, as in Domain.
const (
	sSearch = iota
	sHier
	sProject
	numSchemaPanels
)

const (
	searchLimit = 20
	debounce    = 150 * time.Millisecond
	// acceptFloor is the score a suggestion needs for a (accept all):
	// suggest's own floor for proposing a mapping in next.
	acceptFloor = 0.6
	// searchLog is the prefix of a search's command line: a refined search
	// replaces the previous one in the log.
	searchLog = "domainforge schema search "
	// searchTimeout bounds a search that embeds the query: past it the
	// keyword results stand and semantic counts as off for that search.
	searchTimeout = 3 * time.Second
)

// Database states: whether Schema may search (it never pulls a database
// the CLI's search would not, and checks with db status first).
const (
	dbUnknown = iota
	dbChecking
	dbReady
	dbMissing
)

// Semantic search states, for the header chip.
const (
	semUnknown = iota
	semOn
	semOff
)

type searchTickMsg struct{ seq int }

// schemaWS is the Schema workspace's state. It is a value on Model (View
// draws a copy); its maps are written only by Update.
type schemaWS struct {
	entered bool
	status  int
	version string
	sem     int
	semMsg  string // why semantic search is off
	semHint string

	query   input
	editing bool // the query line has the keys
	pending bool // include pending terms (p)
	forRef  string
	why     bool

	focus, last int

	seq        int // debounce: a tick of another seq is void
	gen        int // search generation: other generations' results are dropped
	cancel     context.CancelFunc
	searching  bool
	semantic   bool // the hybrid pass is still to come
	wantSearch bool // search once the database is known to be there
	started    time.Time
	elapsed    time.Duration
	ran        string             // the query line the results are for
	ranKey     string             // the query line and pending setting they are for
	debouncing bool               // an edit's search has not started yet
	resume     bool               // a search was cancelled by leaving Schema
	forID      string             // the for: object's identity (URI fragment): forRef follows renames and moves
	prefilled  string             // the query s pre-filled, while untouched
	mapCancel  context.CancelFunc // the mapping view's suggest read
	cellCancel context.CancelFunc // the Fields cell's suggest read
	suggested  bool               // the results are suggested types (empty query, for: set)
	res        []core.SchemaHit
	total      int
	mode       string
	err        []contract.Problem
	probs      []contract.Problem

	cursor, offset   int
	sel              string // the focused hit by id, kept across a result merge; "" when it left
	hierFor          string // the term the hierarchy is drawn around
	hCursor, hOffset int
	pCursor, pOffset int

	tab     map[string]int // per tab set
	scroll  int
	propF   input // the Properties tab's filter
	propEd  bool  // editing it
	terms   map[string]termInfo
	loading map[string]int // show and tree reads in flight per term

	mapv mappingView
	// cellSugg are property suggestions for the Domain Fields table's
	// schema.org cell, per object and snapshot.
	cellSugg map[string][]core.FieldSuggestion
	cellGen  map[string]int
}

func newSchemaWS() schemaWS {
	return schemaWS{
		tab: map[string]int{}, terms: map[string]termInfo{}, loading: map[string]int{},
		cellSugg: map[string][]core.FieldSuggestion{}, cellGen: map[string]int{},
		mapv: mappingView{choice: map[string]int{}, failed: map[string]string{}},
	}
}

// termInfo is what the main pane and hierarchy show for one term.
type termInfo struct {
	show *core.SchemaTerm
	tree *core.SchemaTreeOut
	err  []contract.Problem
}

// mappingView is the two-column mapping of an object's fields to a type's
// properties (m).
type mappingView struct {
	on       bool
	obj, typ string
	gen      int
	loading  bool
	err      []contract.Problem
	fields   []core.FieldSuggestion
	choice   map[string]int    // the candidate shown per field (left/right)
	failed   map[string]string // the last accept's failure per field
	row      int
	offset   int
}

// editingInput is the input that has the keys in Schema, if any.
func (s *schemaWS) editingInput(ws int) *input {
	switch {
	case ws != wsSchema:
		return nil
	case s.editing:
		return &s.query
	case s.propEd:
		return &s.propF
	}
	return nil
}

// schemaFor opens Schema for an object with a query.
func (m *Model) schemaFor(ref, query string) tea.Cmd {
	s := &m.sch
	m.ws = wsSchema
	s.forRef, s.forID = ref, ""
	if _, o := m.objectByRef(ref); o != nil {
		s.forID = fragment(o.Meta)
	}
	s.query, s.prefilled = newInput(query), query
	s.editing, s.why, s.focus, s.last = false, false, sSearch, sSearch
	s.mapv.on = false
	s.res, s.ran, s.err, s.cursor, s.offset, s.sel = nil, "", nil, 0, 0, ""
	if !s.entered {
		s.wantSearch = true
		return nil // Update enters the workspace, which searches
	}
	return m.startSearch()
}

// enterSchema runs once, when Schema is first shown: db status says
// whether a database is installed (it never downloads one); embed status
// whether semantic search works. Without the assets seam the first search
// tells.
func (m *Model) enterSchema() tea.Cmd {
	s := &m.sch
	s.entered = true
	if m.o.Deps.Assets == nil {
		s.status = dbReady
		return m.startSearch()
	}
	s.status = dbChecking
	return readOp(m, m.ctx, core.DBStatus(), core.EmptyIn{}, func(m *Model, res core.Result[core.DBInfo], err error, _ string) tea.Cmd {
		s := &m.sch
		switch {
		case err != nil:
			s.status, s.err = dbMissing, contract.ProblemsOf(err) // never search blind
			return nil
		case res.Data.Active == "":
			s.status = dbMissing
			return nil
		default:
			s.status, s.version = dbReady, res.Data.Active
		}
		if s.prefilled != "" && s.query.String() == s.prefilled {
			// The pre-filled query depends on semantic search being on:
			// ask first, then search (embed status is bounded).
			return m.modelStatus(func(m *Model) tea.Cmd {
				m.reprefill()
				return m.startSearch()
			})
		}
		return tea.Batch(m.modelStatus(nil), m.startSearch())
	})
}

// modelStatus fills the semantic chip from embed status, then runs next.
// Its server check is bounded by searchTimeout.
func (m *Model) modelStatus(next func(m *Model) tea.Cmd) tea.Cmd {
	ctx, cancel := context.WithTimeout(m.ctx, searchTimeout)
	return readOp(m, ctx, core.EmbedStatus(), core.EmptyIn{}, func(m *Model, res core.Result[core.ModelInfo], err error, _ string) tea.Cmd {
		cancel()
		s := &m.sch
		switch {
		case err != nil || s.sem != semUnknown: // a search got there first
		case res.Data.Check == "ok":
			s.sem = semOn
		default:
			s.sem, s.semMsg, s.semHint = semOff, res.Data.Check, "check embed.url; domainforge embed status"
		}
		if next != nil {
			return next(m)
		}
		return nil
	})
}

// prefill is the query s starts with: types only, the object's name in
// words and, when semantic search can use it, its description; keyword
// search instead gets the glossary's synonyms of the name, which a
// description would only dilute.
func (m *Model) prefill(o *model.DocObject) string {
	q := "type: " + strings.ToLower(strings.ReplaceAll(model.Kebab(o.Name), "-", " "))
	if m.sch.sem == semOff {
		for _, t := range m.snap.doc.Glossary {
			if strings.EqualFold(t.Name, o.Name) {
				for _, syn := range t.Synonyms {
					q += " " + strings.ToLower(syn)
				}
			}
		}
		return oneLine(q)
	}
	if d := strings.Join(strings.Fields(deref(o.Description)), " "); d != "" {
		q += " " + d
	}
	if r := []rune(q); len(r) > 120 {
		q = string(r[:120])
	}
	return oneLine(q)
}

// reprefill redoes an untouched pre-filled query once the semantic state
// is known.
func (m *Model) reprefill() {
	s := &m.sch
	if _, o := m.objectByRef(s.forRef); o != nil && s.query.String() == s.prefilled {
		q := m.prefill(o)
		s.query, s.prefilled = newInput(q), q
	}
}

// reanchor keeps for: and the mapping view on their object, by identity,
// across a reload (a rename or move in Domain, or on disk).
func (m *Model) reanchor() {
	s := &m.sch
	if s.forID == "" {
		return
	}
	for _, c := range m.snap.doc.Contexts {
		for _, o := range c.Objects {
			if fragment(o.Meta) == s.forID {
				ref := objRef(c, o)
				if s.mapv.obj == s.forRef {
					s.mapv.obj = ref
				}
				s.forRef = ref
				return
			}
		}
	}
}

// schemaMsg handles a read's result and the search debounce's tick.
func (m *Model) schemaMsg(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case readMsg:
		m.reading = max(m.reading-1, 0)
		return msg.apply(m)
	case searchTickMsg:
		if msg.seq == m.sch.seq {
			return tea.Batch(m.startSearch(), m.replay())
		}
	}
	return nil
}

// queryKey is what results are for: the query line and the pending
// setting.
func (s *schemaWS) queryKey() string {
	return s.query.String() + "\x00" + strconv.FormatBool(s.pending)
}

// stale reports whether the results shown are not (yet) the current
// query's: an edit's search has not started, or its results have not
// landed.
func (s *schemaWS) stale() bool { return s.debouncing || s.ranKey != s.queryKey() }

// waitResults reports whether an input event acts on a result while the
// results shown are stale: such keys wait in the input buffer (and the rest
// behind them) until the current query's results land, so m never maps the
// previous query's hit.
func (m *Model) waitResults(msg tea.Msg) bool {
	switch v := msg.(type) {
	case heldVerb:
		msg = v.k // waits as the key it is
	case aimedKey:
		msg = v.k
	}
	switch m.ws {
	case wsProjects:
		return m.projWait(msg)
	case wsGenerate:
		return m.genWait(msg)
	case wsFlows:
		return m.flowsWait(msg)
	case wsRules:
		return m.rulesWait(msg)
	}
	s := &m.sch
	if c, ok := msg.(tea.MouseClickMsg); ok {
		// A click on a result picks it: it waits for the current query's.
		ms := c.Mouse()
		return m.ws == wsSchema && s.stale() && m.mouseOK() && m.rects[sSearch].has(ms.X, ms.Y)
	}
	k, ok := msg.(tea.KeyPressMsg)
	if !ok || m.ws != wsSchema || m.form != nil || m.confirm != nil || m.overlay != overlayNone || s.editing || s.propEd || !s.stale() {
		return false
	}
	if s.focus != sSearch && (s.focus != focusMain || s.last != sSearch || s.mapv.on) {
		return false
	}
	switch k.String() {
	case "m", "c", "o", "y", "enter", "space":
		return true
	}
	return false
}

// leftSchema cancels a search in flight when Schema is left, to run it
// again on return.
func (m *Model) leftSchema() {
	s := &m.sch
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	if s.searching || s.debouncing {
		s.searching, s.semantic, s.debouncing, s.resume = false, false, false, true
	}
}

// cancelProjectReads cancels the suggest reads that share the executor
// with writes, when a write starts: the write never waits for one; their
// callers load again after it.
func (m *Model) cancelProjectReads() {
	m.cancelExprChecks()
	m.cancelProjShows()
	s := &m.sch
	for _, c := range []*context.CancelFunc{&s.mapCancel, &s.cellCancel} {
		if *c != nil {
			(*c)()
			*c = nil
		}
	}
}

// queryChanged debounces a search after an edit of the query line.
func (m *Model) queryChanged() tea.Cmd {
	s := &m.sch
	if s.propEd {
		return nil
	}
	s.seq++
	s.debouncing = true
	return m.o.Tick(debounce, searchTickMsg{seq: s.seq})
}

// startSearch cancels the search in flight and starts the one the query
// line asks for: keyword first, then hybrid, when no prefix chose a mode.
func (m *Model) startSearch() tea.Cmd {
	s := &m.sch
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.gen++
	s.seq++
	s.wantSearch, s.debouncing, s.resume = false, false, false
	line, key := s.query.String(), s.queryKey()
	in := core.ParseSearchQuery(line)
	if strings.TrimSpace(in.Query) == "" {
		s.searching, s.semantic, s.err, s.probs = false, false, nil, nil
		s.res, s.ran, s.suggested, s.sel = nil, "", false, ""
		if cmd := m.suggestTypes(key); cmd != nil {
			return cmd
		}
		s.ranKey = key
		return nil
	}
	if s.status != dbReady {
		s.wantSearch = s.status != dbMissing
		s.res, s.sel, s.ranKey = nil, "", key // nothing to wait for
		return nil
	}
	in.Limit = searchLimit
	in.Pending = in.Pending || s.pending
	// No --for: it loads the project, which would make the search share the
	// executor with writes; the TUI knows the object already.
	ctx, cancel := context.WithCancel(m.ctx)
	s.cancel = cancel
	gen := s.gen
	s.searching, s.err = true, nil
	s.started = m.o.Now()
	final := func(m *Model, res core.Result[core.SchemaSearchOut], err error, l string) tea.Cmd {
		if gen != m.sch.gen {
			return nil
		}
		cancel()
		return tea.Batch(m.searchDone(line, key, res, err, l), m.replay())
	}
	// A search that embeds the query is bounded, so a slow embeddings
	// server costs at most searchTimeout.
	bounded := func() context.Context {
		c, stop := context.WithTimeout(ctx, searchTimeout)
		go func() { <-ctx.Done(); stop() }()
		return c
	}
	switch in.Mode {
	case core.ModeKeyword:
		s.semantic = false
		return readOp(m, ctx, core.SchemaSearch(), in, final)
	case core.ModeSemantic:
		s.semantic = false
		return readOp(m, bounded(), core.SchemaSearch(), in, final)
	}
	kin := in
	kin.Mode = core.ModeKeyword
	s.semantic = true
	return readOp(m, ctx, core.SchemaSearch(), kin, func(m *Model, res core.Result[core.SchemaSearchOut], err error, l string) tea.Cmd {
		if gen != m.sch.gen {
			return nil
		}
		if err != nil {
			cancel()
			return tea.Batch(m.searchDone(line, key, res, err, l), m.replay())
		}
		// Keyword results paint now; the hybrid pass merges into them.
		m.installResults(line, key, res.Data)
		m.sch.probs = res.Problems
		hin := in
		hin.Why = true
		return tea.Batch(m.termCmd(m.focusTerm()), readOp(m, bounded(), core.SchemaSearch(), hin, final), m.replay())
	})
}

// searchDone installs a search's final result, or its failure.
func (m *Model) searchDone(line, key string, res core.Result[core.SchemaSearchOut], err error, logLine string) tea.Cmd {
	s := &m.sch
	s.searching, s.semantic, s.cancel = false, false, nil
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		m.logLine(logLine, true, searchLog)
		if errors.Is(err, context.DeadlineExceeded) && s.ranKey == key {
			// The hybrid pass timed out: the keyword results stand.
			s.sem, s.semMsg = semOff, fmt.Sprintf("semantic search took over %s; showing keyword results", searchTimeout)
			s.semHint = "check the embeddings server (domainforge embed status)"
			return nil
		}
		ps := contract.ProblemsOf(err)
		if len(ps) == 0 {
			ps = []contract.Problem{{Code: "internal", Severity: contract.SeverityError, Message: err.Error()}}
		}
		s.res, s.sel, s.ranKey = nil, "", key
		if hasCode(ps, "db.unavailable") {
			s.status, s.ran = dbMissing, ""
			return nil
		}
		s.err = ps
		return nil
	}
	m.installResults(line, key, res.Data)
	s.probs = res.Problems
	s.elapsed = m.o.Now().Sub(s.started)
	if res.Data.Version != "" {
		s.version = res.Data.Version
	}
	switch {
	case res.Data.Mode == core.ModeHybrid || res.Data.Mode == core.ModeSemantic:
		s.sem, s.semMsg, s.semHint = semOn, "", ""
	case hasCode(res.Problems, "search.semantic_disabled"):
		for _, p := range res.Problems {
			if p.Code == "search.semantic_disabled" {
				s.sem, s.semMsg, s.semHint = semOff, p.Message, p.Hint
			}
		}
	}
	m.logLine(logLine, false, searchLog)
	return m.termCmd(m.focusTerm())
}

// installResults shows a search's hits. Results for a new query start at
// the top. A merge (the hybrid pass into the keyword one) never changes
// which term is selected: the cursor follows it by id, and when it is gone
// nothing is selected until the cursor moves.
func (m *Model) installResults(line, key string, out core.SchemaSearchOut) {
	s := &m.sch
	merge := s.ranKey == key && !s.suggested && len(s.res) > 0
	s.res, s.total, s.mode, s.ran, s.ranKey, s.suggested = out.Results, out.Total, out.Mode, line, key, false
	if !merge {
		s.cursor, s.offset = 0, 0
		m.hitChanged()
		return
	}
	if s.sel == "" {
		return
	}
	if i := slices.IndexFunc(s.res, func(h core.SchemaHit) bool { return h.ID == s.sel }); i >= 0 {
		s.cursor = i
		return
	}
	s.sel = ""
	s.cursor = min(s.cursor, max(len(s.res)-1, 0))
}

// suggestTypes fills the results with schema suggest's types for the
// for: object, the empty query's state.
func (m *Model) suggestTypes(key string) tea.Cmd {
	s := &m.sch
	if _, o := m.objectByRef(s.forRef); o == nil || deref(o.Schema) != "" || s.status != dbReady {
		return nil // suggest ranks types only for an unmapped object
	}
	gen := s.gen
	s.searching = true
	return readOp(m, m.ctx, core.SchemaSuggest(), core.SchemaSuggestIn{Object: s.forRef}, func(m *Model, res core.Result[core.SchemaSuggestOut], err error, l string) tea.Cmd {
		s := &m.sch
		if gen != s.gen {
			return nil
		}
		s.searching, s.ranKey = false, key
		if err != nil {
			s.err = contract.ProblemsOf(err)
			if hasCode(s.err, "db.unavailable") {
				s.status, s.err = dbMissing, nil
			}
			return m.replay()
		}
		m.logLine(l, false, "")
		s.res, s.total, s.mode, s.ran, s.suggested = res.Data.Types, len(res.Data.Types), res.Data.Mode, "", true
		s.cursor, s.offset = 0, 0
		m.hitChanged()
		return tea.Batch(m.termCmd(m.focusTerm()), m.replay())
	})
}

// hitChanged records the focused hit and re-anchors the hierarchy on it.
func (m *Model) hitChanged() {
	s := &m.sch
	s.cursor = min(max(s.cursor, 0), max(len(s.res)-1, 0))
	s.sel = ""
	if s.cursor < len(s.res) {
		s.sel = s.res[s.cursor].ID
	}
	if s.last == sSearch {
		if s.hierFor != s.sel {
			s.hCursor, s.hOffset = 0, 0
		}
		s.hierFor = s.sel
	}
}

// focusTerm is the term the main pane describes: the focused row of the
// list last focused.
func (m *Model) focusTerm() string {
	s := &m.sch
	switch s.last {
	case sHier:
		if rs := m.hierRows(); s.hCursor < len(rs) {
			return rs[s.hCursor].id
		}
	case sProject:
		if rs := m.projectRows(); s.pCursor < len(rs) {
			return rs[s.pCursor].id
		}
	default:
		return s.sel
	}
	return ""
}

// focusHit is the search hit of a term, if it is one.
func (m *Model) focusHit(id string) *core.SchemaHit {
	for i := range m.sch.res {
		if m.sch.res[i].ID == id {
			return &m.sch.res[i]
		}
	}
	return nil
}

// termKind and termLabel come from the search hit or the term's show.
func (m *Model) termKind(id string) string {
	if h := m.focusHit(id); h != nil {
		return h.Kind
	}
	if t := m.sch.terms[id].show; t != nil {
		return t.Kind
	}
	for _, r := range m.hierRows() {
		if r.id == id {
			return r.kind
		}
	}
	return ""
}

func (m *Model) termLabel(id string) string {
	if h := m.focusHit(id); h != nil {
		return h.Label
	}
	if t := m.sch.terms[id].show; t != nil {
		return t.Label
	}
	return strings.TrimPrefix(id, "schema:")
}

// termCmd loads a term's show and tree, once per session: the database
// does not change under a running TUI.
func (m *Model) termCmd(id string) tea.Cmd {
	s := &m.sch
	if id == "" || s.status != dbReady {
		return nil
	}
	if _, ok := s.terms[id]; ok || s.loading[id] > 0 {
		return nil
	}
	s.loading[id] = 2
	land := func(m *Model, f func(t *termInfo)) {
		s := &m.sch
		t := s.terms[id]
		f(&t)
		s.terms[id] = t
		if s.loading[id]--; s.loading[id] <= 0 {
			delete(s.loading, id)
		}
	}
	return tea.Batch(
		readOp(m, m.ctx, core.SchemaShow(), core.SchemaShowIn{ID: id}, func(m *Model, res core.Result[core.SchemaTerm], err error, _ string) tea.Cmd {
			land(m, func(t *termInfo) {
				if err != nil {
					t.err = contract.ProblemsOf(err)
					return
				}
				d := res.Data
				t.show = &d
			})
			return nil
		}),
		readOp(m, m.ctx, core.SchemaTree(), core.SchemaTreeIn{ID: id}, func(m *Model, res core.Result[core.SchemaTreeOut], err error, _ string) tea.Cmd {
			land(m, func(t *termInfo) {
				if err == nil {
					d := res.Data
					t.tree = &d
				}
			})
			return nil
		}),
	)
}

// hrow is one row of the hierarchy panel.
type hrow struct {
	id, label, kind string
	depth           int
	self            bool
}

// hierRows are the hierarchy of the term it is drawn around: its first
// path from schema:Thing, the term, and its direct subtypes.
func (m *Model) hierRows() []hrow {
	s := &m.sch
	t := s.terms[s.hierFor].tree
	if t == nil {
		return nil
	}
	var rows []hrow
	depth := 0
	if len(t.Ancestors) > 0 {
		for _, a := range t.Ancestors[0] {
			rows = append(rows, hrow{id: a.ID, label: a.Label, kind: a.Kind, depth: depth})
			depth++
		}
	}
	rows = append(rows, hrow{id: t.Term.ID, label: t.Term.Label, kind: t.Term.Kind, depth: depth, self: true})
	for _, d := range t.Descendants {
		if d.Depth == 1 {
			rows = append(rows, hrow{id: d.ID, label: d.Label, kind: d.Kind, depth: depth + 1})
		}
	}
	return rows
}

// prow is one row of the In this project panel: a schema.org term and
// what maps to it.
type prow struct {
	id    string
	users []string
	field bool // a property (fields map to it)
}

// projectRows lists the terms the project maps to, from the snapshot:
// types (objects) first, then properties (fields), each sorted.
func (m *Model) projectRows() []prow {
	types, props := map[string][]string{}, map[string][]string{}
	for _, c := range m.snap.doc.Contexts {
		for _, o := range c.Objects {
			if s := deref(o.Schema); s != "" {
				types[s] = append(types[s], o.Name)
			}
			for _, f := range o.Fields {
				if s := deref(f.Schema); s != "" {
					props[s] = append(props[s], o.Name+"."+f.Name)
				}
			}
		}
	}
	var out []prow
	for i, set := range []map[string][]string{types, props} {
		ids := make([]string, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			out = append(out, prow{id: id, users: set[id], field: i == 1})
		}
	}
	return out
}

// objectByRef finds a Ctx.Obj in the snapshot.
func (m *Model) objectByRef(ref string) (*model.DocContext, *model.DocObject) {
	cn, on, ok := strings.Cut(ref, ".")
	if !ok {
		return nil, nil
	}
	for _, c := range m.snap.doc.Contexts {
		if c.Name != cn {
			continue
		}
		for _, o := range c.Objects {
			if o.Name == on {
				return c, o
			}
		}
	}
	return nil, nil
}

// schemaKey handles a key in the Schema workspace.
func (m *Model) schemaKey(k tea.KeyPressMsg) tea.Cmd {
	s := &m.sch
	km := m.keys
	if s.focus == focusMain && s.mapv.on {
		if cmd, ok := m.mappingKey(k); ok {
			return cmd
		}
	}
	switch str := k.String(); {
	case str == "/" || str == "i":
		if s.focus == focusMain && !s.mapv.on && m.curSchemaTab() == "Properties" {
			s.propEd = true
			return nil
		}
		cmd := m.schemaFocus(sSearch)
		m.hitChanged()
		s.editing = true
		return cmd
	case key.Matches(k, km.Down):
		return m.schemaMove(1)
	case key.Matches(k, km.Up):
		return m.schemaMove(-1)
	case key.Matches(k, km.Top):
		return m.schemaMove(-1 << 30)
	case key.Matches(k, km.Bottom):
		return m.schemaMove(1 << 30)
	case key.Matches(k, km.NextPanel):
		return m.schemaFocus(nextSchemaFocus(s.focus, 1))
	case key.Matches(k, km.PrevPanel):
		return m.schemaFocus(nextSchemaFocus(s.focus, -1))
	case key.Matches(k, km.Panel):
		if p := int(str[0] - '1'); p < numSchemaPanels {
			return m.schemaFocus(p)
		}
		return nil
	case key.Matches(k, km.Open):
		if s.focus == sHier && m.focusTerm() != "" {
			return m.drillIn(m.focusTerm())
		}
		if s.focus != focusMain && m.focusTerm() != "" {
			s.focus = focusMain
		}
		return nil
	case key.Matches(k, km.Back):
		switch {
		case s.focus == focusMain:
			s.focus = s.last
		case s.forRef != "":
			return m.backToDomain()
		}
		return nil
	case key.Matches(k, km.NextTab), key.Matches(k, km.PrevTab):
		tabs := m.schemaTabs()
		if n := len(tabs); n > 0 {
			d := 1
			if key.Matches(k, km.PrevTab) {
				d = n - 1
			}
			s.tab[tabSet(tabs)] = (m.schemaTab() + d) % n
			s.scroll = 0
		}
		return nil
	case key.Matches(k, km.Copy):
		return m.copyRef(m.focusTerm())
	}
	return m.schemaVerb(k.String())
}

// schemaVerb handles Schema's own letter keys.
func (m *Model) schemaVerb(key string) tea.Cmd {
	s := &m.sch
	switch key {
	case "p":
		s.pending = !s.pending
		if s.pending {
			return tea.Batch(m.say("Pending terms included"), m.startSearch())
		}
		return tea.Batch(m.say("Pending terms left out"), m.startSearch())
	case "w":
		s.why = !s.why
	case "o":
		return m.openTerm(m.focusTerm())
	case "m":
		return m.mapToType()
	case "c":
		return m.createFromType()
	}
	return nil
}

// drillIn draws the hierarchy around a row of it (enter in [2]).
func (m *Model) drillIn(id string) tea.Cmd {
	s := &m.sch
	s.hierFor, s.hCursor, s.hOffset = id, 0, 0
	s.last = sSearch
	if i := slices.IndexFunc(s.res, func(h core.SchemaHit) bool { return h.ID == id }); i >= 0 {
		s.cursor = i
		m.hitChanged()
	} else {
		s.last = sHier
		s.hCursor = m.hierIndex(id)
	}
	return m.termCmd(id)
}

func nextSchemaFocus(f, d int) int {
	order := []int{sSearch, sHier, sProject, focusMain}
	i := slices.Index(order, f)
	return order[(i+d+len(order))%len(order)]
}

// schemaFocus focuses a panel or the main pane.
func (m *Model) schemaFocus(p int) tea.Cmd {
	s := &m.sch
	s.focus = p
	if p != focusMain && p != s.last {
		s.last = p
		s.mapv.on = false
		s.scroll = 0
	}
	return m.termCmd(m.focusTerm())
}

func (m *Model) hierIndex(id string) int {
	for i, r := range m.hierRows() {
		if r.id == id {
			return i
		}
	}
	return 0
}

// schemaMove moves the focused list's cursor, or scrolls the main pane.
func (m *Model) schemaMove(d int) tea.Cmd {
	s := &m.sch
	clamp := func(c, n int) int { return min(max(c+d, 0), max(n-1, 0)) }
	switch s.focus {
	case focusMain:
		s.scroll = max(min(s.scroll+d, 1<<20), 0)
		return nil
	case sSearch:
		if s.sel != "" || d == 0 {
			s.cursor = clamp(s.cursor, len(s.res))
		} else {
			s.cursor = min(max(s.cursor, 0), max(len(s.res)-1, 0)) // the first move selects the row under the cursor
		}
		s.last = sSearch
		m.hitChanged()
	case sHier:
		s.hCursor = clamp(s.hCursor, len(m.hierRows()))
		s.last = sHier
	case sProject:
		s.pCursor = clamp(s.pCursor, len(m.projectRows()))
		s.last = sProject
	}
	s.mapv.on = false
	s.scroll = 0
	return m.termCmd(m.focusTerm())
}

// queryKey edits the query line (or the Properties filter).
func (m *Model) queryKey(k tea.KeyPressMsg) tea.Cmd {
	s := &m.sch
	if s.propEd {
		switch k.String() {
		case "esc":
			s.propF, s.propEd = input{}, false
		case "enter", "up", "down":
			s.propEd = false
		default:
			s.propF.handle(k)
		}
		s.scroll = 0
		return nil
	}
	switch k.String() {
	case "esc":
		s.editing = false
		return nil
	case "enter":
		s.editing = false
		return m.startSearch()
	case "up", "down", "tab":
		s.editing = false
		if k.String() == "tab" {
			return nil
		}
		return m.schemaKey(k)
	}
	if s.query.handle(k) {
		return m.queryChanged()
	}
	return nil
}

// backToDomain returns to the object Schema was opened for.
func (m *Model) backToDomain() tea.Cmd {
	s := &m.sch
	s.mapv.on, s.editing, s.focus = false, false, sSearch
	m.ws = wsDomain
	c, o := m.objectByRef(s.forRef)
	if o == nil {
		return nil
	}
	for i := range m.lists {
		m.lists[i].filter = ""
	}
	m.lists[pContexts].sel = selection{fragment(c.Meta), c.Name}
	m.lists[pObjects].sel = selection{fragment(o.Meta), o.Name}
	m.lastList, m.focus = pObjects, pObjects
	m.restoreSelection()
	return m.detailCmd(m.selKey())
}

// openTerm opens a term on schema.org through the opener seam.
func (m *Model) openTerm(id string) tea.Cmd {
	if id == "" {
		return m.say("Nothing to open: search for a term first")
	}
	url := "https://schema.org/" + strings.TrimPrefix(id, "schema:")
	open, epoch := m.o.Open, m.epoch
	m.reading++
	return func() tea.Msg {
		err := open(url)
		return readMsg{epoch: epoch, apply: func(m *Model) tea.Cmd {
			if err != nil {
				m.fail([]contract.Problem{{Code: "open.failed", Severity: contract.SeverityError, Message: "could not open " + url + ": " + err.Error()}})
				return nil
			}
			return m.say("Opened " + url)
		}}
	}
}

// openURL is the native opener: open on macOS, xdg-open elsewhere. It
// does not wait for the browser.
func openURL(url string) error {
	name := "xdg-open"
	if runtime.GOOS == "darwin" {
		name = "open"
	}
	c := exec.Command(name, url) //nolint:gosec // a schema.org URL
	if err := c.Start(); err != nil {
		return fmt.Errorf("start %s: %w", name, err)
	}
	go func() { _ = c.Wait() }()
	return nil
}

// isTypeKind reports whether objects map to terms of a kind.
func isTypeKind(kind string) bool {
	return kind == "type" || kind == "enumeration" || kind == ""
}

// mapToType maps the for: object to the focused type (asking first when
// it is mapped to another), then opens the mapping of its fields.
func (m *Model) mapToType() tea.Cmd {
	s := &m.sch
	id := m.focusTerm()
	switch {
	case s.status != dbReady:
		return m.say("m needs the schema.org database: domainforge db pull")
	case id == "":
		return m.say("Search for a type first, then m maps the object to it")
	case s.forRef == "":
		return m.say("m maps the object Schema was opened for: select one in Domain and press s")
	case !isTypeKind(m.termKind(id)):
		return m.say("Objects map to types: " + id + " is a " + m.termKind(id) + " (type: scopes the search to types)")
	}
	_, o := m.objectByRef(s.forRef)
	if o == nil {
		return m.say(s.forRef + " is no longer in the model")
	}
	ref := s.forRef
	run := func(m *Model) tea.Cmd {
		return runOp(m, core.SchemaMap(), core.SchemaMapIn{Target: ref, Term: id}, opSpec[core.EditOut]{
			then: func(m *Model, _ core.EditOut) tea.Cmd {
				return tea.Batch(m.say(m.g.check+" "+ref+" "+m.g.mapped+" "+id), m.openMapping(ref, id))
			},
		})
	}
	switch cur := deref(o.Schema); cur {
	case id:
		return m.openMapping(ref, id)
	case "":
		return run(m)
	default:
		m.confirm = &confirmBox{title: "Map " + ref + " to " + id + "?", action: "Map",
			lines: []string{ref + " is mapped to " + cur + ".",
				"Map it to " + id + " instead? Its fields keep their properties; validate reports any " + id + " lacks."},
			run: run}
		return nil
	}
}

// openMapping shows the mapping view of obj's fields against typ.
func (m *Model) openMapping(obj, typ string) tea.Cmd {
	s := &m.sch
	s.mapv = mappingView{on: true, obj: obj, typ: typ, loading: true, choice: map[string]int{}, failed: map[string]string{}, gen: s.mapv.gen}
	s.focus = focusMain
	return m.loadMapping(true)
}

// loadMapping (re)loads the mapping view's suggestions.
func (m *Model) loadMapping(log bool) tea.Cmd {
	v := &m.sch.mapv
	if m.sch.status != dbReady {
		v.loading = false
		return nil
	}
	v.gen++
	gen, obj, typ := v.gen, v.obj, v.typ
	if m.sch.mapCancel != nil {
		m.sch.mapCancel()
	}
	ctx, cancel := context.WithCancel(m.ctx)
	m.sch.mapCancel = cancel
	return readOp(m, ctx, core.SchemaSuggest(), core.SchemaSuggestIn{Object: obj, Type: typ}, func(m *Model, res core.Result[core.SchemaSuggestOut], err error, l string) tea.Cmd {
		cancel()
		v := &m.sch.mapv
		if gen != v.gen || !v.on {
			return m.replay()
		}
		v.loading = false
		if errors.Is(err, context.Canceled) {
			return m.replay() // a write started; it loads again after
		}
		if err != nil {
			v.err = contract.ProblemsOf(err)
			return m.replay()
		}
		if log {
			m.logLine(l, false, "")
		}
		v.err, v.fields = nil, res.Data.Fields
		v.row = min(v.row, max(len(v.fields)-1, 0))
		return m.replay() // keys typed while the table was empty
	})
}

// mappingEmpty reports whether the mapping view is waiting for its first
// rows: keys typed then are held, like behind a write, so space and j do
// not fall on an empty table.
func (m *Model) mappingEmpty() bool {
	v := &m.sch.mapv
	return m.ws == wsSchema && v.on && v.loading && len(v.fields) == 0
}

// mapField is the focused mapping row.
func (v *mappingView) field() *core.FieldSuggestion {
	if v.row < 0 || v.row >= len(v.fields) {
		return nil
	}
	return &v.fields[v.row]
}

// candidate is the property shown for a field: the chosen candidate, or
// the current mapping.
func (v *mappingView) candidate(f *core.FieldSuggestion) *core.PropertySuggestion {
	if len(f.Candidates) == 0 {
		return nil
	}
	if i, chose := v.choice[f.Field]; chose {
		return &f.Candidates[min(i, len(f.Candidates)-1)] // the user's pick
	}
	if f.Schema != "" {
		for i := range f.Candidates {
			if f.Candidates[i].ID == f.Schema {
				return &f.Candidates[i]
			}
		}
		return nil
	}
	return &f.Candidates[0]
}

// local finds a field of the mapping view by name, for a write's result.
func (m *Model) local(obj, typ, field string) *core.FieldSuggestion {
	v := &m.sch.mapv
	if !v.on || v.obj != obj || v.typ != typ {
		return nil
	}
	for i := range v.fields {
		if v.fields[i].Field == field {
			return &v.fields[i]
		}
	}
	return nil
}

// mappingKey handles the mapping view's keys.
func (m *Model) mappingKey(k tea.KeyPressMsg) (tea.Cmd, bool) {
	v := &m.sch.mapv
	n := len(v.fields)
	switch k.String() {
	case "j", "down":
		v.row = min(v.row+1, max(n-1, 0))
	case "k", "up":
		v.row = max(v.row-1, 0)
	case "<", "home":
		v.row = 0
	case ">", "end":
		v.row = max(n-1, 0)
	case "left", "right":
		if f := v.field(); f != nil && len(f.Candidates) > 1 {
			d := 1
			if k.String() == "left" {
				d = len(f.Candidates) - 1
			}
			cur := 0
			if c := v.candidate(f); c != nil {
				cur = slices.IndexFunc(f.Candidates, func(x core.PropertySuggestion) bool { return x.ID == c.ID })
			}
			v.choice[f.Field] = (max(cur, 0) + d) % len(f.Candidates)
		}
	case "space":
		return m.acceptField(), true
	case "a":
		return m.acceptAll(), true
	case "x":
		return m.customField(), true
	case "r":
		return m.relateField(), true
	case "esc":
		return m.backToDomain(), true
	default:
		return nil, false
	}
	return nil, true
}

// acceptField maps the focused field to its shown candidate, or unmaps a
// mapped one (space toggles, as in lazygit's staging).
func (m *Model) acceptField() tea.Cmd {
	v := &m.sch.mapv
	f := v.field()
	if f == nil {
		return nil
	}
	obj, typ, name := v.obj, v.typ, f.Field
	ref := obj + "." + name
	c := v.candidate(f)
	if f.Schema != "" && (c == nil || c.ID == f.Schema) {
		// The shown property is the mapping: space takes it back.
		return runOp(m, core.SchemaUnmap(), core.SchemaUnmapIn{Target: ref}, opSpec[core.EditOut]{
			then: func(m *Model, _ core.EditOut) tea.Cmd {
				if lf := m.local(obj, typ, name); lf != nil {
					lf.Schema = ""
				}
				return tea.Batch(m.say("Unmapped "+ref), m.loadMapping(false))
			},
		})
	}
	if f.Schema != "" {
		// Another candidate chosen with left/right: remap, asking first as
		// for an object mapped to another type.
		cur, term := f.Schema, c.ID
		m.confirm = &confirmBox{title: "Map " + ref + " to " + term + "?", action: "Map",
			lines: []string{ref + " is mapped to " + cur + ". Map it to " + term + " instead?"},
			run:   func(m *Model) tea.Cmd { return m.mapFieldTo(obj, typ, name, term) }}
		return nil
	}
	if c == nil {
		return m.say("No property suggested for " + name + "; x marks it custom")
	}
	return m.mapFieldTo(obj, typ, name, c.ID)
}

// mapFieldTo maps one field of the mapping view to a property.
func (m *Model) mapFieldTo(obj, typ, name, term string) tea.Cmd {
	ref := obj + "." + name
	return runOp(m, core.SchemaMap(), core.SchemaMapIn{Target: ref, Term: term}, opSpec[core.EditOut]{
		then: func(m *Model, _ core.EditOut) tea.Cmd {
			if lf := m.local(obj, typ, name); lf != nil {
				lf.Schema, lf.Custom = term, false
			}
			delete(m.sch.mapv.failed, name)
			return tea.Batch(m.say(m.g.check+" "+ref+" "+m.g.mapped+" "+term), m.loadMapping(false))
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			if m.local(obj, typ, name) != nil {
				m.sch.mapv.failed[name] = firstError(ps)
			}
			return false, nil
		},
	})
}

func firstError(ps []contract.Problem) string {
	for _, p := range ps {
		if p.Severity == contract.SeverityError {
			return p.Message
		}
	}
	if len(ps) > 0 {
		return ps[0].Message
	}
	return "failed"
}

// mapJob is one field of an accept-all batch.
type mapJob struct{ field, term string }

// batch collects an accept-all's outcome.
type batch struct {
	obj, typ string
	jobs     []mapJob
	ok       int
	failed   []string
	probs    []contract.Problem
}

// acceptAll maps every unmapped, non-custom, non-identity field whose
// shown candidate scores acceptFloor or more, one write after another.
func (m *Model) acceptAll() tea.Cmd {
	v := &m.sch.mapv
	b := &batch{obj: v.obj, typ: v.typ}
	for i := range v.fields {
		f := &v.fields[i]
		if f.Schema != "" || f.Custom || f.Identity {
			continue
		}
		if c := v.candidate(f); c != nil && c.Score >= acceptFloor {
			b.jobs = append(b.jobs, mapJob{f.Field, c.ID})
		}
	}
	if len(b.jobs) == 0 {
		return m.say(fmt.Sprintf("Nothing scores %.2f or more to accept; space accepts the focused row", acceptFloor))
	}
	return m.runBatch(b, 0)
}

// runBatch runs job i, then (from its result) the next: busy never drops
// to zero in between, so held input waits for the whole batch.
func (m *Model) runBatch(b *batch, i int) tea.Cmd {
	j := b.jobs[i]
	ref := b.obj + "." + j.field
	next := func(m *Model) tea.Cmd {
		if i+1 < len(b.jobs) {
			return m.runBatch(b, i+1)
		}
		return m.batchDone(b)
	}
	return runOp(m, core.SchemaMap(), core.SchemaMapIn{Target: ref, Term: j.term}, opSpec[core.EditOut]{
		then: func(m *Model, _ core.EditOut) tea.Cmd {
			b.ok++
			if lf := m.local(b.obj, b.typ, j.field); lf != nil {
				lf.Schema, lf.Custom = j.term, false
			}
			delete(m.sch.mapv.failed, j.field)
			return next(m)
		},
		fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
			b.failed = append(b.failed, j.field)
			b.probs = append(b.probs, ps...)
			if m.local(b.obj, b.typ, j.field) != nil {
				m.sch.mapv.failed[j.field] = firstError(ps)
			}
			return true, next(m)
		},
	})
}

// batchDone reports an accept-all: one toast for what mapped; failures
// stay in the rows and the problems panel.
func (m *Model) batchDone(b *batch) tea.Cmd {
	cmds := []tea.Cmd{m.loadMapping(false)}
	if len(b.failed) > 0 {
		m.fail(b.probs)
	}
	switch {
	case len(b.failed) == 0:
		cmds = append(cmds, m.say(fmt.Sprintf("%s Mapped %d field%s of %s", m.g.check, b.ok, plural(b.ok), b.obj)))
	case b.ok > 0:
		cmds = append(cmds, m.say(fmt.Sprintf("Mapped %d of %d fields; %s failed (! lists why)", b.ok, len(b.jobs), strings.Join(b.failed, ", "))))
	}
	return tea.Batch(cmds...)
}

// customField marks the focused field custom, deliberately unmapped (which
// clears a mapping), or unmarks it.
func (m *Model) customField() tea.Cmd {
	v := &m.sch.mapv
	f := v.field()
	if f == nil {
		return nil
	}
	obj, typ, name := v.obj, v.typ, f.Field
	ref := obj + "." + name
	on := !f.Custom
	msg := ref + " is no longer custom"
	if on {
		msg = ref + " is custom: deliberately unmapped"
	}
	return runOp(m, core.ObjectFieldEdit(), core.FieldEditIn{Field: ref, Custom: boolPtr(on)}, opSpec[core.EditOut]{
		then: func(m *Model, _ core.EditOut) tea.Cmd {
			if lf := m.local(obj, typ, name); lf != nil {
				lf.Custom = on
				if on {
					lf.Schema = ""
				}
			}
			return tea.Batch(m.say(msg), m.loadMapping(false))
		},
	})
}

// relation is what a candidate's expected type is mapped from in the
// project: the field could hold that object.
func (m *Model) relation(obj string, f *core.FieldSuggestion, c *core.PropertySuggestion) string {
	if c == nil {
		return ""
	}
	oc, _ := m.objectByRef(obj)
	for _, r := range c.Range {
		for _, x := range m.snap.doc.Contexts {
			for _, o := range x.Objects {
				if deref(o.Schema) != r {
					continue
				}
				name := o.Name
				if oc != nil && x.Name != oc.Name {
					name = x.Name + "." + o.Name
				}
				t := name
				if deref(o.Kind) == model.KindAggregate {
					t = "ref " + name
				}
				if strings.HasPrefix(f.Type, "list ") {
					t = "list " + t
				}
				return t
			}
		}
	}
	return ""
}

// relateField sets the focused field's type to the object mapped to its
// candidate's expected type.
func (m *Model) relateField() tea.Cmd {
	v := &m.sch.mapv
	f := v.field()
	if f == nil {
		return nil
	}
	t := m.relation(v.obj, f, v.candidate(f))
	switch {
	case t == "":
		return m.say("r relates a field to the object mapped to its expected type; none is mapped in this project")
	case t == f.Type:
		return m.say(f.Field + " already holds " + t)
	}
	obj, typ, name := v.obj, v.typ, f.Field
	ref := obj + "." + name
	return runOp(m, core.ObjectFieldEdit(), core.FieldEditIn{Field: ref, Type: &t}, opSpec[core.EditOut]{
		then: func(m *Model, _ core.EditOut) tea.Cmd {
			if lf := m.local(obj, typ, name); lf != nil {
				lf.Type = t
			}
			return tea.Batch(m.say(ref+" is now "+t), m.loadMapping(false))
		},
	})
}

// createFromType opens the new-object form for the focused type, then
// adds the object and maps it.
func (m *Model) createFromType() tea.Cmd {
	s := &m.sch
	id := m.focusTerm()
	switch {
	case id == "":
		return m.say("Search for a type first, then c creates an object from it")
	case !isTypeKind(m.termKind(id)):
		return m.say("c creates an object from a type: " + id + " is a " + m.termKind(id))
	case m.snap.state != stateReady:
		return m.say("Open a project to create objects")
	}
	var ctxs []string
	for _, c := range m.snap.doc.Contexts {
		ctxs = append(ctxs, c.Name)
	}
	if len(ctxs) == 0 {
		return m.say("Add a context first: in Domain press 1, then n")
	}
	def := ""
	if c, _ := m.objectByRef(s.forRef); c != nil {
		def = c.Name
	} else if c := m.selContext(); c != nil {
		def = c.Name
	}
	label := m.termLabel(id)
	m.form = &form{create: true, title: "New object from " + id, fields: []*formField{
		choiceField("Context", ctxs, def), textField("Name", label), choiceField("Kind", model.Kinds(), model.KindAggregate),
	}, hint: "then maps it to " + id + " " + m.g.dot + " enter next " + m.g.dot + " esc cancel",
		submit: func(m *Model, v []string) tea.Cmd {
			ref := v[0] + "." + v[1]
			return runOp(m, core.ObjectAdd(), core.ObjectAddIn{Object: ref, Kind: v[2]}, opSpec[core.EditOut]{
				then: func(m *Model, _ core.EditOut) tea.Cmd {
					m.closeForm()
					m.sch.forRef, m.sch.forID = ref, "" // m maps it now (and retries a failed map)
					return runOp(m, core.SchemaMap(), core.SchemaMapIn{Target: ref, Term: id}, opSpec[core.EditOut]{
						then: func(m *Model, _ core.EditOut) tea.Cmd {
							return m.say(m.g.check + " Created " + ref + " " + m.g.mapped + " " + id)
						},
						fail: func(m *Model, ps []contract.Problem) (bool, tea.Cmd) {
							m.fail(ps)
							return true, tea.Batch(m.loadCmd(), m.say("Created "+ref+", but mapping it failed (! lists why); m retries"))
						},
					})
				},
				fail: formFail,
			})
		}}
	s.focus = focusMain
	return nil
}

// Main-pane tabs of a term.
var (
	typeTabs     = []string{"Definition", "Properties", "Examples", "Used by"}
	propertyTabs = []string{"Definition", "Domain/Range"}
)

func tabSet(tabs []string) string { return strings.Join(tabs, "|") }

func (m *Model) schemaTabs() []string {
	id := m.focusTerm()
	if id == "" {
		return nil
	}
	switch m.termKind(id) {
	case "property", "member":
		return propertyTabs
	}
	return typeTabs
}

func (m *Model) schemaTab() int {
	tabs := m.schemaTabs()
	t := m.sch.tab[tabSet(tabs)]
	if t >= len(tabs) {
		t = 0
	}
	return t
}

func (m *Model) curSchemaTab() string {
	tabs := m.schemaTabs()
	if len(tabs) == 0 {
		return ""
	}
	return tabs[m.schemaTab()]
}

// propertySuggestions completes the Domain Fields table's schema.org cell
// once the object is mapped: the field's candidates from schema suggest,
// loaded when the cell opens (from the cache after).
func (m *Model) propertySuggestions(ref, field, initial string) (func(string) []string, tea.Cmd) {
	s := &m.sch
	cands := func() []string {
		var out []string
		for _, f := range s.cellSugg[ref] {
			if f.Field == field {
				for _, c := range f.Candidates {
					out = append(out, c.ID)
				}
			}
		}
		return out
	}
	complete := func(q string) []string {
		q = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(q), "schema:"))
		var out []string
		for _, c := range cands() {
			if l := strings.ToLower(strings.TrimPrefix(c, "schema:")); q == "" || (strings.Contains(l, q) && l != q) {
				out = append(out, c)
			}
		}
		return out
	}
	// The closure reads m.sch through s, the live model: it runs in Update.
	if g, ok := s.cellGen[ref]; ok && g == m.snap.gen {
		return complete, nil
	}
	return complete, m.withDB(func(m *Model) tea.Cmd {
		gen := m.snap.gen
		ctx, cancel := context.WithCancel(m.ctx)
		m.sch.cellCancel = cancel
		return readOp(m, ctx, core.SchemaSuggest(), core.SchemaSuggestIn{Object: ref, Limit: 5}, func(m *Model, res core.Result[core.SchemaSuggestOut], err error, _ string) tea.Cmd {
			cancel()
			if err != nil || gen != m.snap.gen {
				return nil
			}
			m.sch.cellSugg[ref], m.sch.cellGen[ref] = res.Data.Fields, gen
			if f := m.form; f != nil && f.row && f.col == colSchema && len(f.fields) == 1 {
				// The cell as it opened lists every candidate; once edited,
				// those matching what is typed.
				q := f.fields[0].in.String()
				if q == initial {
					q = ""
				}
				f.fields[0].sugg, f.fields[0].suggIdx = complete(q), 0
			}
			return nil
		})
	})
}

// withDB runs f once the database is known to be installed: db status
// first (it never downloads), so a read that could pull one never runs
// where the CLI's search would not.
func (m *Model) withDB(f func(m *Model) tea.Cmd) tea.Cmd {
	s := &m.sch
	switch {
	case s.status == dbReady:
		return f(m)
	case m.o.Deps.Assets == nil:
		return f(m)
	case s.status == dbMissing:
		return nil
	}
	return readOp(m, m.ctx, core.DBStatus(), core.EmptyIn{}, func(m *Model, res core.Result[core.DBInfo], err error, _ string) tea.Cmd {
		if err != nil || res.Data.Active == "" {
			return nil
		}
		m.sch.status, m.sch.version = dbReady, res.Data.Active
		return f(m)
	})
}
