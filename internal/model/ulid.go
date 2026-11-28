package model

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"time"
)

// IDs mints identities for new elements. AssignIDs takes one, so tests can make
// identities deterministic.
type IDs interface {
	NewID() (string, error)
}

// ULIDs mints ULIDs: a 48-bit millisecond timestamp and 80 random bits, in
// Crockford base32 (26 characters). It is about thirty lines, so DomainForge
// carries its own rather than a dependency. Identities need only be unique,
// not monotonic within a millisecond, so oklog/ulid's monotonic entropy is
// not needed.
type ULIDs struct {
	now  func() time.Time
	rand io.Reader
}

// NewULIDs returns a ULID source reading time from now and randomness from r.
func NewULIDs(now func() time.Time, r io.Reader) *ULIDs {
	return &ULIDs{now: now, rand: r}
}

// SystemULIDs mints ULIDs from the wall clock and crypto/rand.
func SystemULIDs() *ULIDs { return NewULIDs(time.Now, rand.Reader) }

// NewID implements IDs.
func (u *ULIDs) NewID() (string, error) {
	var b [16]byte
	var ts [8]byte
	binary.BigEndian.PutUint64(ts[:], uint64(u.now().UnixMilli())) //nolint:gosec // times before 1970 are not a concern
	copy(b[:6], ts[2:])
	if _, err := io.ReadFull(u.rand, b[6:]); err != nil {
		return "", fmt.Errorf("read ulid entropy: %w", err)
	}
	return encodeULID(b), nil
}

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// encodeULID writes 128 bits as 26 base32 digits, the first carrying the
// top 3 bits.
func encodeULID(b [16]byte) string {
	var out [26]byte
	for i := range out {
		v := 0
		for j := range 5 {
			v <<= 1
			bit := i*5 + j - 2 // two leading zero bits pad 128 to 130
			if bit >= 0 && b[bit/8]&(0x80>>(bit%8)) != 0 {
				v |= 1
			}
		}
		out[i] = crockford[v]
	}
	return string(out[:])
}

// IsULID reports whether s is a canonical (upper-case) ULID.
func IsULID(s string) bool {
	if len(s) != 26 || s[0] > '7' {
		return false
	}
	for i := range len(s) {
		if !containsByte(crockford, s[i]) {
			return false
		}
	}
	return true
}

func containsByte(s string, c byte) bool {
	for i := range len(s) {
		if s[i] == c {
			return true
		}
	}
	return false
}
