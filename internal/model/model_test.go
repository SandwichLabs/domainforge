package model

import (
	"errors"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKebab(t *testing.T) {
	cases := map[string]string{
		"Order":       "order",
		"OrderLine":   "order-line",
		"HTTPServer":  "http-server",
		"Order_Line":  "order-line",
		"Order Line":  "order-line",
		"placedAt":    "placed-at",
		"Version2Tag": "version2-tag",
		"ID":          "id",
		"":            "",
		"__":          "",
		"Größe":       "gr-e",
		"Ärger":       "rger",
	}
	for in, want := range cases {
		assert.Equal(t, want, Kebab(in), in)
	}
}

func TestIsIdentifier(t *testing.T) {
	for _, s := range []string{"Order", "order_line", "a1"} {
		assert.True(t, IsIdentifier(s), s)
	}
	for _, s := range []string{"", "1a", "_a", "Order Line", "Ordering.Order", "Örder", "a-b"} {
		assert.False(t, IsIdentifier(s), s)
	}
}

func TestIsReservedContextName(t *testing.T) {
	for _, s := range []string{"glossary", "Glossary", "Requirements", "requirements"} {
		assert.True(t, IsReservedContextName(s), s)
	}
	assert.False(t, IsReservedContextName("GlossaryAdmin"))
}

func TestIsRequirementID(t *testing.T) {
	for _, s := range []string{"REQ-001", "REQ-1234"} {
		assert.True(t, IsRequirementID(s), s)
	}
	for _, s := range []string{"REQ-01", "req-001", "REQ-00a", "REQ001", ""} {
		assert.False(t, IsRequirementID(s), s)
	}
}

func TestEncodeULID(t *testing.T) {
	var zero, ones [16]byte
	for i := range ones {
		ones[i] = 0xFF
	}
	assert.Equal(t, "00000000000000000000000000", encodeULID(zero))
	assert.Equal(t, "7ZZZZZZZZZZZZZZZZZZZZZZZZZ", encodeULID(ones))
	// The timestamp is the first ten characters.
	id, err := NewULIDs(func() time.Time { return time.UnixMilli(1_000_000_000) }, rand.NewChaCha8([32]byte{})).NewID()
	require.NoError(t, err)
	assert.Equal(t, "0000XSNJG0", id[:10])
	id, err = NewULIDs(func() time.Time { return time.UnixMilli(1) }, rand.NewChaCha8([32]byte{})).NewID()
	require.NoError(t, err)
	assert.Equal(t, "0000000001", id[:10])
}

func TestULIDs_AreDeterministicGivenClockAndEntropy(t *testing.T) {
	a, b := testIDs(), testIDs()
	x, err := a.NewID()
	require.NoError(t, err)
	y, err := b.NewID()
	require.NoError(t, err)
	assert.Equal(t, x, y)
	assert.True(t, IsULID(x), x)

	next, err := a.NewID()
	require.NoError(t, err)
	assert.NotEqual(t, x, next)
	assert.Equal(t, x[:10], next[:10], "same millisecond, same timestamp")

	sys, err := SystemULIDs().NewID()
	require.NoError(t, err)
	assert.True(t, IsULID(sys), sys)
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

func TestULIDs_ReportEntropyFailure(t *testing.T) {
	_, err := NewULIDs(time.Now, failingReader{}).NewID()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no entropy")
}

func TestIsULID(t *testing.T) {
	id, err := NewULIDs(time.Now, rand.NewChaCha8([32]byte{})).NewID()
	require.NoError(t, err)
	assert.True(t, IsULID(id))
	assert.False(t, IsULID(strings.ToLower(id)))
	assert.False(t, IsULID("8ZZZZZZZZZZZZZZZZZZZZZZZZZ"), "overflows 128 bits")
	assert.False(t, IsULID("01JDZK4N8P"))
	assert.False(t, IsULID("01JDZK4N8P6Y0QH3W2V7XRMB5U"), "U is not Crockford")
}

func TestParseType(t *testing.T) {
	cases := []struct {
		in     string
		want   FieldType
		target string
	}{
		{"uuid", FieldType{Primitive: "uuid"}, ""},
		{"list string", FieldType{List: true, Primitive: "string"}, ""},
		{"Money", FieldType{Name: "Money"}, "Money"},
		{"ref Customer", FieldType{Ref: true, Name: "Customer"}, "Customer"},
		{"list OrderLine", FieldType{List: true, Name: "OrderLine"}, "OrderLine"},
		{"list ref Order", FieldType{List: true, Ref: true, Name: "Order"}, "Order"},
		{"ref Payments.Payment", FieldType{Ref: true, Context: "Payments", Name: "Payment"}, "Payments.Payment"},
		{"  ref   Customer ", FieldType{Ref: true, Name: "Customer"}, "Customer"},
	}
	for _, c := range cases {
		got, err := ParseType(c.in)
		require.NoError(t, err, c.in)
		assert.Equal(t, c.want, got, c.in)
		assert.Equal(t, c.target, got.Target(), c.in)
		assert.Equal(t, strings.Join(strings.Fields(c.in), " "), got.String(), c.in)
	}
	for _, bad := range []string{"", "list", "ref", "ref uuid", "ref list Order", "list list Order", "Order Line", "a.b.c", "Order-Line", "ref"} {
		_, err := ParseType(bad)
		assert.Error(t, err, bad)
	}
}

func TestURIs(t *testing.T) {
	p := &Project{Namespace: "com.example.checkout", ID: "P"}
	c := &Context{Name: "OrderTaking", ID: "C"}
	o := &Object{Name: "Order", ID: "O"}
	f := &Field{Name: "customer", ID: "F"}
	assert.Equal(t, "df://com.example.checkout#P", ProjectURI(p))
	assert.Equal(t, "df://com.example.checkout/order-taking#C", ContextURI(p, c))
	assert.Equal(t, "df://com.example.checkout/order-taking/Order#O", ObjectURI(p, c, o))
	assert.Equal(t, "df://com.example.checkout/order-taking/Order/customer#F", FieldURI(p, c, o, f))
	assert.Equal(t, "df://com.example.checkout/glossary/Line%20Item#T", TermURI(p, &Term{Name: "Line Item", ID: "T"}))
	assert.Equal(t, "df://com.example.checkout/requirements/REQ-001", RequirementURI(p, &Requirement{ID: "REQ-001"}))

	assert.Equal(t, "O", Fragment(ObjectURI(p, c, o)))
	assert.Empty(t, Fragment("df://x/requirements/REQ-001"))
	assert.Equal(t, "glossary/Line Item", uriPath(TermURI(p, &Term{Name: "Line Item", ID: "T"})))
}
