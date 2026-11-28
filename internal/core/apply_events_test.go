package core

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/model"
)

// tree reads every file under dir, for "nothing was written".
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = string(b)
		return err
	}))
	return out
}

func transitionDoc(event string) string {
	return `contexts:
  - name: Ordering
    objects:
      - name: Order
        machines:
          - name: lifecycle
            transitions:
              - {from: Paid, to: Refunded, event: ` + event + `}
`
}

func stepDoc(step, failure string) string {
	doc := `contexts:
  - name: Ordering
    flows:
      - name: PlaceOrder
        steps:
          - command: PlaceOrder
`
	if step != "" {
		doc += "            event: " + step + "\n"
	}
	if failure != "" {
		doc += "            failures:\n              - {when: The order has no lines, event: " + failure + ", compensation: Keep the order in Draft}\n"
	}
	return doc
}

// apply refuses only an event name no command can write (neither an
// identifier nor Context.Event): structural, nothing is written, at its
// document line. An event that names nothing, or an object that is no
// event, is a dangling reference the commands can leave behind: reported
// (validate's codes), and the apply goes ahead.
func TestApply_RefusesOnlyMalformedEvents(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, doc, code string
		refused         bool
	}{
		{"malformed transition event", transitionDoc(`"Not An Event"`), CodeBadEvent, true},
		{"malformed step event", stepDoc(`"a b"`, ""), CodeBadEvent, true},
		{"malformed failure event", stepDoc("", `"Ordering."`), CodeBadEvent, true},
		{"transition on an aggregate", transitionDoc("Customer"), model.CodeNotAnEvent, false},
		{"transition from an unknown context", transitionDoc("Nowhere.Refunded"), model.CodeUnknownEvent, false},
		{"transition on an unknown qualified name", transitionDoc("Payments.Ghost"), model.CodeUnknownEvent, false},
		{"step on an unknown qualified event", stepDoc("Payments.Ghost", ""), "flow.unknown_object", false},
		{"step on a value object", stepDoc("Money", ""), "", false},
		{"failure on an aggregate", stepDoc("", "Order"), "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := copyTree(t)
			before := tree(t, dir)
			for _, dry := range []bool{true, false} {
				res, err := Apply().Run(context.Background(), storeDeps(t, dir), ApplyIn{Document: tc.doc, DryRun: dry})
				if !tc.refused {
					require.NoError(t, err)
					if tc.code != "" {
						codes := []string{}
						for _, p := range res.Problems {
							codes = append(codes, p.Code)
						}
						assert.Contains(t, codes, tc.code, "reported, not refused")
					}
					continue
				}
				require.Error(t, err)
				assert.Equal(t, contract.ExitUsage, contract.ExitCode(err))
				ps := contract.ProblemsOf(err)
				require.NotEmpty(t, ps)
				assert.Equal(t, tc.code, ps[0].Code, ps[0].Message)
				assert.True(t, strings.HasPrefix(ps[0].Location, model.DocumentName+":"), ps[0].Location)
			}
			if tc.refused {
				assert.Equal(t, before, tree(t, dir), "nothing written")
			}
		})
	}
}

// An event that names nothing is never created by apply (unlike machine
// transition add) and never refused (unlike flow step add): validate
// reports it. An event the document defines itself passes.
func TestApply_UnknownEventsAreReportedNotCreated(t *testing.T) {
	t.Parallel()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	res, err := Apply().Run(context.Background(), d, ApplyIn{Document: transitionDoc("RefundIssued")})
	require.NoError(t, err)
	assert.NotContains(t, res.Data.Created, "object Ordering.RefundIssued")
	codes := []string{}
	for _, p := range res.Problems {
		codes = append(codes, p.Code)
	}
	assert.Contains(t, codes, model.CodeUnknownEvent, "validate reports it")
	_, err = Apply().Run(context.Background(), d, ApplyIn{Document: stepDoc("Ghost", "Ghost")})
	require.NoError(t, err)

	doc := `contexts:
  - name: Ordering
    objects:
      - {name: Chargeback, kind: event}
    flows:
      - name: PlaceOrder
        steps:
          - command: PlaceOrder
            failures:
              - {when: The card is charged back, event: Chargeback, compensation: Refund}
`
	_, err = Apply().Run(context.Background(), d, ApplyIn{Document: doc})
	assert.NoError(t, err, "an event the document defines passes")
}

