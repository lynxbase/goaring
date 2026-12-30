// SPDX-License-Identifier: Apache-2.0

package goaring64_test

import (
	"fmt"
	"slices"

	"github.com/lynxbase/goaring/goaring64"
)

func Example() {
	// IDs with a shard in the upper half.
	const shard = 7 << 32
	seen := goaring64.Of(shard+1, shard+2, shard+500)
	today := goaring64.Of(shard+2, shard+3, shard+500)

	fmt.Println("new:", slices.Collect(goaring64.AndNot(nil, today, seen).All()))
	fmt.Println("both:", goaring64.AndCount(today, seen))
	// Output:
	// new: [30064771075]
	// both: 2
}

func ExampleBitmap_Spans() {
	b := goaring64.Or(nil, goaring64.FromSpan(10, 19), goaring64.Of(30))
	for first, last := range b.Spans() {
		fmt.Println(first, "to", last)
	}
	// Output:
	// 10 to 19
	// 30 to 30
}

func ExampleAppendSorted() {
	ids := []int64{12, 700, 5_000_000_000} // from a database, in order
	file, err := goaring64.AppendSorted(nil, ids)
	if err != nil {
		panic(err)
	}
	set, err := goaring64.Open(file)
	if err != nil {
		panic(err)
	}
	fmt.Println(set.Count(), set.Contains(700))
	// Output: 3 true
}
