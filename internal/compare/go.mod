// This module keeps the other Roaring library, which only tests use, out of
// goaring's own dependencies.
module github.com/lynxbase/goaring/internal/compare

go 1.25

require (
	github.com/RoaringBitmap/roaring/v2 v2.36.0
	github.com/lynxbase/goaring v0.0.0
)

require (
	github.com/bits-and-blooms/bitset v1.24.4 // indirect
	github.com/mschoch/smat v0.2.0 // indirect
	golang.org/x/sys v0.30.0 // indirect
)

replace github.com/lynxbase/goaring => ../..
