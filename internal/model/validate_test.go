package model

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/SandwichLabs/domainforge/internal/contract"
	"github.com/SandwichLabs/domainforge/internal/contract/contracttest"
)

// Each case breaks the checkout example in one way and expects exactly one
// new problem (beyond the unchecked-schema warning).
func TestValidate_Checks(t *testing.T) {
	obj := findObject
	cases := []struct {
		name     string
		mut      func(p *Project)
		code     string
		severity contract.Severity
		location string
	}{
		{"duplicate object name", func(p *Project) {
			p.Contexts[0].Objects = append(p.Contexts[0].Objects, &Object{Name: "Money", Kind: KindValueObject})
		}, CodeDuplicateName, contract.SeverityError, "contexts/ordering/objects/money.yaml (Money)"},
		{"object name not an identifier", func(p *Project) {
			p.Contexts[0].Objects = append(p.Contexts[0].Objects, &Object{Name: "Gift Card", Kind: KindValueObject})
		}, CodeInvalidName, contract.SeverityError, "contexts/ordering/objects/gift-card.yaml (Gift Card)"},
		{"unknown kind", func(p *Project) { obj(p, "Ordering", "Money").Kind = "valueobject" },
			CodeInvalid, contract.SeverityError, "contexts/ordering/objects/money.yaml:1 (Money)"},
		{"unknown relation kind", func(p *Project) { p.Contexts[0].Relations[0].Kind = "friends" },
			CodeInvalid, contract.SeverityError, "contexts/ordering/context.yaml:4 (Ordering -> Payments)"},
		{"bad requirement status", func(p *Project) { p.Requirements[0].Status = "wip" },
			CodeInvalid, contract.SeverityError, "requirements.yaml:2 (REQ-001)"},
		{"bad requirement ID", func(p *Project) { p.Requirements = append(p.Requirements, &Requirement{ID: "R3", Status: "draft"}) },
			CodeInvalid, contract.SeverityError, "requirements.yaml (R3)"},
		{"no namespace", func(p *Project) { p.Namespace = "" },
			CodeInvalid, contract.SeverityError, "domainforge.yaml:2 (project)"},
		{"unknown type", func(p *Project) { obj(p, "Ordering", "Order").Fields[3].Type = "Price" },
			CodeUnknownType, contract.SeverityError, "contexts/ordering/objects/order.yaml:18 (Order.total)"},
		{"malformed type", func(p *Project) { obj(p, "Ordering", "Order").Fields[3].Type = "ref uuid" },
			CodeInvalidType, contract.SeverityError, "contexts/ordering/objects/order.yaml:18 (Order.total)"},
		{"unqualified cross-context type", func(p *Project) { obj(p, "Payments", "Payment").Fields[2].Type = "Money" },
			CodeUnknownType, contract.SeverityError, "contexts/payments/objects/payment.yaml:12 (Payment.amount)"},
		{"qualified type, unknown context", func(p *Project) { obj(p, "Payments", "Payment").Fields[2].Type = "Billing.Money" },
			CodeUnknownContext, contract.SeverityError, "contexts/payments/objects/payment.yaml:12 (Payment.amount)"},
		{"relation to unknown context", func(p *Project) { p.Contexts[0].Relations[0].To = "Shipping" },
			CodeUnknownContext, contract.SeverityError, "contexts/ordering/context.yaml:4 (Ordering -> Shipping)"},
		{"entity without aggregate", func(p *Project) { obj(p, "Ordering", "OrderLine").Aggregate = "" },
			CodeEntityWithoutAggregate, contract.SeverityWarning, "contexts/ordering/objects/order-line.yaml:1 (OrderLine)"},
		{"entity names a non-aggregate", func(p *Project) { obj(p, "Ordering", "OrderLine").Aggregate = "Money" },
			CodeEntityWithoutAggregate, contract.SeverityWarning, "contexts/ordering/objects/order-line.yaml:1 (OrderLine)"},
		{"aggregate embedded by value", func(p *Project) { obj(p, "Ordering", "Order").Fields[1].Type = "Customer" },
			CodeAggregateByValue, contract.SeverityWarning, "contexts/ordering/objects/order.yaml:10 (Order.customer)"},
		{"value object with identity", func(p *Project) { obj(p, "Ordering", "Money").Fields[0].Identity = true },
			CodeValueObjectIdentity, contract.SeverityWarning, "contexts/ordering/objects/money.yaml:5 (Money.amount)"},
		{"forbidden synonym as a field", func(p *Project) { obj(p, "Ordering", "Order").Fields[2].Name = "basket" },
			CodeForbiddenSynonym, contract.SeverityWarning, "contexts/ordering/objects/order.yaml:14 (Order.basket)"},
		{"aggregate missing from the glossary", func(p *Project) { p.Glossary = p.Glossary[:2] },
			CodeMissingTerm, contract.SeverityInfo, "contexts/payments/objects/payment.yaml:1 (Payment)"},
		{"unknown requirement", func(p *Project) { obj(p, "Ordering", "Order").Requirements = []string{"REQ-009"} },
			CodeReqUnknown, contract.SeverityError, "contexts/ordering/objects/order.yaml:1 (Order)"},
		{"the two sides disagree on the kind", func(p *Project) { p.Contexts[1].Relations[0].Kind = "conformist" },
			CodeRelationMismatch, contract.SeverityWarning, "contexts/ordering/context.yaml:4 (Ordering -> Payments)"},
		{"a context related to itself", func(p *Project) { p.Contexts[0].Relations[0].To = "Ordering" },
			CodeInvalid, contract.SeverityError, "contexts/ordering/context.yaml:4 (Ordering -> Ordering)"},
		{"both sides downstream", func(p *Project) { p.Contexts[1].Relations[0].Role = "downstream" },
			CodeRelationMismatch, contract.SeverityWarning, "contexts/ordering/context.yaml:4 (Ordering -> Payments)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, _ := loadExample(t)
			c.mut(p)
			var got []contract.Problem
			for _, pr := range validateNoCEL(p) {
				if pr.Code != CodeSchemaUnchecked {
					got = append(got, pr)
				}
			}
			require.Len(t, got, 1, "%+v", got)
			assert.Equal(t, c.code, got[0].Code)
			assert.Equal(t, c.severity, got[0].Severity)
			assert.Equal(t, c.location, got[0].Location)
			assert.NotEmpty(t, got[0].Message)
			if c.code != CodeMissingTerm && c.code != CodeInvalid && c.code != CodeInvalidName && c.code != CodeDuplicateName &&
				c.code != CodeInvalidType && c.code != CodeAggregateByValue && c.code != CodeValueObjectIdentity && c.code != CodeForbiddenSynonym &&
				c.code != CodeRelationMismatch {
				assert.True(t, strings.HasPrefix(got[0].Hint, "domainforge ") || strings.HasPrefix(got[0].Hint, "add "), "%s: hint %q", c.name, got[0].Hint)
			}
		})
	}
}

