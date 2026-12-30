// SPDX-License-Identifier: Apache-2.0

package goaring64

import "github.com/lynxbase/goaring"

// common calls f with the parts of each key that a and b share, until f returns false. It
// reports whether f never did.
func common(a, b *Bitmap, f func(x, y *goaring.Bitmap) bool) bool {
	for i, j := 0, 0; i < len(a.keys) && j < len(b.keys); {
		switch p, q := a.keys[i], b.keys[j]; {
		case p == q:
			if !f(a.parts[i], b.parts[j]) {
				return false
			}
			i++
			j++
		case p < q:
			i = seek(a.keys, i+1, q)
		default:
			j = seek(b.keys, j+1, p)
		}
	}
	return true
}

// AndCount returns the number of values in both a and b.
func AndCount(a, b *Bitmap) uint64 {
	n := uint64(0)
	common(a, b, func(x, y *goaring.Bitmap) bool {
		n += goaring.AndCount(x, y)
		return true
	})
	return n
}

// OrCount returns the number of values in a or b.
func OrCount(a, b *Bitmap) uint64 { return a.Count() + b.Count() - AndCount(a, b) }

// XorCount returns the number of values in exactly one of a and b.
func XorCount(a, b *Bitmap) uint64 { return a.Count() + b.Count() - 2*AndCount(a, b) }

// AndNotCount returns the number of values in a and not in b.
func AndNotCount(a, b *Bitmap) uint64 { return a.Count() - AndCount(a, b) }

// Intersects reports whether a and b share a value. It stops at the first.
func Intersects(a, b *Bitmap) bool {
	return !common(a, b, func(x, y *goaring.Bitmap) bool { return !goaring.Intersects(x, y) })
}

// Subset reports whether every value of a is in b.
func Subset(a, b *Bitmap) bool { return matches(a, b, goaring.Subset) }

// Equal reports whether a and b have the same values.
func Equal(a, b *Bitmap) bool {
	return len(a.keys) == len(b.keys) && matches(a, b, goaring.Equal)
}

// Equal reports whether b and other have the same values. Unlike the function Equal it
// allows nil, which equals only nil. Packages that compare values by this method, such
// as go-cmp, call it with nil too.
func (b *Bitmap) Equal(other *Bitmap) bool {
	if b == nil || other == nil {
		return b == other
	}
	return Equal(b, other)
}

// matches reports whether b has every key of a, with parts that f is true for.
func matches(a, b *Bitmap, f func(x, y *goaring.Bitmap) bool) bool {
	matched := 0
	return len(a.keys) <= len(b.keys) &&
		common(a, b, func(x, y *goaring.Bitmap) bool {
			matched++
			return f(x, y)
		}) && matched == len(a.keys)
}
