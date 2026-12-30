// SPDX-License-Identifier: Apache-2.0

//go:build linux

package main

import (
	"time"

	"github.com/lynxbase/goaring"
)

func goaringDigest(b *goaring.Bitmap) uint64 {
	switch answer {
	case noAnswer:
		return 0
	case countAnswer:
		return b.Count()
	}
	sum := b.Count()
	for v := range b.All() {
		sum = digest(sum, v)
	}
	return sum
}

func goaringTests(in *input) []test {
	type bitmap = goaring.Bitmap
	sets := make([]*bitmap, len(in.encoded))
	for i, data := range in.encoded {
		sets[i] = new(bitmap)
		must(sets[i].UnmarshalBinary(data))
	}

	made := func(op func(dst, a, b *bitmap) *bitmap) func() uint64 {
		return func() (sum uint64) {
			for i := range len(sets) - 1 {
				sum = mix(sum, goaringDigest(op(nil, sets[i], sets[i+1])))
			}
			return sum
		}
	}
	reused := func(op func(dst, a, b *bitmap) *bitmap) func() uint64 {
		dst := new(bitmap)
		return func() (sum uint64) {
			for i := range len(sets) - 1 {
				start := time.Now()
				op(dst, sets[i], sets[i+1])
				measured += time.Since(start)
				sum = mix(sum, goaringDigest(dst))
			}
			return sum
		}
	}
	build := func(ids [][]uint32, from func([]uint32) (*bitmap, error)) func() uint64 {
		return func() (sum uint64) {
			for _, values := range ids {
				b, err := from(values)
				must(err)
				sum = mix(sum, goaringDigest(b))
			}
			return sum
		}
	}

	return []test{
		{"new", "and", "And(nil)", made(goaring.And)},
		{"new", "or", "Or(nil)", made(goaring.Or)},
		{"new", "xor", "Xor(nil)", made(goaring.Xor)},
		{"new", "andnot", "AndNot(nil)", made(goaring.AndNot)},
		{"reuse", "and", "And(dst)", reused(goaring.And)},
		{"reuse", "or", "Or(dst)", reused(goaring.Or)},
		{"reuse", "xor", "Xor(dst)", reused(goaring.Xor)},
		{"reuse", "andnot", "AndNot(dst)", reused(goaring.AndNot)},
		{"reuse", "write", "AppendBinary", rewritten(func(data []byte, i int) []byte {
			data, err := sets[i].AppendBinary(data)
			must(err)
			return data
		}, len(sets))},
		{"new", "count", "AndCount", func() (sum uint64) {
			for i := range len(sets) - 1 {
				sum = mix(sum, goaring.AndCount(sets[i], sets[i+1]))
			}
			return sum
		}},
		{"new", "pairs", "And+Or+AndCount", func() (sum uint64) {
			for i := 0; i < len(in.pairs); i += 2 {
				a, b := sets[in.pairs[i]], sets[in.pairs[i+1]]
				sum = mix(sum, goaringDigest(goaring.And(nil, a, b)))
				sum = mix(sum, goaringDigest(goaring.Or(nil, a, b)))
				sum = mix(sum, goaring.AndCount(a, b))
			}
			return sum
		}},
		{"new", "union-of-all", "OrAll(nil)", func() uint64 {
			return goaringDigest(goaring.OrAll(nil, sets...))
		}},
		{"new", "intersection-of-many", "AndAll(nil)", func() (sum uint64) {
			for i := 0; i+groupSize <= len(sets); i += groupSize {
				sum = mix(sum, goaringDigest(goaring.AndAll(nil, sets[i:i+groupSize]...)))
			}
			return sum
		}},
		{"new", "iterate", "Cursor.Fill", func() (sum uint64) {
			var buf [batch]uint32
			for _, b := range sets {
				c := b.Cursor()
				for n := c.Fill(buf[:]); n > 0; n = c.Fill(buf[:]) {
					sum = digestBatch(sum, buf[:n])
				}
			}
			return sum
		}},
		{"new", "skip-ahead", "Cursor.Seek+Next", func() (sum uint64) {
			for i, b := range sets {
				c := b.Cursor()
				at, ok := c.Next()
				for _, v := range in.targets[i] {
					if ok && at < v {
						c.Seek(v)
						at, ok = c.Next()
					}
					if !ok {
						break
					}
					sum += uint64(at)
				}
			}
			return sum
		}},
		{"new", "lookup", "Contains", func() (hits uint64) {
			for _, b := range sets {
				for _, v := range in.quarters {
					if b.Contains(v) {
						hits++
					}
				}
			}
			return hits
		}},
		{"new", "random-lookup", "Contains", func() (hits uint64) {
			for i, b := range sets {
				for _, v := range in.probes[i] {
					if b.Contains(v) {
						hits++
					}
				}
			}
			return hits
		}},
		{"new", "build-sorted", "FromSorted", build(in.sorted, goaring.FromSorted)},
		{"new", "build-shuffled", "Of", build(in.shuffled, func(v []uint32) (*bitmap, error) {
			return goaring.Of(v...), nil
		})},
		{"new", "write", "MarshalBinary", func() (sum uint64) {
			for _, b := range sets {
				data, err := b.MarshalBinary()
				must(err)
				sum = mix(sum, digestBytes(data))
			}
			return sum
		}},
		{"new", "load", "UnmarshalBinary", func() (sum uint64) {
			for _, data := range in.encoded {
				b := new(bitmap)
				must(b.UnmarshalBinary(data))
				sum = mix(sum, goaringDigest(b))
			}
			return sum
		}},
		{"new", "open", "Open", func() (sum uint64) {
			for _, data := range in.encoded {
				b, err := goaring.Open(data)
				must(err)
				sum = mix(sum, goaringDigest(b))
			}
			return sum
		}},
	}
}
