// SPDX-License-Identifier: Apache-2.0

package goaring

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math/bits"
	"os"
	"runtime"
	"slices"
	"sync"
	"testing"
	"testing/iotest"
	"time"
)

func TestEncoding(t *testing.T) {
	t.Parallel()
	for seed := range uint64(rounds(100)) {
		r := random(seed)
		x := randomValues(r, 6)
		b := build(t, r, x)
		data, err := b.MarshalBinary()
		if err != nil || len(data) != b.EncodedSize() {
			t.Fatalf("encoded %d bytes, want %d: %v", len(data), b.EncodedSize(), err)
		}
		before := slices.Clone(data)

		appended, _ := b.AppendBinary([]byte("start"))
		if string(appended[:5]) != "start" || !bytes.Equal(appended[5:], data) {
			t.Fatal("AppendBinary differs from MarshalBinary")
		}
		var w bytes.Buffer
		if n, err := b.WriteTo(&w); err != nil || n != int64(len(data)) || !bytes.Equal(w.Bytes(), data) {
			t.Fatalf("WriteTo wrote %d bytes: %v", n, err)
		}

		// An odd address, and data that follows.
		shifted := append(make([]byte, 1, len(data)+4), data...)
		shifted = append(shifted, "end"...)
		opened, rest, err := OpenPrefix(shifted[1:])
		if err != nil || string(rest) != "end" {
			t.Fatalf("OpenPrefix: rest %q, %v", rest, err)
		}
		check(t, "OpenPrefix", opened, x)
		if _, err := Open(shifted[1:]); !errors.Is(err, ErrFormat) {
			t.Fatalf("Open with more data: %v", err)
		}
		reused := build(t, r, randomValues(r, 3))
		if rest, err := reused.Reopen(shifted[1:]); err != nil || string(rest) != "end" {
			t.Fatalf("Reopen: rest %q, %v", rest, err)
		}
		check(t, "Reopen", reused, x)

		// Writing to an opened set must leave the bytes alone.
		y := randomValues(r, 3)
		Xor(reused, reused, build(t, r, y))
		check(t, "Xor into opened", reused, combineSorted(x, y, func(a, b bool) bool { return a != b }))
		if !bytes.Equal(shifted[1:1+len(data)], before) {
			t.Fatal("the opened bytes were changed")
		}

		// Decoded sets and clones do not need the bytes.
		opened = opened.Clone()
		decoded, err := Decode(nil, iotest.HalfReader(bytes.NewReader(data)))
		if err != nil {
			t.Fatal(err)
		}
		if err := reused.UnmarshalBinary(data); err != nil {
			t.Fatal(err)
		}
		loaded := new(Bitmap)
		if err := loaded.UnmarshalBinary(data); err != nil {
			t.Fatal(err)
		}
		clear(shifted)
		clear(data)
		check(t, "Clone of opened", opened, x)
		check(t, "Decode", decoded, x)
		check(t, "UnmarshalBinary", reused, x)
		check(t, "UnmarshalBinary into a new Bitmap", loaded, x)
		// The memory of what was loaded can be written to like any other.
		Or(loaded, reused, build(t, r, y))
		check(t, "Or into loaded", loaded, combineSorted(x, y, func(a, b bool) bool { return a || b }))
	}
}

func TestUnmarshalEmptyReuse(t *testing.T) {
	if indexSize(2) < 32 {
		t.Fatalf("indexSize(2) = %d, want >= 32", indexSize(2))
	}
	empty, err := new(Bitmap).MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	var b Bitmap
	if err := b.UnmarshalBinary(empty); err != nil {
		t.Fatal(err)
	}
	if b.mem.chunk != nil || b.mem.size != 0 || b.index != nil || b.room != 0 {
		t.Fatalf("empty UnmarshalBinary allocated memory: %+v", b.set)
	}
	even := FromWords(slices.Repeat([]uint64{0x5555555555555555}, bitsWords))
	Or(&b, even, Of(1))
	if b.Count() != containerSpan/2+1 {
		t.Fatalf("Count = %d, want %d", b.Count(), containerSpan/2+1)
	}
	if b.mem.gaps != 0 {
		t.Fatalf("b.mem.gaps = %d, want 0", b.mem.gaps)
	}
}

