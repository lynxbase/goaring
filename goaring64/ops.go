// SPDX-License-Identifier: Apache-2.0

package goaring64

import (
	"cmp"
	"slices"

	"github.com/lynxbase/goaring"
)

// And returns the values in both a and b. It writes them to dst, which can be a or b, or
// to a new Bitmap if dst is nil. The other operations do the same.
func And(dst, a, b *Bitmap) *Bitmap { return apply(goaring.And, false, false, dst, a, b) }

// Or returns the values in a or b.
func Or(dst, a, b *Bitmap) *Bitmap { return apply(goaring.Or, true, true, dst, a, b) }

// Xor returns the values in exactly one of a and b.
func Xor(dst, a, b *Bitmap) *Bitmap { return apply(goaring.Xor, true, true, dst, a, b) }

// AndNot returns the values in a and not in b.
func AndNot(dst, a, b *Bitmap) *Bitmap { return apply(goaring.AndNot, true, false, dst, a, b) }

// apply combines parts with the same key by op. onlyA and onlyB say whether parts that
// are only in a, or only in b, are in the result.
func apply(op func(dst, a, b *goaring.Bitmap) *goaring.Bitmap, onlyA, onlyB bool, dst, a, b *Bitmap) *Bitmap {
	r := begin(dst, dst != nil && (dst == a || dst == b))
	switch {
	case onlyA && onlyB:
		r.reserve(max(len(a.keys), len(b.keys)))
	case onlyA:
		r.reserve(len(a.keys))
	}
	i, j := 0, 0
	for i < len(a.keys) && j < len(b.keys) {
		switch p, q := a.keys[i], b.keys[j]; {
		case p == q:
			switch x, y := a.parts[i], b.parts[j]; dst {
			case nil:
				r.add(p, op(nil, x, y))
			case a:
				r.keep(p, op(x, x, y))
			case b:
				r.keep(p, op(y, x, y))
			default:
				r.add(p, op(r.take(), x, y))
			}
			i++
			j++
		case p < q:
			from := i
			i = seek(a.keys, i+1, q)
			if onlyA {
				r.addAll(a, from, i)
			}
		default:
			from := j
			j = seek(b.keys, j+1, p)
			if onlyB {
				r.addAll(b, from, j)
			}
		}
	}
	if onlyA {
		r.addAll(a, i, len(a.keys))
	}
	if onlyB {
		r.addAll(b, j, len(b.keys))
	}
	return r.finish()
}

// addAll adds the parts of b from i to j, which stay where they are if b is dst.
func (r *result) addAll(b *Bitmap, i, j int) {
	for ; i < j; i++ {
		if b == r.dst {
			r.keep(b.keys[i], b.parts[i])
		} else {
			r.copy(b.keys[i], b.parts[i])
		}
	}
}

// seek returns the first position from i on with a key that is at least key, or the
// length of keys. It is fast if that is near i.
func seek(keys []uint32, i int, key uint32) int {
	step := 1
	for i+step <= len(keys) && keys[i+step-1] < key {
		i += step
		step *= 2
	}
	n, _ := slices.BinarySearch(keys[i:min(i+step-1, len(keys))], key)
	return i + n
}

// AndAll returns the values in every one of the sets. Of no sets, it is empty.
func AndAll(dst *Bitmap, sets ...*Bitmap) *Bitmap {
	switch len(sets) {
	case 0:
		r := begin(dst, false)
		return r.finish()
	case 1:
		r := begin(dst, dst == sets[0])
		r.reserve(len(sets[0].keys))
		r.addAll(sets[0], 0, len(sets[0].keys))
		return r.finish()
	case 2:
		return And(dst, sets[0], sets[1])
	}
	r := begin(dst, dst != nil && slices.Contains(sets, dst))
	r.andAll(sets)
	return r.finish()
}

