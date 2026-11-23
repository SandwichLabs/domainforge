//go:build browser

package playground

import (
	"encoding/json"
	"fmt"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"github.com/stretchr/testify/require"
)

// captureWhen is the when of checkout's CapturePayment failure path (its
// event goes to the instances order and payment).
const captureWhen = "The amount received is not the payment's amount or the order's total"

// flowsState is dfPage.flows.state.
type flowsState struct {
	Focus   string         `json:"focus"`
	Last    string         `json:"last"`
	Tab     string         `json:"tab"`
	Machine string         `json:"machine"`
	Row     string         `json:"row"`
	Rows    []string       `json:"rows"`
	Flow    string         `json:"flow"`
	Flows   []string       `json:"flows"`
	Step    string         `json:"step"`
	Steps   []string       `json:"steps"`
	Target  string         `json:"target"`
	Ref     string         `json:"ref"`
	OnTr    bool           `json:"onTr"`
	Toast   string         `json:"toast"`
	Reads   int            `json:"reads"`
	Ignored int            `json:"ignored"`
	Recent  []string       `json:"recent"`
	Sim     *simState      `json:"sim"`
	Run     *runState      `json:"run"`
	Layout  bool           `json:"layout"`
	Settled bool           `json:"settled"`
	Extra   map[string]any `json:"-"`
}

// runState is the Swimlane's run of the whole flow (flows-run.js).
type runState struct {
	Ref      string   `json:"ref"`
	Busy     bool     `json:"busy"`
	End      string   `json:"end"`
	At       int      `json:"at"`
	Outcomes []string `json:"outcomes"`
	Final    []string `json:"final"`
	Marks    []string `json:"marks"`
	Err      []string `json:"err"`
	Argv     []string `json:"argv"`
	Stale    bool     `json:"stale"`
	// A step with several instances: "Step inst:outcome,…"; a failure's
	// several deliveries: "Step inst:state,…".
	Together   []string `json:"together"`
	Deliveries []string `json:"deliveries"`
}

type simState struct {
	Ref      string     `json:"ref"`
	From     string     `json:"from"`
	Now      string     `json:"now"`
	Events   []string   `json:"events"`
	Payloads []string   `json:"payloads"`
	Object   string     `json:"object"`
	Draft    string     `json:"draft"`
	EvDraft  string     `json:"evDraft"`
	Busy     bool       `json:"busy"`
	Outcomes []string   `json:"outcomes"`
	Final    string     `json:"final"`
	Err      []string   `json:"err"`
	Argv     []string   `json:"argv"`
	Changes  [][]string `json:"changes"`
	Rules    [][]string `json:"rules"`
	// What core's simulate reports beyond the steps' changes and rules.
	Others     [][]string `json:"others"`
	Truncated  [][]string `json:"truncated"`
	StartRules []string   `json:"startRules"`
	Unchecked  []string   `json:"unchecked"`
	Note       string     `json:"note"`
	ChangesCut bool       `json:"changesCut"`
}

func (b tab) fw() flowsState {
	b.t.Helper()
	var s flowsState
	require.NoError(b.t, json.Unmarshal([]byte(eval[string](b, `JSON.stringify(dfPage.flows.state)`)), &s))
	return s
}

// fsettled waits until Flows' reads (layout, analysis, source, a
// simulation step) have landed and the page is idle.
func (b tab) fsettled() {
	b.t.Helper()
	b.idle()
	poll[bool](b, `dfPage.flows.state.settled && dfPage.busy === 0`, wait)
}

// fkeys presses keys one by one, waiting for Flows to settle after each.
func (b tab) fkeys(keys ...string) {
	b.t.Helper()
	for _, k := range keys {
		b.do(chromedp.KeyEvent(k))
		b.fsettled()
	}
}

// flows switches to the Flows workspace by its g prefix and waits.
func (b tab) flows() {
	b.t.Helper()
	b.do(chromedp.KeyEvent("g"), chromedp.KeyEvent("f"))
	poll[bool](b, `dfPage.workspace === "flows"`, wait)
	b.fsettled()
}

// toMachine selects the machine ref in [1] (by clicking its row) and
// focuses [2].
func (b tab) toMachine(ref string) {
	b.t.Helper()
	b.click(fmt.Sprintf(`#l-fmachines [data-ref=%q]`, ref))
	b.fsettled()
	require.Equal(b.t, ref, b.fw().Machine)
	b.fkeys("2")
}

// fTo moves [2]'s cursor (or the Swimlane's, with lane) to the row key.
func (b tab) fTo(key string, lane bool) {
	b.t.Helper()
	for range 400 {
		st := b.fw()
		rows, cur := st.Rows, st.Row
		if lane {
			rows, cur = st.Steps, st.Step
		}
		if cur == key {
			return
		}
		want, at := -1, -1
		for i, k := range rows {
			if k == key {
				want = i
			}
			if k == cur {
				at = i
			}
		}
		require.GreaterOrEqual(b.t, want, 0, "no row %q in %q", key, rows)
		if at < want {
			b.fkeys("j")
		} else {
			b.fkeys("k")
		}
	}
	b.t.Fatalf("never reached %q", key)
}

// pickIn types text into the open dialog's picker field name and waits
// for value to be the chosen row.
func (b tab) pickIn(name, text, value string) {
	b.t.Helper()
	b.typeIn(name, text, true)
	poll[bool](b, fmt.Sprintf(`document.querySelector("dialog[open] [name=%s]").closest(".picker-wrap").querySelector("[role=option][aria-selected=true]")?.dataset.value === %q`, name, value), wait)
}

// fTo2Flow moves [3]'s cursor to the flow ref.
func (b tab) fTo2Flow(ref string) {
	b.t.Helper()
	for range 200 {
		st := b.fw()
		if st.Flow == ref {
			return
		}
		want, at := -1, -1
		for i, f := range st.Flows {
			if f == ref {
				want = i
			}
			if f == st.Flow || (st.Flow == "" && f == "+f") {
				at = i
			}
		}
		require.GreaterOrEqual(b.t, want, 0, "no flow %q in %q", ref, st.Flows)
		if at < want {
			b.fkeys("j")
		} else {
			b.fkeys("k")
		}
	}
	b.t.Fatalf("never reached flow %q", ref)
}

var _ = kb.Enter
