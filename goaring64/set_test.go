// SPDX-License-Identifier: Apache-2.0

package goaring64

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/lynxbase/goaring"
)

// The tests keep a few sets, and use them as operands and destinations of one operation
// after another, in every combination, so that each meets the memory that the ones before
// it left behind. A map is the model of a set. After each step they look at all of the
// sets, because a mistake in sharing memory shows in one that the step did not name.

func random(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, 64)) }

type model map[uint64]bool

func (m model) sorted() []uint64 { return slices.Sorted(maps.Keys(m)) }

func filter(f func(a, b bool) bool, a, b model) model {
	m := model{}
	for _, from := range []model{a, b} {
		for v := range from {
			if f(a[v], b[v]) {
				m[v] = true
			}
		}
	}
	return m
}

// problem returns an error unless b is well formed and has the values of m.
func problem(b *Bitmap, m model) error {
	if len(b.keys) != len(b.parts) {
		return fmt.Errorf("%d keys and %d parts", len(b.keys), len(b.parts))
	}
	for i := range b.keys {
		if i > 0 && b.keys[i] <= b.keys[i-1] {
			return errors.New("keys out of order")
		}
		if b.parts[i].IsEmpty() {
			return errors.New("an empty part")
		}
	}
	if got, want := slices.Collect(b.All()), m.sorted(); !slices.Equal(got, want) {
		return fmt.Errorf("%d values, want %d", len(got), len(want))
	}
	return nil
}

// unshared returns an error if two places have the same part.
func unshared(sets []*Bitmap) error {
	seen := map[*goaring.Bitmap]bool{}
	for i, b := range sets {
		for _, p := range slices.Concat(b.parts, b.spare) {
			if p == nil || seen[p] {
				return fmt.Errorf("set %d has a part that is nil or in use elsewhere", i)
			}
			seen[p] = true
		}
	}
	return nil
}

// keysFor are upper halves that follow each other, at either end or in between.
func keysFor(r *rand.Rand) []uint32 {
	first := []uint32{0, 7, math.MaxUint32 - 4}[r.IntN(3)]
	return []uint32{first, first + 1, first + 2, first + 4}
}

func randomValue(r *rand.Rand, keys []uint32) uint64 {
	low := uint32(r.IntN(300))
	switch r.IntN(4) {
	case 0:
		low = math.MaxUint32 - low
	case 1:
		low = 1<<16 - 150 + low
	}
	return join(keys[r.IntN(len(keys))], low)
}

func randomModel(r *rand.Rand, keys []uint32) model {
	m := model{}
	for range r.IntN(1 << r.IntN(10)) {
		m[randomValue(r, keys)] = true
	}
	return m
}

var operations = []struct {
	name  string
	do    func(dst, a, b *Bitmap) *Bitmap
	count func(a, b *Bitmap) uint64
	has   func(a, b bool) bool
}{
	{"And", And, AndCount, func(a, b bool) bool { return a && b }},
	{"Or", Or, OrCount, func(a, b bool) bool { return a || b }},
	{"Xor", Xor, XorCount, func(a, b bool) bool { return a != b }},
	{"AndNot", AndNot, AndNotCount, func(a, b bool) bool { return a && !b }},
}

