package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/SandwichLabs/domainforge/internal/decimal"
	"github.com/SandwichLabs/domainforge/internal/decimal/decimaltest"
)

// EnumValue reads an enum value as the field's type, by the parsers
// CheckInstance compares with, and enumEqual is it: a value that does not
// read matches nothing.
func TestEnumValue(t *testing.T) {
	ty := func(k string) ExprType { return ExprType{Kind: k} }
	for _, c := range []struct {
		kind, e string
		want    any
	}{
		{ExprString, "paid", "paid"},
		{ExprInt, "42", int64(42)},
		{ExprInt, "4.2", nil},
		{ExprDouble, "1.5", 1.5},
		{ExprDecimal, "0.10", decimaltest.MustParse("0.1")},
		{ExprBool, "true", true},
		{ExprTimestamp, "2024-03-01", time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)},
		{ExprTimestamp, "yesterday", nil},
		{ExprDuration, "1h30m", 90 * time.Minute},
		{ExprList, "x", nil},
	} {
		v, ok := EnumValue(ty(c.kind), c.e)
		assert.Equal(t, c.want != nil, ok, "%s %q", c.kind, c.e)
		if !ok {
			assert.False(t, enumEqual(ty(c.kind), c.e, v), "%s %q", c.kind, c.e)
			continue
		}
		if d, isDec := c.want.(decimal.Decimal); isDec {
			got, isDec := v.(decimal.Decimal)
			assert.True(t, isDec && d.Cmp(got) == 0, "%s %q", c.kind, c.e)
		} else if ts, isTime := c.want.(time.Time); isTime {
			got, isTime := v.(time.Time)
			assert.True(t, isTime && ts.Equal(got), "%s %q", c.kind, c.e)
		} else {
			assert.Equal(t, c.want, v)
		}
		assert.True(t, enumEqual(ty(c.kind), c.e, c.want), "%s %q", c.kind, c.e)
	}
	assert.False(t, enumEqual(ty(ExprInt), "42", 42.0), "an int enum never equals a double")
}