// andAll looks for the keys of the set that has the fewest in all of the sets.
func (r *result) andAll(sets []*Bitmap) {
	fewest := slices.MinFunc(sets, func(a, b *Bitmap) int { return cmp.Compare(len(a.keys), len(b.keys)) })
	at := make([]int, len(sets)) // the place in the keys of each set
	parts := make([]*goaring.Bitmap, len(sets))
next:
	for _, key := range fewest.keys {
		var own *goaring.Bitmap
		for i, b := range sets {
			if at[i] = seek(b.keys, at[i], key); at[i] == len(b.keys) {
				return
			}
			if b.keys[at[i]] != key {
				continue next
			}
			if parts[i] = b.parts[at[i]]; b == r.dst {
				own = parts[i]
			}
		}
		if own != nil {
			r.keep(key, goaring.AndAll(own, parts...))
		} else {
			r.add(key, goaring.AndAll(r.take(), parts...))
		}
	}
}

// OrAll returns the values in any of the sets.
func OrAll(dst *Bitmap, sets ...*Bitmap) *Bitmap {
	switch len(sets) {
	case 0, 1:
		return AndAll(dst, sets...) // the same
	case 2:
		return Or(dst, sets[0], sets[1])
	}
	r := begin(dst, dst != nil && slices.Contains(sets, dst))
	total := 0
	for _, b := range sets {
		total += len(b.keys)
	}
	type place struct {
		key uint32
		set int
		at  int
	}
	places := make([]place, 0, total)
	for i, b := range sets {
		for j, key := range b.keys {
			places = append(places, place{key, i, j})
		}
	}
	slices.SortFunc(places, func(p, q place) int { return cmp.Compare(p.key, q.key) })
	var same []*goaring.Bitmap
	for len(places) > 0 {
		key := places[0].key
		var own *goaring.Bitmap
		same = same[:0]
		for len(places) > 0 && places[0].key == key {
			p := places[0]
			b := sets[p.set]
			if same = append(same, b.parts[p.at]); b == dst {
				own = b.parts[p.at]
			}
			places = places[1:]
		}
		if own != nil {
			r.keep(key, goaring.OrAll(own, same...))
		} else {
			r.add(key, goaring.OrAll(r.take(), same...))
		}
	}
	return r.finish()
}

// FlipSpan returns the values of a with those from first to last switched: the ones that
// were present are removed, and the ones that were absent are added. Values outside the
// span are kept. It makes a Bitmap of the span first, so a long one takes as much memory
// as in FromSpan.
func FlipSpan(dst, a *Bitmap, first, last uint64) *Bitmap {
	return Xor(dst, a, FromSpan(first, last))
}

// Shift returns the values of a with by added to each. Values that would no longer be a
// uint64 are dropped.
func Shift(dst, a *Bitmap, by int64) *Bitmap {
	r := begin(dst, dst != nil && dst == a)
	keys, low := by>>32, by&(1<<32-1) // rounds down, so 0 <= low
	valid := func(key int64) bool { return 0 <= key && key < 1<<32 }

	// A part can go on into the next key. That piece waits until it is known whether
	// there are others for the same key.
	var waiting *goaring.Bitmap
	var waitingKey uint32
	for i, p := range a.parts {
		key := int64(a.keys[i]) + keys
		if valid(key) {
			q := goaring.Shift(r.take(), p, low)
			if waiting != nil && waitingKey == uint32(key) {
				q = goaring.Or(q, q, waiting)
				if r.dst != nil {
					r.spare = append(r.spare, waiting)
				}
				waiting = nil
			}
			if waiting != nil {
				r.add(waitingKey, waiting)
				waiting = nil
			}
			r.add(uint32(key), q)
		}
		if low > 0 && valid(key+1) { // nothing is waiting now: only key -1 gets here without the above
			waiting, waitingKey = goaring.Shift(r.take(), p, low-1<<32), uint32(key+1)
		}
	}
	if waiting != nil {
		r.add(waitingKey, waiting)
	}
	return r.finish()
}
