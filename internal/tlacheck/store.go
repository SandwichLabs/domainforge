package tlacheck

import (
	"bytes"
	"encoding/binary"
	"math/bits"
	"slices"
	"unsafe"
)

// The states found are stored compactly (issue #50, phase 2): each state
// is one canonical byte encoding of its variables' values, kept in a
// chunked arena, with its parent and action; the seen-set is an
// open-addressing table from a 64-bit fingerprint of those bytes to the
// state's id. A fingerprint match is confirmed by comparing the bytes, so
// unlike TLC's fingerprint set no collision can merge two distinct states
// (docs/tla-checking.md, The Go checker: Fingerprints). Values are decoded
// from the bytes only to expand a state, evaluate liveness or print a
// trace, so memory is bytes per state, not a tree of Go values the garbage
// collector walks.
//
// The encoding (canonical: equal values have equal bytes, as sets are
// normalised and functions have one form, and distinct values distinct
// bytes):
//
//	FALSE 0x00 | TRUE 0x01 | integer 0x02 zigzag-uvarint
//	string 0x03 ref | model value 0x04 ref
//	sequence 0x05 n elem... | record 0x06 n ref... value...
//	function 0x07 n dom... value... | set 0x08 n elem...
//
// where ref is uvarint(k): k > 0 is the run's interned string k-1, k = 0 is
// followed by the string itself (uvarint length, bytes). A state is its
// variables' values in order.

const (
	encFalse byte = iota
	encTrue
	encInt
	encStr
	encModel
	encTuple
	encRecord
	encFcn
	encSet
)

// strTable interns the strings a run's states may hold (every string and
// identifier the modules spell, and the .cfg's model values), built before
// the search and read-only during it, so workers share it.
type strTable struct {
	ids  map[string]uint32
	strs []string
	vals []Value // the Str of each, boxed once
	mods []Value // the Model of each
}

func newStrTable(strs []string) *strTable {
	t := &strTable{ids: make(map[string]uint32, len(strs))}
	for _, s := range strs {
		if _, ok := t.ids[s]; ok {
			continue
		}
		t.ids[s] = uint32(len(t.strs))
		t.strs = append(t.strs, s)
		t.vals = append(t.vals, Str(s))
		t.mods = append(t.mods, Model(s))
	}
	return t
}

// encoder writes canonical encodings into a reused buffer.
type encoder struct {
	strs *strTable
	buf  []byte
	memo [256]strMemo // strings' ids, by where their bytes are
}

// strMemo remembers a string's id by its bytes' address: the strings a
// state holds share the table's and the modules' bytes, so most refs hit
// without hashing the string. It holds the string, so its bytes stay
// alive and the address cannot be reused for another.
type strMemo struct {
	s  string
	id uint32
}

func (e *encoder) uvarint(x uint64) { e.buf = binary.AppendUvarint(e.buf, x) }

func (e *encoder) ref(s string) {
	if e.strs != nil && len(s) > 0 {
		p := unsafe.StringData(s)
		slot := &e.memo[(uintptr(unsafe.Pointer(p))>>3)&255]
		if len(slot.s) == len(s) && unsafe.StringData(slot.s) == p {
			e.uvarint(uint64(slot.id) + 1)
			return
		}
		if id, ok := e.strs.ids[s]; ok {
			*slot = strMemo{s: s, id: id}
			e.uvarint(uint64(id) + 1)
			return
		}
	} else if e.strs != nil {
		if id, ok := e.strs.ids[s]; ok {
			e.uvarint(uint64(id) + 1)
			return
		}
	}
	e.uvarint(0)
	e.uvarint(uint64(len(s)))
	e.buf = append(e.buf, s...)
}

// state encodes a state's values into the buffer, replacing what it held.
func (e *encoder) state(vals []Value) []byte {
	e.buf = e.buf[:0]
	for _, v := range vals {
		e.value(v)
	}
	return e.buf
}

// successor encodes a successor of the state cur (encoded as curEnc,
// segs its variables' offsets): a variable whose value is cur's very value
// takes cur's bytes.
func (e *encoder) successor(next, cur []Value, curEnc []byte, segs []int) []byte {
	e.buf = e.buf[:0]
	for i, v := range next {
		if sameValue(v, cur[i]) {
			e.buf = append(e.buf, curEnc[segs[i]:segs[i+1]]...)
			continue
		}
		e.value(v)
	}
	return e.buf
}

// sameValue reports whether a and b are one value in memory (or equal
// scalars), cheaply: false says nothing.
func sameValue(a, b Value) bool {
	switch x := a.(type) {
	case Bool:
		y, ok := b.(Bool)
		return ok && x == y
	case Int:
		y, ok := b.(Int)
		return ok && x == y
	case Str:
		y, ok := b.(Str)
		return ok && x == y
	case Model:
		y, ok := b.(Model)
		return ok && x == y
	case Tuple:
		y, ok := b.(Tuple)
		return ok && len(x) == len(y) && (len(x) == 0 || &x[0] == &y[0])
	case *Record:
		y, ok := b.(*Record)
		return ok && x == y
	case *Fcn:
		y, ok := b.(*Fcn)
		return ok && x == y
	case *SetVal:
		y, ok := b.(*SetVal)
		return ok && x == y
	}
	return false
}

