package model

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var formatCases = map[string]struct{ valid, invalid []string }{
	"uuid": {
		valid: []string{"123e4567-e89b-12d3-a456-426614174000", "00000000-0000-0000-0000-000000000000", "123E4567-E89B-12D3-A456-426614174000",
			"ffffffff-ffff-ffff-ffff-ffffffffffff", "123e4567-E89B-12d3-a456-426614174000"},
		invalid: []string{"", "123e4567-e89b-12d3-a456-42661417400", "123e4567-e89b-12d3-a456-4266141740000", " 123e4567-e89b-12d3-a456-426614174000",
			"123e4567-e89b-12d3-a456-426614174000 ", "123e4567-e89b-12d3-a456-426614174000\n", "{123e4567-e89b-12d3-a456-426614174000}",
			"urn:uuid:123e4567-e89b-12d3-a456-426614174000", "123e4567e89b12d3a456426614174000", "123g4567-e89b-12d3-a456-426614174000",
			"１23e4567-e89b-12d3-a456-426614174000", "\u212a23e4567-e89b-12d3-a456-426614174000", "o1", "not-a-uuid"},
	},
	"email": {
		valid: []string{"a@b.co", "user.name+tag@example.com", "a@b", "a@1.2", ".a@b.com", "a.@b.com", "a@" + strings.Repeat("a", 63) + ".com",
			"!#$%&'*+/=?^_`{|}~-@x.y"},
		invalid: []string{"", "a", "@b.com", "a@", "a@-b.com", "a@b-.com", "a@b..com", "a b@b.com", "a@b.com ", " a@b.com", "a@b.com\n", "\"a\"@b.com",
			"a@" + strings.Repeat("a", 64) + ".com", "é@b.com", "a@é.com", "a@b.c_m", "a@[1.2.3.4]", "a@@b.com", "a@b.com.", "not-an-email",
			"a@" + strings.Repeat("a.", 130) + "a"},
	},
	"uri": {
		valid: []string{"http://example.com", "https://user:pw@host:8080/p/a/t/h?q=1&r=2#frag", "mailto:a@b.com", "urn:isbn:0451450523", "file:///etc/hosts",
			"ftp://ftp.is.co.za/rfc/rfc1808.txt", "http://[2001:db8::7]/c=GB?objectClass?one", "telnet://192.0.2.16:80/", "tel:+1-816-555-1212",
			"foo://example.com:8042/over/there?name=ferret#nose", "a:", "a://", "http://[::1]", "http://[1:2:3:4:5:6:1.2.3.4]",
			"http://[v1.fe80::a+en1]", "http://a/%41", "data:text/plain;base64,SGVsbG8=", "http://a/" + strings.Repeat("%41", 2000)},
		invalid: []string{"", "//example.com", "/path", "example.com", "1http://a", ":foo", "http://a b", "http://a/%zz", "http://[1:2:3:4:5:6:7]",
			"http://[::1.2.3.256]", "http://[::1", "http://a/?q#f#g", "http://a:80:90", "http://a@b@c", "http://a/[", "http://a/|", "http://é.com",
			" http://example.com", "http://example.com ", "http://example.com\n", "not a uri", "http://a/" + strings.Repeat("a", 9000)},
	},
}

func TestFormats_Table(t *testing.T) {
	for name, c := range formatCases {
		d, ok := FormatDefOf(name)
		require.True(t, ok, name)
		for _, s := range c.valid {
			assert.True(t, d.Valid(s), "%s %q", name, clip40(s))
		}
		for _, s := range c.invalid {
			assert.False(t, d.Valid(s), "%s %q", name, clip40(s))
		}
	}
}

func clip40(s string) string {
	if len(s) > 40 {
		return s[:40] + "..."
	}
	return s
}

// A value over the cap is refused without running the expression, however
// long: the check is a length test first.
func TestFormats_CapComesFirst(t *testing.T) {
	for _, d := range FormatDefs() {
		assert.False(t, d.Valid(strings.Repeat("a", d.Max+1)), d.Name)
		assert.False(t, d.Valid(strings.Repeat("é", d.Max+1)), d.Name)
		assert.False(t, d.Valid(strings.Repeat("a", 1<<20)), d.Name)
		assert.Contains(t, d.CEL("v"), fmt.Sprintf("size(v) <= %d && ", d.Max), d.Name)
	}
}

// The expressions are anchored, explicit ASCII and flag-free (so a JS
// RegExp reads them as RE2 does): no (?i), \d, \w, \s, \p.
func TestFormats_ExpressionsAreDialectFree(t *testing.T) {
	for _, d := range FormatDefs() {
		assert.True(t, strings.HasPrefix(d.Expr, "^") && strings.HasSuffix(d.Expr, "$"), d.Name)
		for _, bad := range []string{`(?`, `\d`, `\w`, `\s`, `\p`, `\P`, `\b`, `\A`, `\z`} {
			if bad == "(?" {
				assert.NotContains(t, strings.ReplaceAll(d.Expr, "(?:", ""), bad, d.Name)
				continue
			}
			assert.NotContains(t, d.Expr, bad, d.Name)
		}
	}
}

// evalrt's formats_table_test.tsv is the table, for the Pike VM's worst-case
// test (evalrt cannot import model).
func TestFormats_EvalrtCopyIsTheTable(t *testing.T) {
	data, err := os.ReadFile("../gen/evalrt/formats_table_test.tsv")
	require.NoError(t, err)
	var want strings.Builder
	for _, d := range FormatDefs() {
		fmt.Fprintf(&want, "%s\t%d\t%s\n", d.Name, d.Max, d.Expr)
	}
	assert.Equal(t, want.String(), string(data))
}

func TestFormats_Messages(t *testing.T) {
	d, _ := FormatDefOf("uuid")
	assert.Equal(t, "it is not a valid uuid (8-4-4-4-12 hexadecimal digits, 36 characters)", d.Message(""))
	assert.Equal(t, "it is not a valid uuid, the format of Customer's identity (8-4-4-4-12 hexadecimal digits, 36 characters)", d.Message("Customer"))
}
