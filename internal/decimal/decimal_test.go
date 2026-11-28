package decimal

import (
	"math/big"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParse_Canonical(t *testing.T) {
	for in, want := range map[string]string{
		"0": "0", "-0": "0", "0.000": "0", "1.50": "1.5", "1e3": "1000", "2.5E-2": "0.025",
		"-0.05": "-0.05", "007.10": "7.1", ".5": "0.5", "1.": "1", "+3": "3", "20": "20",
	} {
		d, err := Parse(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, d.String(), in)
	}
	for _, bad := range []string{"", "-", ".", "1,5", "NaN", "1e", "e3", " 1", "1 ", "0x10", "1e999999", strings.Repeat("9", 39), "1e40", "1e-39"} {
		_, err := Parse(bad)
		assert.Error(t, err, bad)
	}
	assert.Equal(t, mustParse("1.0"), mustParse("1"), "equal values are equal Go values")
}

func TestArithmetic_Exact(t *testing.T) {
	p := mustParse
	sum, err := p("0.1").Add(p("0.2"))
	require.NoError(t, err)
	assert.Equal(t, p("0.3"), sum)
	prod, err := p("0.1").Mul(p("3"))
	require.NoError(t, err)
	assert.Equal(t, "0.3", prod.String())
	diff, _ := p("1").Sub(p("1.01"))
	assert.Equal(t, "-0.01", diff.String())
	assert.Equal(t, 0, p("1.00").Cmp(p("1")))
	assert.Equal(t, -1, p("-2.5").Cmp(p("-2.4")))
	_, err = p(strings.Repeat("9", 38)).Add(p("1"))
	assert.ErrorIs(t, err, ErrOverflow)
	_, err = p("0." + strings.Repeat("1", 20)).Mul(p("0." + strings.Repeat("1", 20)))
	assert.ErrorIs(t, err, ErrOverflow, "40 places")
}

func TestRoundAndDiv_Modes(t *testing.T) {
	p := mustParse
	cases := []struct {
		v      string
		places int
		up     string
		even   string
	}{
		{"2.5", 0, "3", "2"}, {"3.5", 0, "4", "4"}, {"-2.5", 0, "-3", "-2"}, {"-3.5", 0, "-4", "-4"},
		{"2.345", 2, "2.35", "2.34"}, {"2.355", 2, "2.36", "2.36"}, {"2.344", 2, "2.34", "2.34"},
		{"-0.005", 2, "-0.01", "0"}, {"1.2", 3, "1.2", "1.2"},
	}
	for _, c := range cases {
		up, err := p(c.v).Round(c.places, HalfUp)
		require.NoError(t, err)
		even, _ := p(c.v).Round(c.places, HalfEven)
		assert.Equal(t, c.up, up.String(), c.v)
		assert.Equal(t, c.even, even.String(), c.v)
	}
	q, err := p("1").Div(p("8"), 2, HalfEven)
	require.NoError(t, err)
	assert.Equal(t, "0.12", q.String())
	q, _ = p("1").Div(p("8"), 2, HalfUp)
	assert.Equal(t, "0.13", q.String())
	q, _ = p("-5").Div(p("2"), 0, HalfUp)
	assert.Equal(t, "-3", q.String())
	q, _ = p("10").Div(p("3"), 4, HalfUp)
	assert.Equal(t, "3.3333", q.String())
	q, _ = p("0.5").Div(p("0.25"), 0, HalfUp)
	assert.Equal(t, "2", q.String())
	_, err = p("1").Div(Zero, 2, HalfUp)
	assert.ErrorIs(t, err, ErrDivZero)
	_, err = p("1").Round(19, HalfUp)
	assert.Error(t, err)
	assert.Equal(t, "2", RoundDiv(big.NewInt(5), big.NewInt(2), HalfEven).String())
}

func TestConversions(t *testing.T) {
	d, err := FromFloat(0.1)
	require.NoError(t, err)
	assert.Equal(t, "0.1", d.String())
	x, y := 0.1, 0.2
	d, _ = FromFloat(x + y)
	assert.Equal(t, "0.30000000000000004", d.String())
	i, err := mustParse("-2.7").Int64()
	require.NoError(t, err)
	assert.Equal(t, int64(-2), i)
	_, err = mustParse("1e30").Int64()
	assert.Error(t, err)
	assert.Equal(t, "-0.05", mustParse("-0.05").Neg().Neg().String())
	b, _ := mustParse("10.50").MarshalJSON()
	assert.Equal(t, "10.5", string(b))
	var u Decimal
	require.NoError(t, u.UnmarshalJSON([]byte(`"0.10"`)))
	assert.Equal(t, "0.1", u.String())
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{"1.5", "-0.0", "1e3", "9e37", "0.1e-37"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		d, err := Parse(s)
		if err != nil {
			return
		}
		back, err := Parse(d.String())
		if err != nil || back != d {
			t.Fatalf("%q: canonical %q does not read back", s, d)
		}
	})
}

// mustParse is Parse for the tests' constants (other packages' tests use
// decimaltest.MustParse); it panics on bad text.
func mustParse(text string) Decimal {
	d, err := Parse(text)
	if err != nil {
		panic(err)
	}
	return d
}
