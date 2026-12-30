// SPDX-License-Identifier: Apache-2.0

package goaring

import (
	"cmp"
	"math/bits"
	"slices"
	"sync"
	"unsafe"
)

// And returns the values in both a and b. It writes them to dst, which can be a or b,
// or to a new Bitmap if dst is nil. The other operations do the same.
func And(dst, a, b *Bitmap) *Bitmap { return apply(opAnd, dst, a, b) }

// Or returns the values in a or b.
func Or(dst, a, b *Bitmap) *Bitmap { return apply(opOr, dst, a, b) }

// Xor returns the values in exactly one of a and b.
func Xor(dst, a, b *Bitmap) *Bitmap { return apply(opXor, dst, a, b) }

// AndNot returns the values in a and not in b.
func AndNot(dst, a, b *Bitmap) *Bitmap { return apply(opAndNot, dst, a, b) }

func apply(o op, dst, a, b *Bitmap) *Bitmap {
	if dst == nil {
		if o == opAnd {
			if i, _ := nextShared(a.keys(), b.keys(), 0, 0); i == int(a.n) {
				return new(Bitmap) // without taking a set from the pool
			}
		}
		if n := expectBitsets(o, &a.set, &b.set); n > 0 {
			return applyBitsets(o, a, b, n)
		}
	}
	s := begin(dst, dst != nil && dst != a && dst != b)
	s.apply(o, &a.set, &b.set)
	return finish(dst, s)
}

// applyBitsets returns a new Bitmap with a o b, which is expected to be n bitsets.
// They are computed where they stay, because copying a bitset takes as long as
// computing it.
func applyBitsets(o op, a, b *Bitmap, n int) *Bitmap {
	dst := newBitmap(most(o, &a.set, &b.set), n*bitsBytes)
	dst.set.apply(o, &a.set, &b.set)
	if size := dst.dataSize(); int(dst.mem.size) > size+size/8 {
		return newCopy(&dst.set) // the guess was wrong
	}
	return dst
}

// expectBitsets guesses the number of containers in x o y if nearly all of them
// will be bitsets, and returns 0 if not. It takes values to be spread evenly.
func expectBitsets(o op, x, y *set) int {
	xs, ys := x.keys(), y.keys()
	xe, ye := x.entries(), y.entries()
	// One container of each is enough to rule out most sets.
	if m, n := len(xs)/2, len(ys)/2; n >= len(ys) || m >= len(xs) ||
		xe[m].kind != bitsKind && ye[n].kind != bitsKind {
		return 0
	}
	if o == opAnd && (farLonger(len(xs), len(ys)) || farLonger(len(ys), len(xs))) {
		return 0 // the search for the keys of the short one is faster than this loop
	}
	bitsets, others := 0, 0
	var none shape
	for i, j := 0, 0; i < len(xs) || j < len(ys); {
		c, d := &none, &none
		inX := j == len(ys) || i < len(xs) && xs[i] <= ys[j]
		inY := i == len(xs) || j < len(ys) && ys[j] <= xs[i]
		if inX {
			c = &xe[i].shape
			i++
		}
		if inY {
			d = &ye[j].shape
			j++
		}
		both := int(int64(c.card) * int64(d.card) / containerSpan)
		card := 0
		switch o {
		case opAnd:
			card = both
		case opOr:
			card = int(c.card+d.card) - both
		case opXor:
			card = int(c.card+d.card) - 2*both
		case opAndNot:
			card = int(c.card) - both
		}
		switch {
		case arrayMax < card && card < containerSpan && (c.kind == bitsKind || d.kind == bitsKind):
			bitsets++
		case card > 0:
			others++
		}
		if others > 1+bitsets/8 {
			return 0
		}
	}
	if others > bitsets/8 {
		return 0
	}
	return bitsets + others
}

// most returns the most containers that x o y can have.
func most(o op, x, y *set) int {
	switch o {
	case opAnd:
		return int(min(x.n, y.n))
	case opAndNot:
		return int(x.n)
	default:
		return int(min(x.n+y.n, containerSpan))
	}
}