func TestStream(t *testing.T) {
	t.Parallel()
	r := random(1)
	var w bytes.Buffer
	var sets [][]uint32
	for range 20 {
		x := randomValues(r, 5)
		sets = append(sets, x)
		if _, err := build(t, r, x).WriteTo(&w); err != nil {
			t.Fatal(err)
		}
	}
	var b Bitmap
	for i, x := range sets {
		if _, err := Decode(&b, &w); err != nil {
			t.Fatalf("set %d: %v", i, err)
		}
		check(t, "Decode", &b, x)
	}
	if got, err := Decode(&b, &w); err != io.EOF || got != nil || !b.IsEmpty() {
		t.Fatalf("at the end: %v", err)
	}
}

// An error of the reader comes through as it is, wherever it happens.
func TestReadError(t *testing.T) {
	data, _ := Or(nil, FromRange(5, 100000), Of(1<<20, 1<<21)).MarshalBinary()
	for n := range data {
		r := io.MultiReader(bytes.NewReader(data[:n]), iotest.ErrReader(errFull))
		if got, err := Decode(nil, r); got != nil || err != errFull {
			t.Fatalf("after %d of %d bytes: %v", n, len(data), err)
		}
	}
}

func TestWriteError(t *testing.T) {
	t.Parallel()
	b := build(t, random(2), randomValues(random(2), 6))
	for _, limit := range []int64{0, 10, 9000, 20000} {
		if limit >= int64(b.EncodedSize()) {
			continue
		}
		n, err := b.WriteTo(&limitedWriter{limit})
		if err != errFull || n != limit {
			t.Fatalf("limit %d: wrote %d, %v", limit, n, err)
		}
	}
}

// WriteTo writes the same whatever leads to the writer, and needs no memory of its own.
func TestWriteToKinds(t *testing.T) {
	r := random(3)
	sets := []*Bitmap{new(Bitmap), Of(1, 2, 1<<20), FromRange(5, 1<<20)}
	for size := range 7 {
		sets = append(sets, build(t, r, randomValues(r, size)))
	}
	for i, b := range sets {
		want, _ := b.MarshalBinary()
		var used bytes.Buffer // with something in it that was not read yet
		used.WriteString("read,")
		used.WriteString("left,")
		used.Next(5)
		if n, err := b.WriteTo(&used); err != nil || n != int64(len(want)) || used.String() != "left,"+string(want) {
			t.Fatalf("set %d to a used buffer: %d, %v", i, n, err)
		}
		for _, room := range []int{16, 1 << 14, 1 << 20} {
			var got bytes.Buffer
			w := bufio.NewWriterSize(&got, room)
			w.WriteString("before,")
			n, err := b.WriteTo(w)
			w.Flush()
			if err != nil || n != int64(len(want)) || got.String() != "before,"+string(want) {
				t.Fatalf("set %d through %d bytes: %d, %v", i, room, n, err)
			}
			w = bufio.NewWriterSize(&limitedWriter{10}, room)
			if _, err = b.WriteTo(w); err == nil {
				err = w.Flush()
			}
			if len(want) > 10 && err == nil {
				t.Fatalf("set %d through %d bytes: no error", i, room)
			}
		}
		if raceEnabled || i > 2 {
			continue // the race detector drops pooled memory at random, and build wastes room
		}
		var again bytes.Buffer
		again.Grow(len(want))
		for _, w := range []io.Writer{&again, io.Discard} {
			if n := testing.AllocsPerRun(100, func() { again.Reset(); b.WriteTo(w) }); n > 0 {
				t.Fatalf("set %d to %T: %v allocations", i, w, n)
			}
		}
	}
}

// Writers at the same time do not share memory.
func TestWriteToTogether(t *testing.T) {
	var all sync.WaitGroup
	for i := range 8 {
		all.Go(func() {
			b := FromRange(uint64(i), uint64(i)+1<<17)
			b = AndNot(nil, b, Of(uint32(i)+70000))
			want, _ := b.MarshalBinary()
			for range 200 {
				var got bytes.Buffer
				if _, err := b.WriteTo(struct{ io.Writer }{&got}); err != nil || !bytes.Equal(got.Bytes(), want) {
					t.Errorf("set %d: other bytes, %v", i, err)
					return
				}
			}
		})
	}
	all.Wait()
}

