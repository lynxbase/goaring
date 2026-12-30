// SPDX-License-Identifier: Apache-2.0

//go:build darwin || linux

package goaring

import (
	"slices"
	"syscall"
	"testing"
	"unsafe"
)

// guarded returns memory that ends where a page that cannot be read or written
// starts, so that a kernel that goes past the end of it crashes.
func guarded(t *testing.T, size int) []byte {
	page := syscall.Getpagesize()
	size = (size + page - 1) &^ (page - 1)
	b, err := syscall.Mmap(-1, 0, size+page, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Munmap(b) })
	if err := syscall.Mprotect(b[size:], syscall.PROT_NONE); err != nil {
		t.Fatal(err)
	}
	return b[:size:size]
}

func guardedArray(t *testing.T, n int) []uint16 {
	b := guarded(t, 2*n)
	return unsafe.Slice((*uint16)(unsafe.Pointer(unsafe.SliceData(b))), len(b)/2)
}

// The kernels may read past the end of an array only within its page, and may
// write no further than the room they ask for.
func TestArrayKernelsAtPageEnd(t *testing.T) { eachLevel(t, testArrayKernelsAtPageEnd) }

func testArrayKernelsAtPageEnd(t *testing.T) {
	const most = 128
	xRoom, yRoom, dstRoom := guardedArray(t, most), guardedArray(t, most), guardedArray(t, 2*most+mergeRoom)
	want := make([]uint16, 2*most)
	r := random(3)
	for range rounds(100000) {
		// A narrow range gives many equal values, and one at the top gives the
		// largest value, which some kernels treat apart.
		limit := most << r.IntN(10)
		base := uint16(r.IntN(2) * (containerSpan - limit))
		atEnd := func(room []uint16) []uint16 {
			a := randomArray(r, r.IntN(1+r.IntN(most)), limit)
			for i := range a {
				a[i] += base
			}
			// Some end a little before the page does.
			end := len(room) - r.IntN(2)*r.IntN(20)
			out := room[end-len(a) : end]
			copy(out, a)
			return out
		}
		x, y := atEnd(xRoom), atEnd(yRoom)
		for _, k := range mergeKernels {
			dst := dstRoom[len(dstRoom)-k.room(len(x), len(y)):]
			n, m := k.fast(dst, x, y), k.plain(want, x, y)
			if !slices.Equal(dst[:n], want[:m]) {
				t.Fatalf("%s of %v and %v is %v, want %v", k.name, x, y, dst[:n], want[:m])
			}
		}
		if !increasing(x) {
			t.Fatalf("increasing of %v is false", x)
		}
		v := uint16(r.IntN(containerSpan))
		if len(x) > 0 && r.IntN(2) == 0 {
			v = x[r.IntN(len(x))]
		}
		want := placeGo(x, v)
		if has(x, v) != (want >= 0) {
			t.Fatalf("has(%v, %d) is wrong", x, v)
		}
		if len(x) >= 16 && placeKey(x, v) != want { // the 32 bytes it needs
			t.Fatalf("placeKey of %d in %v is %d, want %d", v, x, placeKey(x, v), want)
		}
		if n, m := mergeAndCount(x, y), mergeAndCountGo(x, y); n != m {
			t.Fatalf("mergeAndCount of %v and %v is %d, want %d", x, y, n, m)
		}
	}
}

// guardedCopy returns a copy of a that ends where a page that cannot be read starts.
func guardedCopy[T any](room []byte, a []T) []T {
	size := len(a) * int(unsafe.Sizeof(*new(T)))
	out := unsafe.Slice((*T)(unsafe.Pointer(unsafe.SliceData(room[len(room)-size:]))), len(a))
	copy(out, a)
	return out
}

func TestFillKernelsAtPageEnd(t *testing.T) { eachLevel(t, testFillKernelsAtPageEnd) }