// apply writes x o y to s, which is empty and neither x nor y.
func (s *set) apply(o op, x, y *set) {
	xs, ys := x.keys(), y.keys()
	s.reserve(most(o, x, y))
	if (o == opAnd || o == opAndNot) && min(len(xs), len(ys)) >= manyKeys {
		i, j := 0, 0
		for _, key := range s.sharedKeys(xs, ys) {
			from := i
			i, j = seek(xs, i, key), seek(ys, j, key)
			if o == opAndNot && from < i {
				s.addCopies(x, from, i)
			}
			c, d := x.at(i), y.at(j)
			s.add(key, s.mem.apply(o, &c, &d))
			i++
			j++
		}
		if o == opAndNot && i < len(xs) {
			s.addCopies(x, i, len(xs))
		}
		return
	}
	if o == opAnd {
		for i, j := nextShared(xs, ys, 0, 0); i < len(xs); i, j = nextShared(xs, ys, i+1, j+1) {
			c, d := x.at(i), y.at(j)
			s.add(xs[i], s.mem.apply(opAnd, &c, &d))
		}
		return
	}
	keepY := o != opAndNot // keys only in y
	i, j := 0, 0
	for i < len(xs) && j < len(ys) {
		p, q := xs[i], ys[j]
		switch {
		case p == q:
			c, d := x.at(i), y.at(j)
			s.add(p, s.mem.apply(o, &c, &d))
			i++
			j++
		case p < q:
			from := i
			i = seek(xs, i+1, q)
			s.addCopies(x, from, i)
		default:
			from := j
			j = seek(ys, j+1, p)
			if keepY {
				s.addCopies(y, from, j)
			}
		}
	}
	if i < len(xs) {
		s.addCopies(x, i, len(xs))
	}
	if keepY && j < len(ys) {
		s.addCopies(y, j, len(ys))
	}
}

// manyKeys is from how many keys on in each set it pays to find those that they share
// first. In sets of values that are far apart, most are in only one.
const manyKeys = 32

// sharedKeys returns the keys in both xs and ys, which are at least manyKeys each. s
// is empty, with room for the containers of an intersection. The keys are at the end
// of its index, which cannot fill up that far before the last of them is dealt with:
// an entry takes more room than a key.
func (s *set) sharedKeys(xs, ys []uint16) []uint16 {
	room := unsafe.Slice((*uint16)(s.index), indexSize(int(s.room))/2)
	n := intersect(room, xs, ys)
	keys := room[len(room)-n:]
	copy(keys, room[:n])
	return keys
}

// nextShared returns the positions, from i and j on, of the first key that is
// in both x and y. If there is none, it returns the lengths of x and y.
func nextShared(x, y []uint16, i, j int) (int, int) {
	search := farLonger(len(x), len(y)) || farLonger(len(y), len(x))
	for i < len(x) && j < len(y) {
		p, q := x[i], y[j]
		switch {
		case p == q:
			return i, j
		case search && p < q:
			i = seek(x, i+1, q)
		case search:
			j = seek(y, j+1, p)
		default:
			// Without a branch to predict, because the keys are in no pattern.
			i += b2i(p < q)
			j += b2i(q < p)
		}
	}
	return len(x), len(y)
}

// pair names the kinds of two containers, for use in a switch.
type pair struct{ x, y kind }

// apply returns x o y in memory from m.
func (m *memory) apply(o op, x, y *container) container {
	if o != opAndNot && x.kind > y.kind {
		x, y = y, x // the other operations are symmetric
	}
	switch (pair{x.kind, y.kind}) {
	case pair{arrayKind, arrayKind}:
		return m.arrays(o, x.array(), y.array())
	case pair{arrayKind, bitsKind}:
		return m.arrayBits(o, x.array(), y)
	case pair{arrayKind, runsKind}:
		return m.arrayRuns(o, x.array(), y.runs())
	case pair{bitsKind, bitsKind}:
		dst := m.grabBits()
		return m.storeBits(dst, combine(o, dst, x.bits(), y.bits()))
	case pair{bitsKind, runsKind}:
		return m.bitsRuns(o, x, y)
	case pair{runsKind, runsKind}:
		return m.runs(o, x.runs(), y.runs())

	// Only x and not y gets here with the kinds the other way round.
	case pair{bitsKind, arrayKind}:
		dst := m.grabBits()
		*dst = *x.bits()
		return m.storeBits(dst, removeBits(dst, y.array(), int(x.card)))
	case pair{runsKind, arrayKind}:
		dst, ys := m.grabWithArray(y.array(), int(x.len))
		n, card := subtractRuns(dst, x.runs(), ys)
		return m.storeRuns(dst, n, card)
	default: // runs and not bits
		dst := m.grabBits()
		*dst = words{}
		setRuns(dst, x.runs())
		return m.storeBits(dst, combine(opAndNot, dst, dst, y.bits()))
	}
}

