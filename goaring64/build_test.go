// SPDX-License-Identifier: Apache-2.0

package goaring64

import (
	"bytes"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"testing"
)

// large returns sorted values that share an upper half, more of them than AppendSorted
// reads at once.
func large(r *rand.Rand) []uint64 {
	v := uint64(r.IntN(3))<<32 | uint64(r.IntN(200000))
	var values []uint64
	for len(values) < 70000+r.IntN(200000) {
		step := []uint64{1, 1, 2, 50, 3000}[r.IntN(5)]
		n := 1 + r.IntN(90000)
		if step > 2 {
			n = 1 + r.IntN(5000)
		}
		for range n {
			values = append(values, v)
			v += 1 + r.Uint64N(step)
		}
		v += r.Uint64N(300000)
	}
	return values
}

func TestAppendSortedLarge(t *testing.T) {
	for seed := range uint64(60) {
		r := rand.New(rand.NewPCG(seed, 0))
		values := large(r)
		for range r.IntN(3) { // more parts, of any size
			from := (values[len(values)-1]>>32 + 1 + uint64(r.IntN(2))) << 32
			next := large(r)
			for _, v := range next[:1+r.IntN(len(next))] {
				values = append(values, from+uint64(uint32(v)))
			}
		}
		b, err := FromSorted(values)
		if err != nil {
			t.Fatal(err)
		}
		before := make([]byte, 5, 5+r.IntN(100000))
		want, _ := b.AppendBinary(slices.Clone(before))
		got, err := AppendSorted(before, values)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("seed %d: AppendSorted differs from AppendBinary for %d values (%v)", seed, len(values), err)
		}

		// One value that is out of order, often where one read ends and the next starts.
		i := 1 + r.IntN(len(values)-1)
		if r.IntN(2) == 0 {
			i = 1<<16 - 1 + r.IntN(3)
		}
		old := values[i]
		values[i] = []uint64{0, values[i-1], values[i-1] - 1, math.MaxUint64}[r.IntN(4)]
		if values[i-1] < values[i] && (i+1 == len(values) || values[i] < values[i+1]) {
			continue // the last value can be any larger one
		}
		if got, err := AppendSorted(before, values); err == nil || !bytes.Equal(got, before) {
			t.Fatalf("seed %d: AppendSorted took %d instead of %d at %d", seed, values[i], old, i)
		}
	}
}

// The values are in order up to the end of the first read, and what is wrong comes later.
func TestAppendSortedUnsortedLarge(t *testing.T) {
	const n = 1 << 16
	for name, change := range map[string]func(values []uint64){
		"next read is lower":        func(v []uint64) { v[n] = 5 },
		"next read repeats":         func(v []uint64) { v[n] = v[n-1] },
		"other upper half":          func(v []uint64) { v[n+9] = 1 },
		"out of order in container": func(v []uint64) { v[n+9], v[n+8] = v[n+8], v[n+9] },
		"last is lowest":            func(v []uint64) { v[len(v)-1] = 1 << 40 },
	} {
		values := make([]uint64, 3*n)
		for i := range values {
			values[i] = 1<<40 + 1 + uint64(i)
		}
		change(values)
		if got, err := AppendSorted(nil, values); err == nil || got != nil {
			t.Errorf("%s: %v", name, err)
		}
	}

	// After the largest uint32 comes 0, and not as the value that follows it.
	whole := make([]uint32, n+1)
	for i := range n {
		whole[i] = math.MaxUint32 - n + 1 + uint32(i)
	}
	if got, err := AppendSorted(nil, whole); err == nil || got != nil {
		t.Errorf("0 after the largest value: %v", err)
	}
}

func testSortedType[T Integer](t *testing.T, values ...T) {
	t.Helper()
	wide := make([]uint64, len(values))
	for i, v := range values {
		wide[i] = uint64(v)
	}
	want, err := AppendSorted(nil, wide)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := AppendSorted(nil, values); err != nil || !bytes.Equal(got, want) {
		t.Errorf("%T: other bytes than for uint64 (%v)", values, err)
	}
	if got, err := FromSorted(values); err != nil || !got.Equal(Of(wide...)) {
		t.Errorf("%T: FromSorted gives another set than for uint64 (%v)", values, err)
	}
	slices.Reverse(values)
	if got, err := AppendSorted(nil, values); err == nil || got != nil {
		t.Errorf("%T: took values out of order", values)
	}
	if got, err := FromSorted(values); err == nil || got != nil {
		t.Errorf("%T: FromSorted took values out of order", values)
	}
}