// Small sets are written at once, without room for large ones.
func TestWriteSmall(t *testing.T) {
	b := Of(1, 2, 1<<20)
	size := int64(b.EncodedSize())
	if n, err := b.WriteTo(&limitedWriter{size - 1}); err != errFull || n != size-1 {
		t.Fatalf("wrote %d, %v", n, err)
	}
	if n, err := b.WriteTo(shortWriter{}); err != io.ErrShortWrite || n != 0 {
		t.Fatalf("short write: %d, %v", n, err)
	}
	if n := testing.AllocsPerRun(100, func() { b.WriteTo(io.Discard) }); n > 1 {
		t.Fatalf("%v allocations", n)
	}
}

type shortWriter struct{}

func (shortWriter) Write([]byte) (int, error) { return 0, nil }

var errFull = errors.New("full")

type limitedWriter struct{ left int64 }

func (w *limitedWriter) Write(p []byte) (int, error) {
	n := min(int64(len(p)), w.left)
	w.left -= n
	if n < int64(len(p)) {
		return int(n), errFull
	}
	return int(n), nil
}

// Reopen trades memory between Bitmaps. That must not make one of them keep the
// bytes that another was opened on.
func TestReopenLetsGo(t *testing.T) {
	small, _ := Of(1).MarshalBinary()
	data, _ := Of(2, 70000).MarshalBinary()
	freed := make(chan bool, 1)
	runtime.AddCleanup(&data[0], func(int) { freed <- true }, 0)

	first, _ := Open(small)
	if _, err := first.Reopen(data); err != nil {
		t.Fatal(err)
	}
	second := new(Bitmap)
	if _, err := second.Reopen(small); err != nil {
		t.Fatal(err)
	}
	first, data = nil, nil
	if !happens(freed) {
		t.Error("the bytes are still in use")
	}
	runtime.KeepAlive(second)
}

// happens reports whether the garbage collector soon frees what freed is about.
func happens(freed chan bool) bool {
	for range 100 {
		runtime.GC()
		select {
		case <-freed:
			return true
		case <-time.After(10 * time.Millisecond):
		}
	}
	return false
}

