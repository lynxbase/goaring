// SPDX-License-Identifier: Apache-2.0

//go:build !goaring_portable

package goaring

import "unsafe"

// Each kernel here picks the version for the level of this machine. The levels
// are in cpu_amd64.go.

func combine(o op, dst, x, y *words) int {
	switch cpu {
	case levelAVX512:
		switch o {
		case opAnd:
			return andAVX512(dst, x, y)
		case opOr:
			return orAVX512(dst, x, y)
		case opXor:
			return xorAVX512(dst, x, y)
		default:
			return andNotAVX512(dst, x, y)
		}
	case levelAVX2:
		switch o {
		case opAnd:
			return andAVX2(dst, x, y)
		case opOr:
			return orAVX2(dst, x, y)
		case opXor:
			return xorAVX2(dst, x, y)
		default:
			return andNotAVX2(dst, x, y)
		}
	}
	return combineGo(o, dst, x, y)
}

func combineEight(o op, dst *words, xs *[8]*words) int {
	switch cpu {
	case levelAVX512:
		if o == opAnd {
			return andEightAVX512(dst, xs)
		}
		return orEightAVX512(dst, xs)
	case levelAVX2:
		if o == opAnd {
			return andEightAVX2(dst, xs)
		}
		return orEightAVX2(dst, xs)
	}
	return combineEightGo(o, dst, xs)
}

func andCount(x, y *words) int {
	switch cpu {
	case levelAVX512:
		return andCountAVX512(x, y)
	case levelAVX2:
		return andCountAVX2(x, y)
	}
	return andCountGo(x, y)
}

// popcountBlock is the words that the popcounts in assembly count at a time.
const popcountBlock = 32

func popcount(w []uint64) int {
	n := 0
	if blocks := len(w) / popcountBlock; blocks > 0 && cpu != levelGo {
		if cpu == levelAVX512 {
			n = popcountAVX512(unsafe.SliceData(w), blocks)
		} else {
			n = popcountAVX2(unsafe.SliceData(w), blocks)
		}
		w = w[blocks*popcountBlock:]
	}
	return n + popcountGo(w)
}

// recount is when addBitsGo and the like count the whole bitset again.
const recount = 512

func setBits(w *words, a []uint16)               { setBitsGo(w, a) }
func addBits(w *words, a []uint16, n int) int    { return addBitsGo(w, a, n) }
func flipBits(w *words, a []uint16, n int) int   { return flipBitsGo(w, a, n) }
func removeBits(w *words, a []uint16, n int) int { return removeBitsGo(w, a, n) }

func bitsToRuns(dst []run, w *words) int {
	if cpu == levelAVX512 {
		return bitsToRunsAVX512(dst, w)
	}
	return bitsToRunsGo(dst, w)
}

