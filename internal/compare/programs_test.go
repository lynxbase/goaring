// SPDX-License-Identifier: Apache-2.0

package compare

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/RoaringBitmap/roaring/v2"
	"github.com/RoaringBitmap/roaring/v2/roaring64"
	"github.com/lynxbase/goaring"
	"github.com/lynxbase/goaring/goaring64"
)

// What this file checks and times came up when goaring took the place of
// RoaringBitmap/roaring in programs that people use. The values are made up, in the same shapes.
// RoaringBitmap/roaring is faster in some of these cases, and they are here so that we see it.

// Programs that change over keep their files, so both libraries should write the same
// bytes for the same values, once RoaringBitmap/roaring has looked for runs.
func TestSameBytes(t *testing.T) {
	for seed := range uint64(1000) {
		r := rand.New(rand.NewPCG(seed, 9))
		_, x := randomPair(t, r)
		values := x.ToArray()
		want, err := theirs(values).ToBytes()
		if err != nil {
			t.Fatal(err)
		}
		sorted, err := goaring.AppendSorted(nil, values)
		if err != nil {
			t.Fatal(err)
		}
		r.Shuffle(len(values), func(i, j int) { values[i], values[j] = values[j], values[i] })
		shuffled, _ := goaring.Of(values...).MarshalBinary()
		if !bytes.Equal(sorted, want) || !bytes.Equal(shuffled, want) {
			t.Fatalf("seed %d: %d values: %d and %d bytes, RoaringBitmap/roaring %d", seed, len(values), len(sorted), len(shuffled), len(want))
		}
	}
}

func TestSameBytesWide(t *testing.T) {
	for seed := range uint64(300) {
		r := rand.New(rand.NewPCG(seed, 10))
		x := roaring64.New()
		for range 1 + r.IntN(5) {
			at := []uint64{r.Uint64(), r.Uint64N(1 << 20), -r.Uint64N(1 << 20), r.Uint64N(4)<<32 - r.Uint64N(70000)}[r.IntN(4)]
			step := []uint64{1, 1, 2, 40, 70000}[r.IntN(5)]
			for range 1 << r.IntN(14) {
				x.Add(at)
				at += 1 + r.Uint64N(step)
			}
		}
		x.RunOptimize()
		want, err := x.ToBytes()
		if err != nil {
			t.Fatal(err)
		}
		values := x.ToArray()
		sorted, err := goaring64.AppendSorted(nil, values)
		if err != nil {
			t.Fatal(err)
		}
		r.Shuffle(len(values), func(i, j int) { values[i], values[j] = values[j], values[i] })
		shuffled, _ := goaring64.Of(values...).MarshalBinary()
		if !bytes.Equal(sorted, want) || !bytes.Equal(shuffled, want) {
			t.Fatalf("seed %d: %d values: %d and %d bytes, RoaringBitmap/roaring %d", seed, len(values), len(sorted), len(shuffled), len(want))
		}
	}
}

// If goaring takes damaged data, RoaringBitmap/roaring finds nothing wrong with it either,
// and reads the same values. The reverse does not hold: goaring checks more.
func TestDamagedBoth(t *testing.T) {
	changes := 300
	if testing.Short() {
		changes = 30
	}
	taken, refused := 0, 0
	for seed := range uint64(200) {
		r := rand.New(rand.NewPCG(seed, 11))
		_, x := randomPair(t, r)
		good, err := x.ToBytes()
		if err != nil {
			t.Fatal(err)
		}
		for range changes {
			bad := bytes.Clone(good)
			for range 1 + r.IntN(2) {
				// Mostly the header, which small changes seldom hit in a large set.
				bad[r.IntN(1+r.IntN(len(bad)))] = byte(r.Uint32())
			}
			b, err := goaring.Open(bad)
			if err != nil {
				refused++
				continue
			}
			taken++
			y := roaring.New()
			if _, err := y.ReadFrom(bytes.NewReader(bad)); err != nil {
				t.Fatalf("seed %d: only RoaringBitmap/roaring refuses it: %v", seed, err)
			}
			if err := y.Validate(); err != nil {
				t.Fatalf("seed %d: only RoaringBitmap/roaring finds it invalid: %v", seed, err)
			}
			if !slices.Equal(slices.Collect(b.All()), y.ToArray()) {
				t.Fatalf("seed %d: other values", seed)
			}
		}
	}
	t.Logf("%d taken, %d refused", taken, refused)
	if taken == 0 || refused == 0 {
		t.Error("the changes test nothing")
	}
}