func runSequence(t testing.TB, seed uint64, steps int) {
	r := random(seed)
	keys := keysFor(r)
	var sets [4]*Bitmap
	var want [4]model
	var opened, copies [][]byte // what sets were opened on must never change
	for i := range sets {
		want[i] = randomModel(r, keys)
		sets[i] = Of(want[i].sorted()...)
	}
	var log []string
	for range steps {
		d, i, j := r.IntN(4), r.IntN(4), r.IntN(4)
		dst := sets[d]
		if r.IntN(4) == 0 {
			dst = nil
		}
		var step string
		var got *Bitmap
		m := model{}
		switch r.IntN(8) {
		case 0, 1, 2:
			op := operations[r.IntN(len(operations))]
			step = op.name
			m = filter(op.has, want[i], want[j])
			if n := op.count(sets[i], sets[j]); n != uint64(len(m)) {
				t.Fatalf("seed %d: %sCount is %d, want %d", seed, op.name, n, len(m))
			}
			got = op.do(dst, sets[i], sets[j])
		case 3:
			n, all := r.IntN(5), r.IntN(2) == 0
			step = fmt.Sprintf("of %d, all %v", n, all)
			var from []*Bitmap
			for k := range n {
				p := r.IntN(4)
				from = append(from, sets[p])
				if k == 0 {
					m = maps.Clone(want[p])
				} else if all {
					m = filter(operations[0].has, m, want[p])
				} else {
					m = filter(operations[1].has, m, want[p])
				}
			}
			if all {
				got = AndAll(dst, from...)
			} else {
				got = OrAll(dst, from...)
			}
		case 4:
			step = "Shift"
			by := int64(r.IntN(600)-300) + int64(r.IntN(5)-2)<<32
			if r.IntN(8) == 0 {
				by = []int64{math.MinInt64, math.MaxInt64}[r.IntN(2)]
			}
			for v := range want[i] {
				if w := v + uint64(by); (w > v) == (by > 0) || by == 0 {
					m[w] = true
				}
			}
			got = Shift(dst, sets[i], by)
		case 5:
			step = "FlipSpan"
			m = maps.Clone(want[i])
			first := randomValue(r, keys)
			last := first + uint64(r.IntN(200))
			if last < first {
				last = math.MaxUint64
			}
			for v := first; ; v++ {
				if m[v] {
					delete(m, v)
				} else {
					m[v] = true
				}
				if v == last {
					break
				}
			}
			got = FlipSpan(dst, sets[i], first, last)
		case 6: // new values, with damaged data tried first
			m = randomModel(r, keys)
			data, _ := Of(m.sorted()...).MarshalBinary()
			got = new(Bitmap)
			if dst != nil {
				got = dst
			}
			bad := slices.Clone(data[:r.IntN(len(data))])
			var err error
			switch r.IntN(3) {
			case 0:
				step = "Reopen"
				if _, err = got.Reopen(bad); err == nil {
					t.Fatalf("seed %d: Reopen took short data", seed)
				}
				if dst != nil {
					if err := problem(got, want[d]); err != nil {
						t.Fatalf("seed %d: failed Reopen: %v", seed, err)
					}
				}
				_, err = got.Reopen(data)
				opened, copies = append(opened, data), append(copies, slices.Clone(data))
			case 1:
				step = "UnmarshalBinary"
				if err = got.UnmarshalBinary(bad); err == nil {
					t.Fatalf("seed %d: UnmarshalBinary took short data", seed)
				}
				if dst != nil {
					if err := problem(got, want[d]); err != nil {
						t.Fatalf("seed %d: failed UnmarshalBinary: %v", seed, err)
					}
				}
				err = got.UnmarshalBinary(data)
				clear(data)
			default:
				step = "Decode"
				if _, err = Decode(dst, bytes.NewReader(bad)); err == nil {
					t.Fatalf("seed %d: Decode took short data", seed)
				}
				if dst != nil && !dst.IsEmpty() {
					t.Fatalf("seed %d: failed Decode left values", seed)
				}
				got, err = Decode(dst, bytes.NewReader(data))
			}
			if err != nil {
				t.Fatalf("seed %d: %s: %v", seed, step, err)
			}
		case 7:
			step = "Builder"
			m = maps.Clone(want[i])
			d := changed(t, r, keys, sets[i], m)
			shared := uint64(len(filter(operations[0].has, m, want[j])))
			if d.AndCount(sets[j]) != shared || d.Intersects(sets[j]) != (shared > 0) {
				t.Fatalf("seed %d: Builder.AndCount is %d, want %d", seed, d.AndCount(sets[j]), shared)
			}
			got = d.Bitmap(dst)
		}
		log = append(log, fmt.Sprintf("%s to %d (new %v) from %d and %d", step, d, dst == nil, i, j))
		if dst != nil && got != dst {
			t.Fatalf("seed %d: %s did not return dst", seed, step)
		}
		sets[d], want[d] = got, m
		for k := range sets {
			if err := problem(sets[k], want[k]); err != nil {
				t.Fatalf("seed %d: set %d: %v\n%q", seed, k, err, log)
			}
		}
		if err := unshared(sets[:]); err != nil {
			t.Fatalf("seed %d: %v\n%q", seed, err, log)
		}
	}
	for i := range opened {
		if !bytes.Equal(opened[i], copies[i]) {
			t.Fatalf("seed %d: opened bytes have changed", seed)
		}
	}
	for i := range sets {
		look(t, r, keys, sets[i], want[i])
		if got, want := Equal(sets[i], sets[0]), maps.Equal(want[i], want[0]); got != want {
			t.Fatalf("seed %d: Equal is %v", seed, got)
		}
		subset := len(filter(operations[3].has, want[i], want[0])) == 0
		if got := Subset(sets[i], sets[0]); got != subset {
			t.Fatalf("seed %d: Subset is %v", seed, got)
		}
		shared := len(filter(operations[0].has, want[i], want[0])) > 0
		if got := Intersects(sets[i], sets[0]); got != shared {
			t.Fatalf("seed %d: Intersects is %v", seed, got)
		}
	}
}