// yamlFiles are a project's model files (no gen/ output).
func yamlFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for p, v := range tree(t, dir) {
		rel, err := filepath.Rel(dir, p)
		require.NoError(t, err)
		if strings.HasPrefix(rel, "gen"+string(filepath.Separator)) || !strings.HasSuffix(rel, ".yaml") {
			continue
		}
		out[filepath.ToSlash(rel)] = v
	}
	return out
}

// States the commands can write round-trip: export -> init -> apply into
// an empty project reproduces the files, and project duplicate accepts the
// project too, for the dangling and kind-changed events the edit commands
// leave behind (rm never rewrites references). apply reports them, ok.
func TestApply_StatesTheCommandsWriteRoundTrip(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	str := func(s string) *string { return &s }
	mv := func(t *testing.T, d Deps) {
		_, err := ObjectMv().Run(ctx, d, ObjectMvIn{Object: "Ordering.PaymentReceived", Context: "Payments"})
		require.NoError(t, err)
	}
	for _, tc := range []struct {
		name  string
		steps func(*testing.T, Deps)
	}{
		{"event made an aggregate", func(t *testing.T, d Deps) {
			_, err := ObjectEdit().Run(ctx, d, ObjectEditIn{Object: "Ordering.OrderShipped", Kind: str("aggregate")})
			require.NoError(t, err)
		}},
		{"moved event removed", func(t *testing.T, d Deps) {
			mv(t, d)
			_, err := Rm().Run(ctx, d, RmIn{Ref: "Payments.PaymentReceived", Yes: true})
			require.NoError(t, err)
		}},
		{"context of a moved event removed", func(t *testing.T, d Deps) {
			mv(t, d)
			_, err := Rm().Run(ctx, d, RmIn{Ref: "Payments", Yes: true})
			require.NoError(t, err)
		}},
		{"moved event made a value object", func(t *testing.T, d Deps) {
			mv(t, d)
			_, err := ObjectEdit().Run(ctx, d, ObjectEditIn{Object: "Payments.PaymentReceived", Kind: str("value_object")})
			require.NoError(t, err)
		}},
		// Flow instances and interruptions (REQ-039, G1): a start state
		// removed, an instance removed under its steps, an interruption
		// whose event is gone.
		{"instances and interruptions left dangling", func(t *testing.T, d Deps) {
			_, err := FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "second", Aggregate: "Order", Start: "Placed"})
			require.NoError(t, err)
			_, err = FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "third", Aggregate: "Order"})
			require.NoError(t, err)
			_, err = FlowStepEdit().Run(ctx, d, FlowStepEditIn{Step: "Ordering.PlaceOrder/MarkPaid", Instance: str("third")})
			require.NoError(t, err)
			_, err = FlowInterruptionAdd().Run(ctx, d, FlowInterruptionAddIn{Flow: "Ordering.PlaceOrder", When: "The customer leaves", Event: "OrderShipped"})
			require.NoError(t, err)
			_, err = Rm().Run(ctx, d, RmIn{Ref: "Ordering.Order#lifecycle/Placed", Yes: true})
			require.NoError(t, err)
			_, err = FlowInstanceRm().Run(ctx, d, FlowInstanceRmIn{Flow: "Ordering.PlaceOrder", Name: "third", Yes: true})
			require.NoError(t, err)
			_, err = Rm().Run(ctx, d, RmIn{Ref: "Ordering.OrderShipped", Yes: true})
			require.NoError(t, err)
		}},
		// Effects and with: (REQ-039, G2), and an effect key left dangling
		// by the removal of its field.
		{"effects and with: values, one left dangling", func(t *testing.T, d Deps) {
			_, err := MachineTransitionEdit().Run(ctx, d, MachineTransitionEditIn{Transition: "Ordering.Order#lifecycle/Placed:Paid",
				Effect: []string{"total=event.amount", "placedAt=placedAt"}})
			require.NoError(t, err)
			_, err = FlowInstanceAdd().Run(ctx, d, FlowInstanceAddIn{Flow: "Ordering.PlaceOrder", Name: "second", Aggregate: "Order",
				With: []string{`total={"amount": 5, "currency": "EUR"}`, "placedAt='2026-01-01T00:00:00Z'"}})
			require.NoError(t, err)
			_, err = Rm().Run(ctx, d, RmIn{Ref: "Ordering.Order.placedAt", Yes: true})
			require.NoError(t, err)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, d := checkoutDepsG2(t)
			tc.steps(t, d)
			exp, err := Export().Run(ctx, d, ExportIn{})
			require.NoError(t, err)
			doc, err := model.EncodeDocument(&exp.Data)
			require.NoError(t, err)

			fresh := t.TempDir()
			fd := storeDeps(t, fresh)
			_, err = Init().Run(ctx, fd, InitIn{Name: "Checkout", Namespace: "com.example.checkout"})
			require.NoError(t, err)
			res, err := Apply().Run(ctx, fd, ApplyIn{Document: string(doc)})
			require.NoError(t, err, "export -> init -> apply")
			assert.NotEmpty(t, res.Problems, "the dangling event is reported")
			assert.Equal(t, yamlFiles(t, dir), yamlFiles(t, fresh))

			_, err = ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: dir, Dest: filepath.Join(t.TempDir(), "copy")})
			require.NoError(t, err, "duplicate agrees with init + apply")
		})
	}
}

