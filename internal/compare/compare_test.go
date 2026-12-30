// SPDX-License-Identifier: Apache-2.0

package compare

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/RoaringBitmap/roaring/v2"
	"github.com/lynxbase/goaring"
)

type dataset struct {
	name string
	sets [][]uint32
}

// datasets returns made-up sets, and the real ones if there are any.
func datasets(t testing.TB) []dataset {
	r := rand.New(rand.NewPCG(1, 2))
	made := dataset{name: "made-up"}
	for i := range 60 {
		var v []uint32
		limit := uint32(1) << (14 + i%6)
		step := uint32(1) << (i % 9)
		for x := r.Uint32N(100); x < limit; x += 1 + r.Uint32N(step) {
			if i%4 == 0 { // runs
				for range r.IntN(300) {
					v = append(v, x)
					x++
				}
			}
			v = append(v, x)
		}
		made.sets = append(made.sets, v)
	}
	out := []dataset{made}

	files, err := filepath.Glob(filepath.Join(os.Getenv("GOARING_DATA"), "*.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("GOARING_DATA") == "" {
		files = nil
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		next := func() uint32 {
			v := binary.LittleEndian.Uint32(raw)
			raw = raw[4:]
			return v
		}
		d := dataset{name: strings.TrimSuffix(filepath.Base(f), ".bin")}
		for range next() {
			set := make([]uint32, next())
			for i := range set {
				set[i] = next()
			}
			d.sets = append(d.sets, set)
		}
		out = append(out, d)
	}
	return out
}

// theirs and ours build the same set in each library.
func theirs(values []uint32) *roaring.Bitmap {
	b := roaring.BitmapOf(values...)
	b.RunOptimize()
	return b
}

func ours(t testing.TB, values []uint32) *goaring.Bitmap {
	b, err := goaring.FromSorted(values)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

var operations = []struct {
	name   string
	ours   func(dst, a, b *goaring.Bitmap) *goaring.Bitmap
	theirs func(a, b *roaring.Bitmap) *roaring.Bitmap
}{
	{"And", goaring.And, roaring.And},
	{"Or", goaring.Or, roaring.Or},
	{"Xor", goaring.Xor, roaring.Xor},
	{"AndNot", goaring.AndNot, roaring.AndNot},
}

func TestSameResults(t *testing.T) {
	for _, d := range datasets(t) {
		t.Run(d.name, func(t *testing.T) {
			t.Parallel()
			var a, b *goaring.Bitmap
			var x, y *roaring.Bitmap
			for i, values := range d.sets {
				a, x = b, y
				b, y = ours(t, values), theirs(values)
				same(t, fmt.Sprintf("set %d", i), b, y)
				if i == 0 {
					continue
				}
				for _, o := range operations {
					same(t, fmt.Sprintf("%s of set %d", o.name, i), o.ours(nil, a, b), o.theirs(x, y))
				}
				if goaring.AndCount(a, b) != x.AndCardinality(y) || goaring.Intersects(a, b) != x.Intersects(y) {
					t.Fatalf("set %d: AndCount or Intersects differs", i)
				}
				lo, hi := uint64(values[len(values)/3]), uint64(values[len(values)/2])
				same(t, "Flip", goaring.Flip(nil, b, lo, hi), roaring.Flip(y, lo, hi))
				by := int64(i*7919) - 100000
				same(t, "Shift", goaring.Shift(nil, b, by), roaring.AddOffset64(y, by))
			}
		})
	}
}

// same fails the test unless a and x hold the same values and each library can
// read what the other writes.
func same(t *testing.T, what string, a *goaring.Bitmap, x *roaring.Bitmap) {
	t.Helper()
	encoded, err := x.ToBytes()
	if err != nil {
		t.Fatal(err)
	}
	b, err := goaring.Open(encoded)
	if err != nil {
		t.Fatalf("%s: cannot open their encoding: %v", what, err)
	}
	if !goaring.Equal(a, b) {
		t.Fatalf("%s: %d values, want %d", what, a.Count(), b.Count())
	}
	encoded, _ = a.MarshalBinary()
	y := roaring.New()
	if _, err := y.ReadFrom(bytes.NewReader(encoded)); err != nil {
		t.Fatalf("%s: they cannot read ours: %v", what, err)
	}
	if err := y.Validate(); err != nil {
		t.Fatalf("%s: they find ours invalid: %v", what, err)
	}
	if !y.Equals(x) {
		t.Fatalf("%s: ours reads back differently", what)
	}
}

func BenchmarkOperations(b *testing.B) {
	for _, d := range datasets(b) {
		sets := d.sets[:min(len(d.sets), 200)]
		mine, other := make([]*goaring.Bitmap, len(sets)), make([]*roaring.Bitmap, len(sets))
		for i, v := range sets {
			mine[i], other[i] = ours(b, v), theirs(v)
		}
		pairs := func(b *testing.B, f func(i int)) {
			b.ReportAllocs()
			for b.Loop() {
				for i := 1; i < len(sets); i++ {
					f(i)
				}
			}
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*(len(sets)-1)), "ns/pair")
		}
		for _, o := range operations {
			b.Run(d.name+"/"+o.name+"/roaring", func(b *testing.B) {
				pairs(b, func(i int) { o.theirs(other[i-1], other[i]) })
			})
			b.Run(d.name+"/"+o.name+"/goaring-new", func(b *testing.B) {
				pairs(b, func(i int) { o.ours(nil, mine[i-1], mine[i]) })
			})
			b.Run(d.name+"/"+o.name+"/goaring-reuse", func(b *testing.B) {
				var dst goaring.Bitmap
				pairs(b, func(i int) { o.ours(&dst, mine[i-1], mine[i]) })
			})
		}
		b.Run(d.name+"/AndCount/roaring", func(b *testing.B) {
			pairs(b, func(i int) { other[i-1].AndCardinality(other[i]) })
		})
		b.Run(d.name+"/AndCount/goaring", func(b *testing.B) {
			pairs(b, func(i int) { goaring.AndCount(mine[i-1], mine[i]) })
		})
	}
}