// changed returns a Builder from b with random changes, which it makes to m too.
func changed(t testing.TB, r *rand.Rand, keys []uint32, b *Bitmap, m model) *Builder {
	d := new(Builder)
	switch r.IntN(3) {
	case 0:
		d = NewBuilder(b)
	case 1: // with memory from before
		d.AddMany(randomModel(r, keys).sorted())
		d.Reset()
		fallthrough
	default:
		clear(m)
	}
	for range r.IntN(20) {
		v := randomValue(r, keys)
		w := v + uint64(r.IntN(200))
		if w < v {
			w = math.MaxUint64
		}
		switch r.IntN(6) {
		case 0:
			if d.Add(v) == m[v] {
				t.Fatalf("Add(%d) is %v", v, m[v])
			}
			m[v] = true
		case 1:
			if d.Remove(v) != m[v] {
				t.Fatalf("Remove(%d) is %v", v, !m[v])
			}
			delete(m, v)
		case 2:
			more := make([]uint64, r.IntN(1<<r.IntN(9)))
			for i := range more {
				more[i] = randomValue(r, keys)
				m[more[i]] = true
			}
			if r.IntN(2) == 0 {
				slices.Sort(more)
			}
			d.AddMany(more)
		case 3:
			d.AddSpan(v, w)
			for ; ; v++ {
				if m[v] = true; v == w {
					break
				}
			}
		case 4:
			if r.IntN(3) == 0 { // over other parts too
				w = max(v, randomValue(r, keys))
			}
			d.RemoveSpan(v, w)
			maps.DeleteFunc(m, func(x uint64, _ bool) bool { return v <= x && x <= w })
		case 5:
			if d.Contains(v) != m[v] {
				t.Fatalf("Contains(%d) is %v", v, !m[v])
			}
			if w < math.MaxUint64 {
				d.AddSpan(w+1, w) // nothing
				d.RemoveSpan(w+1, w)
			}
		}
		if d.Count() != uint64(len(m)) {
			t.Fatalf("Builder has %d values, want %d", d.Count(), len(m))
		}
	}
	return d
}

// look checks every way to read b, which has the values of m.
func look(t testing.TB, r *rand.Rand, keys []uint32, b *Bitmap, m model) {
	t.Helper()
	values := m.sorted()
	n := uint64(len(values))
	if b.Count() != n || b.IsEmpty() != (n == 0) {
		t.Fatalf("Count is %d, want %d", b.Count(), n)
	}
	first, ok := b.Min()
	last, ok2 := b.Max()
	if ok != (n > 0) || ok2 != ok || ok && (first != values[0] || last != values[n-1]) {
		t.Fatalf("Min and Max are %d and %d", first, last)
	}
	down := slices.Collect(b.Backward())
	slices.Reverse(down)
	if !slices.Equal(down, values) {
		t.Fatal("Backward has other values")
	}
	var spans []uint64
	for first, last := range b.Spans() {
		if len(spans) > 0 && first <= spans[len(spans)-1]+1 {
			t.Fatal("spans touch")
		}
		for v := first; ; v++ {
			if spans = append(spans, v); v == last {
				break
			}
		}
	}
	if !slices.Equal(spans, values) {
		t.Fatal("Spans has other values")
	}
	for range b.All() {
		break
	}
	for range b.Backward() {
		break
	}
	for range b.Spans() {
		break
	}

	c := b.Cursor()
	at := uint64(0)
	for range 40 {
		v := randomValue(r, keys)
		i, found := slices.BinarySearch(values, v)
		if b.Contains(v) != found || b.Rank(v) != uint64(i) {
			t.Fatalf("Contains(%d) is %v and Rank %d", v, !found, b.Rank(v))
		}
		if got, ok := b.Select(uint64(i)); ok != (uint64(i) < n) || ok && got != values[i] {
			t.Fatalf("Select(%d) is %d", i, got)
		}
		switch r.IntN(8) {
		case 0:
			c.Seek(v)
			at = max(at, uint64(i))
		case 1, 2, 3:
			got, ok := c.Next()
			if ok != (at < n) || ok && got != values[at] {
				t.Fatalf("Next is %d, %v at %d", got, ok, at)
			}
			at = min(at+1, n)
		case 4:
			if c.Pos() != at {
				t.Fatalf("Pos is %d, want %d", c.Pos(), at)
			}
		case 5:
			buf := make([]uint64, r.IntN(1<<r.IntN(10)))
			k := c.Fill(buf)
			if want := values[at:min(n, at+uint64(len(buf)))]; !slices.Equal(buf[:k], want) {
				t.Fatalf("Fill gave %d values, want %d", k, len(want))
			}
			at += uint64(k)
		}
	}

	data, _ := b.MarshalBinary()
	if len(data) != b.EncodedSize() {
		t.Fatalf("%d bytes, EncodedSize is %d", len(data), b.EncodedSize())
	}
	var buf bytes.Buffer
	if n, err := b.WriteTo(&buf); err != nil || n != int64(len(data)) || !bytes.Equal(buf.Bytes(), data) {
		t.Fatalf("WriteTo wrote %d bytes, want %d (%v)", n, len(data), err)
	}
	again, err := Open(data)
	if err != nil || !Equal(again, b) || !Equal(b.Clone(), b) {
		t.Fatalf("Open gives another set (%v)", err)
	}
	if _, err := Open(append(data, 0)); !errors.Is(err, ErrFormat) {
		t.Fatalf("Open took an extra byte (%v)", err)
	}
	if err := new(Bitmap).UnmarshalBinary(append(data, 0)); !errors.Is(err, ErrFormat) {
		t.Fatalf("UnmarshalBinary took an extra byte (%v)", err)
	}
	shuffled := slices.Clone(values)
	r.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
	if !Equal(Of(shuffled...), b) || !Equal(Collect(b.Backward()), b) {
		t.Fatal("Of gives another set")
	}
	sorted, err := FromSorted(values)
	if err != nil || !Equal(sorted, b) {
		t.Fatalf("FromSorted gives another set (%v)", err)
	}
	before := []byte("before")
	want, _ := sorted.AppendBinary(before)
	if got, err := AppendSorted(before, values); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("AppendSorted differs from AppendBinary (%v)", err)
	}
	if !slices.IsSorted(shuffled) {
		if _, err := FromSorted(shuffled); err == nil {
			t.Fatal("FromSorted took values out of order")
		}
		if got, err := AppendSorted(before, shuffled); err == nil || !bytes.Equal(got, before) {
			t.Fatal("AppendSorted took values out of order")
		}
	}
}

