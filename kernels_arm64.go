// SPDX-License-Identifier: Apache-2.0

//go:build !goaring_portable

package goaring

import (
	"math/bits"
	"unsafe"
)

// NEON is part of every arm64 processor, so there is nothing to detect.

func combine(o op, dst, x, y *words) int {
	switch o {
	case opAnd:
		return andNEON(dst, x, y)
	case opOr:
		return orNEON(dst, x, y)
	case opXor:
		return xorNEON(dst, x, y)
	default:
		return andNotNEON(dst, x, y)
	}
}

func combineEight(o op, dst *words, xs *[8]*words) int {
	if o == opAnd {
		return andEightNEON(dst, xs)
	}
	return orEightNEON(dst, xs)
}

func andCount(x, y *words) int { return andCountNEON(x, y) }

// popcountBlock is the words that popcountNEON counts at a time.
const popcountBlock = 32

func popcount(w []uint64) int {
	n := 0
	if blocks := len(w) / popcountBlock; blocks > 0 {
		n = popcountNEON(unsafe.SliceData(w), blocks)
		w = w[blocks*popcountBlock:]
	}
	return n + popcountGo(w)
}

// recount is when addBitsGo and the like count the whole bitset again.
const recount = 512

// lanes is the array values in a vector.
const lanes = 8

// fewValues is how many values two arrays need to have before setting up vectors to
// merge them pays.
const fewValues = 8

// skewed is how many times longer one array must be before searching it for each
// value of the other beats merging the two.
const skewed = 64

