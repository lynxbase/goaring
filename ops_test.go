// SPDX-License-Identifier: Apache-2.0

package goaring

import (
	"fmt"
	"maps"
	"math"
	"math/rand/v2"
	"runtime"
	"runtime/debug"
	"slices"
	"sync"
	"testing"
	"unsafe"
)

var operations = []struct {
	name  string
	f     func(dst, a, b *Bitmap) *Bitmap
	count func(a, b *Bitmap) uint64
	keep  func(inA, inB bool) bool
}{
	{"And", And, AndCount, func(a, b bool) bool { return a && b }},
	{"Or", Or, OrCount, func(a, b bool) bool { return a || b }},
	{"Xor", Xor, XorCount, func(a, b bool) bool { return a != b }},
	{"AndNot", AndNot, AndNotCount, func(a, b bool) bool { return a && !b }},
}

func TestOperations(t *testing.T) {
	eachSeed(t, rounds(150), func(t *testing.T, seed uint64) {
		r := random(seed)
		x, y := randomValues(r, 4), randomValues(r, 4)
		if r.IntN(8) == 0 {
			y = append([]uint32(nil), x...) // equal sets, perhaps laid out differently
		}
		a, b := build(t, r, x), build(t, r, y)
		reused := build(t, r, randomValues(r, 3))
		for _, o := range operations {
			want := combineSorted(x, y, o.keep)
			fresh := o.f(nil, a, b)
			check(t, o.name+" new", fresh, want)
			if n := o.count(a, b); n != uint64(len(want)) {
				t.Fatalf("seed %d: %sCount = %d, want %d", seed, o.name, n, len(want))
			}
			if got := o.f(reused, a, b); got != reused {
				t.Fatalf("%s did not return its destination", o.name)
			}
			check(t, o.name+" reused", reused, want)

			left, right := a.Clone(), b.Clone()
			check(t, o.name+" into a", o.f(left, left, b), want)
			check(t, o.name+" into b", o.f(right, a, right), want)
			both := a.Clone()
			check(t, o.name+" of a with itself", o.f(both, both, both), combineSorted(x, x, o.keep))
			// Later operations must not write to memory that earlier results use.
			check(t, o.name+" new, later", fresh, want)
		}
		check(t, "a afterwards", a, x)
		check(t, "b afterwards", b, y)

		both := combineSorted(x, y, func(a, b bool) bool { return a && b })
		if got := Intersects(a, b); got != (len(both) > 0) {
			t.Fatalf("seed %d: Intersects = %v", seed, got)
		}
		if got := Subset(a, b); got != (len(both) == len(x)) {
			t.Fatalf("seed %d: Subset = %v", seed, got)
		}
		if !Subset(And(nil, a, b), a) || !Subset(a, Or(nil, a, b)) {
			t.Fatalf("seed %d: Subset is false for a subset", seed)
		}
		if got := Equal(a, b); got != slices.Equal(x, y) {
			t.Fatalf("seed %d: Equal = %v", seed, got)
		}
		if !Equal(a, a.Clone()) {
			t.Fatalf("seed %d: not equal to its clone", seed)
		}
	})
}

// A container with every value settles an operation, and so does a set with few keys.
func TestShortOperands(t *testing.T) {
	t.Parallel()
	r := random(21)
	full := FromRange(containerSpan, 2*containerSpan)
	everything := slices.Collect(full.All())
	for _, density := range []uint64{0, 0x0100_0000_0000_0100, 0x5555_5555_5555_5555, 1<<40 - 1, math.MaxUint64} {
		b := FromWords(slices.Repeat([]uint64{density}, 100*bitsWords))
		few := Of(5, containerSpan+r.Uint32N(containerSpan), 1<<30)
		for _, pair := range [][2]*Bitmap{{b, full}, {b, few}, {full, few}} {
			x, y := pair[0], pair[1]
			a, b := slices.Collect(x.All()), slices.Collect(y.All())
			for _, o := range operations {
				check(t, o.name, o.f(nil, x, y), combineSorted(a, b, o.keep))
				check(t, o.name+" the other way round", o.f(new(Bitmap), y, x), combineSorted(b, a, o.keep))
			}
		}
	}
	check(t, "full", full, everything) // no result was written to it
}

