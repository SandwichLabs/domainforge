package tlacheck

import "math/bits"

// Fingerprints: a 64-bit hash of a value's canonical form (sets
// normalised, functions in their one form), so equal values and equal
// states have one fingerprint. The seen-set of the search keys on them, as
// TLC's does; at the state counts of the subset (millions) the chance of a
// collision is below 10^-6.

const (
	fpPrime1 = 0x9E3779B185EBCA87
	fpPrime2 = 0xC2B2AE3D27D4EB4F
	fpSeed   = 0x27D4EB2F165667C5
)

type fpHash struct{ h uint64 }

func (f *fpHash) word(x uint64) {
	f.h ^= bits.RotateLeft64(x*fpPrime2, 31) * fpPrime1
	f.h = bits.RotateLeft64(f.h, 27)*fpPrime1 + 0x85EBCA77C2B2AE63
}

func (f *fpHash) str(s string) {
	f.word(uint64(len(s)))
	for len(s) >= 8 {
		f.word(uint64(s[0]) | uint64(s[1])<<8 | uint64(s[2])<<16 | uint64(s[3])<<24 |
			uint64(s[4])<<32 | uint64(s[5])<<40 | uint64(s[6])<<48 | uint64(s[7])<<56)
		s = s[8:]
	}
	var w uint64
	for i := 0; i < len(s); i++ {
		w |= uint64(s[i]) << (8 * i)
	}
	f.word(w)
}

func (f *fpHash) sum() uint64 {
	h := f.h
	h ^= h >> 33
	h *= 0xFF51AFD7ED558CCD
	h ^= h >> 33
	h *= 0xC4CEB9FE1A85EC53
	h ^= h >> 33
	return h
}

func (f *fpHash) value(v Value) {
	switch v := v.(type) {
	case Bool:
		if v {
			f.word(0x11)
		} else {
			f.word(0x10)
		}
	case Int:
		f.word(0x20)
		f.word(uint64(v))
	case Str:
		f.word(0x30)
		f.str(string(v))
	case Model:
		f.word(0x40)
		f.str(string(v))
	case Tuple:
		f.word(0x50)
		f.word(uint64(len(v)))
		for _, e := range v {
			f.value(e)
		}
	case *Record:
		f.word(0x60)
		f.word(uint64(len(v.Names)))
		for i, n := range v.Names {
			f.str(n)
			f.value(v.Vals[i])
		}
	case *Fcn:
		f.word(0x70)
		f.word(uint64(len(v.Dom)))
		for i, d := range v.Dom {
			f.value(d)
			f.value(v.Vals[i])
		}
	case *opValue:
		throw(CodeEval, "an operator as a state's value")
	default:
		es := normal(v)
		f.word(0x80)
		f.word(uint64(len(es)))
		for _, e := range es {
			f.value(e)
		}
	}
}

// fingerprint is a state's: its variables' values in order.
func fingerprint(vals []Value) uint64 {
	f := fpHash{h: fpSeed}
	for _, v := range vals {
		f.value(v)
	}
	return f.sum()
}

// sizeOf estimates the bytes a value takes in memory, for the memory cap.
func sizeOf(v Value) int64 {
	switch v := v.(type) {
	case Bool, Int:
		return 16
	case Str:
		return 32 + int64(len(v))
	case Model:
		return 32 + int64(len(v))
	case Tuple:
		n := int64(24)
		for _, e := range v {
			n += sizeOf(e)
		}
		return n
	case *Record:
		n := int64(64)
		for i, s := range v.Names {
			n += 16 + int64(len(s)) + sizeOf(v.Vals[i])
		}
		return n
	case *Fcn:
		n := int64(64)
		for i, d := range v.Dom {
			n += sizeOf(d) + sizeOf(v.Vals[i])
		}
		return n
	}
	if s, ok := v.(setValue); ok && s.finite() {
		n := int64(48)
		for _, e := range s.normal() {
			n += sizeOf(e)
		}
		return n
	}
	return 64
}