// spread replaces every value by one that is anywhere in 32 bits, the same one in
// every set. That leaves few values for each container.
func spread(sets [][]uint32) [][]uint32 {
	out := make([][]uint32, len(sets))
	for i, values := range sets {
		out[i] = make([]uint32, len(values))
		for j, v := range values {
			out[i][j] = v * 0x9e3779b1 // odd, so no two become the same
		}
		slices.Sort(out[i])
	}
	return out
}

// BenchmarkSets times what is done with one set or with many, rather than two.
func BenchmarkSets(b *testing.B) {
	for _, d := range datasets(b) {
		for _, d := range []dataset{d, {d.name + "-spread", spread(d.sets)}} {
			sets := d.sets[:min(len(d.sets), 200)]
			r := rand.New(rand.NewPCG(5, 6))
			mine, other := make([]*goaring.Bitmap, len(sets)), make([]*roaring.Bitmap, len(sets))
			shuffled := make([][]uint32, len(sets))
			most := uint32(0)
			for i, v := range sets {
				mine[i], other[i] = ours(b, v), theirs(v)
				shuffled[i] = slices.Clone(v)
				r.Shuffle(len(v), func(j, k int) { shuffled[i][j], shuffled[i][k] = shuffled[i][k], shuffled[i][j] })
				most = max(most, slices.Max(v))
			}
			probes := make([]uint32, 1000)
			for i := range probes {
				probes[i] = uint32(r.Uint64N(uint64(most) + 1))
			}
			for _, c := range []struct {
				name string
				f    func()
			}{
				{"OrAll/roaring", func() { roaring.FastOr(other...) }},
				{"OrAll/goaring", func() { goaring.OrAll(nil, mine...) }},
				{"AndAll/roaring", func() {
					for i := 4; i <= len(other); i += 4 {
						roaring.FastAnd(other[i-4 : i]...)
					}
				}},
				{"AndAll/goaring", func() {
					for i := 4; i <= len(mine); i += 4 {
						goaring.AndAll(nil, mine[i-4:i]...)
					}
				}},
				{"Contains/roaring", func() {
					for _, x := range other {
						for _, v := range probes {
							x.Contains(v)
						}
					}
				}},
				{"Contains/goaring", func() {
					for _, x := range mine {
						for _, v := range probes {
							x.Contains(v)
						}
					}
				}},
				{"shuffled/roaring", func() {
					for _, v := range shuffled {
						theirs(v)
					}
				}},
				{"shuffled/goaring", func() {
					for _, v := range shuffled {
						goaring.Of(v...)
					}
				}},
			} {
				b.Run(d.name+"/"+c.name, func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						c.f()
					}
				})
			}
		}
	}
}

