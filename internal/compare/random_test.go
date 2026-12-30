// SPDX-License-Identifier: Apache-2.0

package compare

import (
	"math/rand/v2"
	"testing"

	"github.com/RoaringBitmap/roaring/v2"
	"github.com/lynxbase/goaring"
)

// randomPair returns the same random set in each library. It is made of ranges and
// loose values around a few containers, so all three layouts occur. A container of
// theirs may have a layout that ours would not choose, and the reverse.
func randomPair(t testing.TB, r *rand.Rand) (*goaring.Bitmap, *roaring.Bitmap) {
	var d goaring.Builder
	x := roaring.New()
	first := uint64([]int{0, 254, 65536 - 6}[r.IntN(3)]) << 16
	for range r.IntN(12) {
		at := first + uint64(r.IntN(6<<16))
		switch r.IntN(4) {
		case 0: // a range, perhaps over several containers
			end := min(first+6<<16, at+uint64(r.IntN(1<<r.IntN(18))))
			d.AddRange(at, end)
			x.AddRange(at, end)
		case 1: // take one away
			end := min(first+6<<16, at+uint64(r.IntN(1<<r.IntN(18))))
			d.RemoveRange(at, end)
			x.RemoveRange(at, end)
		default: // loose values, in any order
			many := make([]uint32, r.IntN(1<<r.IntN(14)))
			start, width := at>>16<<16, uint64(1)<<(4+r.IntN(13))
			for i := range many {
				many[i] = uint32(start + r.Uint64N(width))
			}
			d.AddMany(many)
			x.AddMany(many)
		}
	}
	if r.IntN(2) == 0 {
		x.RunOptimize()
	}
	a := d.Bitmap(nil)
	if r.IntN(2) == 0 { // take on their layouts
		encoded, err := x.ToBytes()
		if err != nil {
			t.Fatal(err)
		}
		if a, err = goaring.Open(encoded); err != nil {
			t.Fatalf("cannot open their encoding: %v", err)
		}
	}
	return a, x
}

func compareRandom(t *testing.T, seed uint64) {
	r := rand.New(rand.NewPCG(seed, 3))
	a, x := randomPair(t, r)
	b, y := randomPair(t, r)
	same(t, "set", a, x)
	for _, o := range operations {
		same(t, o.name, o.ours(nil, a, b), o.theirs(x, y))
	}
	if goaring.AndCount(a, b) != x.AndCardinality(y) || goaring.OrCount(a, b) != x.OrCardinality(y) ||
		goaring.Intersects(a, b) != x.Intersects(y) || goaring.Equal(a, b) != x.Equals(y) {
		t.Fatalf("seed %d: a question about two sets has different answers", seed)
	}
	c, z := randomPair(t, r)
	same(t, "OrAll", goaring.OrAll(nil, a, b, c), roaring.FastOr(x, y, z))
	same(t, "AndAll", goaring.AndAll(nil, a, b, c), roaring.FastAnd(x, y, z))
	if n := x.GetCardinality(); n > 0 {
		i := r.Uint64N(n)
		v, _ := a.Select(i)
		if w, err := x.Select(uint32(i)); err != nil || v != w || a.Rank(v)+1 != x.Rank(v) {
			t.Fatalf("seed %d: Select(%d) is %d, want %d, or its Rank is wrong", seed, i, v, w)
		}
	}
}

func TestRandom(t *testing.T) {
	t.Parallel()
	for seed := range uint64(1500) {
		compareRandom(t, seed)
	}
}

func FuzzRandom(f *testing.F) {
	f.Add(uint64(1))
	f.Fuzz(compareRandom)
}
