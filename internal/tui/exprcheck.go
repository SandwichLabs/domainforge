//go:build !js

package tui

// The live type-check of an expression field (a guard): each pause in
// typing (150 ms, through Tick) runs rule typecheck, a read, against the
// object's scope and the event's payload, and the field shows its first
// problem (✖ and the message) or that it type-checks. Typing fast runs
// one check: every edit bumps the field's sequence, and only the tick of
// the latest one starts a read. A result lands only on the form and the
// edit it was started from; a newer edit, a closed form or a cancelled
// read (a write starting) shows nothing rather than a stale mark.

import (
	"context"
	"errors"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/core"
)

// exprCheck is a field's live type-check.
type exprCheck struct {
	object string               // the object whose scope it checks in: Context.Object
	event  func(f *form) string // the event read as event ("" for none), from the form; nil for a rule
	// objectOf, when set, reads the object from the form instead (a new
	// rule's object picker).
	objectOf func(f *form) string
	// newEvent: the form adds a transition, which creates an event that
	// names nothing yet (with no fields): the check reads it so
	// (rule typecheck --new-event), as validate will after the add.
	newEvent bool
	// field, when set, reads the field an effect sets from the form: the
	// expression is checked as a value of that field (rule typecheck --field).
	field func(f *form) string
	// fixed: what the check reads does not depend on the form's other
	// fields, so changing them does not run it again.
	fixed  bool
	seq    int                  // bumped by each edit
	ranSeq int                  // the edit the result shown is for (0: none)
	busy   bool                 // a check of the current edit is in flight
	valid  bool                 // the result: it type-checks
	issues []core.ExprIssueView // or why not
	failed string               // the check could not run (an unknown object, say)
	cancel context.CancelFunc   // cancels the read in flight
	runs   int                  // checks started, for the tests
}

// exprTickMsg is the debounce of an edit of a checked field.
type exprTickMsg struct {
	f   *form
	fl  *formField
	seq int
}

// current reports whether the result shown is for what the field holds.
func (c *exprCheck) current() bool { return c.ranSeq == c.seq && c.ranSeq > 0 }

// exprChanged debounces a check after an edit of fl.
func (m *Model) exprChanged(f *form, fl *formField) tea.Cmd {
	c := fl.check
	if c == nil {
		return nil
	}
	c.seq++
	return m.o.Tick(debounce, exprTickMsg{f: f, fl: fl, seq: c.seq})
}

// onExprTick starts the check of the latest edit; an older tick is void.
func (m *Model) onExprTick(msg exprTickMsg) tea.Cmd {
	if m.form != msg.f || msg.fl.check == nil || msg.fl.check.seq != msg.seq {
		return nil
	}
	return m.startExprCheck(msg.f, msg.fl)
}

// startExprCheck runs rule typecheck on what fl holds now.
func (m *Model) startExprCheck(f *form, fl *formField) tea.Cmd {
	c := fl.check
	if c.cancel != nil {
		c.cancel()
		c.cancel = nil
	}
	seq, text := c.seq, fl.in.String()
	if strings.TrimSpace(text) == "" {
		// No guard: nothing to check, nothing to show.
		c.ranSeq, c.busy, c.valid, c.issues, c.failed = seq, false, true, nil, ""
		return nil
	}
	ctx, cancel := context.WithCancel(m.ctx)
	c.cancel, c.busy = cancel, true
	c.runs++
	in := core.RuleCheckIn{Object: c.object, Expression: text, NewEvent: c.newEvent}
	if c.objectOf != nil {
		in.Object = c.objectOf(f)
	}
	if c.event != nil {
		in.Event = strings.TrimSpace(c.event(f))
	}
	if in.Object == "" {
		c.ranSeq, c.busy, c.valid, c.issues, c.failed = seq, false, false, nil, "choose the object first"
		return nil
	}
	if c.field != nil {
		if in.Field = strings.TrimSpace(c.field(f)); in.Field == "" {
			c.ranSeq, c.busy, c.valid, c.issues, c.failed = seq, false, false, nil, "choose the field first"
			return nil
		}
	}
	run := c.runs
	return readOp(m, ctx, core.RuleTypecheck(), in, func(m *Model, res core.Result[core.RuleCheckOut], err error, _ string) tea.Cmd {
		cancel()
		if c.runs == run {
			c.busy, c.cancel = false, nil // the latest check is done
		}
		if m.form != f || c.seq != seq {
			return nil // a newer edit, or another form: dropped
		}
		if errors.Is(err, context.Canceled) {
			return nil // a write started: show nothing rather than a guess
		}
		c.ranSeq, c.failed, c.issues, c.valid = seq, "", nil, false
		if err != nil {
			c.failed = "the check did not run"
			if ps := contract.ProblemsOf(err); len(ps) > 0 {
				c.failed = ps[0].Message
			}
			return nil
		}
		c.valid, c.issues = res.Data.Valid, res.Data.Issues
		return nil
	})
}

// cancelExprChecks cancels the checks of the open form (a write is
// starting: it never waits behind one).
func (m *Model) cancelExprChecks() {
	if m.form == nil {
		return
	}
	for _, fl := range m.form.fields {
		if c := fl.check; c != nil && c.cancel != nil {
			c.cancel()
			c.cancel, c.busy = nil, false
		}
	}
}

// checkLine is a checked field's result, for the line under the form:
// its first problem, that it type-checks, or nothing while it is not
// known for what the field holds.
func (fl *formField) checkLine(st styles, g glyphs) string {
	c := fl.check
	if c == nil || strings.TrimSpace(fl.in.String()) == "" {
		return ""
	}
	switch {
	case c.busy:
		return st.muted.Render("checking" + g.ellipsis)
	case !c.current():
		return ""
	case c.failed != "":
		return st.er.Render(g.errG + " " + oneLine(c.failed))
	case len(c.issues) > 0:
		is := c.issues[0]
		more := ""
		if n := len(c.issues) - 1; n > 0 {
			more = " (+" + strconv.Itoa(n) + ")"
		}
		return st.er.Render(g.errG+" "+oneLine(is.Message)) + st.muted.Render(" "+g.dot+" col "+strconv.Itoa(is.Column)+more)
	}
	return st.success.Render(g.check + " type-checks")
}