func TestDamagedBothWide(t *testing.T) {
	changes := 300
	if testing.Short() {
		changes = 30
	}
	taken, refused := 0, 0
	for seed := range uint64(200) {
		r := rand.New(rand.NewPCG(seed, 13))
		parts := 1 + r.IntN(3)
		good := binary.LittleEndian.AppendUint64(nil, uint64(parts))
		for key := range parts {
			_, x := randomPair(t, r)
			x.Add(9) // a part has values
			part, err := x.ToBytes()
			if err != nil {
				t.Fatal(err)
			}
			good = append(binary.LittleEndian.AppendUint32(good, uint32(key*3)), part...)
		}
		for range changes {
			bad := bytes.Clone(good)
			for range 1 + r.IntN(2) {
				bad[r.IntN(1+r.IntN(len(bad)))] = byte(r.Uint32())
			}
			b, err := goaring64.Open(bad)
			if err != nil {
				refused++
				continue
			}
			taken++
			y := roaring64.New()
			if _, err := y.ReadFrom(bytes.NewReader(bad)); err != nil {
				t.Fatalf("seed %d: only RoaringBitmap/roaring refuses it: %v", seed, err)
			}
			if err := y.Validate(); err != nil {
				t.Fatalf("seed %d: only RoaringBitmap/roaring finds it invalid: %v", seed, err)
			}
			if !slices.Equal(slices.Collect(b.All()), y.ToArray()) {
				t.Fatalf("seed %d: other values", seed)
			}
		}
	}
	t.Logf("%d taken, %d refused", taken, refused)
	if taken == 0 || refused == 0 {
		t.Error("the changes test nothing")
	}
}

// lists are sets of IDs or of row numbers, as programs keep them.
func lists() []dataset {
	r := rand.New(rand.NewPCG(1, 12))
	some := func(k, n int) []uint32 { // k of the first n
		v := make([]uint32, k)
		for i, x := range r.Perm(n)[:k] {
			v[i] = uint32(x)
		}
		slices.Sort(v)
		return v
	}
	var blocks []uint32
	for i := range uint32(1 << 20) {
		if i%2000 < 1000 {
			blocks = append(blocks, i)
		}
	}
	return []dataset{
		{"10 of 1M", [][]uint32{some(10, 1_000_000)}},
		{"1K of 50K", [][]uint32{some(1000, 50_000)}},
		{"10K of 1M", [][]uint32{some(10_000, 1_000_000)}},
		{"50K of 100K", [][]uint32{some(50_000, 100_000)}},
		{"100K of 100K", [][]uint32{some(100_000, 100_000)}},
		{"half of 1M in blocks", [][]uint32{blocks}},
	}
}

type side struct {
	name string
	f    func()
}

func compare(b *testing.B, name string, sides ...side) {
	for _, s := range sides {
		b.Run(name+"/"+s.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				s.f()
			}
		})
	}
}

var found uint64 // keeps the compiler from leaving out a loop

