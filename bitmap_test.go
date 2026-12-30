// SPDX-License-Identifier: Apache-2.0

package goaring

import (
	"bytes"
	"fmt"
	"iter"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"unsafe"
)

// probes returns values worth asking about for a set with the values x.
func probes(r *rand.Rand, x []uint32) []uint32 {
	out := []uint32{0, 1, 63, 64, 65535, 65536, 1<<32 - 1}
	for range 40 {
		out = append(out, r.Uint32N(6<<16))
		if len(x) > 0 {
			v := x[r.IntN(len(x))]
			out = append(out, v-1, v, v+1, v|0xffff, v&^0xffff)
		}
	}
	return out
}

func TestQueries(t *testing.T) {
	t.Parallel()
	for seed := range uint64(rounds(100)) {
		r := random(seed)
		x := randomValues(r, 4)
		b := build(t, r, x)
		if b.Count() != uint64(len(x)) || b.IsEmpty() != (len(x) == 0) {
			t.Fatalf("Count = %d, want %d", b.Count(), len(x))
		}
		lowest, okMin := b.Min()
		highest, okMax := b.Max()
		if okMin != (len(x) > 0) || okMax != okMin || okMin && (lowest != x[0] || highest != x[len(x)-1]) {
			t.Fatalf("Min, Max = %d %v, %d %v", lowest, okMin, highest, okMax)
		}
		for _, v := range probes(r, x) {
			i, in := slices.BinarySearch(x, v)
			if b.Contains(v) != in {
				t.Fatalf("seed %d: Contains(%d) = %v", seed, v, !in)
			}
			if b.Rank(v) != uint64(i) {
				t.Fatalf("seed %d: Rank(%d) = %d, want %d", seed, v, b.Rank(v), i)
			}
		}
		for range 40 {
			i := r.IntN(len(x) + 2)
			v, ok := b.Select(uint64(i))
			if ok != (i < len(x)) || ok && v != x[i] {
				t.Fatalf("seed %d: Select(%d) = %d, %v", seed, i, v, ok)
			}
		}
		c := b.Clone()
		check(t, "Clone", c, x)
		for i, e := range b.entries() {
			if c.entries()[i].encodedSize() > e.encodedSize() {
				t.Fatalf("seed %d: Clone made container %d larger", seed, i)
			}
		}
	}
}

func TestBuilding(t *testing.T) {
	t.Parallel()
	for seed := range uint64(rounds(100)) {
		r := random(seed)
		x := randomValues(r, 3)
		b, err := FromSorted(x)
		if err != nil {
			t.Fatal(err)
		}
		check(t, "FromSorted", b, x)

		mixed := slices.Clone(x)
		if len(x) > 0 {
			mixed = append(mixed, x[:len(x)/3+1]...)
		}
		r.Shuffle(len(mixed), func(i, j int) { mixed[i], mixed[j] = mixed[j], mixed[i] })
		before := slices.Clone(mixed)
		check(t, "Of", Of(mixed...), x)
		if !slices.Equal(mixed, before) {
			t.Fatal("Of changed its arguments")
		}
		check(t, "Collect", Collect(slices.Values(mixed)), x)

		if len(x) > 1 {
			i := 1 + r.IntN(len(x)-1)
			bad := slices.Clone(x)
			if r.IntN(2) == 0 {
				bad[i] = bad[i-1]
			} else {
				bad[i-1], bad[i] = bad[i], bad[i-1]
			}
			if _, err := FromSorted(bad); err == nil {
				t.Fatalf("seed %d: FromSorted took values out of order at %d", seed, i)
			}
		}
	}
}

// A whole container is found by its length, so what follows needs a look of its own.
func TestRepeatAfterWholeContainer(t *testing.T) {
	values := slices.Collect(FromRange(1<<16, 2<<16).All())
	if _, err := FromSorted(append(values, 2<<16-1)); err == nil {
		t.Fatal("FromSorted took a value twice")
	}
}