// A set can lose the memory for its data and keep its index. If the two came in one
// allocation, all of it would stay in use, and MemSize would not say so.
func TestLargeMemoryLetsGo(t *testing.T) {
	const containers = 64
	all := FromRange(0, containers*containerSpan)
	even := FromWords(slices.Repeat([]uint64{0x5555555555555555}, containers*bitsWords))
	data, _ := even.MarshalBinary()
	decoded := new(Bitmap)
	if err := decoded.UnmarshalBinary(data); err != nil {
		t.Fatal(err)
	}
	var arrays Builder
	for v := uint32(0); v < containers*containerSpan; v += 17 {
		arrays.Add(v)
	}
	// The index goes to the pool the first time, and may come back the second time.
	reopen := func(b *Bitmap) {
		tiny, _ := Of(7).MarshalBinary()
		for range 2 {
			if _, err := b.Reopen(tiny); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, test := range map[string]struct {
		b   *Bitmap
		use func(b *Bitmap)
	}{
		"a result, reopened":    {And(nil, all, even), reopen},
		"a copy, reopened":      {arrays.Bitmap(nil), reopen},
		"decoded and reopened":  {decoded, reopen},
		"outgrown by its data":  {arrays.Bitmap(nil), func(b *Bitmap) { And(b, all, even) }},
		"outgrown by its index": {arrays.Bitmap(nil), func(b *Bitmap) { Or(b, b, FromRange(0, 1<<32)) }},
	} {
		freed, old := make(chan bool, 1), uintptr(test.b.mem.chunk)
		runtime.AddCleanup((*byte)(test.b.mem.chunk), func(int) { freed <- true }, 0)
		test.use(test.b)
		for scratch.Get().(*set).mem.chunk != nil { // it may have the memory now
		}
		if uintptr(test.b.mem.chunk) != old && !happens(freed) {
			t.Errorf("%s: the old memory is still in use, and MemSize is %d", name, test.b.MemSize())
		}
		runtime.KeepAlive(test.b)
	}
}

// The example worked through in the format specification.
func TestSpecExample(t *testing.T) {
	t.Parallel()
	b := Or(nil, Of(5, 10, 1000), FromRange(131072, 131172))
	want := []byte{
		0x3b, 0x30, 1, 0, 2, 0, 0, 2, 0, 2, 0, 99, 0,
		5, 0, 10, 0, 0xe8, 3, 1, 0, 0, 0, 99, 0,
	}
	if got, _ := b.MarshalBinary(); !bytes.Equal(got, want) {
		t.Fatalf("got  %x\nwant %x", got, want)
	}
}

// The files that every implementation is tested against.
func TestSpecFiles(t *testing.T) {
	t.Parallel()
	var want []uint32
	for v := uint32(0); v < 100000; v += 1000 {
		want = append(want, v)
	}
	for v := uint32(100000); v < 200000; v++ {
		want = append(want, 3*v)
	}
	for v := uint32(700000); v < 800000; v++ {
		want = append(want, v)
	}
	for _, name := range []string{"bitmapwithruns.bin", "bitmapwithoutruns.bin"} {
		data, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		b, err := Open(data)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		check(t, name, b, want)
		if got, _ := b.MarshalBinary(); !bytes.Equal(got, data) {
			t.Fatalf("%s: writing it gives other bytes", name)
		}
	}
	data, _ := os.ReadFile("testdata/bitmapwithruns.bin")
	b, _ := FromSorted(want)
	if got, _ := b.MarshalBinary(); !bytes.Equal(got, data) {
		t.Fatal("FromSorted gives other bytes than bitmapwithruns.bin")
	}
}

func TestAppendSorted(t *testing.T) {
	eachSeed(t, rounds(3000), func(t *testing.T, seed uint64) {
		r := random(seed)
		values := randomValues(r, 1+r.IntN(6))
		b, err := FromSorted(values)
		if err != nil {
			t.Fatal(err)
		}
		before := []byte("before")[:r.IntN(7)]
		want, _ := b.AppendBinary(slices.Clone(before))
		got, err := AppendSorted(slices.Clone(before), values)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("seed %d: AppendSorted differs from AppendBinary for %d values (%v)", seed, len(values), err)
		}
		if len(values) < 2 {
			return
		}
		i := 1 + r.IntN(len(values)-1)
		values[i] = values[i-1] - min(values[i-1], uint32(r.IntN(2)))
		if got, err := AppendSorted(before, values); err == nil || !bytes.Equal(got, before) {
			t.Fatalf("seed %d: AppendSorted took values out of order at %d", seed, i)
		}
	})
}

func TestAppendSortedReuse(t *testing.T) {
	values := randomValues(random(1), 40)
	room, _ := AppendSorted(nil, values)
	if raceEnabled {
		t.Skip("the race detector makes sync.Pool forget")
	}
	if n := testing.AllocsPerRun(20, func() { room, _ = AppendSorted(room[:0], values) }); n > 0 {
		t.Fatalf("AppendSorted into enough room allocates %v times", n)
	}
}

// A set can have a container for every key, and the format has no room for more.
func TestEveryKey(t *testing.T) {
	t.Parallel()
	var loose, ranges []uint32
	for k := range uint32(containerSpan) {
		loose = append(loose, k<<16|k)
		for v := range uint32(8) {
			ranges = append(ranges, k<<16|(8*k+v)&0xffff)
		}
	}
	for _, want := range [][]uint32{loose, ranges} {
		b, err := FromSorted(want)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := b.MarshalBinary()
		check(t, "a container for every key", checkReaders(t, data), want)
		check(t, "Or", Or(nil, b, b), want)
		check(t, "OrAll", OrAll(nil, b, FromRange(5, 5), b, b), want)
		if n := Shift(nil, b, 1<<16).Count(); n != uint64(len(want)-len(want)/containerSpan) {
			t.Fatalf("Shift by a container leaves %d values", n)
		}
	}
	data, _ := Of(loose...).MarshalBinary()
	le.PutUint32(data[4:], containerSpan+1)
	if _, err := Open(append(data, make([]byte, 100)...)); !errors.Is(err, ErrFormat) {
		t.Fatalf("a container too many: %v", err)
	}
}

// Every way of cutting or changing small data must give an error or a well
// formed set, the same one from each reader.
func TestDamage(t *testing.T) {
	t.Parallel()
	b := Or(nil, Of(1, 2, 3, 1<<16, 5<<16+7, 6<<16+9, 7<<16+1), FromRange(3<<16+10, 4<<16+500))
	good, _ := b.MarshalBinary()
	for n := range good {
		checkReaders(t, good[:n:n])
		if _, err := Open(good[:n:n]); !errors.Is(err, ErrFormat) {
			t.Fatalf("cut to %d bytes: %v", n, err)
		}
		if _, err := Decode(nil, bytes.NewReader(good[:n])); n > 0 && err != io.ErrUnexpectedEOF {
			t.Fatalf("Decode cut to %d bytes: %v", n, err)
		}
		for bit := range 8 {
			bad := slices.Clone(good)
			bad[n] ^= 1 << bit
			checkReaders(t, bad)
		}
	}
	for _, c := range []struct {
		name string
		data []uint16
	}{
		{"unknown cookie", []uint16{12345, 0, 0, 0}},
		{"too many containers", []uint16{12346, 0, 1, 1}},
		{"array out of order", []uint16{12346, 0, 1, 0, 0, 1, 16, 0, 5, 4}},
		{"array repeats", []uint16{12346, 0, 1, 0, 0, 1, 16, 0, 5, 5}},
		{"keys repeat", []uint16{12346, 0, 2, 0, 3, 0, 3, 0, 24, 0, 26, 0, 1, 1}},
		{"wrong position", []uint16{12346, 0, 1, 0, 0, 0, 18, 0, 5}},
	} {
		var data []byte
		for _, v := range c.data {
			data = binary.LittleEndian.AppendUint16(data, v)
		}
		if _, err := Open(data); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: %v", c.name, err)
		}
		checkReaders(t, data)
	}
	runs := func(card int, rs ...uint16) []byte {
		data := []byte{0x3b, 0x30, 0, 0, 1, 0, 0}
		data = binary.LittleEndian.AppendUint16(data, uint16(card-1))
		data = binary.LittleEndian.AppendUint16(data, uint16(len(rs)/2))
		for _, v := range rs {
			data = binary.LittleEndian.AppendUint16(data, v)
		}
		return data
	}
	if _, err := Open(runs(6, 1, 2, 9, 2)); err != nil {
		t.Errorf("good runs: %v", err)
	}
	for name, data := range map[string][]byte{
		"no runs":       runs(1),
		"runs touch":    runs(6, 1, 2, 4, 2),
		"runs overlap":  runs(6, 1, 2, 3, 2),
		"runs backward": runs(6, 9, 2, 1, 2),
		"run too long":  runs(3, 65534, 2),
		"wrong count":   runs(7, 1, 2, 9, 2),
	} {
		if _, err := Open(data); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: %v", name, err)
		}
		checkReaders(t, data)
	}
}