func (m *memory) arrays(o op, x, y []uint16) container {
	switch o {
	case opAnd:
		dst := m.grabArray(min(len(x), len(y)) + mergeRoom)
		return m.storeArray(dst, intersect(dst, x, y))
	case opAndNot:
		dst := m.grabArray(len(x) + mergeRoom)
		return m.storeArray(dst, difference(dst, x, y))
	}
	if len(x)+len(y) > arrayMax {
		dst := m.grabBits()
		*dst = words{}
		setBits(dst, x)
		if o == opOr {
			return m.storeBits(dst, addBits(dst, y, len(x)))
		}
		return m.storeBits(dst, flipBits(dst, y, len(x)))
	}
	dst := m.grabArray(len(x) + len(y) + mergeRoom)
	if o == opOr {
		return m.storeArray(dst, union(dst, x, y))
	}
	return m.storeArray(dst, symmetricDifference(dst, x, y))
}

func (m *memory) arrayBits(o op, x []uint16, y *container) container {
	switch o {
	case opAnd, opAndNot:
		dst := m.grabArray(len(x))
		return m.storeArray(dst, filterBits(dst, x, y.bits(), uint64(b2i(o == opAnd))))
	}
	dst := m.grabBits()
	*dst = *y.bits()
	if o == opOr {
		return m.storeBits(dst, addBits(dst, x, int(y.card)))
	}
	return m.storeBits(dst, flipBits(dst, x, int(y.card)))
}

func (m *memory) arrayRuns(o op, x []uint16, y []run) container {
	switch o {
	case opAnd:
		dst := m.grabArray(len(x))
		return m.storeArray(dst, arrayInRuns(dst, x, y))
	case opAndNot:
		dst := m.grabArray(len(x))
		return m.storeArray(dst, arrayOutsideRuns(dst, x, y))
	}
	dst, xs := m.grabWithArray(x, len(y))
	var n, card int
	if o == opOr {
		n, card = unionRuns(dst, xs, y)
	} else {
		n, card = xorRuns(dst, xs, y)
	}
	return m.storeRuns(dst, n, card)
}

// grabWithArray grabs room for the result of combining a, as runs, with another
// list of runs. It returns the runs in a too, in the room that is to spare.
func (m *memory) grabWithArray(a []uint16, other int) (dst, as []run) {
	dst = m.grabRuns(len(a) + other + 1)
	as = spareRuns(dst)
	return dst, as[:arrayToRuns(as, a)]
}

func (m *memory) runs(o op, x, y []run) container {
	dst := m.grabRuns(len(x) + len(y) + 1)
	var n, card int
	switch o {
	case opAnd:
		n, card = intersectRuns(dst, x, y)
	case opOr:
		n, card = unionRuns(dst, x, y)
	case opXor:
		n, card = xorRuns(dst, x, y)
	default:
		n, card = subtractRuns(dst, x, y)
	}
	return m.storeRuns(dst, n, card)
}

func (m *memory) bitsRuns(o op, x, y *container) container {
	rs := y.runs()
	if o == opAnd && y.card <= arrayMax { // few values: look each one up
		dst := m.grabArray(int(y.card))
		return m.storeArray(dst, runsInBits(dst, rs, x.bits()))
	}
	if y.card == containerSpan && o != opXor { // y has every value
		switch o {
		case opAnd:
			return m.storeCopy(x)
		case opOr:
			return m.storeCopy(y)
		default:
			return container{}
		}
	}
	dst := m.grabBits()
	*dst = *x.bits()
	switch o {
	case opAnd:
		at := 0
		for _, r := range rs {
			if at < r.start() {
				clearRange(dst, at, r.start())
			}
			at = r.end()
		}
		if at < containerSpan {
			clearRange(dst, at, containerSpan)
		}
	case opOr:
		setRuns(dst, rs)
	case opXor:
		for _, r := range rs {
			flipRange(dst, r.start(), r.end())
		}
	case opAndNot:
		for _, r := range rs {
			clearRange(dst, r.start(), r.end())
		}
	}
	return m.storeBits(dst, popcount(dst[:]))
}