// Only the references a document writes or changes are checked: export
// then apply of a project with a hand-written bad event is still a no-op
// (validate keeps reporting it).
func TestApply_LeavesHandWrittenEventsToValidate(t *testing.T) {
	t.Parallel()
	dir := copyTree(t)
	path := filepath.Join(dir, "contexts", "ordering", "objects", "order.yaml")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(b), "event: OrderShipped", "event: Customer", 1)), 0o644))
	flow := filepath.Join(dir, "contexts", "ordering", "flows", "place-order.yaml")
	b, err = os.ReadFile(flow)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(flow, []byte(strings.Replace(string(b), "event: PaymentReceived", "event: Ghost", 1)), 0o644))
	d := storeDeps(t, dir)
	_, err = Fmt().Run(context.Background(), d, FmtIn{}) // meta.refs as a write leaves them
	require.NoError(t, err)
	exp, err := Export().Run(context.Background(), d, ExportIn{})
	require.NoError(t, err)
	doc, err := model.EncodeDocument(&exp.Data)
	require.NoError(t, err)
	before := tree(t, dir)
	res, err := Apply().Run(context.Background(), d, ApplyIn{Document: string(doc)})
	require.NoError(t, err)
	assert.Empty(t, res.Data.Files)
	assert.Equal(t, before, tree(t, dir))
}

// init + apply and project duplicate agree on a malformed event name a
// hand edit wrote: both refuse it (machine.bad_event), nothing is made.
func TestDuplicate_RefusesMalformedEventsLikeApply(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir, d := checkoutDeps(t, nil)
	path := filepath.Join(dir, "contexts", "ordering", "objects", "order.yaml")
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(b), "event: OrderShipped", `event: "Order Shipped"`, 1)), 0o644))
	exp, err := Export().Run(ctx, d, ExportIn{})
	require.NoError(t, err)
	doc, err := model.EncodeDocument(&exp.Data)
	require.NoError(t, err)
	fresh := t.TempDir()
	fd := storeDeps(t, fresh)
	_, err = Init().Run(ctx, fd, InitIn{Name: "Checkout", Namespace: "com.example.checkout"})
	require.NoError(t, err)
	_, err = Apply().Run(ctx, fd, ApplyIn{Document: string(doc)})
	assert.Equal(t, CodeBadEvent, codeOf(err))

	dest := filepath.Join(t.TempDir(), "copy")
	_, err = ProjectDuplicate().Run(ctx, d, ProjectDuplicateIn{Source: dir, Dest: dest})
	assert.Equal(t, CodeBadEvent, codeOf(err))
	_, statErr := os.Stat(filepath.Join(dest, model.ProjectFile))
	assert.True(t, os.IsNotExist(statErr), "nothing made")
}