func TestSortedTypes(t *testing.T) {
	testSortedType[int](t, 0, 7, math.MinInt, -1)
	testSortedType[int8](t, 0, 7, math.MinInt8, -1)
	testSortedType[int16](t, 0, 7, math.MinInt16, -1)
	testSortedType[int32](t, 0, 7, math.MinInt32, -1)
	testSortedType[int64](t, 0, 7, 1<<40, math.MinInt64, -1)
	testSortedType[uint32](t, 0, 7, math.MaxUint32)
	type id int64
	testSortedType[id](t, 0, 7, 1<<40, -1)
}

// AppendSorted reads the values through a small window, so what it needs besides the
// result does not grow with them.
func TestAppendSortedMemory(t *testing.T) {
	values := make([]int64, 1<<21)
	for i := range values {
		values[i] = int64(i)
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	if _, err := AppendSorted(nil, values); err != nil {
		t.Fatal(err)
	}
	runtime.ReadMemStats(&after)
	if n := after.TotalAlloc - before.TotalAlloc; n > 1<<20 {
		t.Errorf("%d bytes for %d values in a row", n, len(values))
	}
}

// A few values that are far apart say nothing about how much room the rest will take.
func TestAppendSortedRoom(t *testing.T) {
	values := []uint64{5}
	for v := range uint64(1 << 21) {
		values = append(values, 1<<32+v)
	}
	got, err := AppendSorted(nil, values)
	if err != nil {
		t.Fatal(err)
	}
	if cap(got) > 1<<19 {
		t.Errorf("%d bytes of memory for %d", cap(got), len(got))
	}
	r := random(2)
	for range 300 {
		values := randomModel(r, keysFor(r)).sorted()
		if len(values) == 0 {
			continue
		}
		got, _ := AppendSorted(nil, values)
		if most := mostBytes(values); len(got)-countSize > most {
			t.Fatalf("%d bytes for %d values, and mostBytes says %d", len(got)-countSize, len(values), most)
		}
	}
}

func TestAppendSortedPartRoom(t *testing.T) {
	values := make([]uint64, 0, 4096+1_000_000)
	for i := range uint64(4096) {
		values = append(values, 2*i)
	}
	for v := uint64(65536); v < 1_065_536; v++ {
		values = append(values, v)
	}
	encoded, err := AppendSorted(nil, values)
	if err != nil {
		t.Fatal(err)
	}
	if cap(encoded) >= 256<<10 {
		t.Fatalf("cap(encoded) = %d, want < %d", cap(encoded), 256<<10)
	}
	opened, err := Open(encoded)
	if err != nil {
		t.Fatal(err)
	}
	want, err := FromSorted(values)
	if err != nil {
		t.Fatal(err)
	}
	if !Equal(opened, want) {
		t.Fatalf("opened count = %d, want %d", opened.Count(), want.Count())
	}
}

// Of sorts the values, or deals them out by their upper halves, depending on how many
// there are of both.
func TestOfSpread(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, n := range []int{0, 1, 2, 499, 500, 501, 3000, 20000} {
		for _, keys := range []uint64{1, 2, 50, 1000, 1 << 32} {
			values := make([]uint64, n)
			for i := range values {
				values[i] = r.Uint64N(keys)<<32 | uint64(r.Uint32()>>r.IntN(20))
			}
			given := slices.Clone(values)
			b := Of(values...)
			if !slices.Equal(values, given) {
				t.Fatalf("%d values with %d upper halves: Of changed its arguments", n, keys)
			}
			slices.Sort(values)
			if got := slices.Collect(b.All()); !slices.Equal(got, slices.Compact(values)) {
				t.Fatalf("%d values with %d upper halves: Of has %d others", n, keys, len(got))
			}
		}
	}
}
