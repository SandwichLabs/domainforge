// Package decimal is DomainForge's exact decimal number: the value of a
// `decimal` field in rules, guards, effects and payloads (project-format.md,
// Exact decimals). A Decimal is c × 10^-s, an integer coefficient c of at
// most MaxDigits digits and 0 ≤ s ≤ MaxPlaces places, kept in canonical
// text (no exponent, no trailing zeros, no "-0"), so equal values are equal
// Go values (==, maps, reflect.DeepEqual) and a value never rounds unless
// Round or Div is asked to. Plain Go on math/big: it builds for GOOS=js.
package decimal

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
)

// Limits of the type.
const (
	// MaxDigits is the most significant digits a value has.
	MaxDigits = 38
	// MaxPlaces is the most digits after the point.
	MaxPlaces = 38
	// MaxRoundPlaces is the most places Round and Div round to.
	MaxRoundPlaces = 18
	// maxText bounds the text Parse reads (a value is at most ~80 bytes).
	maxText = 256
)

// ErrOverflow is a result the type cannot hold exactly.
var ErrOverflow = errors.New("decimal overflow: the exact result needs more than 38 digits")

// ErrDivZero is a division by zero.
var ErrDivZero = errors.New("decimal division by zero")

// Decimal is an exact decimal number. The zero value is 0.
type Decimal struct {
	s string // canonical text; "" is 0
}

// Zero is 0.
var Zero = Decimal{}

// Mode is a rounding mode.
type Mode int

// The rounding modes: half away from zero (the default, like CEL's
// math.round) and half to even.
const (
	HalfUp Mode = iota
	HalfEven
)

// ParseMode reads a mode's name: half_up or half_even.
func ParseMode(s string) (Mode, bool) {
	switch s {
	case "half_up":
		return HalfUp, true
	case "half_even":
		return HalfEven, true
	}
	return 0, false
}

// Modes lists the names ParseMode reads.
func Modes() []string { return []string{"half_up", "half_even"} }

// Parse reads decimal text: an optional minus, digits with an optional
// fraction, and an optional exponent (1e3, 2.5E-2). It is exact; a value
// past the type is ErrOverflow.
func Parse(text string) (Decimal, error) {
	if len(text) > maxText {
		return Zero, fmt.Errorf("%q is not a decimal: it is too long", text[:16]+"…")
	}
	s := text
	neg := false
	if strings.HasPrefix(s, "-") {
		neg, s = true, s[1:]
	} else if strings.HasPrefix(s, "+") {
		s = s[1:]
	}
	mant, exp := s, 0
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		mant = s[:i]
		e, err := strconv.Atoi(s[i+1:])
		if err != nil || len(s[i+1:]) > 5 || strings.HasPrefix(s[i+1:], "+-") {
			return Zero, fmt.Errorf("%q is not a decimal", text)
		}
		exp = e
	}
	intPart, frac := mant, ""
	if i := strings.IndexByte(mant, '.'); i >= 0 {
		intPart, frac = mant[:i], mant[i+1:]
	}
	if intPart == "" && frac == "" || !digits(intPart) || !digits(frac) {
		return Zero, fmt.Errorf("%q is not a decimal", text)
	}
	c, ok := new(big.Int).SetString("0"+intPart+frac, 10)
	if !ok {
		return Zero, fmt.Errorf("%q is not a decimal", text)
	}
	if neg {
		c.Neg(c)
	}
	places := len(frac) - exp
	if places < -2*MaxDigits || places > 4*MaxPlaces {
		return Zero, ErrOverflow
	}
	return fromParts(c, places)
}

func digits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// MustParse is Parse for constants; it panics on bad text.
func MustParse(text string) Decimal {
	d, err := Parse(text)
	if err != nil {
		panic(err)
	}
	return d
}

// FromInt is i exactly.
func FromInt(i int64) Decimal {
	d, _ := fromParts(big.NewInt(i), 0)
	return d
}

