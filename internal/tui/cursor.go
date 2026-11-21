//go:build !js

package tui

import "slices"

// cursor is a list cursor anchored by identity: row is where it is drawn,
// key the element it is on, kept across reloads so other elements
// appearing or a rename never move it. A selection key matches by URI
// fragment, then by name (find); any other by equality. The zero key never
// matches (nothing is under the cursor).
type cursor[K comparable] struct {
	row int
	key K
}

// sync clamps the row to keys and records the key under it: the zero key
// when there are none.
func (c *cursor[K]) sync(keys []K) {
	c.row = moveRow(c.row, 0, len(keys))
	var zero K
	c.key = zero
	if len(keys) > 0 {
		c.key = keys[c.row]
	}
}

// restore puts the row back on the key when keys still lists it, then
// syncs (with no keys the key is cleared).
func (c *cursor[K]) restore(keys []K) {
	c.find(keys)
	c.sync(keys)
}

// reanchor is restore for a list that may be empty for a while (a filter,
// a machine with no states yet): with no keys the key is kept, so the
// cursor finds its element again when it comes back.
func (c *cursor[K]) reanchor(keys []K) {
	c.find(keys)
	c.row = moveRow(c.row, 0, len(keys))
	if len(keys) > 0 {
		c.key = keys[c.row]
	}
}

// find moves the row onto the key, when keys lists it.
func (c *cursor[K]) find(keys []K) {
	var zero K
	if c.key == zero {
		return
	}
	if i := indexKey(keys, c.key); i >= 0 {
		c.row = i
	}
}

// indexKey is where k is in keys, or -1: a selection by identity, then
// name.
func indexKey[K comparable](keys []K, k K) int {
	if xs, ok := any(keys).([]selection); ok {
		s, _ := any(k).(selection) // K is selection here
		return find(xs, s)
	}
	return slices.Index(keys, k)
}