// Values are sorted in one of several ways, by how many there are and how far
// apart, both in all and for each key.
func TestOfAnyOrder(t *testing.T) {
	t.Parallel()
	for seed := range uint64(rounds(300)) {
		r := random(seed)
		values := make([]uint32, r.IntN(1<<r.IntN(18)))
		shift, up := r.IntN(32), r.Uint32()
		for i := range values {
			values[i] = up + r.Uint32()>>shift // may wrap
		}
		want := slices.Clone(values)
		slices.Sort(want)
		want = slices.Compact(want)
		before := slices.Clone(values)
		check(t, "Of", Of(values...), want)
		if !slices.Equal(values, before) {
			t.Fatal("Of changed its arguments")
		}
		check(t, "Collect", Collect(slices.Values(values)), want)
	}
}

// Values with a key each are next to each other in memory, between other containers.
func TestValuesFarApart(t *testing.T) {
	t.Parallel()
	for seed := range uint64(rounds(200)) {
		r := random(seed)
		var values []uint32
		for key := 0; key < 1000; key += 1 + r.IntN(1<<r.IntN(8)) {
			n := 1
			switch r.IntN(20) {
			case 0:
				n = 2 + r.IntN(5)
			case 1:
				n = r.IntN(2 * arrayMax)
			}
			for v := r.IntN(100); n > 0; n-- {
				values = append(values, join(uint16(key), uint16(v)))
				v += 1 + r.IntN(3)
			}
		}
		b := Of(values...)
		check(t, "Of", b, values)
		check(t, "Clone", b.Clone(), values)
		data, _ := b.MarshalBinary()
		if want, _ := NewBuilder(b).Bitmap(nil).MarshalBinary(); !bytes.Equal(data, want) {
			t.Fatal("another encoding than from a Builder")
		}
		far := FromRange(1<<30, 1<<30+5)
		check(t, "Or", Or(nil, b, far), append(slices.Clone(values), slices.Collect(far.All())...))
		i := 1 + r.IntN(len(values)-1)
		for _, v := range []uint32{values[i-1], values[i-1] - min(values[i-1], 1<<16)} { // out of order
			bad := slices.Insert(slices.Clone(values), i, v)
			if _, err := FromSorted(bad); err == nil {
				t.Fatalf("FromSorted took %d after %d", v, values[i-1])
			}
		}
	}
}

func TestWords(t *testing.T) {
	t.Parallel()
	for seed := range uint64(rounds(150)) {
		r := random(seed)
		var x []uint32
		for len(x) == 0 || x[len(x)-1] > 1<<24 {
			x = randomValues(r, 4)
		}
		prefix := []uint64{1, 2, 3}
		w := build(t, r, x).AppendWords(prefix)
		if !slices.Equal(w[:3], prefix) || len(w) != 3+int(x[len(x)-1]/64)+1 {
			t.Fatalf("AppendWords gave %d words", len(w))
		}
		w = w[3:]
		n := 0
		for _, v := range x {
			n += int(w[v/64] >> (v % 64) & 1)
		}
		if n != len(x) || popcount(w) != n {
			t.Fatal("AppendWords has the wrong bits")
		}
		check(t, "FromWords", FromWords(w), x)
		used := make([]uint64, len(w)+3)
		for i := range used {
			used[i] = r.Uint64()
		}
		if !slices.Equal(build(t, r, x).AppendWords(used[:3])[3:], w) {
			t.Fatal("AppendWords left what was there before")
		}
	}
	if got := new(Bitmap).AppendWords(nil); len(got) != 0 {
		t.Fatal("words for the empty set")
	}
}

