// SPDX-License-Identifier: Apache-2.0

package goaring64

import (
	"fmt"
	"iter"
	"slices"

	"github.com/lynxbase/goaring"
)

// Of returns the set of the given values, which can be in any order and can repeat.
func Of(values ...uint64) *Bitmap {
	if len(values) < 500 {
		return sortOf(values)
	}
	// The values are dealt out by their upper halves. at has the number of values for
	// each at first, and then where the next of them goes.
	at := make(map[uint32]int)
	for i := 0; i < len(values); {
		key, _ := split(values[i])
		end := keyEnd(values, i)
		at[key] += end - i
		if len(at) > len(values)/6 {
			return sortOf(values) // faster, with so few values for each upper half
		}
		i = end
	}
	keys := make([]uint32, 0, len(at))
	for key := range at {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	ends, n := make([]int, len(keys)), 0
	for i, key := range keys {
		at[key], n = n, n+at[key]
		ends[i] = n
	}
	lows := make([]uint32, len(values))
	for i := 0; i < len(values); {
		key, _ := split(values[i])
		end, to := keyEnd(values, i), at[key]
		at[key] += end - i
		for ; i < end; i++ {
			lows[to] = uint32(values[i])
			to++
		}
	}
	b := &Bitmap{keys: keys, parts: make([]*goaring.Bitmap, len(keys))}
	from := 0
	for i, end := range ends {
		b.parts[i] = goaring.Of(lows[from:end]...)
		from = end
	}
	return b
}

// sortOf does the same as Of, by sorting all the values.
func sortOf(values []uint64) *Bitmap {
	values = slices.Clone(values)
	slices.Sort(values)
	b, _ := FromSorted(slices.Compact(values))
	return b
}

// keyEnd returns the end of the values from index i on that share an upper half.
func keyEnd(values []uint64, i int) int {
	key := values[i] >> 32
	for i++; i < len(values) && values[i]>>32 == key; i++ {
	}
	return i
}

// Collect returns the set of the values from seq, which can be in any order and can
// repeat.
func Collect(seq iter.Seq[uint64]) *Bitmap { return Of(slices.Collect(seq)...) }

// FromSorted returns the set of the given values, which must be strictly increasing. It
// is the fastest way to build a large set, and it returns an error if the values are out
// of order or repeat.
//
// Values of another type than uint64 are converted to it first, and it is the results
// that must be increasing. So negative ones come after all others.
func FromSorted[T Integer](values []T) (*Bitmap, error) {
	b := new(Bitmap)
	var lows []uint32
	for i := 0; i < len(values); {
		var sorted bool
		lows, sorted = nextPart(lows[:0], values[i:])
		p, err := goaring.FromSorted(lows)
		if err != nil || !sorted {
			return nil, notSorted(values)
		}
		b.keys = append(b.keys, uint32(uint64(values[i])>>32))
		b.parts = append(b.parts, p)
		i += len(lows)
	}
	return b, nil
}

// nextPart appends to dst, which is empty, the lower halves of the values that share the
// upper half of the first. It reports false if it finds that the values are not sorted.
// The caller has to check the order of the lower halves.
func nextPart[T Integer](dst []uint32, values []T) (lows []uint32, sorted bool) {
	n := partEnd(values)
	lows = slices.Grow(dst, n)[:n]
	return lows, lowerHalves(lows, values, uint32(uint64(values[0])>>32))
}

// partEnd returns the end of the values that share the upper half of the first, assuming
// that they are sorted. If they are not, either the values up to it are out of order, in
// their upper or in their lower halves, or all of them are smaller than the next one.
func partEnd[T Integer](values []T) int {
	// Step ever further until past the part, then search the last step. If the values are
	// not sorted this can end after any of them, but only before a larger upper half.
	key := uint64(values[0]) >> 32
	lo, hi := 1, 1
	for hi < len(values) && uint64(values[hi])>>32 <= key {
		lo, hi = hi+1, 2*hi+1
	}
	hi = min(hi, len(values))
	for lo < hi {
		m := int(uint(lo+hi) >> 1)
		if uint64(values[m])>>32 > key {
			hi = m
		} else {
			lo = m + 1
		}
	}
	return lo
}

// lowerHalves fills lows with the lower halves of the first values, and reports whether
// key is the upper half of them all.
func lowerHalves[T Integer](lows []uint32, values []T, key uint32) bool {
	values = values[:len(lows)]
	upper := uint64(key) << 32
	other := uint64(0)
	for len(values) >= 4 && len(lows) >= 4 { // much faster than one at a time
		a, b, c, d := uint64(values[0]), uint64(values[1]), uint64(values[2]), uint64(values[3])
		lows[0], lows[1], lows[2], lows[3] = uint32(a), uint32(b), uint32(c), uint32(d)
		other |= (a ^ upper) | (b ^ upper) | (c ^ upper) | (d ^ upper)
		values, lows = values[4:], lows[4:]
	}
	for i, v := range values {
		lows[i] = uint32(v)
		other |= uint64(v) ^ upper
	}
	return other>>32 == 0
}

func notSorted[T Integer](values []T) error {
	for i := 1; i < len(values); i++ {
		if uint64(values[i]) <= uint64(values[i-1]) {
			return fmt.Errorf("goaring64: value %d at index %d does not follow %d", values[i], i, values[i-1])
		}
	}
	panic("goaring64: values are sorted")
}

// FromSpan returns the set of values from first to last, both included. It is empty if
// first is larger than last. It takes about 1.4 MiB for every 1<<32 values.
func FromSpan(first, last uint64) *Bitmap {
	b := new(Bitmap)
	eachKey(first, last, func(key uint32, lo, hi uint64) {
		b.keys = append(b.keys, key)
		b.parts = append(b.parts, goaring.FromRange(lo, hi))
	})
	return b
}

// eachKey calls f with each upper half from first to last, and the range of the lower
// halves.
func eachKey(first, last uint64, f func(key uint32, lo, hi uint64)) {
	if first > last {
		return
	}
	firstKey, firstLow := split(first)
	lastKey, lastLow := split(last)
	for key := uint64(firstKey); key <= uint64(lastKey); key++ {
		lo, hi := uint64(0), uint64(1<<32)
		if key == uint64(firstKey) {
			lo = uint64(firstLow)
		}
		if key == uint64(lastKey) {
			hi = uint64(lastLow) + 1
		}
		f(uint32(key), lo, hi)
	}
}