// Sets that differ in one value have the same keys, and may have as many values.
func TestAlmostEqual(t *testing.T) {
	t.Parallel()
	for name, b := range map[string]*Bitmap{
		"array":  Of(1, 70000, 70002, 70004),
		"bitset": Or(nil, Of(1), FromWords(slices.Repeat([]uint64{0x5555555555555555}, 2*bitsWords))),
		"runs":   FromRange(1, 70005),
	} {
		other := Xor(nil, b, Of(70004, 70005)) // 70005 for 70004
		more := Or(nil, b, Of(70005))
		if other.Count() != b.Count() || Equal(b, other) || Equal(other, b) || Equal(b, more) {
			t.Errorf("%s: equal to another set", name)
		}
		// The same values as runs, whether that is the smallest layout or not.
		asRuns := new(Bitmap)
		s := begin(asRuns, true)
		for i, key := range b.keys() {
			c := b.at(i)
			w := runWriter{dst: make([]run, c.countRuns())}
			c.eachRun(func(start, end int) bool { w.add(start, end); return true })
			w.flush()
			s.add(key, s.mem.storeCopy(&container{unsafe.Pointer(unsafe.SliceData(w.dst)), shape{c.card, uint16(w.n), runsKind}}))
		}
		finish(asRuns, s)
		if !Equal(b, asRuns) || !Equal(asRuns, b) || !Equal(asRuns, asRuns.Clone()) || Equal(asRuns, other) {
			t.Errorf("%s: wrong about the same values as runs", name)
		}
	}
}

// Many runs in a gap of a bitset need one search of it.
func TestIntersectsGap(t *testing.T) {
	t.Parallel()
	low, high := new(Builder), new(Builder)
	for v := uint64(0); v < 15000; v += 8 {
		low.AddRange(v, v+4)
	}
	for v := uint32(40000); v < 60000; v += 2 {
		high.Add(v)
	}
	runs, bitset := low.Bitmap(nil), high.Bitmap(nil)
	if runs.at(0).kind != runsKind || bitset.at(0).kind != bitsKind {
		t.Fatal("other layouts than meant")
	}
	if Intersects(runs, bitset) || Intersects(bitset, runs) {
		t.Error("they share nothing")
	}
	for _, v := range []uint32{0, 3, 14995} {
		if !Intersects(runs, Or(nil, bitset, Of(v))) {
			t.Errorf("they share %d", v)
		}
	}
	if Intersects(runs, Or(nil, bitset, Of(4, 14996, 39999))) {
		t.Error("values between the runs are not in them")
	}
}

func TestManySets(t *testing.T) {
	eachSeed(t, rounds(150), func(t *testing.T, seed uint64) {
		r := random(seed)
		var sets []*Bitmap
		var values [][]uint32
		for range r.IntN(7) {
			v := randomValues(r, 3)
			if len(values) > 0 && r.IntN(2) == 0 { // so that the intersection has something
				v = combineSorted(v, values[0], func(a, b bool) bool { return a || b })
			}
			values = append(values, v)
			sets = append(sets, build(t, r, v))
		}
		all, anyOf := []uint32{}, []uint32{}
		for i, v := range values {
			if i == 0 {
				all = v
			}
			all = combineSorted(all, v, func(a, b bool) bool { return a && b })
			anyOf = combineSorted(anyOf, v, func(a, b bool) bool { return a || b })
		}
		order := slices.Clone(sets)
		check(t, "AndAll", AndAll(nil, sets...), all)
		check(t, "OrAll", OrAll(nil, sets...), anyOf)
		if !slices.Equal(order, sets) {
			t.Fatal("the caller's slice was changed")
		}
		var dst Bitmap
		check(t, "AndAll reused", AndAll(&dst, sets...), all)
		check(t, "OrAll reused", OrAll(&dst, sets...), anyOf)
		for i := range sets {
			check(t, "operand", sets[i], values[i])
		}
		if len(sets) > 0 {
			i := r.IntN(len(sets))
			c := sets[i].Clone()
			sets[i] = c
			check(t, "AndAll in place", AndAll(c, sets...), all)
			sets[i] = build(t, r, values[i])
			check(t, "OrAll in place", OrAll(sets[i], sets...), anyOf)
		}
	})
}