func TestValidate_SuggestsTheQualifiedName(t *testing.T) {
	p, _ := loadExample(t)
	findObject(p, "Payments", "Payment").Fields[2].Type = "Money"
	probs := validateNoCEL(p)
	assert.Contains(t, probs[0].Message, "did you mean Ordering.Money?")
}

type fakeSchema struct {
	known map[string]bool
	err   error
	calls int
}

func (f *fakeSchema) HasTerm(_ context.Context, id string) (bool, error) {
	f.calls++
	return f.known[id], f.err
}

func TestValidate_SchemaMappings(t *testing.T) {
	p, _ := loadExample(t)
	known := map[string]bool{}
	for _, c := range p.Contexts {
		for _, o := range c.Objects {
			known[o.Schema] = true
			for _, f := range o.Fields {
				known[f.Schema] = true
			}
		}
	}
	db := &fakeSchema{known: known}
	noCEL := func(probs []contract.Problem) []contract.Problem {
		return slices.DeleteFunc(probs, func(pr contract.Problem) bool { return pr.Code == CodeRuleUnchecked })
	}
	assert.Empty(t, noCEL(Validate(context.Background(), p, Options{Schema: db})))

	delete(known, "schema:orderDate")
	probs := noCEL(Validate(context.Background(), p, Options{Schema: db}))
	require.Len(t, probs, 1)
	assert.Equal(t, CodeSchemaUnknown, probs[0].Code)
	assert.Equal(t, contract.SeverityError, probs[0].Severity)
	assert.Equal(t, "contexts/ordering/objects/order.yaml:26 (Order.placedAt)", probs[0].Location)
	assert.Equal(t, `domainforge schema search "orderDate"`, probs[0].Hint)

	// A database that fails is one warning, not one per mapping.
	failing := &fakeSchema{err: errors.New("database unavailable")}
	probs = noCEL(Validate(context.Background(), p, Options{Schema: failing}))
	assert.Equal(t, []string{CodeSchemaUnchecked}, contracttest.CodesOf(probs))
	assert.Equal(t, 1, failing.calls)

	// No database: one warning with the install command.
	probs = validateNoCEL(p)
	assert.Equal(t, []string{CodeSchemaUnchecked}, contracttest.CodesOf(probs))
	assert.Equal(t, "domainforge db pull", probs[0].Hint)
}

