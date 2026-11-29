package model

import (
	"testing"

	"github.com/SandwichLabs/domainforge/internal/textsafe/textsafetest"
)

// FuzzDescribeValue: a payload string a type mismatch repeats is printable
// UTF-8 within its cap, however hostile (it used to be cut at byte 40,
// mid-rune).
func FuzzDescribeValue(f *testing.F) {
	for _, s := range textsafetest.Seeds() {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		out := describeValue(s)
		textsafetest.CheckEcho(t, s, out[len("the string "):], 4*40+5)
	})
}

// FuzzEnumWhat: a field name an enum message repeats is escaped and capped.
func FuzzEnumWhat(f *testing.F) {
	for _, s := range textsafetest.Seeds() {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		textsafetest.CheckEcho(t, s, enumWhat(s)[len("the enum of "):], 4*maxEnumFieldEcho+5)
	})
}