func TestIterators(t *testing.T) {
	t.Parallel()
	for seed := range uint64(rounds(150)) {
		r := random(seed)
		x := randomValues(r, 4)
		b := build(t, r, x)
		back := slices.Collect(b.Backward())
		slices.Reverse(back)
		if !slices.Equal(back, x) {
			t.Fatalf("seed %d: Backward is wrong", seed)
		}
		var fromRanges Builder
		last := int64(-1)
		for lo, hi := range b.Ranges() {
			if int64(lo) <= last || hi <= lo {
				t.Fatalf("range [%d, %d) after %d", lo, hi, last)
			}
			last = int64(hi)
			fromRanges.AddRange(lo, hi)
		}
		if !slices.Equal(slices.Collect(fromRanges.Bitmap(nil).All()), x) {
			t.Fatalf("seed %d: Ranges is wrong", seed)
		}
		// Every iterator can be stopped early.
		stop := r.IntN(len(x) + 1)
		for _, seq := range []iter.Seq[uint32]{b.All(), b.Backward()} {
			n := 0
			for range seq {
				if n == stop {
					break
				}
				n++
			}
			if n != stop {
				t.Fatalf("stopped after %d, want %d", n, stop)
			}
		}
		for range b.Ranges() {
			break
		}
	}
	for lo, hi := range FromRange(0, 1<<32).Ranges() {
		if lo != 0 || hi != 1<<32 {
			t.Fatalf("full range is [%d, %d)", lo, hi)
		}
	}
}

func TestCursor(t *testing.T) {
	t.Parallel()
	buf := make([]uint32, 3000)
	for seed := range uint64(rounds(150)) {
		r := random(seed)
		x := randomValues(r, 4)
		b := build(t, r, x)
		c, at := b.Cursor(), 0
		for step := range 300 {
			switch r.IntN(5) {
			case 0, 1:
				v, ok := c.Next()
				if ok != (at < len(x)) || ok && v != x[at] {
					t.Fatalf("seed %d step %d: Next = %d, %v at %d", seed, step, v, ok, at)
				}
				at = min(at+1, len(x))
			case 2:
				size := r.IntN(80)
				if r.IntN(4) == 0 {
					size = r.IntN(len(buf))
				}
				n := c.Fill(buf[:size])
				if n != min(size, len(x)-at) || !slices.Equal(buf[:n], x[at:at+n]) {
					t.Fatalf("seed %d step %d: Fill(%d) = %d at %d", seed, step, size, n, at)
				}
				at += n
			case 3:
				var v uint32
				if at < len(x) {
					v = x[min(at+r.IntN(1+r.IntN(20000)), len(x)-1)] + uint32(r.IntN(3)) - 1
				}
				if r.IntN(10) == 0 {
					v = r.Uint32N(6 << 16) // often backwards
				}
				c.Seek(v)
				i, _ := slices.BinarySearch(x, v)
				at = max(at, i)
			case 4:
				if got := c.Pos(); got != uint64(at) {
					t.Fatalf("seed %d step %d: Pos = %d, want %d", seed, step, got, at)
				}
			}
		}
	}
}

// Past the largest value there is, the position is one that a uint32 cannot hold.
func TestCursorPastEverything(t *testing.T) {
	c := FromRange(0, 1<<32).Cursor()
	c.Seek(math.MaxUint32)
	if v, ok := c.Next(); !ok || v != math.MaxUint32 {
		t.Errorf("Next = %d, %v at the last value", v, ok)
	}
	if v, ok := c.Next(); ok {
		t.Errorf("Next = %d after the last value", v)
	}
	if got := c.Pos(); got != 1<<32 {
		t.Errorf("Pos = %d after every value", got)
	}
}