// FromBig is c × 10^-places exactly, or ErrOverflow.
func FromBig(c *big.Int, places int) (Decimal, error) {
	return fromParts(new(big.Int).Set(c), places)
}

// FromFloat is the shortest decimal that reads back as f (what JSON and
// strconv print: FromFloat(0.1) is 0.1). NaN and infinities are errors.
func FromFloat(f float64) (Decimal, error) {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return Zero, fmt.Errorf("%v is not a decimal", f)
	}
	return Parse(strconv.FormatFloat(f, 'g', -1, 64))
}

// fromParts canonicalises c × 10^-places (c is owned).
func fromParts(c *big.Int, places int) (Decimal, error) {
	if c.Sign() == 0 {
		return Zero, nil
	}
	ten := big.NewInt(10)
	if places < 0 {
		c.Mul(c, new(big.Int).Exp(ten, big.NewInt(int64(-places)), nil))
		places = 0
	}
	r := new(big.Int)
	for places > 0 {
		q, m := new(big.Int).QuoRem(c, ten, r)
		if m.Sign() != 0 {
			break
		}
		c, places = q, places-1
	}
	abs := new(big.Int).Abs(c).String()
	if len(abs) > MaxDigits || places > MaxPlaces {
		return Zero, ErrOverflow
	}
	var b strings.Builder
	if c.Sign() < 0 {
		b.WriteByte('-')
	}
	if places == 0 {
		b.WriteString(abs)
		return Decimal{b.String()}, nil
	}
	if len(abs) <= places {
		abs = strings.Repeat("0", places-len(abs)+1) + abs
	}
	b.WriteString(abs[:len(abs)-places])
	b.WriteByte('.')
	b.WriteString(abs[len(abs)-places:])
	return Decimal{b.String()}, nil
}

// parts is d as c × 10^-places.
func (d Decimal) parts() (*big.Int, int) {
	if d.s == "" {
		return new(big.Int), 0
	}
	s := d.s
	places := 0
	if i := strings.IndexByte(s, '.'); i >= 0 {
		places = len(s) - i - 1
		s = s[:i] + s[i+1:]
	}
	c, _ := new(big.Int).SetString(s, 10)
	return c, places
}

// Parts is d as an integer coefficient and its places (d = c × 10^-places).
func (d Decimal) Parts() (*big.Int, int) { return d.parts() }

// String is the canonical text: no exponent, no trailing zeros ("1.5",
// "20", "-0.05", "0").
func (d Decimal) String() string {
	if d.s == "" {
		return "0"
	}
	return d.s
}

// Places is the number of digits after the point (0 for a whole number).
func (d Decimal) Places() int {
	if i := strings.IndexByte(d.s, '.'); i >= 0 {
		return len(d.s) - i - 1
	}
	return 0
}

// Sign is -1, 0 or 1.
func (d Decimal) Sign() int {
	switch {
	case d.s == "":
		return 0
	case d.s[0] == '-':
		return -1
	}
	return 1
}

// IsInt reports whether d is a whole number.
func (d Decimal) IsInt() bool { return d.Places() == 0 }

// align is d and e as coefficients at one number of places.
func align(d, e Decimal) (a, b *big.Int, places int) {
	a, pa := d.parts()
	b, pb := e.parts()
	places = max(pa, pb)
	a.Mul(a, pow10(places-pa))
	b.Mul(b, pow10(places-pb))
	return a, b, places
}

func pow10(n int) *big.Int {
	return new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n)), nil)
}

// Cmp compares d and e: -1, 0 or 1.
func (d Decimal) Cmp(e Decimal) int {
	if d.s == e.s {
		return 0
	}
	a, b, _ := align(d, e)
	return a.Cmp(b)
}

// Add is d + e, exact.
func (d Decimal) Add(e Decimal) (Decimal, error) {
	a, b, p := align(d, e)
	return fromParts(a.Add(a, b), p)
}