func (e *encoder) value(v Value) {
	switch v := v.(type) {
	case Bool:
		if v {
			e.buf = append(e.buf, encTrue)
		} else {
			e.buf = append(e.buf, encFalse)
		}
	case Int:
		e.buf = append(e.buf, encInt)
		e.buf = binary.AppendVarint(e.buf, int64(v))
	case Str:
		e.buf = append(e.buf, encStr)
		e.ref(string(v))
	case Model:
		e.buf = append(e.buf, encModel)
		e.ref(string(v))
	case Tuple:
		e.buf = append(e.buf, encTuple)
		e.uvarint(uint64(len(v)))
		for _, x := range v {
			e.value(x)
		}
	case *Record:
		e.buf = append(e.buf, encRecord)
		e.uvarint(uint64(len(v.Names)))
		for _, n := range v.Names {
			e.ref(n)
		}
		for _, x := range v.Vals {
			e.value(x)
		}
	case *Fcn:
		e.buf = append(e.buf, encFcn)
		e.uvarint(uint64(len(v.Dom)))
		for _, d := range v.Dom {
			e.value(d)
		}
		for _, x := range v.Vals {
			e.value(x)
		}
	case *opValue, *letSlot:
		throw(CodeEval, "an operator as a state's value")
	default:
		es := normal(v)
		e.buf = append(e.buf, encSet)
		e.uvarint(uint64(len(es)))
		for _, x := range es {
			e.value(x)
		}
	}
}

// hashBytes is the 64-bit fingerprint of an encoding.
func hashBytes(b []byte) uint64 {
	h := uint64(fpSeed) ^ uint64(len(b))*fpPrime1
	for len(b) >= 8 {
		w := binary.LittleEndian.Uint64(b)
		h ^= bits.RotateLeft64(w*fpPrime2, 31) * fpPrime1
		h = bits.RotateLeft64(h, 27)*fpPrime1 + 0x85EBCA77C2B2AE63
		b = b[8:]
	}
	if len(b) > 0 {
		var w uint64
		for i, c := range b {
			w |= uint64(c) << (8 * i)
		}
		h ^= bits.RotateLeft64(w*fpPrime2, 31) * fpPrime1
		h = bits.RotateLeft64(h, 27)*fpPrime1 + 0x85EBCA77C2B2AE63
	}
	h ^= h >> 33
	h *= 0xFF51AFD7ED558CCD
	h ^= h >> 33
	h *= 0xC4CEB9FE1A85EC53
	h ^= h >> 33
	return h
}

// decoder rebuilds values from encodings. Each worker has its own: it
// caches record shapes and function domains by their bytes, so a decoded
// record shares its names with every other of its shape.
type decoder struct {
	strs   *strTable
	shapes map[string][]string
	doms   map[string][]Value
}

func newDecoder(strs *strTable) *decoder {
	return &decoder{strs: strs, shapes: map[string][]string{}, doms: map[string][]Value{}}
}

// state decodes a state's values into dst (reused when it has room).
func (d *decoder) state(b []byte, dst []Value) []Value {
	dst, _ = d.stateSegs(b, dst, nil)
	return dst
}

// stateSegs is state, and where each variable's bytes start in b (with
// len(b) last), so a successor can reuse the bytes of what it leaves
// unchanged.
func (d *decoder) stateSegs(b []byte, dst []Value, segs []int) ([]Value, []int) {
	dst, segs = dst[:0], segs[:0]
	all := len(b)
	for len(b) > 0 {
		segs = append(segs, all-len(b))
		var v Value
		v, b = d.value(b)
		dst = append(dst, v)
	}
	return dst, append(segs, all)
}

func uvarint(b []byte) (uint64, []byte) {
	x, n := binary.Uvarint(b)
	if n <= 0 {
		panic("tlacheck: a corrupt state encoding")
	}
	return x, b[n:]
}

func (d *decoder) str(b []byte) (string, Value, []byte) {
	k, b := uvarint(b)
	if k > 0 {
		return d.strs.strs[k-1], d.strs.vals[k-1], b
	}
	n, b := uvarint(b)
	s := string(b[:n])
	return s, nil, b[n:]
}

