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

// apply refuses the events the edit commands refuse (CheckEventName's
// rule), for the transitions, flow steps and failures a document writes:
// structural, so nothing is written, each at its document line.
func TestApply_RefusesBadEvents(t *testing.T) {
	for _, tc := range []struct {
		name, doc, code string
		exit            int
	}{
		{"malformed transition event", transitionDoc(`"Not An Event"`), CodeBadEvent, contract.ExitUsage},
		{"transition on an aggregate", transitionDoc("Customer"), model.CodeNotAnEvent, contract.ExitInvalid},
		{"transition from an unknown context", transitionDoc("Nowhere.Refunded"), model.CodeUnknownEvent, contract.ExitInvalid},
		{"transition on an unknown qualified name", transitionDoc("Payments.Ghost"), model.CodeUnknownEvent, contract.ExitInvalid},
		{"malformed step event", stepDoc(`"a b"`, ""), CodeBadEvent, contract.ExitUsage},
		{"step on an unknown qualified event", stepDoc("Payments.Ghost", ""), model.CodeUnknownEvent, contract.ExitInvalid},
		{"step on a value object", stepDoc("Money", ""), model.CodeNotAnEvent, contract.ExitInvalid},
		{"failure on an aggregate", stepDoc("", "Order"), model.CodeNotAnEvent, contract.ExitInvalid},
		{"failure from an unknown context", stepDoc("", "Nowhere.Ghost"), model.CodeUnknownEvent, contract.ExitInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := copyTree(t)
			before := tree(t, dir)
			for _, dry := range []bool{true, false} {
				_, err := Apply().Run(context.Background(), storeDeps(t, dir), ApplyIn{Document: tc.doc, DryRun: dry})
				require.Error(t, err)
				assert.Equal(t, tc.exit, contract.ExitCode(err))
				ps := contract.ProblemsOf(err)
				require.NotEmpty(t, ps)
				assert.Equal(t, tc.code, ps[0].Code, ps[0].Message)
				assert.True(t, strings.HasPrefix(ps[0].Location, model.DocumentName+":"), ps[0].Location)
			}
			assert.Equal(t, before, tree(t, dir), "nothing written")
		})
	}
}

// A bare name that names nothing is neither created nor refused, for a
// transition or a flow (validate reports it): rm never rewrites references,
// so a project the edit commands left that way must apply back. An event
// the document defines itself passes.
func TestApply_BareUnknownEventsAreValidates(t *testing.T) {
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

// object edit --kind can leave a transition on an object that is no
// longer an event (validate warns). Its export applies back into its own
// project, but into an empty one every transition is new, so apply refuses
// it there until the reference is fixed: the one op-reachable state that
// export -> apply into an empty project does not reproduce.
func TestApply_NotAnEventFromAnEditRefusesIntoAnEmptyProject(t *testing.T) {
	ctx := context.Background()
	dir := copyTree(t)
	d := storeDeps(t, dir)
	kind := "aggregate"
	_, err := ObjectEdit().Run(ctx, d, ObjectEditIn{Object: "Ordering.OrderShipped", Kind: &kind})
	require.NoError(t, err)
	exp, err := Export().Run(ctx, d, EmptyIn{})
	require.NoError(t, err)
	doc, err := model.EncodeDocument(&exp.Data)
	require.NoError(t, err)
	res, err := Apply().Run(ctx, d, ApplyIn{Document: string(doc)})
	require.NoError(t, err, "into itself: nothing is new")
	assert.Empty(t, res.Data.Files)

	fresh := t.TempDir()
	fd := storeDeps(t, fresh)
	_, err = Init().Run(ctx, fd, InitIn{Name: "Checkout", Namespace: "com.example.checkout"})
	require.NoError(t, err)
	_, err = Apply().Run(ctx, fd, ApplyIn{Document: string(doc)})
	require.Error(t, err)
	assert.Equal(t, model.CodeNotAnEvent, codeOf(err))
}

// Only the references a document writes or changes are checked: export
// then apply of a project with a hand-written bad event is still a no-op
// (validate keeps reporting it).
func TestApply_LeavesHandWrittenEventsToValidate(t *testing.T) {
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
	exp, err := Export().Run(context.Background(), d, EmptyIn{})
	require.NoError(t, err)
	doc, err := model.EncodeDocument(&exp.Data)
	require.NoError(t, err)
	before := tree(t, dir)
	res, err := Apply().Run(context.Background(), d, ApplyIn{Document: string(doc)})
	require.NoError(t, err)
	assert.Empty(t, res.Data.Files)
	assert.Equal(t, before, tree(t, dir))
}