// runsInBits writes the values of the runs that are set in w. dst needs room for
// all of the runs' values.
func runsInBits(dst []uint16, rs []run, w *words) int {
	k := 0
	for _, r := range rs {
		for v := r.start(); v < r.end(); v++ {
			dst[k] = uint16(v)
			k += int(w[v>>6] >> (v & 63) & 1)
		}
	}
	return k
}

// AndAll returns the values in every one of the sets. Of no sets, it is empty.
func AndAll(dst *Bitmap, sets ...*Bitmap) *Bitmap {
	switch len(sets) {
	case 0:
		return finish(dst, begin(dst, dst != nil))
	case 1:
		if dst == nil {
			return newCopy(&sets[0].set)
		}
		s := begin(dst, dst != sets[0])
		s.copyFrom(&sets[0].set)
		return finish(dst, s)
	case 2:
		return And(dst, sets[0], sets[1])
	}
	var atRoom [16]int
	at := append(atRoom[:0], make([]int, len(sets))...)
	if !nextInAll(sets, at) {
		return finish(dst, begin(dst, dst != nil))
	}
	s := begin(dst, dst != nil && !slices.Contains(sets, dst))
	s.andAll(sets, at)
	return finish(dst, s)
}

// andAll makes s, which is empty and not one of the sets, the values in all of
// them. at is from nextInAll. It takes one key at a time, so it computes nothing for
// a key that any of the sets is without.
func (s *set) andAll(sets []*Bitmap, at []int) {
	t, u := begin(nil, false), begin(nil, false)
	var room [16]container
	cs := room[:0]
	for more := true; more; more = nextInAll(sets, at) {
		cs = cs[:0]
		for i, b := range sets {
			cs = append(cs, b.at(at[i]))
		}
		s.add(sets[0].keys()[at[0]], s.mem.andAll(cs, &t.mem, &u.mem))
		for i := range at {
			at[i]++
		}
	}
	release(t)
	release(u)
}

// nextInAll moves at, a position in the keys of each set, forward to the next key
// that all of them have. It returns false if there is none.
func nextInAll(sets []*Bitmap, at []int) bool {
	if at[0] >= len(sets[0].keys()) {
		return false
	}
	key := sets[0].keys()[at[0]]
	for i, agree := 1, 1; agree < len(sets); i++ {
		if i == len(sets) {
			i = 0
		}
		keys := sets[i].keys()
		at[i] = seek(keys, at[i], key)
		if at[i] >= len(keys) {
			return false
		}
		agree++
		if keys[at[i]] != key {
			key, agree = keys[at[i]], 1
		}
	}
	return true
}

// andAll returns the values in all of the containers, which it reorders. There are
// at least two. It overwrites t and u.
func (m *memory) andAll(cs []container, t, u *memory) container {
	// Starting from the smallest keeps every step small.
	slices.SortFunc(cs, func(a, b container) int { return cmp.Compare(a.card, b.card) })
	var room [8]*words
	c := cs[0]
	for cs = cs[1:]; ; {
		n := 1 // of the containers, combined with c at once
		if c.kind == bitsKind {
			xs := append(room[:0], c.bits())
			for i := 0; i < min(len(cs), len(room)-1) && cs[i].kind == bitsKind; i++ {
				xs = append(xs, cs[i].bits())
			}
			n = atOnce(opAnd, xs) - 1
		}
		into := m
		if n < len(cs) {
			t.reset()
			into = t
		}
		if n == 1 {
			c = into.apply(opAnd, &c, &cs[0])
		} else {
			dst := into.grabBits()
			c = into.storeBits(dst, combineBitsets(opAnd, dst, room[:n+1]))
		}
		if cs = cs[n:]; len(cs) == 0 || c.card == 0 {
			return c
		}
		t, u = u, t
	}
}