func (d *decoder) value(b []byte) (Value, []byte) {
	tag := b[0]
	b = b[1:]
	switch tag {
	case encFalse:
		return Bool(false), b
	case encTrue:
		return Bool(true), b
	case encInt:
		x, n := binary.Varint(b)
		if n <= 0 {
			panic("tlacheck: a corrupt state encoding")
		}
		return Int(x), b[n:]
	case encStr:
		s, v, rest := d.str(b)
		if v == nil {
			v = Str(s)
		}
		return v, rest
	case encModel:
		k, rest := uvarint(b)
		if k > 0 {
			return d.strs.mods[k-1], rest
		}
		s, _, rest := d.str(b)
		return Model(s), rest
	case encTuple:
		n, rest := uvarint(b)
		t := make(Tuple, n)
		for i := range t {
			t[i], rest = d.value(rest)
		}
		return t, rest
	case encRecord:
		n, rest := uvarint(b)
		start := rest
		for range n {
			_, _, rest = d.str(rest)
		}
		key := start[:len(start)-len(rest)]
		names, ok := d.shapes[string(key)]
		if !ok {
			names = make([]string, n)
			r := start
			for i := range names {
				names[i], _, r = d.str(r)
			}
			if len(d.shapes) < 1<<16 {
				d.shapes[string(key)] = names
			}
		}
		vals := make([]Value, n)
		for i := range vals {
			vals[i], rest = d.value(rest)
		}
		return &Record{Names: names, Vals: vals}, rest
	case encFcn:
		n, rest := uvarint(b)
		start := rest
		dom := make([]Value, n)
		for i := range dom {
			dom[i], rest = d.value(rest)
		}
		key := start[:len(start)-len(rest)]
		if shared, ok := d.doms[string(key)]; ok {
			dom = shared
		} else if len(d.doms) < 1<<16 {
			d.doms[string(key)] = dom
		}
		vals := make([]Value, n)
		for i := range vals {
			vals[i], rest = d.value(rest)
		}
		return &Fcn{Dom: dom, Vals: vals}, rest
	case encSet:
		n, rest := uvarint(b)
		es := make([]Value, n)
		for i := range es {
			es[i], rest = d.value(rest)
		}
		return &SetVal{elems: es}, rest
	}
	panic("tlacheck: a corrupt state encoding")
}

// arenaChunk is the size of the arena's chunks: a state's encoding is
// never split, and one larger than a chunk gets a chunk of its own.
const arenaChunk = 1 << 20

// store holds the states found, by id (0, 1, ...): their encodings, their
// parents and the actions that reached them, and the table that finds a
// state by its encoding.
type store struct {
	chunks [][]byte
	loc    []uint64 // chunk<<32 | offset of the state's length-prefixed encoding
	parent []int32
	via    []int16

	slots []slot // open addressing, linear probing; len a power of two
	used  int
	bytes int64 // the arena's bytes allocated
}

type slot struct {
	fp uint64
	id uint32 // id+1; 0 is an empty slot
}

func newStore() *store {
	return &store{slots: make([]slot, 1<<10)}
}

func (s *store) len() int { return len(s.loc) }

// enc is state id's encoding.
func (s *store) enc(id int32) []byte {
	l := s.loc[id]
	c := s.chunks[l>>32]
	b := c[uint32(l):]
	n, k := binary.Uvarint(b)
	return b[k : k+int(n)]
}

// find returns the id of the state with this encoding, or -1.
func (s *store) find(fp uint64, b []byte) int32 {
	mask := uint64(len(s.slots) - 1)
	for i := fp & mask; ; i = (i + 1) & mask {
		sl := s.slots[i]
		if sl.id == 0 {
			return -1
		}
		if sl.fp == fp && bytes.Equal(s.enc(int32(sl.id-1)), b) {
			return int32(sl.id - 1)
		}
	}
}

// add stores a state not in the table and returns its id.
func (s *store) add(fp uint64, b []byte, parent int32, via int16) int32 {
	need := binary.MaxVarintLen64 + len(b)
	if len(s.chunks) == 0 || cap(s.chunks[len(s.chunks)-1])-len(s.chunks[len(s.chunks)-1]) < need {
		s.chunks = append(s.chunks, make([]byte, 0, max(arenaChunk, need)))
		s.bytes += int64(max(arenaChunk, need))
	}
	ci := len(s.chunks) - 1
	c := s.chunks[ci]
	off := len(c)
	c = binary.AppendUvarint(c, uint64(len(b)))
	c = append(c, b...)
	s.chunks[ci] = c
	id := int32(len(s.loc))
	s.loc = append(s.loc, uint64(ci)<<32|uint64(off))
	s.parent = append(s.parent, parent)
	s.via = append(s.via, via)
	if (s.used+1)*4 > len(s.slots)*3 {
		s.grow()
	}
	s.put(fp, id)
	return id
}

func (s *store) put(fp uint64, id int32) {
	mask := uint64(len(s.slots) - 1)
	i := fp & mask
	for s.slots[i].id != 0 {
		i = (i + 1) & mask
	}
	s.slots[i] = slot{fp: fp, id: uint32(id) + 1}
	s.used++
}

func (s *store) grow() {
	old := s.slots
	s.slots = make([]slot, 2*len(old))
	s.used = 0
	for _, sl := range old {
		if sl.id != 0 {
			s.put(sl.fp, int32(sl.id-1))
		}
	}
}

// memory is the bytes the store takes, as counted for the memory cap.
func (s *store) memory() int64 {
	return s.bytes + int64(cap(s.slots))*16 + int64(cap(s.loc))*8 + int64(cap(s.parent))*4 + int64(cap(s.via))*2
}

// sameEncoding reports whether two states' values are equal, by bytes.
func sameEncoding(a, b []byte) bool { return slices.Equal(a, b) }
