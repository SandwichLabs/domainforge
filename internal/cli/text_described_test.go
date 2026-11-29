//go:build !js

package cli

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
)

// describedModel is a project whose parts all have descriptions (the
// checkout example's have none): fields, states, transitions with
// commands and actions, a flow step's failure; and dates below the top
// level (a list date, an embedded object's date, a list of them).
const describedModel = `contexts:
  - name: Diary
    description: Keeping a diary.
    objects:
      - name: Dated
        kind: value_object
        description: Something that happened on a day.
        fields:
          - {name: "on", type: date, required: true, description: The day it happened.}
          - {name: at, type: datetime, description: "When exactly, if known."}
          - {name: note, type: string}
      - {name: Logged, kind: event, description: A day is logged.}
      - {name: Jotted, kind: event}
      - {name: Closed, kind: event}
      - name: Journal
        kind: aggregate
        description: One person's diary.
        fields:
          - {name: id, type: uuid, identity: true, description: The journal's identity.}
          - {name: status, type: string, description: Where the journal is in its life.}
          - {name: day, type: date, description: The day being written.}
          - {name: days, type: list date, description: The days already logged.}
          - {name: entry, type: Dated, description: The latest entry.}
          - {name: entries, type: list Dated}
        machines:
          - name: diary
            field: status
            description: A journal from first page to last.
            states:
              - {name: Open, initial: true, description: Pages are still being written.}
              - {name: Shut, terminal: true, description: The last page is written.}
            transitions:
              - from: Open
                to: Open
                event: Logged
                command: log
                description: Log the day being written.
                effects: {days: "days + [day]"}
              - from: Open
                to: Open
                event: Jotted
                command: jot
                effects: {entry: "{'on': day, 'note': 'jotted'}", entries: "dyn(entries) + [{'on': day, 'note': 'jotted'}]"}
              - from: Open
                to: Shut
                event: Closed
                command: close
                description: Close the journal for good.
                actions: [Archive it]
`

// described is a new project holding describedModel.
func described(t *testing.T) *project {
	t.Helper()
	p := newProject(t, t.TempDir())
	require.Equal(t, contract.ExitOK, p.run("init", "Diary").code)
	p.stdin = describedModel
	r := p.run("apply", "-f", "-", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	p.stdin = ""
	return p
}

// The text forms print every description, a transition's command and
// actions (docs/contract.md, Text output), pinned on a project that has
// them; and a simulation writes each date below the top level as its
// day.
func TestText_DescribedGolden(t *testing.T) {
	const machine = "Diary.Journal#diary"
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"text_object_show_described.txt", []string{"object", "show", "Diary.Journal"}},
		{"text_object_show_described_verbose.txt", []string{"object", "show", "Diary.Journal", "--verbose"}},
		{"text_machine_show_described.txt", []string{"machine", "show", machine}},
		{"text_machine_show_described_verbose.txt", []string{"machine", "show", machine, "--verbose"}},
		{"machine_simulate_dates_at_depth.json", []string{"machine", "simulate", machine,
			"--object", `{"day": "2024-02-29", "days": ["2024-02-28"], "entries": [{"on": "2024-02-27", "at": "2024-02-27T10:30:00+01:00"}]}`,
			"--event", "Logged", "--event", "Jotted", "--event", "Closed", "--json"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := described(t).run(tc.args...)
			require.Equal(t, contract.ExitOK, r.code, "stdout: %s\nstderr: %s", r.stdout, r.stderr)
			golden(t, tc.name, r.stdout)
		})
	}
	// The simulation's dates, at every depth, are days; the embedded
	// datetime is RFC 3339, in UTC.
	r := described(t).run("machine", "simulate", machine,
		"--object", `{"day": "2024-02-29", "days": ["2024-02-28"], "entries": [{"on": "2024-02-27", "at": "2024-02-27T10:30:00+01:00"}]}`,
		"--event", "Logged", "--event", "Jotted", "--json")
	require.Equal(t, contract.ExitOK, r.code, r.stdout)
	var env struct {
		Data struct {
			Object struct {
				Days    []string                  `json:"days"`
				Entry   struct{ On string }       `json:"entry"`
				Entries []struct{ On, At string } `json:"entries"`
			} `json:"object"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &env))
	o := env.Data.Object
	assert.Equal(t, []string{"2024-02-28", "2024-02-29"}, o.Days, "a list date's elements")
	assert.Equal(t, "2024-02-29", o.Entry.On, "an embedded object's date")
	require.Len(t, o.Entries, 2)
	assert.Equal(t, "2024-02-27", o.Entries[0].On, "an embedded date in a list")
	assert.Equal(t, "2024-02-27T09:30:00Z", o.Entries[0].At, "an embedded datetime")
	assert.Equal(t, "2024-02-29", o.Entries[1].On)
}