// atOnce returns how many of the bitsets, from the first on, are best combined by o,
// which is opAnd or opOr, at once. It is all of them, up to 8, or 2.
func atOnce(o op, xs []*words) int {
	if len(xs) < 4 {
		return 2
	}
	// The first two may leave nearly nothing to do for the others, because they share few
	// values or have nearly all of them. A few of their words tell.
	const step = 128
	x, y, open := xs[0], xs[1], 0
	for i := 0; i < bitsWords; i += step {
		if o == opAnd {
			open += bits.OnesCount64(x[i] & y[i])
		} else {
			open += bits.OnesCount64(^(x[i] | y[i]))
		}
	}
	if open <= arrayMax/step {
		return 2
	}
	return len(xs)
}

// combineBitsets writes the result of o, which is opAnd or opOr, for up to 8 bitsets to
// dst, which may be one of them, and returns the number of values.
func combineBitsets(o op, dst *words, xs []*words) int {
	if len(xs) == 2 {
		return combine(o, dst, xs[0], xs[1])
	}
	var eight [8]*words
	for i := copy(eight[:], xs); i < len(eight); i++ {
		eight[i] = xs[0] // which changes nothing
	}
	return combineEight(o, dst, &eight)
}

// OrAll returns the values in any of the sets.
func OrAll(dst *Bitmap, sets ...*Bitmap) *Bitmap {
	switch len(sets) {
	case 0, 1:
		return AndAll(dst, sets...) // the same
	case 2:
		return Or(dst, sets[0], sets[1])
	}
	s := begin(dst, dst != nil && !slices.Contains(sets, dst))
	s.orAll(sets)
	return finish(dst, s)
}

// orAll makes s, which is empty and not one of the sets, the values in any of
// them.
func (s *set) orAll(sets []*Bitmap) {
	total := 0
	for _, b := range sets {
		total += len(b.keys())
	}
	if len(sets)*total <= 1024 {
		s.orFew(sets, total)
		return
	}

	// This is a counting sort of the containers by key. The counts are only for
	// keys that are there, and rank gives the place of each among those.
	var there words
	for _, b := range sets {
		setBits(&there, b.keys())
	}
	var before [bitsWords]uint16 // the keys in earlier words
	keys := 0
	for i, w := range there {
		before[i] = uint16(keys)
		keys += bits.OnesCount64(w)
	}
	rank := func(key uint16) int {
		return int(before[key>>6]) + onesBelow(there[key>>6], key&63)
	}
	room := sorting.Get().(*sortRoom)
	if most := tinyMax(keys, total); most > 0 && mostlyTiny(sets, total, most) {
		s.reserve(keys)
		entries, into := s.extend(keys)
		extract(into, &there)
		s.orTiny(entries, sets, rank, room)
		releaseSortRoom(room)
		return
	}
	ends := resized(&room.ends, keys)
	clear(ends)
	for _, b := range sets {
		for _, key := range b.keys() {
			ends[rank(key)]++
		}
	}
	at := 0
	for i, n := range ends {
		ends[i] = at // where the first goes, and in the end where the last went
		at += n
	}
	all := resized(&room.all, total)
	for _, b := range sets {
		for i, key := range b.keys() {
			r := rank(key)
			all[ends[r]] = b.at(i)
			ends[r]++
		}
	}

	s.reserve(keys)
	entries, into := s.extend(keys)
	extract(into, &there)
	t := begin(nil, false)
	from := 0
	for i, end := range ends {
		c := s.mem.orAll(all[from:end], &t.mem)
		entries[i] = s.mem.entry(&c)
		from = end
	}
	release(t)
	if cap(room.all) <= maxSortCap {
		clear(all) // so that it does not keep the sets alive
	}
	releaseSortRoom(room)
}

// bitsetKeys is the most keys that orTiny has a bitset for, which take 2 MB.
const bitsetKeys = 256