// BenchmarkRead reads every value of sets the size of a 40,000-document index.
func BenchmarkRead(b *testing.B) {
	r := rand.New(rand.NewPCG(3, 4))
	for _, percent := range []int{2, 20, 60} {
		var v []uint32
		for i := range uint32(40000) {
			if r.IntN(100) < percent {
				v = append(v, i)
			}
		}
		mine, other := ours(b, v), theirs(v)
		buf := make([]uint32, 256)
		var sum uint32
		for _, c := range []struct {
			name string
			f    func()
		}{
			{"roaring-Iterator", func() {
				for it := other.Iterator(); it.HasNext(); {
					sum += it.Next()
				}
			}},
			{"roaring-ManyIterator", func() {
				it := other.ManyIterator()
				for n := it.NextMany(buf); n > 0; n = it.NextMany(buf) {
					for _, v := range buf[:n] {
						sum += v
					}
				}
			}},
			{"goaring-All", func() {
				for v := range mine.All() {
					sum += v
				}
			}},
			{"goaring-Next", func() {
				c := mine.Cursor()
				for v, ok := c.Next(); ok; v, ok = c.Next() {
					sum += v
				}
			}},
			{"goaring-Fill", func() {
				c := mine.Cursor()
				for n := c.Fill(buf); n > 0; n = c.Fill(buf) {
					for _, v := range buf[:n] {
						sum += v
					}
				}
			}},
		} {
			b.Run(fmt.Sprintf("%d%%/%s", percent, c.name), func(b *testing.B) {
				for b.Loop() {
					c.f()
				}
				b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N*len(v)), "ns/value")
			})
		}
	}
}

func BenchmarkBytes(b *testing.B) {
	d := datasets(b)[0]
	v := slices.MaxFunc(d.sets, func(a, b []uint32) int { return len(a) - len(b) })
	mine, other := ours(b, v), theirs(v)
	data, _ := mine.MarshalBinary()
	var opened goaring.Bitmap
	buf := make([]byte, 0, len(data))
	for _, c := range []struct {
		name string
		f    func()
	}{
		{"build/roaring", func() { theirs(v) }},
		{"build/goaring", func() { ours(b, v) }},
		{"open/roaring-unchecked", func() { roaring.New().FromBuffer(data) }},
		{"open/roaring-checked", func() { x := roaring.New(); x.FromBuffer(data); x.Validate() }},
		{"open/goaring", func() { goaring.Open(data) }},
		{"open/goaring-reuse", func() { opened.Reopen(data) }},
		{"write/roaring", func() { other.ToBytes() }},
		{"write/goaring", func() { mine.MarshalBinary() }},
		{"write/goaring-reuse", func() { mine.AppendBinary(buf) }},
	} {
		b.Run(c.name, func(b *testing.B) {
			b.SetBytes(int64(len(data)))
			b.ReportAllocs()
			for b.Loop() {
				c.f()
			}
		})
	}
}