func testFillKernelsAtPageEnd(t *testing.T) {
	const most = 300
	const base = 5 << 16
	in, out := guarded(t, bitsBytes), guarded(t, 4*containerSpan)
	r := random(7)
	for range rounds(20000) {
		w := new(words)
		for range 1 + r.IntN(8) { // some near the end, where the kernels have to stop
			v := containerSpan - 1 - r.IntN(1<<(4+r.IntN(13)))
			setRange(w, v, min(v+1+r.IntN(40), containerSpan))
		}
		a := make([]uint16, popcountGo(w[:]))
		extractGo(a, w, 0)
		rs := make([]run, len(a))
		rs = rs[:bitsToRunsGo(rs, w)]
		want := make([]uint32, len(a))
		widenGo(want, a, base)

		room := func(n int) []uint32 { return guardedCopy(out, make([]uint32, n)) }
		check := func(name string, got, want []uint32) {
			if len(got) > len(want) || !slices.Equal(got, want[:len(got)]) {
				t.Fatalf("%s gives %v, want %v", name, got, want)
			}
		}
		dst := room(len(a))
		widen(dst, guardedCopy(in, a), base)
		check("widen", dst, want)

		short := guardedCopy(in, make([]uint16, len(a)))
		if narrow(short, guardedCopy(out, want)); !slices.Equal(short, a) {
			t.Fatalf("narrow gives %v, want %v", short, a)
		}
		if n, _ := sortedRunCount(guardedCopy(out, want)); n != len(rs) {
			t.Fatalf("sortedRunCount of %v is %d, want %d", want, n, len(rs))
		}

		up := make([]uint32, r.IntN(most))
		countUpGo(up, base)
		dst = room(len(up))
		countUp(dst, base)
		check("countUp", dst, up)

		dst = room(r.IntN(len(a) + 80))
		k, _ := fillRuns(dst, guardedCopy(in, rs), base)
		check("fillRuns", dst[:k], want)
		k, _ = fillWords(dst, &guardedCopy(in, []words{*w})[0], 0, base)
		check("fillWords", dst[:k], want)

		part := w[r.IntN(bitsWords):]
		if n, m := popcount(guardedCopy(in, part)), popcountGo(part); n != m {
			t.Fatalf("popcount of %d words is %d, want %d", len(part), n, m)
		}
	}
}

func TestCursorFillAtPageEnd(t *testing.T) { eachLevel(t, testCursorFillAtPageEnd) }

func testCursorFillAtPageEnd(t *testing.T) {
	in, out := guarded(t, bitsBytes), guarded(t, 4*containerSpan)

	var arrayVals []uint32
	for i := range uint32(64) {
		arrayVals = append(arrayVals, 1<<16|3*i)
	}
	arraySet, err := FromSorted(arrayVals)
	if err != nil {
		t.Fatal(err)
	}
	smallArraySet := Of(1, 4, 9, 16, 25)

	denseWords := slices.Repeat([]uint64{0x5555555555555555}, 16)
	sparseWords := make([]uint64, 80)
	for i := range sparseWords {
		sparseWords[i] = 0x1101001001
	}
	bitsDense := FromWords(append(slices.Clone(denseWords), slices.Repeat([]uint64{0xaaaaaaaaaaaaaaaa}, bitsWords-len(denseWords))...))
	bitsSparse := FromWords(append(slices.Clone(sparseWords), slices.Repeat([]uint64{0x101010101010101}, bitsWords-len(sparseWords))...))

	var runBuilder Builder
	at := uint64(2 << 16)
	for _, length := range []uint64{1, 2, 3, 7, 8, 9, 15, 16, 35} {
		runBuilder.AddRange(at, at+length)
		at += length + 5
	}
	runSet := runBuilder.Bitmap(nil)

	rc := runSet.at(0)
	if k, i := fillRuns(nil, guardedCopy(in, rc.runs()), 2<<16); k != 0 || i != 0 {
		t.Fatalf("fillRuns(nil) = (%d, %d), want (0, 0)", k, i)
	}
	bc := bitsDense.at(0)
	if k, to := fillWords(nil, &guardedCopy(in, []words{*bc.bits()})[0], 3, 0); k != 0 || to != 3 {
		t.Fatalf("fillWords(nil, from=3) = (%d, %d), want (0, 3)", k, to)
	}

	sizes := []int{0, 1, 2, 3, 7, 8, 9, 15, 16}
	for name, b := range map[string]*Bitmap{
		"smallArray": smallArraySet,
		"array":      arraySet,
		"bitsDense":  bitsDense,
		"bitsSparse": bitsSparse,
		"runs":       runSet,
	} {
		want := slices.Collect(b.All())
		for _, size := range sizes {
			dst := guardedCopy(out, make([]uint32, size))
			c := b.Cursor()
			if size == 0 {
				if n := c.Fill(nil); n != 0 || c.Pos() != 0 {
					t.Fatalf("%s Fill(nil) = %d, Pos = %d", name, n, c.Pos())
				}
				if n := c.Fill(dst); n != 0 || c.Pos() != 0 {
					t.Fatalf("%s Fill(0) = %d, Pos = %d", name, n, c.Pos())
				}
				continue
			}
			var got []uint32
			for {
				n := c.Fill(dst)
				if n == 0 {
					break
				}
				got = append(got, dst[:n]...)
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