// tinyMax returns the most values in a container that take less time to set in a bitset
// for each key than to sort by key. It is 0 if sorting always takes less, because there
// are few containers for each key. Up to 64 bitsets fit in the cache that is next to the
// processor's core, and with those it is worth it more often.
func tinyMax(keys, total int) int {
	switch {
	case keys <= 64 && total >= 32*keys:
		return 64
	case keys <= bitsetKeys && total >= 64*keys:
		return 16
	}
	return 0
}

// mostlyTiny reports whether nearly all of the containers, of which there are total, have
// at most so many values. It gives up soon if many do not.
func mostlyTiny(sets []*Bitmap, total, most int) bool {
	others := total / 32
	for _, b := range sets {
		for _, e := range b.entries() {
			if int(e.card) > most {
				if others--; others < 0 {
					return false
				}
			}
		}
	}
	return true
}

// orTiny is orAll for many containers with few values each. It sets the values in one
// bitset for each key, in the order they come, so there is nothing to sort.
func (s *set) orTiny(entries []entry, sets []*Bitmap, rank func(uint16) int, room *sortRoom) {
	all := resized(&room.bits, len(entries))
	clear(all)
	var anyRuns [bitsetKeys]bool
	for _, b := range sets {
		for i, key := range b.keys() {
			c, r := b.at(i), rank(key)
			w := &all[r]
			switch c.kind {
			case arrayKind:
				if c.len > 8 {
					setBits(w, c.array())
					break
				}
				for _, v := range c.array() {
					w[v>>6] |= 1 << (v & 63)
				}
			case bitsKind:
				for i, v := range c.bits() {
					w[i] |= v
				}
			default:
				setRuns(w, c.runs())
				anyRuns[r] = true
			}
		}
	}
	for i := range all {
		dst := s.mem.grabBits()
		// *dst = all[i] can crash on s390x before Go 1.28. The compiler works out where all[i]
		// ends before it calls grabBits, and the garbage collector refuses an address past
		// the end (go.dev/issue/83097).
		copy(dst[:], all[i][:])
		c := s.mem.storeUnion(dst, popcount(dst[:]), anyRuns[i])
		entries[i] = s.mem.entry(&c)
	}
}

// sortRoom is what orAll sorts containers in, or the bitsets of orTiny.
type sortRoom struct {
	ends []int
	all  []container
	bits []words
}

var sorting = sync.Pool{New: func() any { return new(sortRoom) }}

const maxSortCap = 1 << 16

func releaseSortRoom(room *sortRoom) {
	if cap(room.ends) > maxSortCap {
		room.ends = nil
	}
	if cap(room.all) > maxSortCap {
		room.all = nil
	}
	if cap(room.bits) > maxPoolMem/bitsBytes {
		room.bits = nil
	}
	sorting.Put(room)
}

// resized returns *s with length n. Its elements can have any value.
func resized[T any](s *[]T, n int) []T {
	*s = slices.Grow((*s)[:0], n)[:n]
	return *s
}

// orFew is orAll for sets with only a few keys, total between them. It finds each key
// by looking at all of the sets, which is faster than preparing to sort the keys.
func (s *set) orFew(sets []*Bitmap, total int) {
	s.reserve(total)
	t := begin(nil, false)
	var atRoom [16]int
	at := append(atRoom[:0], make([]int, len(sets))...) // the next key of each set
	var room [16]container
	cs := room[:0]
	for total > 0 {
		cs = cs[:0]
		var key uint16
		for i, b := range sets {
			keys := b.keys()
			if at[i] == len(keys) {
				continue
			}
			if k := keys[at[i]]; len(cs) == 0 || k < key {
				key, cs = k, cs[:0]
			} else if k > key {
				continue
			}
			cs = append(cs, b.at(at[i]))
		}
		for i, b := range sets {
			if keys := b.keys(); at[i] < len(keys) && keys[at[i]] == key {
				at[i]++
			}
		}
		total -= len(cs)
		s.add(key, s.mem.orAll(cs, &t.mem))
	}
	release(t)
}