func TestFlip(t *testing.T) {
	t.Parallel()
	for seed := range uint64(rounds(150)) {
		r := random(seed)
		x := randomValues(r, 4)
		a := build(t, r, x)
		lo := uint64(r.IntN(6 << 16))
		if len(x) > 0 && r.IntN(2) == 0 {
			lo = uint64(x[r.IntN(len(x))])
		}
		hi := lo + uint64(r.IntN(3<<16))
		if r.IntN(10) == 0 {
			hi = maxValues + 5
			lo = max(lo, maxValues-3<<16)
		}
		var span []uint32
		for v := lo; v < min(hi, maxValues); v++ {
			span = append(span, uint32(v))
		}
		check(t, "FromRange", FromRange(lo, hi), span)
		want := combineSorted(x, span, func(a, b bool) bool { return a != b })
		check(t, "Flip", Flip(nil, a, lo, hi), want)
		check(t, "Flip in place", Flip(a, a, lo, hi), want)
	}
	if n := Flip(nil, new(Bitmap), 0, 1<<32).Count(); n != 1<<32 {
		t.Fatalf("complement of nothing has %d values", n)
	}
	if !FromRange(5, 5).IsEmpty() || !FromRange(9, 2).IsEmpty() || !FromRange(1<<33, 1<<34).IsEmpty() {
		t.Fatal("empty range has values")
	}
}

func TestShift(t *testing.T) {
	t.Parallel()
	for seed := range uint64(rounds(150)) {
		r := random(seed)
		x := randomValues(r, 4)
		a := build(t, r, x)
		by := int64(r.IntN(5<<16) - 5<<15)
		switch r.IntN(4) {
		case 0:
			by &^= 0xffff
		case 1:
			by &^= 63
		case 2:
			if len(x) > 0 { // move one value to the very edge
				v := int64(x[r.IntN(len(x))])
				by = -v
				if v > 1<<31 {
					by = maxValues - 1 - v
				}
			}
		}
		want := []uint32{}
		for _, v := range x {
			if to := int64(v) + by; 0 <= to && to < maxValues {
				want = append(want, uint32(to))
			}
		}
		check(t, "Shift", Shift(nil, a, by), want)
		check(t, "operand", a, x)
		check(t, "Shift in place", Shift(a, a, by), want)
	}
	a := Of(0, 7, 1<<32-1)
	for by, want := range map[int64][]uint32{
		maxValues - 1:    {1<<32 - 1},
		-(maxValues - 1): {0},
		maxValues:        {},
		-maxValues:       {},
		-1 << 63:         {},
		1 << 16:          {1 << 16, 1<<16 + 7},
		-1 << 16:         {1<<32 - 1 - 1<<16},
		1:                {1, 8},
		-1:               {6, 1<<32 - 2},
		1<<63 - 1:        {},
	} {
		check(t, "extreme Shift", Shift(nil, a, by), want)
	}
}

