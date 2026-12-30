// SPDX-License-Identifier: Apache-2.0

package compare

import (
	"bytes"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/RoaringBitmap/roaring/v2/roaring64"
	"github.com/lynxbase/goaring/goaring64"
)

// wideValues returns values in a few groups, each with its own upper half, that fill
// about one in every of the places there are.
func wideValues(r *rand.Rand, n, groups int, every uint64) []uint64 {
	values := make([]uint64, n)
	for i := range values {
		values[i] = r.Uint64N(uint64(groups))<<32*3 + r.Uint64N(uint64(n/groups)*every)
	}
	return values
}

func toWide(t testing.TB, x *roaring64.Bitmap) *goaring64.Bitmap {
	t.Helper()
	data, err := x.ToBytes()
	if err != nil {
		t.Fatal(err)
	}
	b, err := goaring64.Open(data)
	if err != nil {
		t.Fatalf("cannot open their encoding: %v", err)
	}
	return b
}

func TestWide(t *testing.T) {
	for seed := range uint64(60) {
		r := rand.New(rand.NewPCG(seed, 64))
		n, groups := 20+r.IntN(200_000), 1+r.IntN(8)
		var a, b *goaring64.Bitmap
		x, y := roaring64.New(), roaring64.New()
		for i, z := range []*roaring64.Bitmap{x, y} {
			values := wideValues(r, n, groups, 1+r.Uint64N(40))
			z.AddMany(values)
			first := uint64(r.IntN(groups)) << 32 * 3
			z.AddRange(first, first+r.Uint64N(300_000))
			if r.IntN(2) == 0 {
				z.RunOptimize()
			}
			b = toWide(t, z)
			if i == 0 {
				a = b
			}
		}
		for _, c := range []struct {
			name string
			got  *goaring64.Bitmap
			want *roaring64.Bitmap
		}{
			{"and", goaring64.And(nil, a, b), roaring64.And(x, y)},
			{"or", goaring64.Or(nil, a, b), roaring64.Or(x, y)},
			{"xor", goaring64.Xor(nil, a, b), roaring64.Xor(x, y)},
			{"andnot", goaring64.AndNot(nil, a, b), roaring64.AndNot(x, y)},
			{"of", goaring64.Of(x.ToArray()...), x},
		} {
			// They read ours, and have the same values.
			data, _ := c.got.MarshalBinary()
			back := roaring64.New()
			if _, err := back.ReadFrom(bytes.NewReader(data)); err != nil {
				t.Fatalf("seed %d: %s: they cannot read ours: %v", seed, c.name, err)
			}
			if !back.Equals(c.want) || !goaring64.Equal(toWide(t, c.want), c.got) {
				t.Fatalf("seed %d: %s differs", seed, c.name)
			}
		}
		if got, want := goaring64.AndCount(a, b), x.AndCardinality(y); got != want {
			t.Fatalf("seed %d: AndCount is %d, want %d", seed, got, want)
		}
		if v := x.ToArray()[r.IntN(int(x.GetCardinality()))]; a.Rank(v)+1 != x.Rank(v) {
			t.Fatalf("seed %d: Rank(%d) is %d", seed, v, a.Rank(v))
		}
	}
}

// Their files come from CRoaring, and some are damaged.
func TestWideFiles(t *testing.T) {
	module, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/RoaringBitmap/roaring/v2").Output()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(strings.TrimSpace(string(module)), "roaring64", "testdata")
	files, _ := filepath.Glob(filepath.Join(dir, "*.bin"))
	if len(files) == 0 {
		t.Fatal("no files")
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		x := roaring64.New()
		_, theirs := x.ReadFrom(bytes.NewReader(data))
		b, ours := goaring64.Open(data)
		t.Logf("%s: %d bytes, theirs: %v, ours: %v", filepath.Base(file), len(data), theirs, ours)
		if (theirs == nil) != (ours == nil) {
			t.Errorf("%s: they say %v, we say %v", filepath.Base(file), theirs, ours)
		} else if ours == nil && !slices.Equal(slices.Collect(b.All()), x.ToArray()) {
			t.Errorf("%s has other values", filepath.Base(file))
		}
	}
}

func BenchmarkWide(b *testing.B) {
	r := rand.New(rand.NewPCG(1, 1))
	for _, shape := range []struct {
		name   string
		n      int
		groups int
		every  uint64
	}{
		{"dense", 1_000_000, 4, 4},
		{"sparse", 1_000_000, 4, 300},
		{"many groups", 200_000, 20_000, 300},
	} {
		va, vb := wideValues(r, shape.n, shape.groups, shape.every), wideValues(r, shape.n, shape.groups, shape.every)
		x, y := roaring64.BitmapOf(va...), roaring64.BitmapOf(vb...)
		p, q := toWide(b, x), toWide(b, y)
		sorted := x.ToArray()
		data, _ := x.ToBytes()
		var dst goaring64.Bitmap
		run := func(name string, theirs, ours func()) {
			b.Run(shape.name+"/"+name+"/theirs", func(b *testing.B) {
				for b.Loop() {
					theirs()
				}
			})
			b.Run(shape.name+"/"+name+"/ours", func(b *testing.B) {
				for b.Loop() {
					ours()
				}
			})
		}
		run("and", func() { roaring64.And(x, y) }, func() { goaring64.And(nil, p, q) })
		run("or", func() { roaring64.Or(x, y) }, func() { goaring64.Or(nil, p, q) })
		run("and, reused", func() { roaring64.And(x, y) }, func() { goaring64.And(&dst, p, q) })
		run("or, reused", func() { roaring64.Or(x, y) }, func() { goaring64.Or(&dst, p, q) })
		run("count", func() { x.AndCardinality(y) }, func() { goaring64.AndCount(p, q) })
		run("build", func() { roaring64.BitmapOf(va...) }, func() { goaring64.Of(va...) })
		run("build sorted", func() { roaring64.BitmapOf(sorted...) }, func() { goaring64.FromSorted(sorted) })
		run("contains", func() {
			for _, v := range vb[:1000] {
				x.Contains(v)
			}
		}, func() {
			for _, v := range vb[:1000] {
				p.Contains(v)
			}
		})
		theirs, ours := make([]uint64, 1024), make([]uint64, 1024)
		run("iterate", func() {
			for it := x.ManyIterator(); it.NextMany(theirs) > 0; {
			}
		}, func() {
			for c := p.Cursor(); c.Fill(ours) > 0; {
			}
		})
		run("open", func() { roaring64.New().FromUnsafeBytes(data) }, func() { goaring64.Open(data) })
		run("write", func() { x.ToBytes() }, func() { p.MarshalBinary() })
		var room []byte
		run("write sorted", func() { roaring64.BitmapOf(sorted...).ToBytes() }, func() { room, _ = goaring64.AppendSorted(room[:0], sorted) })
	}
}
