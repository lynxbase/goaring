// SPDX-License-Identifier: Apache-2.0

package goaring64

import (
	"iter"
	"slices"

	"github.com/lynxbase/goaring"
)

// All returns an iterator over the values in increasing order. b must not be written to
// during the loop.
func (b *Bitmap) All() iter.Seq[uint64] {
	return func(yield func(uint64) bool) {
		for i, p := range b.parts {
			key := b.keys[i]
			for low := range p.All() {
				if !yield(join(key, low)) {
					return
				}
			}
		}
	}
}

// Backward returns an iterator over the values in decreasing order. b must not be written
// to during the loop.
func (b *Bitmap) Backward() iter.Seq[uint64] {
	return func(yield func(uint64) bool) {
		for i, p := range slices.Backward(b.parts) {
			key := b.keys[i]
			for low := range p.Backward() {
				if !yield(join(key, low)) {
					return
				}
			}
		}
	}
}

// Spans returns an iterator over the values as spans, in increasing order. Each pair
// first, last stands for the values from first to last, both included. No two spans
// touch. b must not be written to during the loop.
func (b *Bitmap) Spans() iter.Seq2[uint64, uint64] {
	return func(yield func(uint64, uint64) bool) {
		// A span can go on from one part to the next, so each is held back until the
		// next one is known not to touch it.
		var first, last uint64
		held := false
		for i, p := range b.parts {
			key := b.keys[i]
			for lo, hi := range p.Ranges() {
				f, l := join(key, uint32(lo)), join(key, uint32(hi-1))
				if held && f == last+1 {
					last = l
					continue
				}
				if held && !yield(first, last) {
					return
				}
				first, last, held = f, l, true
			}
		}
		if held {
			yield(first, last)
		}
	}
}

// Cursor reads the values of a Bitmap in increasing order. Unlike the iterator from All
// it can skip ahead, read in batches, and tell the position of a value.
//
// Copying a Cursor makes a second one at the same place. The Bitmap must not be written
// to while a Cursor is reading it.
type Cursor struct {
	keys  []uint32 // of the Bitmap
	parts []*goaring.Bitmap
	i     int            // the current part, or the number of parts at the end
	c     goaring.Cursor // in that part

	// Pos counts from the last place it was asked about.
	before   uint64 // values in the parts before part beforeAt
	beforeAt int
}

// Cursor returns a Cursor that starts at the smallest value.
func (b *Bitmap) Cursor() Cursor {
	c := Cursor{keys: b.keys, parts: b.parts}
	c.open(0)
	return c
}

// open moves to the start of part i.
func (c *Cursor) open(i int) {
	if c.i = i; i < len(c.parts) {
		c.c = c.parts[i].Cursor()
	}
}

// Next returns the next value and moves past it. It returns false at the end.
func (c *Cursor) Next() (uint64, bool) {
	for c.i < len(c.parts) {
		if low, ok := c.c.Next(); ok {
			return join(c.keys[c.i], low), true
		}
		c.open(c.i + 1)
	}
	return 0, false
}

// Fill writes the next values to buf, moves past them and returns how many there were. It
// fills buf unless it reaches the end, so with room in buf a result of 0 means there are
// no more. It suits work that is done a batch at a time.
func (c *Cursor) Fill(buf []uint64) int {
	var lows [256]uint32
	n := 0
	for n < len(buf) && c.i < len(c.parts) {
		k := c.c.Fill(lows[:min(len(lows), len(buf)-n)])
		if k == 0 {
			c.open(c.i + 1)
			continue
		}
		base := join(c.keys[c.i], 0)
		out := buf[n : n+k]
		for i, low := range lows[:k] {
			out[i] = base | uint64(low)
		}
		n += k
	}
	return n
}

// Seek moves forward to the first value that is at least v, so that Next returns it. It
// does nothing if the next value already is.
func (c *Cursor) Seek(v uint64) {
	key, low := split(v)
	if c.i >= len(c.keys) || key < c.keys[c.i] {
		return
	}
	if c.keys[c.i] != key {
		c.open(seek(c.keys, c.i+1, key))
		if c.i >= len(c.keys) || c.keys[c.i] != key {
			return
		}
	}
	c.c.Seek(low)
}

// Pos returns the number of values before the next one, which is the position of the
// next value, or the number of values at the end.
func (c *Cursor) Pos() uint64 {
	for ; c.beforeAt < c.i; c.beforeAt++ {
		c.before += c.parts[c.beforeAt].Count()
	}
	if c.i == len(c.parts) {
		return c.before
	}
	return c.before + c.c.Pos()
}