// Random changes to larger sets, which get past the first checks more often than
// those of TestDamage.
func TestDamageLarge(t *testing.T) {
	t.Parallel()
	accepted, refused := 0, 0
	for seed := range uint64(rounds(60)) {
		r := random(seed)
		good, _ := build(t, r, randomValues(r, 1+r.IntN(8))).MarshalBinary()
		if checkReaders(t, good) == nil {
			t.Fatal("refused good data")
		}
		for range 40 {
			bad := slices.Clone(good)
			at := r.IntN(len(bad))
			if r.IntN(2) == 0 {
				at = r.IntN(min(len(bad), 80)) // the header, or near it
			}
			switch r.IntN(5) {
			case 0:
				bad[at] ^= 1 << r.IntN(8)
			case 1:
				bad[at] = byte(r.Uint32())
			case 2: // swap neighbours, or make them equal
				if at &^= 1; at+4 <= len(bad) {
					copy(bad[at:], good[at+2:at+4])
					if r.IntN(2) == 0 {
						copy(bad[at+2:], good[at:at+2])
					}
				}
			case 3:
				bad = bad[:at:at]
			case 4:
				bad = append(bad, byte(r.Uint32()))
			}
			if checkReaders(t, bad) == nil {
				refused++
			} else {
				accepted++
			}
		}
	}
	if accepted == 0 || refused == 0 {
		t.Fatalf("accepted %d and refused %d", accepted, refused)
	}
}