// Reusing a destination settles into making no allocations.
func TestNoAllocation(t *testing.T) {
	if raceEnabled {
		t.Skip("sync.Pool drops values at random under the race detector")
	}
	r := random(1)
	var a, b *Bitmap
	for a == nil || len(a.keys()) < 3 || len(b.keys()) < 3 {
		a, b = build(t, r, randomValues(r, 4)), build(t, r, randomValues(r, 4))
	}
	encoded, _ := a.MarshalBinary()
	long, one := Shift(nil, FromRange(0, 200*containerSpan), 7), Of(5<<16, 6<<16) // long has a search of its own
	var dst, opened Bitmap
	buf := make([]uint32, 256)
	for name, f := range map[string]func(){
		"operations": func() {
			for _, o := range operations {
				o.f(&dst, a, b)
				o.count(a, b)
			}
		},
		"in place": func() { And(&dst, &dst, a); Or(&dst, &dst, b) },
		"flip":     func() { Flip(&dst, a, 100, 200000) },
		"shift":    func() { Shift(&dst, a, 12345) },
		"comparisons": func() {
			AndCount(long, one)
			Intersects(a, b)
			Subset(a, b)
		},
		"cursor": func() {
			c := a.Cursor()
			for c.Fill(buf) > 0 {
				c.Seek(uint32(c.Pos()))
			}
		},
		"reopen": func() {
			if _, err := opened.Reopen(encoded); native && err != nil {
				t.Fatal(err)
			}
		},
	} {
		for range 5 {
			f()
		}
		if n := testing.AllocsPerRun(50, f); n >= 1 {
			t.Errorf("%s: %v allocations", name, n)
		}
	}
}

func TestPoolCaps(t *testing.T) {
	even := make([]uint64, 200*bitsWords)
	for i := range even {
		even[i] = 0x5555555555555555
	}
	manyBits := FromWords(even)
	manyKeys := FromRange(0, 6000<<16)
	if got := Or(nil, manyBits, manyKeys); got.Count() != manyKeys.Count() {
		t.Fatalf("Or count = %d, want %d", got.Count(), manyKeys.Count())
	}

	encodedKeys, _ := manyKeys.MarshalBinary()
	smallData, _ := Of(1).MarshalBinary()
	dst := manyBits.Clone()
	if _, err := dst.Reopen(encodedKeys); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.Reopen(smallData); err != nil {
		t.Fatal(err)
	}

	sets300 := slices.Repeat([]*Bitmap{FromRange(0, 300<<16)}, 300)
	if got := OrAll(nil, sets300...); got.Count() != 300<<16 {
		t.Fatalf("OrAll count = %d, want %d", got.Count(), 300<<16)
	}
	a60k := FromRange(0, 60000<<16)
	a65k := FromRange(0, 65536<<16)
	OrAll(nil, a60k, a60k, a60k)
	OrAll(nil, a65k, a65k, a65k)

	tiny := make([]uint32, 200)
	for i := range tiny {
		tiny[i] = uint32(i) << 16
	}
	tiny200, err := FromSorted(tiny)
	if err != nil {
		t.Fatal(err)
	}
	if got := OrAll(nil, slices.Repeat([]*Bitmap{tiny200}, 64)...); got.Count() != 200 {
		t.Fatalf("OrAll tiny count = %d, want 200", got.Count())
	}

	for name, pool := range map[string]*sync.Pool{"scratch": &scratch, "opening": &opening} {
		for range 32 {
			s := pool.Get().(*set)
			if s.mem.size > maxPoolMem || (s.mem.size == 0 && s.mem.chunk != nil) {
				t.Fatalf("%s retained mem.size=%d chunk=%p", name, s.mem.size, s.mem.chunk)
			}
			if s.room > maxPoolRoom || (s.room == 0 && s.index != nil) {
				t.Fatalf("%s retained room=%d index=%p", name, s.room, s.index)
			}
		}
	}
	for range 32 {
		room := sorting.Get().(*sortRoom)
		if cap(room.all) > maxSortCap || cap(room.ends) > maxSortCap || cap(room.bits) > maxPoolMem/bitsBytes {
			t.Fatalf("sorting retained caps all=%d ends=%d bits=%d", cap(room.all), cap(room.ends), cap(room.bits))
		}
	}
}

// Under the race detector this shows that sharing needs no locks.
func TestSharedReads(t *testing.T) {
	t.Parallel()
	r := random(3)
	x, y := randomValues(r, 4), randomValues(r, 4)
	a, b := build(t, r, x), build(t, r, y)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Go(func() {
			r := rand.New(rand.NewPCG(uint64(g), 9))
			var own Bitmap
			for range rounds(30) {
				o := operations[r.IntN(len(operations))]
				want := combineSorted(x, y, o.keep)
				for _, got := range []*Bitmap{o.f(nil, a, b), o.f(&own, a, b)} {
					if !slices.Equal(slices.Collect(got.All()), want) || problem(got) != nil {
						t.Errorf("%s is wrong when shared", o.name)
					}
				}
				Flip(&own, &own, 5, 500000)
				a.Clone()
				b.AppendBinary(nil)
			}
		})
	}
	wg.Wait()
	check(t, "a", a, x)
	check(t, "b", b, y)
}