func TestSequence(t *testing.T) {
	n := 1500
	if testing.Short() {
		n = 200
	}
	workers := runtime.GOMAXPROCS(0)
	for w := range workers {
		t.Run(fmt.Sprint("part ", w), func(t *testing.T) {
			t.Parallel()
			for seed := w; seed < n; seed += workers {
				runSequence(t, uint64(seed), 40)
			}
		})
	}
}

func FuzzSequence(f *testing.F) {
	f.Fuzz(func(t *testing.T, seed uint64) { runSequence(t, seed, 40) })
}

func TestSpan(t *testing.T) {
	const top = math.MaxUint64
	for _, c := range []struct{ first, last, count uint64 }{
		{0, 0, 1},
		{5, 4, 0},
		{top, top, 1},
		{top - 9, top, 10},
		{1<<32 - 1, 1 << 32, 2},
		{1, 3 << 32, 3 << 32},
	} {
		b := FromSpan(c.first, c.last)
		var d Builder
		d.AddSpan(c.first, c.last)
		if b.Count() != c.count || d.Count() != c.count || !Equal(d.Bitmap(nil), b) {
			t.Errorf("%d to %d has %d values, want %d", c.first, c.last, b.Count(), c.count)
		}
		spans := 0
		for first, last := range b.Spans() {
			if spans++; first != c.first || last != c.last {
				t.Errorf("%d to %d has the span %d to %d", c.first, c.last, first, last)
			}
		}
		if spans > 1 {
			t.Errorf("%d to %d has %d spans", c.first, c.last, spans)
		}
		if d.RemoveSpan(0, top); d.Count() != 0 || !d.Bitmap(nil).IsEmpty() {
			t.Errorf("%d to %d: values are left", c.first, c.last)
		}
	}
}

