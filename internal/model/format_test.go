package model

import (
	"fmt"
	"math/rand/v2"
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
	"date": {
		valid:   []string{"2024-01-15", "2024-02-29", "2000-02-29", "1900-03-01", "0001-01-01", "9999-12-31", "2023-04-30", "2024-12-31"},
		invalid: []string{"2024-02-30", "2023-02-29", "1900-02-29", "2024-04-31", "2024-13-01", "2024-00-10", "2024-01-00", "0000-01-01", "24-01-15", "2024-1-5", "20240115", "2024-01-15 ", " 2024-01-15", "2024-01-15\n", "2024-01-15T00:00:00Z", "２０２４-01-15", ""},
	},
	"date-time": {
		valid:   []string{"2024-01-15T10:30:00Z", "2024-01-15T10:30:00.5Z", "2024-01-15T10:30:00+05:30", "2024-01-15T10:30:00-08:00", "2024-02-29T23:59:59.999999999Z", "2024-01-15T00:00:00-00:00"},
		invalid: []string{"2024-01-15", "2024-01-15T10:30:00", "2024-01-15 10:30:00Z", "2024-01-15t10:30:00Z", "2024-01-15T10:30:00z", "2024-02-30T10:30:00Z", "2024-01-15T24:00:00Z", "2024-12-31T23:59:60Z", "2024-01-15T10:30Z", "2024-01-15T10:30:00.Z", "2024-01-15T10:30:00+0530", "2024-01-15T10:30:00+24:00", "2024-01-15T1:30:00Z", "0000-01-01T00:00:00Z", "2024-01-15T10:30:00Z\n", "2024-01-15T10:30:00." + strings.Repeat("1", 44) + "Z"},
	},
	"time": {
		valid:   []string{"10:30:00Z", "10:30:00.123+01:00", "00:00:00-00:00", "23:59:59Z"},
		invalid: []string{"10:30:00", "10:30Z", "24:00:00Z", "23:59:60Z", "10:30:00z", "10:30:00+25:00", "10:30:00 Z", "1:30:00Z", "10:30:00.Z"},
	},
	"ipv4": {
		valid:   []string{"0.0.0.0", "127.0.0.1", "255.255.255.255", "192.168.1.10", "10.0.0.9"},
		invalid: []string{"256.1.1.1", "01.2.3.4", "1.2.3", "1.2.3.4.5", "1.2.3.04", "1.2.3.4 ", "a.b.c.d", "1..2.3", "-1.2.3.4", "1.2.3.4/24", "00.0.0.0", "1.2.3.256"},
	},
	"ipv6": {
		valid:   []string{"::", "::1", "1::", "2001:db8::1", "2001:0db8:0000:0000:0000:0000:0000:0001", "::ffff:192.168.1.1", "64:ff9b::192.0.2.33", "1:2:3:4:5:6:7:8", "1:2:3:4:5:6:1.2.3.4", "fe80::1", "ABCD:ef01::"},
		invalid: []string{"1:2:3:4:5:6:7", "1:2:3:4:5:6:7:8:9", "12345::1", "::g", ":1", "1:", "1::2::3", "fe80::1%eth0", "::1.2.3", "::01.2.3.4", "[::1]", "1:2:3:4:5:6:7:8::", ":::", "1.2.3.4", ""},
	},
	"hostname": {
		valid:   []string{"localhost", "example.com", "a-b.example.co.uk", "xn--bcher-kva.example", "1.2.3.4", "a", "EXAMPLE.COM", strings.Repeat("a", 63) + ".com"},
		invalid: []string{"", "example.com.", "-a.com", "a-.com", "a_b.com", "a..com", ".com", "a b.com", "exämple.com", strings.Repeat("a", 64) + ".com", "example.com\n", "a.com:80", strings.Repeat("a.", 127) + "a"},
	},
	"uri-reference": {
		valid:   []string{"", "/a/b", "//example.com/a", "a/b", "../x?y#z", "#frag", "?q=1", "https://example.com/a?b#c", "mailto:a@b.c", "a@b.c", "./a:b", "/a:b", "a:b", "//[::1]:80/x", "%41", "urn:isbn:0451450523", "//", "x#"},
		invalid: []string{"a b", "1a:b", ":a", "a%zz", "a b:c", "//[::1", "#a#b", "?a b", "ä", " ", "https://example.com/a b", "\n", "a\\b", "1:b", "//host:port/x y", "a" + strings.Repeat("b", 8192)},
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

// formatWider lists only pairs that hold: every value the narrower accepts
// passes the wider, over the table's valid values and random strings of the
// narrower's alphabet. (The checks are not symmetric: the table is the claim.)
func TestFormats_WiderHoldsEveryNarrowerValue(t *testing.T) {
	alpha := map[string]string{
		"uuid": "0123456789abcdefABCDEF-", "date": "0123456789-", "ipv4": "0123456789.",
		"hostname": "aZ09-.", "uri": "aZ09+.-:/?#[]@!$&'()*+,;=%~_",
	}
	rnd := rand.New(rand.NewPCG(134, 6))
	for narrow, wides := range formatWider {
		dn, ok := FormatDefOf(narrow)
		require.True(t, ok, narrow)
		corpus := append([]string(nil), formatCases[narrow].valid...)
		for range 20000 {
			var b strings.Builder
			for range rnd.IntN(40) {
				b.WriteByte(alpha[narrow][rnd.IntN(len(alpha[narrow]))])
			}
			corpus = append(corpus, b.String())
		}
		valid := 0
		for _, s := range corpus {
			if !dn.Valid(s) {
				continue
			}
			valid++
			for _, w := range wides {
				dw, ok := FormatDefOf(w)
				require.True(t, ok, w)
				assert.True(t, dw.Valid(s), "%s %q is not a %s", narrow, clip40(s), w)
			}
		}
		assert.Positive(t, valid, narrow)
	}
	// and a pair outside the table is a real difference
	assert.False(t, FormatImplies("email", "uri-reference"))
	uri, _ := FormatDefOf("uri-reference")
	assert.False(t, uri.Valid("a{b@c"))
	assert.True(t, FormatImplies("uri", "uri-reference"))
}

func TestFormats_OwnFormatsDropImplied(t *testing.T) {
	names := func(f *Field) []string {
		var out []string
		for _, d := range OwnFormats(f) {
			out = append(out, d.Name)
		}
		return out
	}
	assert.Equal(t, []string{"uri"}, names(&Field{Name: "u", Type: "uri", Format: "uri-reference"}))
	assert.Equal(t, []string{"uuid"}, names(&Field{Name: "u", Type: "uuid", Format: "hostname"}))
	assert.Equal(t, []string{"uuid"}, names(&Field{Name: "u", Type: "uuid", Format: "uuid"}))
	assert.Equal(t, []string{"uuid", "email"}, names(&Field{Name: "u", Type: "uuid", Format: "email"}))
	assert.Equal(t, []string{"email", "uri-reference"}, names(&Field{Name: "u", Type: "email", Format: "uri-reference"}))
	assert.Equal(t, []string{"date-time"}, names(&Field{Name: "u", Type: "string", Format: "date-time"}))
	assert.Empty(t, names(&Field{Name: "u", Type: "string", Format: "iri"}))
}