// Every name, ID and part of a name reference is capped at MaxNameLen
// (model.bad_name, structural), a pattern at MaxPatternLen and a
// pattern or format must be UTF-8 (model.invalid): such values once reached
// the YAML encoder (exit 70) or allocated hundreds of MiB. Oversized finds
// each long one cheaply, and the message does not repeat the whole name.
func TestValidate_NameAndPatternLimits(t *testing.T) {
	long := "A" + strings.Repeat("b", MaxNameLen) // one over
	order := func(p *Project) *Object { return findObject(p, "Ordering", "Order") }
	machine := func(p *Project) *Machine {
		m := &Machine{Name: "flow", States: []*State{{Name: "Open", Initial: true}}}
		order(p).Machines = append(order(p).Machines, m)
		return m
	}
	flow := func(p *Project) *Flow {
		f := &Flow{Name: "Checkout", Steps: []*Step{{Command: "Pay"}}}
		p.Contexts[0].Flows = append(p.Contexts[0].Flows, f)
		return f
	}
	cases := []struct {
		name      string
		mut       func(p *Project)
		code      string
		oversized bool
	}{
		{"context", func(p *Project) { p.Contexts = append(p.Contexts, &Context{Name: long}) }, CodeInvalidName, true},
		{"object", func(p *Project) {
			p.Contexts[0].Objects = append(p.Contexts[0].Objects, &Object{Name: long, Kind: KindValueObject})
		}, CodeInvalidName, true},
		{"field", func(p *Project) { order(p).Fields = append(order(p).Fields, &Field{Name: long, Type: "string"}) }, CodeInvalidName, true},
		{"machine", func(p *Project) { machine(p).Name = long }, CodeInvalidName, true},
		{"state", func(p *Project) { machine(p).States[0].Name = long }, CodeInvalidName, true},
		{"transition state", func(p *Project) {
			m := machine(p)
			m.Transitions = append(m.Transitions, &Transition{From: "Open", To: long, Event: "OrderPlaced"})
		}, CodeInvalidName, true},
		{"transition event", func(p *Project) {
			m := machine(p)
			m.Transitions = append(m.Transitions, &Transition{From: "Open", To: "Open", Event: "Ordering." + long})
		}, CodeInvalidName, true},
		{"rule ID", func(p *Project) {
			order(p).Rules = append(order(p).Rules, &Rule{ID: "R-" + strings.Repeat("0", MaxNameLen) + "1", Expression: "true"})
		}, CodeInvalidName, true},
		{"flow", func(p *Project) { flow(p).Name = long }, CodeInvalidName, true},
		{"step", func(p *Project) { flow(p).Steps[0].Command = long }, CodeInvalidName, true},
		{"step event", func(p *Project) { flow(p).Steps[0].Event = long }, CodeInvalidName, true},
		{"relation", func(p *Project) { p.Contexts[0].Relations[0].To = long }, CodeInvalidName, true},
		{"aggregate", func(p *Project) { findObject(p, "Ordering", "OrderLine").Aggregate = long }, CodeInvalidName, true},
		{"term", func(p *Project) { p.Glossary = append(p.Glossary, &Term{Name: strings.Repeat("word ", 30)}) }, CodeInvalidName, true},
		{"requirement ID", func(p *Project) {
			p.Requirements = append(p.Requirements, &Requirement{ID: "REQ-" + strings.Repeat("1", MaxNameLen), Title: "x", Status: "draft"})
		}, CodeInvalidName, true},
		{"pattern over 4 KiB", func(p *Project) {
			order(p).Fields = append(order(p).Fields, &Field{Name: "note", Type: "string", Pattern: strings.Repeat("a", MaxPatternLen+1)})
		}, CodeInvalid, true},
		{"format too long", func(p *Project) {
			order(p).Fields = append(order(p).Fields, &Field{Name: "note", Type: "string", Format: long})
		}, CodeInvalid, true},
		{"pattern not UTF-8", func(p *Project) {
			order(p).Fields = append(order(p).Fields, &Field{Name: "note", Type: "string", Pattern: "\xff"})
		}, CodeInvalid, false},
		{"format not UTF-8", func(p *Project) {
			order(p).Fields = append(order(p).Fields, &Field{Name: "note", Type: "string", Format: "\xff"})
		}, CodeInvalid, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, _ := loadExample(t)
			require.False(t, Oversized(p))
			c.mut(p)
			assert.Equal(t, c.oversized, Oversized(p))
			probs := Validate(context.Background(), p, Options{})
			i := slices.IndexFunc(probs, func(q contract.Problem) bool { return q.Code == c.code })
			require.GreaterOrEqual(t, i, 0, "%v", probs)
			assert.True(t, BlocksWrite(probs))
			assert.Less(t, len(probs[i].Message), 300, "the message clips the name")
			for _, q := range probs {
				assert.Less(t, len(q.Location), 2*maxLocPart+64, "locations are clipped")
			}
			assert.Equal(t, BlocksWrite(BlockingProblems(p)), true, "BlockingProblems reports it without resolving")
		})
	}

	t.Run("at the limit", func(t *testing.T) {
		p, _ := loadExample(t)
		name := (strings.Repeat("ABc", MaxNameLen/3) + "ABcAB")[:MaxNameLen] // kebab-cases longest: a-bc-a-bc-…
		require.Len(t, name, MaxNameLen)
		require.Greater(t, len(Kebab(name)), MaxNameLen*5/3-2)
		p.Contexts[0].Objects = append(p.Contexts[0].Objects, &Object{Name: name, Kind: KindValueObject})
		order(p).Fields = append(order(p).Fields, &Field{Name: "note", Type: "string", Pattern: strings.Repeat("a", MaxPatternLen)})
		assert.False(t, Oversized(p))
		assert.False(t, BlocksWrite(Validate(context.Background(), p, Options{})))
		assert.Less(t, len(Kebab(name)+".yaml")+len("..0123456789abcdef.tmp"), 256, "the longest name still gives a file name")
	})
}

func TestRefTooLong(t *testing.T) {
	part := strings.Repeat("a", MaxNameLen)
	assert.False(t, RefTooLong(""))
	assert.False(t, RefTooLong(part))
	assert.False(t, RefTooLong(part+"."+part))
	assert.True(t, RefTooLong(part+"a"))
	assert.True(t, RefTooLong(part+"."+part+"a"))
	assert.True(t, RefTooLong(part+"a."+part))
	assert.Equal(t, strings.Repeat("a", 32)+"…", Clip(part+"a"))
	assert.Equal(t, "Order", Clip("Order"))
}