func TestCursorFillSizes(t *testing.T) {
	t.Parallel()
	var arrayVals []uint32
	for i := range uint32(64) {
		arrayVals = append(arrayVals, 3*i)
	}
	arraySet, err := FromSorted(arrayVals)
	if err != nil {
		t.Fatal(err)
	}
	bitsSet := FromWords(slices.Repeat([]uint64{0x5555555555555555, 0x101001001}, bitsWords/2))
	var runBuilder Builder
	at := uint64(0)
	for _, length := range []uint64{1, 2, 3, 7, 8, 9, 15, 16, 40} {
		runBuilder.AddRange(at, at+length)
		at += length + 3
	}
	runSet := runBuilder.Bitmap(nil)

	for name, b := range map[string]*Bitmap{
		"array": arraySet,
		"bits":  bitsSet,
		"runs":  runSet,
	} {
		want := slices.Collect(b.All())
		for _, size := range []int{0, 1, 2, 3, 7, 8, 9, 15, 16} {
			c := b.Cursor()
			buf := make([]uint32, size)
			if size == 0 {
				if n := c.Fill(nil); n != 0 || c.Pos() != 0 {
					t.Fatalf("%s Fill(nil) = %d, Pos = %d", name, n, c.Pos())
				}
				if n := c.Fill(buf); n != 0 || c.Pos() != 0 {
					t.Fatalf("%s Fill(0) = %d, Pos = %d", name, n, c.Pos())
				}
				continue
			}
			var got []uint32
			for {
				n := c.Fill(buf)
				if n == 0 {
					break
				}
				got = append(got, buf[:n]...)
				if n < size {
					break
				}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("%s Fill(%d): got %d values, want %d", name, size, len(got), len(want))
			}
		}
	}
}

func TestZeroValue(t *testing.T) {
	var b Bitmap
	for _, c := range []Cursor{b.Cursor(), {}} {
		c.Seek(5)
		if _, ok := c.Next(); ok || c.Pos() != 0 || c.Fill(make([]uint32, 1)) != 0 {
			t.Fatal("cursor on the empty set")
		}
	}
	if b.Count() != 0 || !b.IsEmpty() || b.Contains(0) || b.Rank(9) != 0 {
		t.Fatal("the zero Bitmap is not empty")
	}
	if !Equal(&b, Of()) || !Subset(&b, Of(1)) || Subset(Of(1), &b) || Intersects(&b, &b) {
		t.Fatal("comparisons with the empty set")
	}
	check(t, "Or", Or(nil, &b, Of(3)), []uint32{3})
	check(t, "Clone", b.Clone(), nil)
}

func TestMemSize(t *testing.T) {
	small := Of(1, 2, 3).MemSize()
	large := FromWords(slices.Repeat([]uint64{0x5555555555555555}, 4096)).MemSize()
	if small > 300 || large < 4*bitsBytes || large > 4*bitsBytes+1000 {
		t.Fatalf("MemSize = %d and %d", small, large)
	}
}

// A new Bitmap should hold little more than its data, whichever way it was made.
func TestNewBitmapsAreSmall(t *testing.T) {
	t.Parallel()
	r := random(11)
	for range rounds(200) {
		a, b := build(t, r, randomValues(r, 20)), build(t, r, randomValues(r, 20))
		for _, o := range operations {
			got := o.f(nil, a, b)
			need, n := got.dataSize(), len(got.keys())
			// Unused room is an eighth of the data, what the next smaller kind of
			// Bitmap lacks, and an entry and a key for each container.
			most := int(unsafe.Sizeof(*got)) + need + need/8 + 128 + 2*n*perContainer
			if size := got.MemSize(); size < need || size > most {
				t.Fatalf("%s of %d containers and %d bytes: MemSize = %d, want at most %d", o.name, n, need, size, most)
			}
		}
	}
}

