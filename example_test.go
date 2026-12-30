// SPDX-License-Identifier: Apache-2.0

package goaring_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/lynxbase/goaring"
)

func Example() {
	red := goaring.Of(1, 2, 5, 8)
	large := goaring.Of(2, 3, 5, 9)

	both := goaring.And(nil, red, large)
	fmt.Println(both.Count(), slices.Collect(both.All()))
	fmt.Println(goaring.OrCount(red, large))
	// Output:
	// 2 [2 5]
	// 6
}

// One destination serves for many operations, and stops allocating once it is
// large enough.
func ExampleAnd_reuse() {
	postings := []*goaring.Bitmap{
		goaring.Of(1, 2, 3, 4, 5, 6),
		goaring.Of(2, 4, 6, 8),
		goaring.Of(4, 5, 6),
	}
	var hits goaring.Bitmap
	goaring.And(&hits, postings[0], postings[1])
	for _, p := range postings[2:] {
		goaring.And(&hits, &hits, p)
	}
	fmt.Println(slices.Collect(hits.All()))
	// Output: [4 6]
}

// Bitmaps can be shared by goroutines without locks as long as none of them is a
// destination.
func ExampleAndCount_parallel() {
	hits := goaring.FromRange(0, 100)
	facets := []*goaring.Bitmap{goaring.Of(1, 200), goaring.FromRange(50, 150), goaring.Of()}

	counts := make([]uint64, len(facets))
	var wg sync.WaitGroup
	for i, f := range facets {
		wg.Go(func() { counts[i] = goaring.AndCount(hits, f) })
	}
	wg.Wait()
	fmt.Println(counts)
	// Output: [1 50 0]
}

func ExampleFlip() {
	deleted := goaring.Of(1, 3)
	live := goaring.Flip(nil, deleted, 0, 6)
	fmt.Println(slices.Collect(live.All()))
	// Output: [0 2 4 5]
}

func ExampleShift() {
	fmt.Println(slices.Collect(goaring.Shift(nil, goaring.Of(1, 5), 100).All()))
	// Output: [101 105]
}

func ExampleBitmap_Ranges() {
	b := goaring.Of(1, 2, 3, 7, 10, 11)
	for lo, hi := range b.Ranges() {
		fmt.Printf("[%d, %d) ", lo, hi)
	}
	// Output: [1, 4) [7, 8) [10, 12)
}

func ExampleBitmap_Backward() {
	for v := range goaring.Of(1, 5, 9).Backward() {
		fmt.Print(v, " ")
	}
	// Output: 9 5 1
}

// Pos finds the entry for a document in an array kept beside its bitmap. The hits are all
// in docs here. For others, look at what Next returns first.
func ExampleCursor_Pos() {
	docs := goaring.Of(3, 14, 15, 92)
	frequency := []int{1, 7, 2, 5} // in the same order

	c := docs.Cursor()
	for _, hit := range []uint32{14, 92} {
		c.Seek(hit)
		fmt.Println(hit, frequency[c.Pos()])
	}
	// Output:
	// 14 7
	// 92 5
}

func ExampleBuilder() {
	var d goaring.Builder
	d.Add(7)
	d.AddRange(100, 104)
	fmt.Println(d.Add(7), d.Remove(101))

	before := d.Bitmap(nil)
	d.Add(8)
	fmt.Println(slices.Collect(before.All()))
	fmt.Println(slices.Collect(d.Bitmap(nil).All()))
	// Output:
	// false true
	// [7 100 102 103]
	// [7 8 100 102 103]
}

// A Builder can be compared with a Bitmap while it changes, without a Bitmap of its own.
func ExampleBuilder_Intersects() {
	taken := goaring.FromRange(100, 200)

	var mine goaring.Builder
	mine.AddMany([]uint32{7, 8, 150})
	fmt.Println(mine.Intersects(taken), mine.AndCount(taken))
	mine.Remove(150)
	fmt.Println(mine.Intersects(taken), mine.AndCount(taken))
	// Output:
	// true 1
	// false 0
}

// A Builder can start from a set that there is already.
func ExampleNewBuilder() {
	members := goaring.Of(1, 2, 3)

	d := goaring.NewBuilder(members)
	d.Remove(2)
	d.Add(10)
	fmt.Println(d.Bitmap(nil), members)
	// Output: {1,3,10} {1,2,3}
}

func ExampleOpen() {
	data, _ := goaring.Of(1, 2, 3).MarshalBinary()

	b, err := goaring.Open(data)
	fmt.Println(b.Count(), err)

	_, err = goaring.Open(data[:5])
	fmt.Println(errors.Is(err, goaring.ErrFormat))
	// Output:
	// 3 <nil>
	// true
}

// An index can write the sorted values of each word one after another.
func ExampleAppendSorted() {
	var file []byte
	for _, documents := range [][]uint32{{1, 5, 9}, {2, 3, 4, 5}} {
		var err error
		if file, err = goaring.AppendSorted(file, documents); err != nil {
			fmt.Println(err)
			return
		}
	}
	for len(file) > 0 {
		b, rest, err := goaring.OpenPrefix(file)
		if err != nil {
			fmt.Println(err)
			return
		}
		fmt.Println(slices.Collect(b.All()))
		file = rest
	}
	// Output:
	// [1 5 9]
	// [2 3 4 5]
}

func ExampleBitmap_AppendBinary() {
	var file []byte
	for _, b := range []*goaring.Bitmap{goaring.Of(1), goaring.Of(2, 3)} {
		file, _ = b.AppendBinary(file)
	}
	for len(file) > 0 {
		b, rest, err := goaring.OpenPrefix(file)
		if err != nil {
			fmt.Println(err)
			return
		}
		fmt.Println(slices.Collect(b.All()))
		file = rest
	}
	// Output:
	// [1]
	// [2 3]
}

func ExampleDecode() {
	var stream bytes.Buffer
	for _, b := range []*goaring.Bitmap{goaring.Of(1), goaring.Of(2, 3)} {
		b.WriteTo(&stream)
	}
	var b goaring.Bitmap
	for {
		_, err := goaring.Decode(&b, &stream)
		if err == io.EOF {
			break
		}
		if err != nil {
			fmt.Println(err)
			return
		}
		fmt.Println(slices.Collect(b.All()))
	}
	// Output:
	// [1]
	// [2 3]
}