// orAll returns the values in any of the containers. There is at least one. It
// overwrites t.
func (m *memory) orAll(cs []container, t *memory) container {
	switch len(cs) {
	case 1:
		return m.storeCopy(&cs[0])
	case 2:
		return m.apply(opOr, &cs[0], &cs[1])
	}
	total, arrays, anyRuns := 0, true, false
	for i := range cs {
		c := &cs[i]
		if c.card == containerSpan {
			return m.storeCopy(c)
		}
		total += int(c.card)
		arrays = arrays && c.kind == arrayKind
		anyRuns = anyRuns || c.kind == runsKind
	}
	if arrays && (len(cs) <= 8 && total <= arrayMax || len(cs) <= mergedArrays && total <= 512) {
		return m.orArrays(cs, total, t)
	}

	// The union of many containers is often full, and then the rest of them need no
	// look. Those that add the most for their size go first.
	dst := m.grabBits()
	card, added := orBitsets(dst, cs), 0 // the values counted, and at most how many since then
	for _, kind := range [2]kind{runsKind, arrayKind} {
		for i := 0; i < len(cs) && card < containerSpan; i++ {
			c := &cs[i]
			if c.kind != kind {
				continue
			}
			if kind == runsKind {
				setRuns(dst, c.runs())
			} else {
				setBits(dst, c.array())
			}
			added += int(c.card)
			if added > arrayMax && card+added >= containerSpan { // it may be full
				card, added = popcount(dst[:]), 0
			}
		}
	}
	if added > 0 {
		card = popcount(dst[:])
	}
	return m.storeUnion(dst, card, anyRuns)
}

// orBitsets makes dst the union of the bitsets among the containers, and returns the
// number of values. It stops once dst is full.
func orBitsets(dst *words, cs []container) int {
	var room [8]*words
	xs, card := room[:0], 0
	for {
		for ; len(cs) > 0 && len(xs) < len(room); cs = cs[1:] {
			if c := &cs[0]; c.kind == bitsKind {
				if xs = append(xs, c.bits()); len(xs) == 1 {
					card = int(c.card)
				}
			}
		}
		if len(xs) < 2 {
			break
		}
		n := atOnce(opOr, xs)
		if card = combineBitsets(opOr, dst, xs[:n]); card == containerSpan {
			return card
		}
		xs = append(room[:0], xs[n-1:]...)
		xs[0] = dst
	}
	if len(xs) == 0 {
		*dst = words{}
	} else if xs[0] != dst {
		*dst = *xs[0]
	}
	return card
}

// storeUnion stores dst, which is from grabBits and has card values. anyRuns is whether
// any of the containers it was made of has runs.
func (m *memory) storeUnion(dst *words, card int, anyRuns bool) container {
	if card == containerSpan {
		rs := m.grabRuns(1)
		rs[0] = newRun(0, containerSpan)
		return m.storeRuns(rs, 1, containerSpan)
	}
	// Listing many runs takes longer than making the union, so that is left to Clone
	// unless it saves a lot.
	if anyRuns && 4*bitsRunCount(dst) < plainSize(card)/8 {
		return m.storeBitsSmallest(dst, card)
	}
	return m.storeBits(dst, card)
}

// mergedArrays is the most arrays that orArrays takes. Merging arrays is faster than
// setting their values in a bitset and reading it back if either there are few of
// them and the result is sure to be an array, or they have few values.
const mergedArrays = 32

// orArrays returns the values in any of the arrays. There are at least two, with
// total values between them. It overwrites t.
func (m *memory) orArrays(cs []container, total int, t *memory) container {
	var as [mergedArrays][]uint16 // the largest first
	insert := func(n int, a []uint16) {
		for ; n > 0 && len(as[n-1]) < len(a); n-- {
			as[n] = as[n-1]
		}
		as[n] = a
	}
	for i := range cs {
		insert(i, cs[i].array())
	}

	// Merging the two smallest each time moves the fewest values. Of n arrays those
	// have at most 2/n of the values, and the sum of that for n from len(cs) down to
	// 3 is less than 1 more than the levels in a balanced tree.
	t.reset()
	spare := t.grabArray((1+bits.Len(uint(len(cs)-1)))*total + mergeRoom)
	for n := len(cs) - 1; n > 1; n-- {
		k := union(spare, as[n], as[n-1])
		insert(n-1, spare[:k])
		spare = spare[k:]
	}
	dst := m.grabArray(total + mergeRoom)
	return m.storeArray(dst, union(dst, as[0], as[1]))
}