// Sets with many upper halves, where only some are in all of the sets.
func TestManyParts(t *testing.T) {
	r := random(5)
	for range 30 {
		sets := make([]*Bitmap, 3+r.IntN(4))
		all, anyOf := map[uint64]bool{}, map[uint64]bool{}
		for i := range sets {
			d := new(Builder)
			for range r.IntN(3000) >> r.IntN(8) {
				d.Add(r.Uint64N(300)<<32 | r.Uint64N(3))
			}
			sets[i] = d.Bitmap(nil)
			for v := range sets[i].All() {
				anyOf[v] = true
			}
		}
		for v := range anyOf {
			if !slices.ContainsFunc(sets, func(b *Bitmap) bool { return !b.Contains(v) }) {
				all[v] = true
			}
		}
		wantAll, wantAny := Collect(maps.Keys(all)), Collect(maps.Keys(anyOf))
		for i, dst := range []*Bitmap{nil, FromSpan(1, 9<<32), sets[0].Clone(), sets[1].Clone()} {
			with := slices.Clone(sets)
			if i >= 2 { // the destination is one of the sets
				with[i-2] = dst
			}
			keep := dst.Equal(nil)
			if got := AndAll(dst, with...); !got.Equal(wantAll) || !keep && got != dst {
				t.Fatalf("AndAll of %d sets has %d values, want %d", len(sets), got.Count(), wantAll.Count())
			}
			if i >= 2 {
				with[i-2] = sets[i-2].Clone()
				dst = with[i-2]
			}
			if got := OrAll(dst, with...); !got.Equal(wantAny) {
				t.Fatalf("OrAll of %d sets has %d values, want %d", len(sets), got.Count(), wantAny.Count())
			}
		}
	}
}

// A part with every value has 1<<32 of them, which a uint32 cannot count.
func TestFullPart(t *testing.T) {
	const n = 1 << 32
	b := FromSpan(0, n) // and one value in the next part
	if got := b.Rank(n); got != n {
		t.Errorf("Rank = %d", got)
	}
	if got, ok := b.Select(n); !ok || got != n {
		t.Errorf("Select = %d, %v", got, ok)
	}
	if got := AndCount(b, b); got != n+1 {
		t.Errorf("AndCount = %d", got)
	}
	c := b.Cursor()
	c.Seek(n)
	if got := c.Pos(); got != n {
		t.Errorf("Pos = %d", got)
	}
}

// Changes to a set do not show in its clone, whether they are to its values or its parts.
func TestCloneIsApart(t *testing.T) {
	for name, change := range map[string]func(b *Bitmap){
		"values": func(b *Bitmap) { Or(b, b, Of(2)) },
		"parts":  func(b *Bitmap) { OrAll(b, Of(1<<32|2)) },
		"none":   func(b *Bitmap) { And(b, b, Of()) },
	} {
		b := Of(1)
		clone := b.Clone()
		if change(b); !clone.Equal(Of(1)) {
			t.Errorf("%s: the clone became %v", name, clone)
		}
	}
}

// Under the race detector this shows that sharing needs no locks.
func TestSharedReads(t *testing.T) {
	a := Or(nil, FromSpan(1<<32-500, 1<<32+500), Of(3, 1<<40))
	data, _ := FromSpan(1<<32, 1<<32+70000).MarshalBinary()
	b, err := Open(data)
	if err != nil {
		t.Fatal(err)
	}
	both := FromSpan(1<<32, 1<<32+500)
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			var own Bitmap
			for range 50 {
				if !And(&own, a, b).Equal(both) || AndCount(a, b) != both.Count() {
					t.Error("And is wrong when shared")
				}
				c := b.Cursor()
				c.Seek(1<<32 + 9)
				if v, ok := c.Next(); !ok || v != 1<<32+9 || a.Rank(1<<40) != 1002 {
					t.Error("reading is wrong when shared")
				}
				Or(&own, &own, b.Clone())
			}
		})
	}
	all.Wait()
}

// Asking why sorted values are not sorted must stop the program, not blame a value.
func TestNotSortedGuard(t *testing.T) {
	defer func() {
		if got := recover(); got != "goaring64: values are sorted" {
			t.Errorf("panicked with %v", got)
		}
	}()
	t.Errorf("returned %v", notSorted([]uint64{1, 1 << 40}))
}

func TestFromSortedErrors(t *testing.T) {
	for _, values := range [][]uint64{{1, 1}, {2, 1}, {1 << 40, 1 << 40}, {1 << 40, 1}, {1, 1 << 40, 1<<40 - 1},
		{1 << 40, 1<<40 + 1, 2, 1<<40 + 3, 1<<40 + 4}, {1 << 40, 1<<41 + 1, 1<<40 + 2, 1<<42 + 3}} {
		if b, err := FromSorted(values); err == nil || b != nil {
			t.Errorf("%d: %v", values, err)
		}
		if got, err := AppendSorted(nil, values); err == nil || got != nil {
			t.Errorf("AppendSorted: %d: %v", values, err)
		}
	}
}

func TestMemSize(t *testing.T) {
	b := FromSpan(0, 1<<20)
	for v := range b.Clone().Spans() {
		b = Or(b, b, Of(v+5<<32))
	}
	least := b.parts[0].MemSize() + b.parts[1].MemSize()
	if n := b.MemSize(); n <= least {
		t.Errorf("%d bytes, with %d in parts", n, least)
	}
	And(b, b, new(Bitmap)) // the parts become spare, and the lists of them may be others
	if n := b.MemSize(); !b.IsEmpty() || n <= least {
		t.Errorf("%d bytes when empty, with %d in spare parts", n, least)
	}
}