// Every array and run list near a good one, against the rules put simply.
func TestOrderChecks(t *testing.T) {
	t.Parallel()
	r := random(3)
	for n := range 40 {
		a := make([]uint16, n)
		for i := range a {
			a[i] = uint16(i * 1700) // the last is past 1<<15, so signs matter
		}
		for i := range a {
			for _, v := range []uint16{0, 1, a[i], a[max(i, 1)-1], a[min(i+1, n-1)], 1 << 15, 1<<16 - 1, uint16(r.Uint32())} {
				b := slices.Clone(a)
				b[i] = v
				want := true
				for j := 1; j < n; j++ {
					want = want && b[j-1] < b[j]
				}
				if increasing(b) != want || increasingGo(b) != want {
					t.Fatalf("increasing(%v) is not %v", b, want)
				}
			}
		}
	}
	for range rounds(200000) {
		rs := make([]run, r.IntN(5))
		at := 0
		for i := range rs {
			rs[i] = run{uint16(at + r.IntN(20000)), uint16(r.IntN(20000))}
			at = rs[i].end() + r.IntN(4) - 1
		}
		card, want, next := 0, true, 0 // next is the first value that may start a run
		for _, x := range rs {
			want = want && x.start() >= next && x.end() <= containerSpan
			next = x.end() + 1
			card += x.end() - x.start()
		}
		if got, ok := checkRuns(rs); ok != want || ok && got != card {
			t.Fatalf("checkRuns(%v) = %d, %v, want %d, %v", rs, got, ok, card, want)
		}
	}
}

// wellFormed is the rules of the format put as simply as possible. It returns the
// size of the set at the start of data, or false if there is none.
func wellFormed(data []byte) (size int, ok bool) {
	at := 0
	short := false
	next := func(n int) int { // reads n bytes
		if short = short || len(data)-at < n; short {
			return 0
		}
		v := 0
		for i := range n {
			v |= int(data[at+i]) << (8 * i)
		}
		at += n
		return v
	}
	n, isRuns := 0, map[int]bool{}
	switch cookie := next(2); cookie {
	case 12346:
		if next(2) != 0 {
			return 0, false
		}
		if n = next(4); uint32(n) > 65536 { // n is negative at times where int has 32 bits
			return 0, false
		}
	case 12347:
		n = next(2) + 1
		for i := 0; i < n && !short; i += 8 {
			flags := next(1)
			for j := range 8 {
				isRuns[i+j] = flags>>j&1 != 0
			}
		}
	default:
		return 0, false
	}
	hasOffsets := len(isRuns) == 0 || n >= 4
	var cards, offsets []int
	last := -1
	for i := 0; i < n && !short; i++ {
		key := next(2)
		if key <= last {
			return 0, false
		}
		last = key
		cards = append(cards, next(2)+1)
	}
	for i := 0; i < n && !short && hasOffsets; i++ {
		offsets = append(offsets, next(4))
	}
	for i := 0; i < n && !short; i++ {
		if hasOffsets && offsets[i] != at {
			return 0, false
		}
		card, last := 0, -1
		switch {
		case isRuns[i]:
			last = -2 // so that a run can start at 0, though runs must not touch
			for count := next(2); count > 0 && !short; count-- {
				first, more := next(2), next(2)
				if first <= last+1 || first+more > 65535 {
					return 0, false
				}
				card += more + 1
				last = first + more
			}
		case cards[i] <= 4096:
			for ; card < cards[i] && !short; card++ {
				v := next(2)
				if v <= last {
					return 0, false
				}
				last = v
			}
		default:
			for range 8192 {
				card += bits.OnesCount(uint(next(1)))
			}
		}
		if card != cards[i] {
			return 0, false
		}
	}
	return at, !short
}