func BenchmarkInPrograms(b *testing.B) {
	for _, d := range lists() {
		v := d.sets[0]
		mine, other := ours(b, v), theirs(v)
		data, _ := mine.MarshalBinary()
		var file bytes.Buffer
		var room []byte

		// A list of IDs is made, sent to a server, and read there.
		compare(b, "make/"+d.name,
			side{"roaring", func() { theirs(v) }},
			side{"goaring", func() { goaring.Of(v...) }})
		compare(b, "write/"+d.name,
			side{"roaring", func() { file.Reset(); other.WriteTo(&file) }},
			side{"goaring", func() { file.Reset(); mine.WriteTo(&file) }},
			side{"goaring-AppendBinary", func() { room, _ = mine.AppendBinary(room[:0]) }})
		compare(b, "read/"+d.name,
			side{"roaring", func() { roaring.New().UnmarshalBinary(data) }}, // which checks little
			side{"roaring-checked", func() {
				x := roaring.New()
				x.UnmarshalBinary(data)
				if err := x.Validate(); err != nil {
					b.Fatal(err)
				}
			}},
			side{"goaring", func() { new(goaring.Bitmap).UnmarshalBinary(data) }})

		// The same from a file with more after the set.
		var from bytes.Reader
		compare(b, "read from a file/"+d.name,
			side{"roaring", func() { from.Reset(data); roaring.New().ReadFrom(&from) }},
			side{"goaring-Decode", func() { from.Reset(data); goaring.Decode(nil, &from) }},
			side{"goaring-Clone", func() {
				x, _, err := goaring.OpenPrefix(data)
				if err != nil {
					b.Fatal(err)
				}
				x.Clone()
			}})

		// Is this row in the set? For every row, in order.
		end := v[len(v)-1] + 1
		compare(b, "ask for each row/"+d.name,
			side{"roaring", func() {
				for i := range end {
					if other.Contains(i) {
						found++
					}
				}
			}},
			side{"goaring", func() {
				for i := range end {
					if mine.Contains(i) {
						found++
					}
				}
			}})

		// A change, then a question, over and over. Some questions a goaring.Builder does not
		// answer, and those take a new Bitmap each time.
		rows := make([]uint32, 100) // which come and go
		for i := range rows {
			rows[i] = v[len(v)*i/len(rows)] + uint32(i%2)
		}
		changing, next, turn := theirs(v), goaring.NewBuilder(mine), 0
		var reused goaring.Bitmap
		change := func(add, remove func(uint32) bool) {
			turn = (turn + 1) % len(rows)
			if !add(rows[turn]) {
				remove(rows[turn])
			}
		}
		compare(b, "read after each change/"+d.name,
			side{"roaring", func() {
				change(changing.CheckedAdd, changing.CheckedRemove)
				if changing.Intersects(other) {
					found++
				}
			}},
			side{"goaring", func() {
				change(next.Add, next.Remove)
				if next.Intersects(mine) {
					found++
				}
			}},
			side{"goaring-Bitmap", func() {
				change(next.Add, next.Remove)
				if goaring.Intersects(next.Bitmap(nil), mine) {
					found++
				}
			}},
			side{"goaring-Bitmap-reuse", func() {
				change(next.Add, next.Remove)
				if goaring.Intersects(next.Bitmap(&reused), mine) {
					found++
				}
			}})

		// 1,000 new rows join the old ones, and the result goes to a file.
		compare(b, "add 1K and write/"+d.name,
			side{"roaring", func() {
				x := roaring.New()
				for i := range uint32(1000) {
					x.Add(i * 1000)
				}
				x.Or(other)
				x.RunOptimize()
				file.Reset()
				x.WriteTo(&file)
			}},
			side{"goaring", func() {
				var n goaring.Builder
				for i := range uint32(1000) {
					n.Add(i * 1000)
				}
				// Clone looks for the smallest layout, as RunOptimize does.
				file.Reset()
				goaring.Or(nil, n.Bitmap(nil), mine).Clone().WriteTo(&file)
			}})
	}

	// Few values, one at a time.
	for _, n := range []uint32{2, 10, 100} {
		compare(b, fmt.Sprintf("add one by one/%d", n),
			side{"roaring", func() {
				x := roaring.New()
				for i := range n {
					x.Add(i * 100_003)
				}
				found += x.GetCardinality()
			}},
			side{"goaring", func() {
				var d goaring.Builder
				for i := range n {
					d.Add(i * 100_003)
				}
				found += d.Bitmap(nil).Count()
			}})
	}

	// 40,000 IDs, each in one of many lists.
	for _, n := range []int{2, 128} {
		r := rand.New(rand.NewPCG(2, 12))
		sets := make([][]uint32, n)
		for id := range uint32(40_000) {
			i := r.IntN(n)
			sets[i] = append(sets[i], id)
		}
		mine, other := make([]*goaring.Bitmap, n), make([]*roaring.Bitmap, n)
		for i, v := range sets {
			mine[i], other[i] = ours(b, v), theirs(v)
		}
		compare(b, fmt.Sprintf("join lists/%d", n),
			side{"roaring", func() { roaring.FastOr(other...) }},
			side{"goaring", func() { goaring.OrAll(nil, mine...) }})
	}
}