// Unions of many sets take a way of their own if a container gets full before the
// last of them, and if they are all small.
func TestOrAllOfMany(t *testing.T) {
	t.Parallel()
	for seed := range uint64(rounds(200)) {
		r := random(seed)
		parts := 3 + r.IntN(60)
		limit := 1 << r.IntN(18) // for each value, one more than the largest
		full := r.IntN(2) == 0
		split := make([][]uint32, parts)
		seen := map[uint32]bool{}
		add := func(v uint32) {
			i := r.IntN(parts)
			split[i] = append(split[i], v)
			seen[v] = true
		}
		if full { // every value of the first container is in one of the sets
			for v := 0; v < containerSpan; {
				i, n := r.IntN(parts), min(1+r.IntN(limit), containerSpan-v)
				for range n {
					split[i] = append(split[i], uint32(v))
					seen[uint32(v)] = true
					v++
				}
			}
		}
		for range r.IntN(1000) {
			add(uint32(r.IntN(limit)))
		}
		sets := make([]*Bitmap, parts)
		for i, values := range split {
			slices.Sort(values)
			sets[i] = build(t, r, slices.Compact(values))
		}
		want := slices.Sorted(maps.Keys(seen))
		check(t, "OrAll", OrAll(nil, sets...), want)
		var dst Bitmap
		OrAll(&dst, sets...)
		check(t, "OrAll reused", OrAll(&dst, sets...), want)
	}
}

// Unions of a few sets find their keys in another way than those of many, and
// merge arrays when the result is sure to be one. Both limits are crossed here.
func TestOrAllOfFew(t *testing.T) {
	t.Parallel()
	var dst Bitmap
	for seed := range uint64(rounds(300)) {
		r := random(seed)
		sets := make([]*Bitmap, 3+r.IntN(40))
		keys := 1 + r.IntN(40)
		limit := 1 << (5 + r.IntN(12)) // for the low half of a value
		values := map[uint32]bool{}
		for i := range sets {
			own := map[uint32]bool{}
			// About as many as make the total cross arrayMax now and then.
			for range r.IntN(1 + 2*arrayMax*(1+r.IntN(keys))/len(sets)) {
				v := join(uint16(r.IntN(keys)*1009), uint16(r.IntN(limit)))
				own[v], values[v] = true, true
			}
			sets[i] = build(t, r, slices.Sorted(maps.Keys(own)))
		}
		want := slices.Sorted(maps.Keys(values))
		check(t, "OrAll", OrAll(nil, sets...), want)
		check(t, "OrAll reused", OrAll(&dst, sets...), want)
		i := r.IntN(len(sets))
		check(t, "OrAll in place", OrAll(sets[i], sets...), want)
	}
}

// Bitsets are combined up to eight at a time, unless the first two settle the answer.
func TestManyBitsets(t *testing.T) {
	t.Parallel()
	var dst Bitmap
	for seed := range uint64(rounds(100)) {
		r := random(seed)
		all, anyOf := new(words), new(words)
		setRange(all, 0, containerSpan)
		sets := make([]*Bitmap, 3+r.IntN(20))
		ors := r.IntN(6) // how full they are
		for i := range sets {
			w := new(words)
			for j := range w {
				w[j] = 0x5555555555555555 << (i & 1) // which the next settles
				if ors > 0 {
					w[j] = r.Uint64()
				}
				for range ors - 1 {
					w[j] |= r.Uint64()
				}
			}
			if r.IntN(8) == 0 { // some that are not bitsets
				start := r.IntN(containerSpan / 2)
				*w = words{}
				setRange(w, start, start+1+r.IntN(containerSpan/2))
			}
			for j := range w {
				all[j] &= w[j]
				anyOf[j] |= w[j]
			}
			sets[i] = Or(nil, FromWords(w[:]), Of(1<<20))
		}
		for _, o := range []struct {
			name string
			f    func(dst *Bitmap, sets ...*Bitmap) *Bitmap
			want *words
		}{{"AndAll", AndAll, all}, {"OrAll", OrAll, anyOf}} {
			want := slices.Collect(Or(nil, FromWords(o.want[:]), Of(1<<20)).All())
			check(t, o.name, o.f(nil, sets...), want)
			check(t, o.name+" reused", o.f(&dst, sets...), want)
			i := r.IntN(len(sets))
			in := slices.Clone(sets)
			in[i] = sets[i].Clone()
			check(t, o.name+" in place", o.f(in[i], in...), want)
		}
	}
}