// Sub is d - e, exact.
func (d Decimal) Sub(e Decimal) (Decimal, error) {
	a, b, p := align(d, e)
	return fromParts(a.Sub(a, b), p)
}

// Mul is d × e, exact.
func (d Decimal) Mul(e Decimal) (Decimal, error) {
	a, pa := d.parts()
	b, pb := e.parts()
	return fromParts(a.Mul(a, b), pa+pb)
}

// Neg is -d.
func (d Decimal) Neg() Decimal {
	switch {
	case d.s == "":
		return d
	case d.s[0] == '-':
		return Decimal{d.s[1:]}
	}
	return Decimal{"-" + d.s}
}

// Abs is |d|.
func (d Decimal) Abs() Decimal {
	if d.Sign() < 0 {
		return d.Neg()
	}
	return d
}

// RoundDiv is n / q rounded to an integer by mode (q ≠ 0): the operator
// generation.md writes in TLA+ as RoundDiv.
func RoundDiv(n, q *big.Int, mode Mode) *big.Int {
	quo, rem := new(big.Int).QuoRem(n, q, new(big.Int)) // truncated
	if rem.Sign() == 0 {
		return quo
	}
	twice := new(big.Int).Abs(rem)
	twice.Lsh(twice, 1)
	c := twice.Cmp(new(big.Int).Abs(q))
	up := c > 0
	if c == 0 {
		up = mode == HalfUp || quo.Bit(0) == 1
	}
	if up {
		if (n.Sign() < 0) == (q.Sign() < 0) {
			quo.Add(quo, big.NewInt(1))
		} else {
			quo.Sub(quo, big.NewInt(1))
		}
	}
	return quo
}

// Round is d rounded to places (0 to MaxRoundPlaces) by mode.
func (d Decimal) Round(places int, mode Mode) (Decimal, error) {
	if places < 0 || places > MaxRoundPlaces {
		return Zero, fmt.Errorf("decimal places %d: from 0 to %d", places, MaxRoundPlaces)
	}
	c, p := d.parts()
	if p <= places {
		return d, nil
	}
	return fromParts(RoundDiv(c, pow10(p-places), mode), places)
}

// Div is d / e rounded to places (0 to MaxRoundPlaces) by mode.
func (d Decimal) Div(e Decimal, places int, mode Mode) (Decimal, error) {
	if places < 0 || places > MaxRoundPlaces {
		return Zero, fmt.Errorf("decimal places %d: from 0 to %d", places, MaxRoundPlaces)
	}
	if e.Sign() == 0 {
		return Zero, ErrDivZero
	}
	a, pa := d.parts()
	b, pb := e.parts()
	// d/e × 10^places = a/b × 10^(places + pb - pa)
	x := places + pb - pa
	if x >= 0 {
		a.Mul(a, pow10(x))
	} else {
		b.Mul(b, pow10(-x))
	}
	return fromParts(RoundDiv(a, b, mode), places)
}

// Int64 is d truncated toward zero, or an error past int64.
func (d Decimal) Int64() (int64, error) {
	c, p := d.parts()
	c.Quo(c, pow10(p))
	if !c.IsInt64() {
		return 0, fmt.Errorf("%s is too large for an integer", d)
	}
	return c.Int64(), nil
}

// Float64 is the double nearest d.
func (d Decimal) Float64() float64 {
	f, _ := strconv.ParseFloat(d.String(), 64)
	return f
}

// MarshalJSON writes d as a JSON number with its exact digits.
func (d Decimal) MarshalJSON() ([]byte, error) { return []byte(d.String()), nil }

// UnmarshalJSON reads a JSON number or a string of decimal text.
func (d *Decimal) UnmarshalJSON(b []byte) error {
	s := string(b)
	if len(s) >= 2 && s[0] == '"' {
		u, err := strconv.Unquote(s)
		if err != nil {
			return err
		}
		s = u
	}
	v, err := Parse(s)
	if err != nil {
		return err
	}
	*d = v
	return nil
}
