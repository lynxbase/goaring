// SPDX-License-Identifier: Apache-2.0

package goaring64

import (
	"slices"
	"sync"

	"github.com/lynxbase/goaring"
)

// result is a set being written, with increasing keys. It becomes the value of dst, or
// a new Bitmap if dst is nil, only at the end, so dst can be an operand until then.
type result struct {
	dst   *Bitmap
	keys  []uint32
	parts []*goaring.Bitmap
	spare []*goaring.Bitmap
	room  *room // where keys and parts are from, if dst still has its own

	opened bool // some part may read bytes that it was opened on
}

// room is a list of keys and parts to write to while those of dst are in use.
type room struct {
	keys  []uint32
	parts []*goaring.Bitmap
}

var rooms = sync.Pool{New: func() any { return new(room) }}

// begin starts a result for dst, which may be nil. inUse says that the values of dst are
// still needed.
func begin(dst *Bitmap, inUse bool) result {
	r := result{dst: dst}
	if dst == nil {
		return r
	}
	r.spare, r.opened = dst.spare, dst.opened
	if inUse {
		r.room = rooms.Get().(*room)
		r.keys, r.parts = r.room.keys[:0], r.room.parts[:0]
		return r
	}
	r.retire(dst.parts)
	r.keys, r.parts, r.opened = dst.keys[:0], dst.parts[:0], false
	return r
}

// reserve makes room for n parts in a new Bitmap. Others keep what room they get.
func (r *result) reserve(n int) {
	if r.dst == nil {
		r.keys, r.parts = make([]uint32, 0, n), make([]*goaring.Bitmap, 0, n)
	}
}

// retire makes parts that are no longer in use spare, and clears the list of them. take
// gives them in the order they had, because results often resemble the ones before.
func (r *result) retire(parts []*goaring.Bitmap) {
	r.letGo(parts...)
	at := len(r.spare)
	r.spare = append(r.spare, parts...)
	slices.Reverse(r.spare[at:])
	clear(parts)
}

// letGo empties parts that are about to be spare if they may be opened on bytes, which
// they would keep in memory.
func (r *result) letGo(parts ...*goaring.Bitmap) {
	if r.opened {
		for _, p := range parts {
			goaring.OrAll(p) // of no sets, so p is empty
		}
	}
}

// take returns a Bitmap to write a part to. It is nil, for a new one, if none is spare.
func (r *result) take() *goaring.Bitmap {
	n := len(r.spare)
	if n == 0 {
		return nil
	}
	p := r.spare[n-1]
	r.spare[n-1] = nil
	r.spare = r.spare[:n-1]
	return p
}

// add adds a part that was written to what take returned. It may be empty.
func (r *result) add(key uint32, p *goaring.Bitmap) {
	if !p.IsEmpty() {
		r.keep(key, p)
	} else if r.dst != nil {
		r.letGo(p)
		r.spare = append(r.spare, p)
	}
}

// keep adds a part that either is new or was a part of dst with the same key. finish
// looks after those of dst that are not kept, so they must not go to add.
func (r *result) keep(key uint32, p *goaring.Bitmap) {
	if !p.IsEmpty() {
		r.keys = append(r.keys, key)
		r.parts = append(r.parts, p)
	}
}

// copy adds a copy of a part of an operand.
func (r *result) copy(key uint32, p *goaring.Bitmap) { r.add(key, goaring.OrAll(r.take(), p)) }

// finish returns the Bitmap with the result.
func (r *result) finish() *Bitmap {
	b := r.dst
	if b == nil {
		return &Bitmap{keys: r.keys, parts: r.parts}
	}
	if r.room != nil {
		// Parts of dst that were not written in place are free now.
		j := 0
		dropped := b.parts[:0]
		for i, key := range b.keys {
			for j < len(r.keys) && r.keys[j] < key {
				j++
			}
			if p := b.parts[i]; j == len(r.keys) || r.parts[j] != p {
				dropped = append(dropped, p)
			}
		}
		r.retire(dropped)
		clear(b.parts)
		r.room.keys, r.room.parts = b.keys, b.parts
		rooms.Put(r.room)
	}
	b.keys, b.parts, b.spare, b.opened = r.keys, r.parts, r.spare, r.opened
	return b
}

// abandon gives dst back its spare memory. Its values are as they were if they were in
// use, and gone if not.
func (r *result) abandon() {
	if r.dst == nil {
		return
	}
	r.retire(r.parts)
	r.dst.spare = r.spare
	if r.room != nil {
		r.room.keys, r.room.parts = r.keys, r.parts
		rooms.Put(r.room)
		return
	}
	r.dst.keys, r.dst.parts = r.keys[:0], r.parts[:0]
}