// Unions of many sets with a few values each go through a bitset for each key.
func TestOrAllOfTiny(t *testing.T) {
	t.Parallel()
	var dst Bitmap
	for seed := range uint64(rounds(200)) {
		r := random(seed)
		sets := make([]*Bitmap, 200+r.IntN(1000))
		keys := 1 + r.IntN(1<<(1+r.IntN(9)))
		most := 2 + r.IntN(1<<(1+r.IntN(9)))
		spread := r.IntN(2) == 0 // each set has values for many keys, or for one
		values := map[uint32]bool{}
		for i := range sets {
			own := map[uint32]bool{}
			n := r.IntN(most)
			if r.IntN(100) == 0 { // some that are not tiny
				n = 2 * arrayMax
			}
			key := r.IntN(keys)
			for range n {
				if spread {
					key = r.IntN(keys)
				}
				v := join(uint16(key*127), uint16(r.IntN(containerSpan)))
				own[v], values[v] = true, true
			}
			sets[i] = build(t, r, slices.Sorted(maps.Keys(own)))
		}
		if r.IntN(4) == 0 { // a full container
			i := r.IntN(len(sets))
			sets[i] = Or(nil, sets[i], FromRange(0, containerSpan))
			for v := range uint32(containerSpan) {
				values[v] = true
			}
		}
		want := slices.Sorted(maps.Keys(values))
		check(t, "OrAll", OrAll(nil, sets...), want)
		check(t, "OrAll reused", OrAll(&dst, sets...), want)
		i := r.IntN(len(sets))
		check(t, "OrAll in place", OrAll(sets[i], sets...), want)
	}
}

func TestCursorSkipsContainers(t *testing.T) {
	t.Parallel()
	for seed := range uint64(rounds(100)) {
		r := random(seed)
		values := make([]uint32, 1+r.IntN(3000))
		for i := range values {
			values[i] = r.Uint32() >> r.IntN(12)
		}
		slices.Sort(values)
		values = slices.Compact(values)
		b := build(t, r, values)
		c := b.Cursor()
		for at := 0; ; {
			v := uint32(0)
			if at < len(values) {
				v = values[at] + r.Uint32()>>(3+r.IntN(28))
			}
			c.Seek(v)
			for at < len(values) && values[at] < v {
				at++
			}
			if r.IntN(3) == 0 {
				if got := c.Pos(); got != uint64(at) {
					t.Fatalf("position %d, want %d", got, at)
				}
			}
			got, ok := c.Next()
			if ok != (at < len(values)) || ok && got != values[at] {
				t.Fatalf("Next gave %d, %v at %d of %d", got, ok, at, len(values))
			}
			if !ok {
				break
			}
			at++
		}
	}
}