// checkReaders fails the test unless every reader agrees about data, and
// accepts only what is well formed. It returns the set, or nil.
func checkReaders(t testing.TB, data []byte) *Bitmap {
	t.Helper()
	before := []uint32{1, 70000}
	kept := Of(before...)
	b, rest, err := OpenPrefix(data)
	rest2, err2 := kept.Reopen(data)
	decoded, err3 := Decode(nil, bytes.NewReader(data))
	size, ok := wellFormed(data)
	if ok != (err == nil) || ok != (err2 == nil) || ok != (err3 == nil) {
		t.Fatalf("good is %v, but the readers say: %v; %v; %v", ok, err, err2, err3)
	}
	if ok && len(rest) != len(data)-size {
		t.Fatalf("%d bytes are left, want %d", len(rest), len(data)-size)
	}
	// UnmarshalBinary has a way of its own for a set without memory.
	loaded, reused := new(Bitmap), Of(before...)
	for _, b := range []*Bitmap{loaded, reused} {
		was := b.Clone()
		if err := b.UnmarshalBinary(data); (err == nil) != (ok && size == len(data)) {
			t.Fatalf("UnmarshalBinary: %v", err)
		} else if err != nil {
			if !errors.Is(err, ErrFormat) || !Equal(b, was) || problem(b) != nil {
				t.Fatalf("after a failed UnmarshalBinary: %v", err)
			}
			b.UnmarshalBinary(data[:size])
		}
	}
	if err != nil {
		check(t, "after a failed Reopen", kept, before)
		if !errors.Is(err, ErrFormat) || !(errors.Is(err3, ErrFormat) || err3 == io.EOF || err3 == io.ErrUnexpectedEOF) {
			t.Fatalf("wrong kind of error: %v; %v", err, err3)
		}
		return nil
	}
	if problem(b) != nil || problem(decoded) != nil || problem(kept) != nil || problem(loaded) != nil || problem(reused) != nil {
		t.Fatal("a reader accepted a malformed set")
	}
	if len(rest) != len(rest2) || !Equal(b, kept) || !Equal(b, decoded) || !Equal(b, loaded) || !Equal(b, reused) {
		t.Fatal("readers gave different sets")
	}
	return b
}

// A small file that claims to be large must not cost much memory.
func TestFalseSize(t *testing.T) {
	data := []byte{0x3b, 0x30, 0xff, 0xff}
	if n := testing.AllocsPerRun(10, func() { Decode(nil, bytes.NewReader(data)) }); n > 20 {
		t.Fatalf("%v allocations", n)
	}
	const times = 100
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for range times {
		Decode(nil, bytes.NewReader(data))
	}
	runtime.ReadMemStats(&after)
	if n := (after.TotalAlloc - before.TotalAlloc) / times; n > 1<<14 {
		t.Fatalf("%d bytes to reject %d", n, len(data))
	}
}

func FuzzOpen(f *testing.F) {
	for seed := range uint64(6) {
		r := random(seed)
		data, _ := build(f, r, randomValues(r, 1)).MarshalBinary()
		if len(data) < 5000 {
			f.Add(data)
		}
	}
	data, _ := Or(nil, Of(1, 2, 3, 1<<16, 5<<16), FromRange(3<<16, 3<<16+500)).MarshalBinary()
	f.Add(data)
	f.Fuzz(func(t *testing.T, data []byte) {
		b := checkReaders(t, data)
		if b == nil {
			return
		}
		// Operations on whatever was accepted keep to the rules.
		n := b.Count()
		c := b.Clone()
		if !Equal(b, c) || problem(c) != nil {
			t.Fatal("clone differs")
		}
		if x := Xor(nil, b, c); !x.IsEmpty() {
			t.Fatal("xor with its clone is not empty")
		}
		up := Shift(nil, b, 1000)
		if problem(up) != nil || up.Count() > n {
			t.Fatal("bad shift")
		}
		if u := Or(nil, b, up); problem(u) != nil || u.Count() != OrCount(b, up) {
			t.Fatal("bad union")
		}
		again, _ := b.MarshalBinary()
		if d, err := Open(again); err != nil || !Equal(b, d) {
			t.Fatalf("does not read back: %v", err)
		}
	})
}

// FuzzOperations turns the input into two sets and compares the operations with
// the model.
func FuzzOperations(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9}, uint64(1))
	f.Fuzz(func(t *testing.T, data []byte, seed uint64) {
		if len(data) > 400 {
			return
		}
		// Each four bytes add a span of values, of a length that depends on the
		// last, to one of the sets.
		sets := [2]*Bitmap{new(Bitmap), new(Bitmap)}
		for ; len(data) >= 4; data = data[4:] {
			v := binary.LittleEndian.Uint32(data)
			lo := uint64(v & 0x3ffff)
			n := uint64(1) << (v >> 28)
			s := sets[v>>27&1]
			Xor(s, s, FromRange(lo, lo+n))
		}
		r := random(seed)
		x, y := slices.Collect(sets[0].All()), slices.Collect(sets[1].All())
		a, b := build(t, r, x), build(t, r, y)
		for _, o := range operations {
			want := combineSorted(x, y, o.keep)
			check(t, o.name, o.f(nil, a, b), want)
			if o.count(a, b) != uint64(len(want)) {
				t.Fatalf("%sCount is wrong", o.name)
			}
		}
	})
}