// Snapshots of a Builder in one destination need no more memory each time.
func TestSnapshotMemory(t *testing.T) {
	var few, many Builder
	for key := range uint64(20) {
		few.Add(key<<32 + 1)
		many.Add(key<<32 + 1)
		many.AddSpan(key<<32, key<<32+key*50)
	}
	for name, builders := range map[string][]*Builder{
		"few values":  {&few},
		"many values": {&many},
		"by turns":    {&few, &many},
	} {
		var b Bitmap
		most := 0
		for i := range 100 {
			d := builders[i%len(builders)]
			if d.Bitmap(&b); b.Count() != d.Count() {
				t.Fatalf("%s: %d values, want %d", name, b.Count(), d.Count())
			}
			if n := b.MemSize(); i < 10 {
				most = max(most, n)
			} else if n > most+most/8 { // the parts trade memory with a pool
				t.Fatalf("%s: %d bytes after %d snapshots, and %d after 10", name, n, i+1, most)
			}
		}
	}
}

// A Bitmap keeps parts that it no longer uses, for later results. They must not keep the
// bytes that they were opened on.
func TestReopenLetsGo(t *testing.T) {
	encode := func(b *Bitmap) []byte {
		data, _ := b.MarshalBinary()
		return data
	}
	reopen := func(b *Bitmap, data []byte) error {
		_, err := b.Reopen(data)
		return err
	}
	two, one := encode(Of(1, 1<<40)), encode(Of(2))
	noValues := le.AppendUint32(le.AppendUint64(nil, 1), 0) // a part without any
	noValues = append(noValues, make([]byte, 8)...)
	le.PutUint32(noValues[countSize+keySize:], 12346)
	for name, test := range map[string]struct {
		data []byte
		use  func(b *Bitmap, data []byte) error
	}{
		"another set": {two, func(b *Bitmap, data []byte) error {
			return errors.Join(reopen(b, data), reopen(b, one))
		}},
		"the empty set": {two, func(b *Bitmap, data []byte) error {
			return errors.Join(reopen(b, data), reopen(b, encode(Of())))
		}},
		"a result": {two, func(b *Bitmap, data []byte) error {
			err := reopen(b, data)
			And(b, b, Of(3))
			return err
		}},
		"a copy": {two, func(b *Bitmap, data []byte) error {
			return errors.Join(reopen(b, data), b.UnmarshalBinary(one))
		}},
		"an error": {two, func(b *Bitmap, data []byte) error {
			if reopen(b, data[:len(data)-1]) == nil {
				return errors.New("took damaged data")
			}
			return nil
		}},
		"an empty part": {noValues, reopen},
	} {
		data := slices.Clone(test.data)
		freed := make(chan bool, 1)
		runtime.AddCleanup(&data[0], func(int) { freed <- true }, 0)
		b := Of(5, 1<<40, 1<<41)
		if err := test.use(b, data); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		data = nil
		if !happens(freed) {
			t.Errorf("%s: the bytes are still in use", name)
		}
		runtime.KeepAlive(b)
	}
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

func TestZeroCursor(t *testing.T) {
	for _, c := range []Cursor{new(Bitmap).Cursor(), {}} {
		c.Seek(5)
		if v, ok := c.Next(); ok || c.Pos() != 0 || c.Fill(make([]uint64, 1)) != 0 {
			t.Errorf("a Cursor over nothing has %d", v)
		}
	}
}

func TestDecodeStream(t *testing.T) {
	a, b := Of(1, 1<<40), Of(2, 3<<50)
	data, _ := a.MarshalBinary()
	data, _ = b.AppendBinary(data)
	r := bytes.NewReader(data)
	for _, want := range []*Bitmap{a, b} {
		got, err := Decode(nil, r)
		if err != nil || !Equal(got, want) {
			t.Fatalf("Decode: %v", err)
		}
	}
	if _, err := Decode(nil, r); err != io.EOF {
		t.Errorf("at the end: %v", err)
	}
	for n := 1; n < a.EncodedSize(); n++ {
		if _, err := Decode(nil, bytes.NewReader(data[:n])); err != io.ErrUnexpectedEOF {
			t.Fatalf("after %d bytes: %v", n, err)
		}
	}
	got, rest, err := OpenPrefix(data)
	if err != nil || !Equal(got, a) || !bytes.Equal(rest, data[a.EncodedSize():]) {
		t.Errorf("OpenPrefix left %d bytes (%v)", len(rest), err)
	}
}

// An error of the reader comes through as it is, wherever it happens.
func TestReadError(t *testing.T) {
	data, _ := Of(1, 2, 1<<40).MarshalBinary()
	for n := range data {
		r := io.MultiReader(bytes.NewReader(data[:n]), iotest.ErrReader(io.ErrClosedPipe))
		if got, err := Decode(nil, r); got != nil || err != io.ErrClosedPipe {
			t.Fatalf("after %d of %d bytes: %v", n, len(data), err)
		}
	}
}

func TestDamaged(t *testing.T) {
	one, _ := goaring.Of(1).MarshalBinary()
	build := func(n uint64, keys []uint32, part []byte) []byte {
		data := le.AppendUint64(nil, n)
		for _, key := range keys {
			data = append(le.AppendUint32(data, key), part...)
		}
		return data
	}
	for name, data := range map[string][]byte{
		"nothing":        nil,
		"key repeated":   build(2, []uint32{1, 1}, one),
		"keys reversed":  build(2, []uint32{2, 1}, one),
		"after the last": build(2, []uint32{math.MaxUint32, 0}, one),
		"part missing":   build(3, []uint32{1, 2}, one),
		"too many":       build(1<<32, []uint32{1, 2}, one),
		"far too many":   build(math.MaxUint64, nil, nil),
		"a large claim":  build(math.MaxUint32, []uint32{1}, one),
		"part damaged":   build(1, []uint32{1}, one[1:]),
	} {
		if _, err := Open(data); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: Open: %v", name, err)
		}
		if err := new(Bitmap).UnmarshalBinary(data); !errors.Is(err, ErrFormat) {
			t.Errorf("%s: UnmarshalBinary: %v", name, err)
		}
		if _, err := Decode(nil, bytes.NewReader(data)); err == nil {
			t.Errorf("%s: Decode took it", name)
		}
	}
}