// Sets of many small containers, of which they share none, some or most.
func TestManyKeys(t *testing.T) {
	t.Parallel()
	var dst Bitmap
	for seed := range uint64(rounds(300)) {
		r := random(seed)
		keys := 40 << r.IntN(10)
		pick := func() map[uint32]bool {
			in := map[uint32]bool{}
			for range 1 + r.IntN(400) {
				key := uint32(r.IntN(keys))
				for range 1 + r.IntN(3) {
					in[key<<16|uint32(r.IntN(4))] = true
				}
			}
			return in
		}
		x, y := pick(), pick()
		var both, onlyX []uint32
		for v := range x {
			if y[v] {
				both = append(both, v)
			} else {
				onlyX = append(onlyX, v)
			}
		}
		slices.Sort(both)
		slices.Sort(onlyX)
		a, b := Of(slices.Collect(maps.Keys(x))...), Of(slices.Collect(maps.Keys(y))...)
		if seed%2 == 0 { // as it is when loaded, with nothing between containers
			data, _ := a.MarshalBinary()
			a = new(Bitmap)
			if err := a.UnmarshalBinary(data); err != nil {
				t.Fatal(err)
			}
		}
		check(t, "And", And(nil, a, b), both)
		check(t, "And reused", And(&dst, a, b), both)
		check(t, "AndNot", AndNot(nil, a, b), onlyX)
		check(t, "AndNot reused", AndNot(&dst, a, b), onlyX)
		check(t, "AndNot in place", AndNot(a, a, b), onlyX)
	}
}

// TestOrTinyUnderCollection joins sets while the garbage collector runs, and while the
// memory after the bitsets is unused. An address just past their end that is kept for
// later then stops the program.
func TestOrTinyUnderCollection(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(1))
	want := Of(1, 5, 9)
	full := newMemory(make([]byte, 1<<20)) // getting more memory than this starts a collection
	full.off = full.size
	for range 4 {
		rooms := make([]sortRoom, 64)
		for i := range rooms {
			rooms[i].bits = make([]words, 1)
		}
		for i := 1; i < len(rooms); i += 2 {
			rooms[i].bits = nil // becomes the unused memory
		}
		runtime.GC()
		for i := 0; i < len(rooms); i += 2 {
			got := Bitmap{set: set{mem: full}}
			got.reserve(1)
			entries, keys := got.extend(1)
			keys[0] = 0
			got.orTiny(entries, []*Bitmap{want}, func(uint16) int { return 0 }, &rooms[i])
			if !got.Equal(want) {
				t.Fatalf("got %v, want %v", &got, want)
			}
		}
	}
}

// BenchmarkOrAll makes unions of many sets, from tiny ones to those that orTiny leaves to
// the sort by key. The names have the number of sets, the values in each and the span they
// are from.
func BenchmarkOrAll(b *testing.B) {
	for _, c := range []struct{ sets, values, span int }{
		{14000, 1, 77537},
		{14000, 3, 77537},
		{14000, 1, 1 << 22},
		{14000, 32, 77537},
		{14000, 150, 77537},
		{14000, 1000, 77537},
		{600, 1, 77537},
		{600, 60, 1 << 22},
		{40, 2000, 1 << 20},
	} {
		r := random(1)
		sets := make([]*Bitmap, c.sets)
		for i := range sets {
			values := make([]uint32, c.values)
			for j := range values {
				values[j] = uint32(r.IntN(c.span))
			}
			sets[i] = Of(values...)
		}
		b.Run(fmt.Sprintf("%dx%d/%d", c.sets, c.values, c.span), func(b *testing.B) {
			var dst Bitmap
			for b.Loop() {
				OrAll(&dst, sets...)
			}
		})
	}
}

// A 32-bit int has no room for the largest counts.
func TestLargeCounts(t *testing.T) {
	for _, n := range []uint64{1<<31 - 1, 1 << 31, 1<<32 - 1, 1 << 32} {
		a, b := FromRange(0, n), FromRange(1, 1<<32)
		if got := AndCount(a, b); got != n-1 {
			t.Errorf("AndCount = %d, want %d", got, n-1)
		}
		if got := OrCount(a, b); got != 1<<32 {
			t.Errorf("OrCount = %d", got)
		}
		if got := XorCount(a, b); got != 1<<32-n+1 {
			t.Errorf("XorCount = %d, want %d", got, 1<<32-n+1)
		}
		if got := AndNotCount(a, b); got != 1 {
			t.Errorf("AndNotCount = %d", got)
		}
	}
}
