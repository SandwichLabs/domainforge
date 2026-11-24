//go:build browser

package playground

// The Schema workspace's batch suggest view (B): one read per scope,
// latest wins; rows mapped through schema map, each re-resolved when it
// fires (a row mapped behind the page is refused, the others keep their
// rows); the budget warning shown; busy ignores the view's keys; a
// read-only tab reads the batch and refuses the map.

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type batchRow struct {
	Target string `json:"target"`
	Kind   string `json:"kind"`
	Best   string `json:"best"`
	Mapped string `json:"mapped"`
	Why    string `json:"why"`
}

type batchState struct {
	On       bool       `json:"on"`
	Scope    string     `json:"scope"`
	Runs     int        `json:"runs"`
	Installs []string   `json:"installs"`
	Reading  bool       `json:"reading"`
	Cur      int        `json:"cur"`
	Rows     []batchRow `json:"rows"`
	Problems []string   `json:"problems"`
	Error    string     `json:"error"`
}

func (b tab) batch() batchState {
	b.t.Helper()
	var s batchState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.schema.state.batch)`)), &s))
	return s
}

func (b tab) batchSettled() {
	b.t.Helper()
	poll[bool](b, `dfPage.busy === 0 && dfPage.schema.state.batchSettled && !dfPage.schema.state.writing && !(dfPage.schema.state.ignored > 0)`, wait)
}

// batchOn opens the batch view from the results list (the query field
// would take the key).
func (b tab) batchOn() {
	b.t.Helper()
	eval[bool](b, `(() => { document.getElementById("l-results").focus(); return true })()`)
	b.press("B")
	b.batchSettled()
	require.True(b.t, b.batch().On)
}

func rowOf(st batchState, target string) (int, batchRow) {
	for i, r := range st.Rows {
		if r.Target == target {
			return i, r
		}
	}
	return -1, batchRow{}
}

func TestBrowser_SchemaBatch(t *testing.T) {
	t.Parallel()
	s := newSession(t)
	one := s.tab(t, nil)
	one.checkout("batch")
	one.schemaWS()
	one.batchOn()
	st := one.batch()
	require.NotEmpty(t, st.Rows)
	assert.Equal(t, 1, st.Runs, "one read")
	// Object rows with candidates: pick two unmapped objects.
	var objs []batchRow
	for _, r := range st.Rows {
		if r.Kind == "object" && r.Best != "" && r.Mapped == "" {
			objs = append(objs, r)
		}
	}
	require.GreaterOrEqual(t, len(objs), 2, "%+v", st.Rows)
	a, b := objs[0], objs[1]

	// Map one through its best candidate's button: one schema map; the
	// row shows the mapping, the others keep theirs (no new read).
	one.click(fmt.Sprintf(`#sb-rows li[data-target=%q] button[data-cand=%q]`, a.Target, a.Best))
	one.batchSettled()
	assert.Equal(t, expectLine([]string{"schema", "map", a.Target, a.Best}), one.lastLine())
	st = one.batch()
	_, ra := rowOf(st, a.Target)
	assert.Equal(t, a.Best, ra.Mapped)
	assert.Equal(t, 1, st.Runs, "a map does not read the batch again")
	assert.True(t, eval[bool](one, fmt.Sprintf(`[...document.querySelectorAll('#sb-rows li[data-target=%q] button')].every(b => b.disabled)`, a.Target)), "a mapped row's buttons are off")

	// Mapped behind the page: the row's m is refused, nothing sent.
	one.behind("schema", "map", b.Target, "schema:Thing")
	one.ping()
	one.schemaWS()
	i, _ := rowOf(one.batch(), b.Target)
	require.GreaterOrEqual(t, i, 0)
	one.click(fmt.Sprintf(`#sb-rows li[data-target=%q]`, b.Target))
	n := one.actions()
	one.press("m")
	one.batchSettled()
	assert.Contains(t, one.sch().Toast, "already: nothing was changed")
	assert.Equal(t, n, one.actions(), "nothing sent")
	// The view owns the type's verbs whatever the focus: from Search, m is
	// the cursor row's (refused: mapped), a and c say so, the toolbar's Map
	// is the row's too; nothing writes against the hidden Properties table.
	eval[bool](one, `(() => { document.getElementById("l-results").focus(); return true })()`)
	one.press("a")
	one.batchSettled()
	assert.Contains(t, one.sch().Toast, "In the batch view")
	one.press("c", "m")
	one.batchSettled()
	one.click("#sb-map")
	one.batchSettled()
	assert.Equal(t, n, one.actions(), "nothing written from Search either")
	assert.False(t, one.dialogOpen(), "c opened no form")

	// Latest wins: two runs while the first is held; only the last
	// installs, once.
	installs := len(one.batch().Installs)
	one.holdMatching("suggest")
	one.press("R")
	poll[bool](one, `dfPage.schema.state.batch.reading`, wait)
	eval[bool](one, `(() => { const s = document.getElementById("sb-scope"); s.value = "Payments"; s.dispatchEvent(new Event("change")); return true })()`)
	one.release()
	one.batchSettled()
	st = one.batch()
	assert.Equal(t, "Payments", st.Scope)
	assert.Len(t, st.Installs, installs+1, "the cancelled run never installs")
	assert.Equal(t, "Payments", st.Installs[len(st.Installs)-1])
	for _, r := range st.Rows {
		assert.Contains(t, r.Target, "Payments.", "only the context's rows")
	}

	// The budget: a batch that ran out says so above its rows.
	env, _ := json.Marshal(map[string]any{"ok": true, "next": []string{}, "data": map[string]any{"batch": true, "mode": "keyword", "targets": []any{}, "types": []any{}, "fields": []any{}},
		"problems": []map[string]string{{"code": "schema.suggest.unfinished", "severity": "warning", "message": "the 30-second budget ran out: 12 rows were not reached"}}})
	eval[bool](one, fmt.Sprintf(`(() => {
		const br = dfPage.bridge;
		const orig = br.worker.onmessage;
		br.worker.onmessage = (e) => {
			const d = e.data;
			if (d && d.id !== undefined && Array.isArray(d.argv) && d.argv.includes("suggest")) { br.worker.onmessage = orig; return orig({data: Object.assign({}, d, {exit: 0, stdout: %q})}); }
			orig(e);
		};
		return true;
	})()`, string(env)+"\n"))
	one.press("R")
	one.batchSettled()
	assert.Equal(t, []string{"schema.suggest.unfinished"}, one.batch().Problems)
	assert.Contains(t, eval[string](one, `document.getElementById("sc-body").textContent`), "budget ran out")

	// Busy: a reload held, the view's keys are ignored.
	one.hold()
	eval[bool](one, `(() => { dfPage.bridge.worker.onmessage({data: {type: "status", files: "changed"}}); return true })()`)
	poll[bool](one, `dfPage.schema.state.hold > 0`, wait)
	runs := one.batch().Runs
	one.press("R", "B")
	assert.Positive(t, eval[int](one, `dfPage.schema.state.ignored`))
	one.release()
	one.batchSettled()
	st = one.batch()
	assert.True(t, st.On, "B was ignored")
	assert.Equal(t, runs, st.Runs, "R was ignored")

	// Domain's s turns the view off: m then acts on the object Schema was
	// opened for, never on a batch row.
	ok(t, one.run("object add Ordering.Shelf --kind aggregate"))
	one.domain()
	one.click(`#l-contexts [data-name="Ordering"]`)
	one.click(`#l-objects [data-name="Shelf"]`)
	one.keys("s")
	poll[bool](one, `dfPage.workspace === "schema"`, wait)
	one.settled()
	require.False(t, one.batch().On, "the batch view went")
	assert.Equal(t, "Ordering.Shelf", one.sch().ForRef)
	n = one.actions()
	one.press("m")
	one.settled()
	if one.actions() > n {
		assert.Contains(t, one.lastLine(), "schema map Ordering.Shelf ", "m maps the object, not a batch row")
	}
	for _, r := range one.batch().Rows {
		if r.Target != a.Target && r.Target != b.Target {
			assert.Empty(t, r.Mapped, "no batch row mapped: %s", r.Target)
		}
	}

	// A read-only tab reads the batch; a map is refused at the gate.
	two := s.tab(t, one.ctx)
	poll[bool](two, `dfPage.project === "batch" && !dfPage.writable && dfPage.busy === 0`, wait)
	two.schemaWS()
	two.batchOn()
	st2 := two.batch()
	require.NotEmpty(t, st2.Rows)
	n = two.actions()
	two.press("m")
	two.batchSettled()
	assert.Equal(t, n, two.actions())
	assert.Contains(t, two.sch().Toast, "Read-only")
}