// Apache Iceberg's Java library writes an empty part for each key without values below the
// largest, so a set may have some.
func TestEmptyParts(t *testing.T) {
	empty, _ := new(goaring.Bitmap).MarshalBinary()
	one, _ := goaring.Of(7).MarshalBinary()
	for _, parts := range [][][]byte{
		{empty},
		{empty, empty},
		{empty, one},
		{one, empty},
		{empty, one, empty, empty, one},
	} {
		data := le.AppendUint64(nil, uint64(len(parts)))
		m := model{}
		for key, part := range parts {
			data = append(le.AppendUint32(data, uint32(key)), part...)
			if &part[0] == &one[0] {
				m[join(uint32(key), 7)] = true
			}
		}
		opened, err := Open(data)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		copied := new(Bitmap)
		if err := copied.UnmarshalBinary(data); err != nil {
			t.Fatalf("UnmarshalBinary: %v", err)
		}
		decoded, err := Decode(nil, bytes.NewReader(data))
		if err != nil {
			t.Fatalf("Decode: %v", err)
		}
		for name, b := range map[string]*Bitmap{"Open": opened, "UnmarshalBinary": copied, "Decode": decoded} {
			if err := problem(b, m); err != nil {
				t.Errorf("%s of %d parts: %v", name, len(parts), err)
			}
		}
	}
}

func FuzzOpen(f *testing.F) {
	for seed := range uint64(20) {
		r := random(seed)
		data, _ := Of(randomModel(r, keysFor(r)).sorted()...).MarshalBinary()
		f.Add(data)
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		b, rest, err := OpenPrefix(data)
		d, decodeErr := Decode(nil, bytes.NewReader(data))
		if (err == nil) != (decodeErr == nil) {
			t.Fatalf("OpenPrefix: %v, Decode: %v", err, decodeErr)
		}
		if err != nil {
			return
		}
		if !Equal(b, d) || b.Count() > 1<<20 {
			if !Equal(b, d) {
				t.Fatal("Decode gives another set")
			}
			return
		}
		if len(rest) > len(data)-countSize {
			t.Fatal("rest is too long")
		}
		if again := Of(slices.Collect(b.All())...); !Equal(again, b) {
			t.Fatal("the values give another set")
		}
	})
}

// failing is a Writer that takes n bytes.
type failing struct{ n int }

func (f *failing) Write(p []byte) (int, error) {
	if len(p) > f.n {
		n := f.n
		f.n = 0
		return n, io.ErrClosedPipe
	}
	f.n -= len(p)
	return len(p), nil
}