// BenchmarkInProgramsWide makes the bytes of a set of 64-bit IDs, to send as a filter.
func BenchmarkInProgramsWide(b *testing.B) {
	r := rand.New(rand.NewPCG(3, 12))
	made := func(n int, f func(i uint64) uint64) []uint64 {
		v := make([]uint64, n)
		for i := range v {
			v[i] = f(uint64(i))
		}
		return v
	}
	for _, shape := range []struct {
		name   string
		values []uint64
	}{
		{"1M in a row", made(1_000_000, func(i uint64) uint64 { return i })},
		{"1M close together", made(1_000_000, func(uint64) uint64 { return 1<<62 + r.Uint64N(64_000_000) })},
		{"1M in 32 bits", made(1_000_000, func(uint64) uint64 { return uint64(r.Uint32()) })},
		{"100K anywhere", made(100_000, func(uint64) uint64 { return r.Uint64() })},
		{"100 close together", made(100, func(uint64) uint64 { return 1<<62 + r.Uint64N(6400) })},
	} {
		sorted := slices.Compact(slices.Sorted(slices.Values(shape.values)))
		twice := slices.Sorted(slices.Values(append(slices.Clone(sorted), sorted...)))
		write := func(x *roaring64.Bitmap) {
			x.RunOptimize()
			if _, err := x.ToBytes(); err != nil {
				b.Fatal(err)
			}
		}
		compare(b, "sorted/"+shape.name,
			side{"roaring", func() { write(roaring64.BitmapOf(sorted...)) }},
			side{"goaring", func() { goaring64.AppendSorted(nil, sorted) }})
		compare(b, "sorted, each twice/"+shape.name, // AppendSorted takes no value twice
			side{"roaring", func() { write(roaring64.BitmapOf(twice...)) }},
			side{"goaring", func() { goaring64.AppendSorted(nil, slices.Compact(slices.Clone(twice))) }})
		compare(b, "any order/"+shape.name,
			side{"roaring", func() { write(roaring64.BitmapOf(shape.values...)) }},
			side{"roaring, sorted first", func() { write(roaring64.BitmapOf(slices.Sorted(slices.Values(shape.values))...)) }},
			side{"goaring", func() { goaring64.Of(shape.values...).MarshalBinary() }})
	}

	// A server takes only so many containers. Without a library, a program can count them
	// before it makes a set. With goaring64.Of it has the set first.
	wide := made(300_000, func(uint64) uint64 { return r.Uint64() })
	compare(b, "count containers/300K anywhere",
		side{"sorting", func() {
			v := slices.Sorted(slices.Values(wide))
			last := uint64(1 << 48) // none
			for _, v := range v {
				if v>>16 != last {
					last = v >> 16
					found++
				}
			}
		}},
		side{"goaring", func() {
			c := goaring64.Of(wide...).Cursor()
			for v, ok := c.Next(); ok; v, ok = c.Next() {
				found++
				if v>>16 == 1<<48-1 {
					break
				}
				c.Seek((v>>16 + 1) << 16)
			}
		}})

	// A file of row numbers in parts, most of them empty, as Apache Iceberg's Java library
	// writes them.
	empty, _ := new(goaring.Bitmap).MarshalBinary()
	rows, _ := goaring.FromRange(5, 5000).MarshalBinary()
	data := binary.LittleEndian.AppendUint64(nil, 1000)
	for key := range uint32(1000) {
		data = binary.LittleEndian.AppendUint32(data, key)
		if key == 999 {
			data = append(data, rows...)
		} else {
			data = append(data, empty...)
		}
	}
	compare(b, "read/999 empty parts",
		side{"roaring", func() {
			if _, err := roaring64.New().ReadFrom(bytes.NewReader(data)); err != nil {
				b.Fatal(err)
			}
		}},
		side{"goaring", func() {
			if err := new(goaring64.Bitmap).UnmarshalBinary(data); err != nil {
				b.Fatal(err)
			}
		}})
}