// The room that comes with a small Bitmap must not end up in another set, nor
// keep old data reachable, once the Bitmap has outgrown it.
func TestOutgrownRoom(t *testing.T) {
	big := FromRange(0, 20*containerSpan)
	for name, grow := range map[string]func(b *Bitmap){
		"in place": func(b *Bitmap) { Or(b, b, big) },
		"reused":   func(b *Bitmap) { Or(b, Of(7), big) },
		"decoded": func(b *Bitmap) {
			data, _ := big.MarshalBinary()
			if _, err := Decode(b, bytes.NewReader(data)); err != nil {
				t.Fatal(err)
			}
		},
	} {
		b := Or(nil, Of(1), Of(2))
		if b.allocated != uint32(unsafe.Sizeof(bitmap4{})) || b.MemSize() != int(b.allocated) {
			t.Fatalf("%s: %d bytes allocated, MemSize = %d", name, b.allocated, b.MemSize())
		}
		grow(b)
		check(t, name, b, slices.Collect(big.All()))
		if b.owns(b.index) || b.MemSize() < int(b.allocated)+20*perContainer {
			t.Errorf("%s: MemSize = %d", name, b.MemSize())
		}
		for range 4 {
			if s := scratch.Get().(*set); b.owns(s.index) || b.owns(s.mem.chunk) {
				t.Errorf("%s: the pool has part of a Bitmap", name)
			}
		}
	}
}

// A small Bitmap is one allocation with its index and its data. When another set takes
// over the memory, it must not get the part that is still in there, even if the other
// part has moved out.
func TestSwapKeepsOwnMemory(t *testing.T) {
	for name, grow := range map[string]func(b *Bitmap){
		"nothing": func(*Bitmap) {},
		"index":   func(b *Bitmap) { b.growIndex(2) },
		"data":    func(b *Bitmap) { b.mem.grabBits() },
	} {
		b := newBitmap(1, 8)
		grow(b)
		var other set
		b.swap(&other)
		if b.owns(other.index) || b.owns(other.mem.chunk) {
			t.Errorf("%s has moved out: the other set has part of the Bitmap", name)
		}
	}
}

// Results that look as if they will be bitsets are computed in place. Sets that
// are not spread evenly must still give the right values and size.
func TestExpectedBitsets(t *testing.T) {
	even := FromWords(slices.Repeat([]uint64{0x5555555555555555}, 10*bitsWords))
	odd := FromWords(slices.Repeat([]uint64{0xaaaaaaaaaaaaaaaa}, 10*bitsWords))
	for _, o := range operations {
		for _, b := range []*Bitmap{even, odd} {
			if n := expectBitsets(opXor, &even.set, &b.set); n != 10 {
				t.Fatalf("expected %d bitsets, want 10", n)
			}
			got := o.f(nil, even, b)
			check(t, o.name, got, combineSorted(slices.Collect(even.All()), slices.Collect(b.All()), o.keep))
			if size := got.MemSize(); size > got.dataSize()+1000 {
				t.Errorf("%s: MemSize = %d for %d bytes", o.name, size, got.dataSize())
			}
		}
	}
}

func TestEqualMethod(t *testing.T) {
	t.Parallel()
	var none *Bitmap
	a := Of(1, 2, 70000)
	if !a.Equal(Of(70000, 2, 1)) || a.Equal(Of(1, 2)) || !new(Bitmap).Equal(Of()) {
		t.Error("Equal is wrong about sets")
	}
	if !none.Equal(nil) || none.Equal(Of()) || Of().Equal(nil) {
		t.Error("nil should equal only nil")
	}
}

func TestString(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		set  *Bitmap
		want string
	}{
		{new(Bitmap), "{}"},
		{Of(7), "{7}"},
		{Of(1<<32-1, 1, 70000), "{1,70000,4294967295}"},
	} {
		if got := fmt.Sprint(c.set); got != c.want {
			t.Errorf("got %s, want %s", got, c.want)
		}
	}
	if got := FromRange(0, 100).String(); !strings.HasSuffix(got, ",98,99}") {
		t.Errorf("100 values: %s", got)
	}
	if got := FromRange(0, 1<<32).String(); !strings.HasSuffix(got, ",98,99,... and 4294967196 more}") {
		t.Errorf("every value: %s", got)
	}
}