func TestWriteToError(t *testing.T) {
	b := Or(nil, FromSpan(0, 10<<16), Of(1<<33, 1<<34))
	d := NewBuilder(b)
	for v := uint64(0); v < 1<<19; v += 2 { // too large to be written at once
		d.Add(3<<40 + v)
	}
	b = d.Bitmap(nil)
	for n := 0; n < b.EncodedSize(); n += 997 {
		if got, err := b.WriteTo(&failing{n}); err != io.ErrClosedPipe || got != int64(n) {
			t.Fatalf("with room for %d bytes: %d, %v", n, got, err)
		}
	}

	// A buffer that is nearly full takes the number of parts, and fails at the first key.
	w := bufio.NewWriterSize(&failing{}, 1<<14)
	w.Write(make([]byte, w.Size()-countSize))
	if n, err := Of(1).WriteTo(w); err != io.ErrClosedPipe || n != countSize {
		t.Errorf("to a full buffer: %d, %v", n, err)
	}
}

// WriteTo writes the same whatever leads to the writer, and needs no memory of its own.
func TestWriteToKinds(t *testing.T) {
	many := NewBuilder(FromSpan(0, 10<<16))
	for v := uint64(0); v < 1<<19; v += 2 {
		many.Add(3<<40 + v)
	}
	sets := []*Bitmap{new(Bitmap), Of(1, 2, 1<<40), many.Bitmap(nil)}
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
			w = bufio.NewWriterSize(&failing{10}, room)
			if _, err = b.WriteTo(w); err == nil {
				err = w.Flush()
			}
			if len(want) > 10 && err == nil {
				t.Fatalf("set %d through %d bytes: no error", i, room)
			}
		}
		if raceEnabled {
			continue // the race detector drops pooled memory at random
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
			b := FromSpan(uint64(i), uint64(i)+1<<17)
			b = AndNot(nil, b, Of(uint64(i)+70000))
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
	b := Of(1, 2, 1<<40)
	if n, err := b.WriteTo(&failing{3}); err != io.ErrClosedPipe || n != 3 {
		t.Fatalf("wrote %d, %v", n, err)
	}
	if n := testing.AllocsPerRun(100, func() { b.WriteTo(io.Discard) }); n > 1 {
		t.Fatalf("%v allocations", n)
	}
}

// Operations with a destination that is large enough need no memory.
func TestAllocations(t *testing.T) {
	if raceEnabled {
		t.Skip("the race detector drops pooled memory at random")
	}
	r := random(1)
	keys := keysFor(r)
	a, b := Of(randomValue(r, keys), 1<<33+5), Of(1<<33+5, 1<<33+9, 1<<34)
	var dst Bitmap
	data, _ := a.MarshalBinary()
	buf := make([]uint64, 100)
	for name, f := range map[string]func(){
		"And":         func() { And(&dst, a, b) },
		"Or":          func() { Or(&dst, a, b) },
		"Xor":         func() { Xor(&dst, a, b) },
		"AndNot":      func() { AndNot(&dst, a, b) },
		"Or in place": func() { Or(&dst, &dst, b) },
		"Shift":       func() { Shift(&dst, a, 5) },
		"Reopen":      func() { dst.Reopen(data) },
		"Fill":        func() { c := a.Cursor(); c.Fill(buf) },
		"counts":      func() { AndCount(a, b); Intersects(a, b); Subset(a, b); a.Contains(9) },
	} {
		for range 10 {
			f()
		}
		if n := testing.AllocsPerRun(100, f); n > 0 {
			t.Errorf("%s: %v allocations", name, n)
		}
	}
}

func TestEqualMethod(t *testing.T) {
	var none *Bitmap
	a := Of(1, 2, 1<<40)
	if !a.Equal(Of(1<<40, 2, 1)) || a.Equal(Of(1, 2)) || !new(Bitmap).Equal(Of()) {
		t.Error("Equal is wrong about sets")
	}
	if !none.Equal(nil) || none.Equal(Of()) || Of().Equal(nil) {
		t.Error("nil should equal only nil")
	}
}

func TestString(t *testing.T) {
	for _, c := range []struct {
		set  *Bitmap
		want string
	}{
		{new(Bitmap), "{}"},
		{Of(math.MaxUint64, 1, 1<<40), "{1,1099511627776,18446744073709551615}"},
	} {
		if got := fmt.Sprint(c.set); got != c.want {
			t.Errorf("got %s, want %s", got, c.want)
		}
	}
	if got := FromSpan(0, 99).String(); !strings.HasSuffix(got, ",98,99}") {
		t.Errorf("100 values: %s", got)
	}
	if got := FromSpan(0, 1<<40).String(); !strings.HasSuffix(got, ",98,99,... and 1099511627677 more}") {
		t.Errorf("a large set: %s", got)
	}
}