// bitsToRunsAVX512 lists the values at which w turns on or off. Runs are pairs of them,
// all but for how the end is written.
func bitsToRunsAVX512(dst []run, w *words) int {
	var edges words
	below := uint64(0)
	for i, x := range w {
		edges[i] = x ^ (x<<1 | below)
		below = x >> 63
	}
	at := unsafe.Slice((*uint16)(unsafe.Pointer(unsafe.SliceData(dst))), 2*len(dst))
	k := extract(at, &edges)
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

func bitsRunCount(w *words) int {
	if cpu == levelAVX512 {
		return bitsRunCountAVX512(w)
	}
	return bitsRunCountGo(w)
}

func extract(dst []uint16, w *words) int {
	if cpu != levelAVX512 {
		return extractGo(dst, w, 0)
	}
	// It stops when dst has no room for the most values a word can have.
	k, i := extractAVX512(unsafe.SliceData(dst), w, len(dst))
	return k + extractGo(dst[k:], w, i)
}

// lanes is the array values in an AVX2 vector. The merges for AVX2 stop when
// either array has less than a vector left, which may be far shorter than the
// rest of the other, so what is left is not always merged. Those for AVX-512 go
// on to the end of one of them.
const lanes = 16

// skewed is how many times longer one array must be before searching it for each
// value of the other beats merging the two.
var skewed = skewedAt(cpu)

func skewedAt(l level) int {
	if l == levelAVX512 {
		return 64
	}
	return 32
}

func mergeAnd(dst, x, y []uint16) int {
	switch {
	case cpu == levelAVX512:
		return mergeAndAVX512(unsafe.SliceData(dst), unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
	case cpu == levelAVX2 && len(x) >= lanes && len(y) >= lanes:
		k, i, j := mergeAndAVX2(unsafe.SliceData(dst), unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
		return k + intersect(dst[k:], x[i:], y[j:])
	}
	return mergeAndGo(dst, x, y)
}

func mergeAndCount(x, y []uint16) int {
	switch {
	case cpu == levelAVX512:
		return mergeAndCountAVX512(unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
	case cpu == levelAVX2 && len(x) >= lanes && len(y) >= lanes:
		k, i, j := mergeAndCountAVX2(unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
		return k + intersectCount(x[i:], y[j:])
	}
	return mergeAndCountGo(x, y)
}

func mergeAndNot(dst, x, y []uint16) int {
	switch {
	case cpu == levelAVX512:
		k, i := mergeAndNotAVX512(unsafe.SliceData(dst), unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
		return k + copy(dst[k:], x[i:])
	case cpu == levelAVX2 && len(x) >= lanes && len(y) >= lanes:
		k, i, j := mergeAndNotAVX2(unsafe.SliceData(dst), unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
		// The vector of x at i may have been compared with vectors of y before j.
		for i < len(x) && j > 0 && y[j-1] >= x[i] {
			j--
		}
		return k + mergeAndNotGo(dst[k:], x[i:], y[j:])
	}
	return mergeAndNotGo(dst, x, y)
}

func mergeOr(dst, x, y []uint16) int {
	var k, i, j int
	switch {
	case cpu == levelAVX512 && len(x) > 0 && len(y) > 0:
		k, i, j = mergeOrAVX512(unsafe.SliceData(dst), unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
	case cpu == levelAVX2 && len(x) >= lanes && len(y) >= lanes:
		k, i, j = mergeOrAVX2(unsafe.SliceData(dst), unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
	default:
		return mergeOrGo(dst, x, y)
	}
	// Of two equal values the one in x goes first, so only that in y can be left.
	if j < len(y) && y[j] == dst[k-1] {
		j++
	}
	return k + union(dst[k:], x[i:], y[j:])
}

func mergeXor(dst, x, y []uint16) int {
	var k, i, j int
	switch {
	case cpu == levelAVX512 && len(x) > 0 && len(y) > 0:
		k, i, j = mergeXorAVX512(unsafe.SliceData(dst), unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
	case cpu == levelAVX2 && len(x) >= lanes && len(y) >= lanes:
		k, i, j = mergeXorAVX2(unsafe.SliceData(dst), unsafe.SliceData(x), unsafe.SliceData(y), len(x), len(y))
	default:
		return mergeXorGo(dst, x, y)
	}
	// The last value taken is not written yet, as its equal may come next. That
	// is in y, because of two equal values the one in x goes first.
	switch {
	case i == 0 || j > 0 && y[j-1] > x[i-1]:
		dst[k] = y[j-1]
		k++
	case j > 0 && y[j-1] == x[i-1]:
	case j < len(y) && y[j] == x[i-1]:
		j++
	default:
		dst[k] = x[i-1]
		k++
	}
	return k + symmetricDifference(dst[k:], x[i:], y[j:])
}

// The lookups of many values at once are for arrays long enough that a vector's
// values are close together in the bitset. The time they can lose where values
// are far apart is bounded, because the bitset has only 32 of their windows.
const (
	manyToFilter = 384
	manyToCount  = 1024 // one at a time is faster when there is nothing to write
)

func filterBits(dst, a []uint16, w *words, want uint64) int {
	if cpu != levelAVX512 || len(a) < manyToFilter {
		return filterBitsGo(dst, a, w, want)
	}
	k, i := filterBitsAVX512(unsafe.SliceData(dst), unsafe.SliceData(a), len(a), w, want-1)
	return k + filterBitsGo(dst[k:], a[i:], w, want)
}

func countBits(a []uint16, w *words) int {
	if cpu != levelAVX512 || len(a) < manyToCount {
		return countBitsGo(a, w)
	}
	k, i := countBitsAVX512(unsafe.SliceData(a), len(a), w)
	return k + countBitsGo(a[i:], w)
}

func increasing(a []uint16) bool {
	// Each vector is compared with the one a place later.
	blocks := (len(a) - 1) / lanes
	if cpu == levelGo || blocks <= 0 {
		return increasingGo(a)
	}
	// The last vector overlaps the one before unless they fit exactly.
	return increasingAVX2(unsafe.SliceData(a), blocks) &&
		increasingAVX2(unsafe.SliceData(a[len(a)-1-lanes:]), 1)
}

// runLanes is the runs in an AVX2 vector.
const runLanes = 8

func checkRuns(rs []run) (card int, ok bool) {
	blocks := (len(rs) - 1) / runLanes
	if cpu == levelGo || blocks <= 0 {
		return checkRunsGo(rs)
	}
	card, ok = checkRunsAVX2(unsafe.SliceData(rs), blocks)
	if !ok {
		return 0, false
	}
	n, ok := checkRunsGo(rs[blocks*runLanes:])
	return card + n, ok
}

// fillLanes is the values that the kernels for a Cursor write at a time.
const fillLanes = 16

func widen(dst []uint32, a []uint16, base uint32) {
	if blocks := len(a) / fillLanes; blocks > 0 && cpu != levelGo {
		widenAVX2(unsafe.SliceData(dst[:len(a)]), unsafe.SliceData(a), blocks, base)
		dst, a = dst[blocks*fillLanes:], a[blocks*fillLanes:]
	}
	widenGo(dst, a, base)
}

func sortedRunCount(values []uint32) (n int, sorted bool) {
	// Each vector is compared with the one a place later.
	blocks := (len(values) - 1) / fillLanes
	if blocks == 0 || cpu == levelGo {
		return sortedRunCountGo(values)
	}
	follow, sorted := followersAVX2(unsafe.SliceData(values), blocks)
	rest := values[blocks*fillLanes:]
	n, restSorted := sortedRunCountGo(rest)
	return n + blocks*fillLanes - follow, sorted && restSorted
}

func narrow(dst []uint16, values []uint32) {
	if blocks := len(values) / fillLanes; blocks > 0 && cpu != levelGo {
		narrowAVX2(unsafe.SliceData(dst[:len(values)]), unsafe.SliceData(values), blocks)
		dst, values = dst[blocks*fillLanes:], values[blocks*fillLanes:]
	}
	narrowGo(dst, values)
}

func countUp(dst []uint32, v uint32) {
	if blocks := len(dst) / fillLanes; blocks > 0 && cpu != levelGo {
		countUpAVX2(unsafe.SliceData(dst), blocks, v)
		dst, v = dst[blocks*fillLanes:], v+uint32(blocks*fillLanes)
	}
	countUpGo(dst, v)
}

func fillRuns(dst []uint32, rs []run, base uint32) (k, i int) {
	if cpu == levelGo {
		return 0, 0
	}
	return fillRunsAVX2(unsafe.SliceData(dst), len(dst), unsafe.SliceData(rs), len(rs), base)
}

func fillWords(dst []uint32, w *words, from int, base uint32) (k, to int) {
	if cpu != levelAVX512 {
		return 0, from
	}
	return fillWordsAVX512(unsafe.SliceData(dst), len(dst), w, from, base)
}

// searchBlock is how many values hasAVX2 and placeAVX2 look at in the end.
const searchBlock = 80

func has(a []uint16, v uint16) bool {
	if cpu == levelGo || len(a) < lanes {
		return hasGo(a, v)
	}
	return hasAVX2(unsafe.SliceData(a), len(a), v)
}

// placeKey is place for the keys of a Bitmap, of which there are at least 2. Then
// there are at least 32 bytes in the index, because the keys and the entries after them
// take 14 bytes for each container, rounded up to 8.
func placeKey(keys []uint16, key uint16) int {
	if cpu == levelGo || len(keys) > lanes {
		return place(keys, key)
	}
	return placeKeyAVX2(unsafe.SliceData(keys), len(keys), key)
}

func place(a []uint16, v uint16) int {
	if cpu == levelGo || len(a) < searchBlock {
		return placeGo(a, v)
	}
	return placeAVX2(unsafe.SliceData(a), len(a), v)
}

// Each of these writes x op y to dst and returns the number of bits set.

//go:noescape
func andAVX512(dst, x, y *words) int

//go:noescape
func orAVX512(dst, x, y *words) int

//go:noescape
func xorAVX512(dst, x, y *words) int

//go:noescape
func andNotAVX512(dst, x, y *words) int

//go:noescape
func andEightAVX512(dst *words, xs *[8]*words) int

//go:noescape
func orEightAVX512(dst *words, xs *[8]*words) int

//go:noescape
func andAVX2(dst, x, y *words) int

//go:noescape
func orAVX2(dst, x, y *words) int

//go:noescape
func xorAVX2(dst, x, y *words) int

//go:noescape
func andEightAVX2(dst *words, xs *[8]*words) int

//go:noescape
func orEightAVX2(dst *words, xs *[8]*words) int

//go:noescape
func andNotAVX2(dst, x, y *words) int

//go:noescape
func andCountAVX512(x, y *words) int

//go:noescape
func andCountAVX2(x, y *words) int

// The popcounts count the bits of blocks*popcountBlock words. blocks must not be
// zero.

//go:noescape
func popcountAVX512(w *uint64, blocks int) int

//go:noescape
func popcountAVX2(w *uint64, blocks int) int

//go:noescape
func bitsRunCountAVX512(w *words) int

// extractAVX512 returns the number of values written and of words read. dst has
// room for n values.
//
//go:noescape
func extractAVX512(dst *uint16, w *words, n int) (k, i int)

// The merges return the number of values written or counted, and how far they got
// in x and y if that is not the end. Those for AVX2 need a vector in both, and
// the unions and symmetric differences need a value in both. A symmetric
// difference has taken one more value than it has decided about.

//go:noescape
func mergeAndAVX512(dst, x, y *uint16, nx, ny int) int

//go:noescape
func mergeAndCountAVX512(x, y *uint16, nx, ny int) int

//go:noescape
func mergeAndNotAVX512(dst, x, y *uint16, nx, ny int) (k, i int)

//go:noescape
func mergeOrAVX512(dst, x, y *uint16, nx, ny int) (k, i, j int)

//go:noescape
func mergeXorAVX512(dst, x, y *uint16, nx, ny int) (k, i, j int)

//go:noescape
func mergeAndAVX2(dst, x, y *uint16, nx, ny int) (k, i, j int)

//go:noescape
func mergeAndCountAVX2(x, y *uint16, nx, ny int) (k, i, j int)

//go:noescape
func mergeAndNotAVX2(dst, x, y *uint16, nx, ny int) (k, i, j int)

//go:noescape
func mergeOrAVX2(dst, x, y *uint16, nx, ny int) (k, i, j int)

//go:noescape
func mergeXorAVX2(dst, x, y *uint16, nx, ny int) (k, i, j int)

// increasingAVX2 reports whether each of the first 16*blocks values of a is less
// than the next, so it reads one more. blocks must not be zero.
//
//go:noescape
func increasingAVX2(a *uint16, blocks int) bool

// These return the number of values counted or written and of values looked up,
// which may leave less than a vector. The first n values of a must be at least a
// vector.

//go:noescape
func countBitsAVX512(a *uint16, n int, w *words) (k, i int)

// filterBitsAVX512 keeps the values whose bit, xored with the bits of flip, is
// set. flip is 0 or all ones.
//
//go:noescape
func filterBitsAVX512(dst, a *uint16, n int, w *words, flip uint64) (k, i int)

// checkRunsAVX2 is checkRuns for the first blocks*runLanes runs, and also checks
// that there is a gap between them and the next, which it reads. blocks must not
// be zero.
//
//go:noescape
func checkRunsAVX2(rs *run, blocks int) (card int, ok bool)

// These two write blocks*fillLanes values. blocks must not be zero.

//go:noescape
func widenAVX2(dst *uint32, a *uint16, blocks int, base uint32)

//go:noescape
func countUpAVX2(dst *uint32, blocks int, v uint32)

// narrowAVX2 writes the lower halves of blocks*fillLanes values. blocks must not be
// zero.
//
//go:noescape
func narrowAVX2(dst *uint16, values *uint32, blocks int)

// followersAVX2 returns how many of the blocks*fillLanes values after the first are 1
// more than the value before them, and whether all are larger than it. blocks must not
// be zero.
//
//go:noescape
func followersAVX2(values *uint32, blocks int) (n int, sorted bool)

// These two stop when dst, which has the given room, may be too short for the
// next run or word. They return the number of values written, and where they
// stopped.

//go:noescape
func fillRunsAVX2(dst *uint32, room int, rs *run, n int, base uint32) (k, i int)

//go:noescape
func fillWordsAVX512(dst *uint32, room int, w *words, from int, base uint32) (k, to int)

// These two look for v among sorted values, which hasAVX2 wants at least lanes of and
// placeAVX2 at least searchBlock.

//go:noescape
func hasAVX2(a *uint16, n int, v uint16) bool

//go:noescape
func placeAVX2(a *uint16, n int, v uint16) int

// placeKeyAVX2 is placeKey for up to 16 keys. It always reads 32 bytes.
//
//go:noescape
func placeKeyAVX2(keys *uint16, n int, key uint16) int
