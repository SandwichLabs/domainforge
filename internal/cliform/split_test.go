package cliform

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSplit(t *testing.T) {
	cases := []struct {
		line string
		want []string
	}{
		{"", nil},
		{"   ", nil},
		{"domainforge version --json", []string{"version", "--json"}},
		{"version", []string{"version"}},
		{`schema search 'customer order'`, []string{"schema", "search", "customer order"}},
		{`schema search "customer \"order\""`, []string{"schema", "search", `customer "order"`}},
		{`a ''`, []string{"a", ""}},
		{`a 'it'\''s'`, []string{"a", "it's"}},
		{`a b\ c`, []string{"a", "b c"}},
		{`a "\n"`, []string{"a", `\n`}},
		{"a\tb\nc", []string{"a", "b", "c"}},
		{`x domainforge`, []string{"x", "domainforge"}},
	}
	for _, c := range cases {
		got, err := Split(c.line)
		require.NoError(t, err, c.line)
		assert.Equal(t, c.want, got, c.line)
	}
	for _, bad := range []string{`a 'b`, `a "b`, `a "b\"`} {
		_, err := Split(bad)
		assert.ErrorIs(t, err, ErrUnterminated, bad)
	}
	_, err := Split(strings.Repeat("a", MaxLine+1))
	assert.ErrorIs(t, err, ErrTooLong)
}

// FuzzSplit_InvertsLine: whatever the words, the line Line renders splits
// back into them (the command bar runs what the log shows).
func FuzzSplit_InvertsLine(f *testing.F) {
	for _, s := range []string{"", "a b", "it's", `"q"`, "=x", "tab\there", "nl\nx", `back\slash`, "domainforge"} {
		f.Add(s, "x")
	}
	f.Fuzz(func(t *testing.T, a, b string) {
		args := []string{a, b}
		got, err := Split(Line(args))
		require.NoError(t, err)
		assert.Equal(t, args, got)
	})
}