// oversizedRuns returns the encoding of the even values below 2*n in each of the first
// few containers, as runs, which take more room than a bitset if there are more than
// mostRuns. No known library writes such data, but the format allows it.
func oversizedRuns(containers, n int) []byte {
	l := newLayout(containers, true)
	data := make([]byte, l.size())
	le.PutUint32(data, cookieRuns|uint32(containers-1)<<16)
	descriptors := l.flagsAt() + l.flags
	for i := range containers {
		data[4+i/8] |= 1 << (i % 8)
		le.PutUint32(data[descriptors+4*i:], uint32(i)|uint32(n-1)<<16)
		if l.hasOffsets() {
			le.PutUint32(data[descriptors+4*(containers+i):], uint32(len(data)))
		}
		data = le.AppendUint16(data, uint16(n))
		for j := range n {
			data = le.AppendUint32(data, uint32(2*j))
		}
	}
	return data
}

// A set never keeps a container that is larger than a bitset. If it did, a few GiB of
// data could hold more than the 32-bit numbers in memory and entry can say.
func TestOversizedRuns(t *testing.T) {
	t.Parallel()
	for _, containers := range []int{1, 5} {
		for _, n := range []int{mostRuns, mostRuns + 1, arrayMax, arrayMax + 1, containerSpan / 2} {
			data := oversizedRuns(containers, n)
			var want []uint32
			for i := range containers {
				for j := range n {
					want = append(want, uint32(i<<16|2*j))
				}
			}
			open := map[string]func() (*Bitmap, error){
				"Open": func() (*Bitmap, error) { return Open(data) },
				"OpenPrefix": func() (*Bitmap, error) {
					b, rest, err := OpenPrefix(append(slices.Clone(data), "end"...))
					if string(rest) != "end" {
						t.Errorf("rest is %q", rest)
					}
					return b, err
				},
				"Reopen": func() (*Bitmap, error) {
					b := Of(1, 2, 3)
					_, err := b.Reopen(data)
					return b, err
				},
				"Decode": func() (*Bitmap, error) { return Decode(nil, bytes.NewReader(data)) },
				"UnmarshalBinary": func() (*Bitmap, error) {
					b := new(Bitmap)
					return b, b.UnmarshalBinary(data)
				},
				"UnmarshalBinary again": func() (*Bitmap, error) {
					b := Of(1, 2, 3)
					return b, b.UnmarshalBinary(data)
				},
			}
			for name, f := range open {
				b, err := f()
				if err != nil {
					t.Fatalf("%s of %d runs: %v", name, n, err)
				}
				check(t, name, b, want)
				for _, e := range b.entries() {
					if e.size() > bitsBytes {
						t.Fatalf("%s of %d runs keeps a container of %d bytes", name, n, e.size())
					}
				}
				if size := b.MemSize(); size > 2*containers*bitsBytes+minChunk+200 && name == "UnmarshalBinary" {
					t.Errorf("%s of %d runs holds %d bytes", name, n, size)
				}
			}
		}
	}

	good := oversizedRuns(1, arrayMax)
	outOfOrder, wrongCount := slices.Clone(good), slices.Clone(good)
	outOfOrder[len(good)-4] = 0
	wrongCount[len(good)-2] = 1
	for name, data := range map[string][]byte{
		"cut short":        good[:len(good)-1],
		"out of order":     outOfOrder,
		"a wrong count":    wrongCount,
		"more data at end": append(slices.Clone(good), 0),
	} {
		if _, err := Open(data); !errors.Is(err, ErrFormat) {
			t.Errorf("Open with %s: %v", name, err)
		}
		if err := new(Bitmap).UnmarshalBinary(data); !errors.Is(err, ErrFormat) {
			t.Errorf("UnmarshalBinary with %s: %v", name, err)
		}
	}
}