func mergeAnd(dst, x, y []uint16) int {
	if len(x)+len(y) < fewValues {
		return mergeAndGo(dst, x, y)
	}
	x, xTop := cutTop(x)
	y, yTop := cutTop(y)
	k := 0
	if len(x) > 0 && len(y) > 0 {
		k = mergeAndNEON(unsafe.SliceData(dst), unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
	}
	if xTop && yTop {
		dst[k] = top
		k++
	}
	return k
}

func mergeAndCount(x, y []uint16) int {
	if len(x)+len(y) < fewValues {
		return mergeAndCountGo(x, y)
	}
	x, xTop := cutTop(x)
	y, yTop := cutTop(y)
	k := b2i(xTop && yTop)
	if len(x) > 0 && len(y) > 0 {
		k += mergeAndCountNEON(unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
	}
	return k
}

// mergeAndNot takes the values that are in both arrays out of x, which has the same
// speed whichever array is longer. They wait at the end of dst. There is room, as the
// result is shorter than x by as many.
func mergeAndNot(dst, x, y []uint16) int {
	if len(x)+len(y) < fewValues {
		return mergeAndNotGo(dst, x, y)
	}
	n := mergeAnd(dst, x, y)
	if n == 0 {
		return copy(dst, x)
	}
	end := len(x) + mergeRoom
	both := dst[end-n : end]
	copy(both, dst)
	return symmetricDifference(dst, x, both)
}

func mergeOr(dst, x, y []uint16) int {
	x, xTop := cutTop(x)
	y, yTop := cutTop(y)
	k := 0
	if len(x) == 0 || len(y) == 0 {
		k = copy(dst, x) + copy(dst, y)
	} else {
		k = mergeOrNEON(unsafe.SliceData(dst), unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
	}
	if xTop || yTop {
		dst[k] = top
		k++
	}
	return k
}

func mergeXor(dst, x, y []uint16) int {
	x, xTop := cutTop(x)
	y, yTop := cutTop(y)
	k := 0
	if len(x) == 0 || len(y) == 0 {
		k = copy(dst, x) + copy(dst, y)
	} else {
		k = mergeXorNEON(unsafe.SliceData(dst), unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
	}
	if xTop != yTop {
		dst[k] = top
		k++
	}
	return k
}

// top is the largest value. mergeOrNEON and mergeXorNEON use it to mean that there
// are no more, so they cannot take it in their input.
const top = containerSpan - 1

// cutTop returns a without the value top, and whether it was there.
func cutTop(a []uint16) ([]uint16, bool) {
	if n := len(a) - 1; n >= 0 && a[n] == top {
		return a[:n], true
	}
	return a, false
}

func bitsRunCount(w *words) int { return bitsRunCountNEON(w) }

// bitsToRuns lists the values at which w turns on or off. Runs are pairs of them,
// all but for how the end is written.
func bitsToRuns(dst []run, w *words) int {
	at := unsafe.Slice((*uint16)(unsafe.Pointer(unsafe.SliceData(dst))), 2*len(dst))
	k, i := 0, 0
	if len(at) >= wordBits {
		k, i = extractEdgesFast(unsafe.SliceData(at), len(at), w)
	}
	for ; i < len(w); i++ {
		x := w[i] << 1
		if i > 0 {
			x |= w[i-1] >> 63
		}
		k += putBits(at[k:], w[i]^x, i)
	}
	if k%2 != 0 {
		at[k] = 0 // containerSpan, in 16 bits
		k++
	}
	rs := dst[:k/2]
	for i := range rs {
		rs[i].more -= rs[i].first + 1
	}
	return len(rs)
}

func extract(dst []uint16, w *words) int {
	k, i := 0, 0
	if len(dst) >= wordBits {
		k, i = extractFast(unsafe.SliceData(dst), len(dst), w)
	}
	for ; i < len(w); i++ {
		k += putBits(dst[k:], w[i], i)
	}
	return k
}

const wordBits = 64

// putBits writes the positions of the set bits of x, which is word i of a bitset.
func putBits(dst []uint16, x uint64, i int) int {
	k := 0
	for ; x != 0; x &= x - 1 {
		dst[k] = uint16(i<<6 + bits.TrailingZeros64(x))
		k++
	}
	return k
}

func setBits(w *words, a []uint16) { setBitsFast(w, unsafe.SliceData(a), len(a)) }

func addBits(w *words, a []uint16, n int) int {
	return n + addBitsFast(w, unsafe.SliceData(a), len(a))
}

func flipBits(w *words, a []uint16, n int) int {
	return n - len(a) + 2*flipBitsFast(w, unsafe.SliceData(a), len(a))
}

func removeBits(w *words, a []uint16, n int) int {
	return n - removeBitsFast(w, unsafe.SliceData(a), len(a))
}

func countBits(a []uint16, w *words) int {
	n, k := len(a)&^3, 0
	if n > 0 {
		k = countBitsFast(unsafe.SliceData(a), w, n)
	}
	return k + countBitsGo(a[n:], w)
}

func filterBits(dst, a []uint16, w *words, want uint64) int {
	n, k := len(a)&^(lanes-1), 0
	if n > 0 {
		k = filterBitsFast(unsafe.SliceData(dst), unsafe.SliceData(a), w, n, want-1)
	}
	return k + filterBitsGo(dst[k:], a[n:], w, want)
}

func increasing(a []uint16) bool {
	if len(a) <= lanes {
		return increasingGo(a)
	}
	return increasingNEON(unsafe.SliceData(a), len(a))
}

func has(a []uint16, v uint16) bool { return hasNEON(unsafe.SliceData(a), len(a), v) }

// placeKey returns the index of a key of a Bitmap, or -1. There are at least 2 keys.
// Then there are at least 32 bytes in the index, because the keys and the entries after
// them take 14 bytes for each container, rounded up to 8.
func placeKey(keys []uint16, key uint16) int {
	return placeKeyNEON(unsafe.SliceData(keys), len(keys), key)
}

func checkRuns(rs []run) (card int, ok bool) { return checkRunsGo(rs) }

// compact[m] is the byte shuffle that moves the lanes whose bits are set in m to
// the front, and compactLen[m] is how many there are.
//
//lint:ignore U1000 the assembly reads it
var compact, compactLen = func() (shuffle [256][16]uint8, n [256]uint8) {
	for m := range shuffle {
		for lane := range uint8(lanes) {
			if m>>lane&1 != 0 {
				shuffle[m][2*n[m]] = 2 * lane
				shuffle[m][2*n[m]+1] = 2*lane + 1
				n[m]++
			}
		}
	}
	return shuffle, n
}()

// laneBits has bit i set in lane i, to turn a comparison into a mask.
//
//lint:ignore U1000 the assembly reads it
var laneBits = [lanes]uint16{1, 2, 4, 8, 16, 32, 64, 128}

// The merges return the number of values written or counted. Neither array can be
// empty or have the value top.

//go:noescape
func mergeAndNEON(dst, x, y *uint16, nx, ny int) int

//go:noescape
func mergeAndCountNEON(x, y *uint16, nx, ny int) int

//go:noescape
func mergeOrNEON(dst, x, y *uint16, nx, ny int) int

//go:noescape
func mergeXorNEON(dst, x, y *uint16, nx, ny int) int

// Each of these writes x op y to dst and returns the number of bits set.

//go:noescape
func andEightNEON(dst *words, xs *[8]*words) int

//go:noescape
func orEightNEON(dst *words, xs *[8]*words) int

//go:noescape
func andNEON(dst, x, y *words) int

//go:noescape
func orNEON(dst, x, y *words) int

//go:noescape
func xorNEON(dst, x, y *words) int

//go:noescape
func andNotNEON(dst, x, y *words) int

//go:noescape
func andCountNEON(x, y *words) int

// popcountNEON counts the bits of blocks*popcountBlock words. blocks must not be
// zero.
//
//go:noescape
func popcountNEON(w *uint64, blocks int) int

// a must have more than a vector.
//
//go:noescape
func increasingNEON(a *uint16, n int) bool

//go:noescape
func bitsRunCountNEON(w *words) int

// extractFast lists the bits that are set, and extractEdgesFast those that differ
// from the one before. They return the number of values written, and the first word
// that they did not get to. room must be at least wordBits.

//go:noescape
func extractFast(dst *uint16, room int, w *words) (k, i int)

//go:noescape
func extractEdgesFast(dst *uint16, room int, w *words) (k, i int)

//go:noescape
func setBitsFast(w *words, a *uint16, n int)

// addBitsFast and flipBitsFast return the number of bits that they set, and
// removeBitsFast the number that it cleared.

//go:noescape
func addBitsFast(w *words, a *uint16, n int) int

//go:noescape
func flipBitsFast(w *words, a *uint16, n int) int

//go:noescape
func removeBitsFast(w *words, a *uint16, n int) int

// n must be a multiple of 4, and not zero.
//
//go:noescape
func countBitsFast(a *uint16, w *words, n int) int

// filterBitsFast writes the values whose bits are not equal to all those of not. n
// must be a multiple of lanes, and not zero.
//
//go:noescape
func filterBitsFast(dst, a *uint16, w *words, n int, not uint64) int

// fillLanes is the values that widen and countUp write at a time.
const fillLanes = 16

func widen(dst []uint32, a []uint16, base uint32) {
	blocks := len(a) / fillLanes
	if blocks == 0 {
		widenGo(dst, a, base)
		return
	}
	dst = dst[:len(a)]
	widenNEON(unsafe.SliceData(dst), unsafe.SliceData(a), blocks, base)
	if n := len(a) - fillLanes; n%fillLanes != 0 { // the rest, and some again
		widenNEON(unsafe.SliceData(dst[n:]), unsafe.SliceData(a[n:]), 1, base)
	}
}

func sortedRunCount(values []uint32) (n int, sorted bool) {
	// Each vector is compared with the one a place later.
	blocks := (len(values) - 1) / fillLanes
	if blocks == 0 {
		return sortedRunCountGo(values)
	}
	follow, sorted := followersNEON(unsafe.SliceData(values), blocks)
	rest := values[blocks*fillLanes:]
	n, restSorted := sortedRunCountGo(rest)
	return n + blocks*fillLanes - follow, sorted && restSorted
}

func narrow(dst []uint16, values []uint32) {
	if blocks := len(values) / fillLanes; blocks > 0 {
		narrowNEON(unsafe.SliceData(dst[:len(values)]), unsafe.SliceData(values), blocks)
		dst, values = dst[blocks*fillLanes:], values[blocks*fillLanes:]
	}
	narrowGo(dst, values)
}

func countUp(dst []uint32, v uint32) {
	blocks := len(dst) / fillLanes
	if blocks == 0 {
		countUpGo(dst, v)
		return
	}
	countUpNEON(unsafe.SliceData(dst), blocks, v)
	if n := len(dst) - fillLanes; n%fillLanes != 0 {
		countUpNEON(unsafe.SliceData(dst[n:]), 1, v+uint32(n))
	}
}

func fillRuns(dst []uint32, rs []run, base uint32) (k, i int) {
	return fillRunsNEON(unsafe.SliceData(dst), len(dst), unsafe.SliceData(rs), len(rs), base)
}

func fillWords(dst []uint32, w *words, from int, base uint32) (k, to int) {
	return fillWordsNEON(unsafe.SliceData(dst), len(dst), w, from, base)
}

// byteBits[m] has the positions of the bits that are set in m, and byteBitsLen[m] is
// the bytes that they take as values of 32 bits.
//
//lint:ignore U1000 the assembly reads it
var byteBits, byteBitsLen = func() (positions [256][8]uint8, size [256]uint8) {
	for m := range positions {
		for bit := range uint8(8) {
			if m>>bit&1 != 0 {
				positions[m][size[m]/4] = bit
				size[m] += 4
			}
		}
	}
	return positions, size
}()

// These two write blocks*fillLanes values. blocks must not be zero.

//go:noescape
func widenNEON(dst *uint32, a *uint16, blocks int, base uint32)

//go:noescape
func countUpNEON(dst *uint32, blocks int, v uint32)

// narrowNEON writes the lower halves of blocks*fillLanes values. blocks must not be
// zero.
//
//go:noescape
func narrowNEON(dst *uint16, values *uint32, blocks int)

// followersNEON returns how many of the blocks*fillLanes values after the first are 1
// more than the value before them, and whether all are larger than it. blocks must not
// be zero.
//
//go:noescape
func followersNEON(values *uint32, blocks int) (n int, sorted bool)

// These two stop when dst, which has the given room, may be too short for the
// next run or word. They return the number of values written, and where they
// stopped.

//go:noescape
func fillRunsNEON(dst *uint32, room int, rs *run, n int, base uint32) (k, i int)

//go:noescape
func fillWordsNEON(dst *uint32, room int, w *words, from int, base uint32) (k, to int)

// hasNEON reports whether v is among n sorted values.
//
//go:noescape
func hasNEON(a *uint16, n int, v uint16) bool

// placeKeyNEON is placeKey. It always reads at least 32 bytes.
//
//go:noescape
func placeKeyNEON(keys *uint16, n int, key uint16) int
