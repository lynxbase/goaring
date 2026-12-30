// SPDX-License-Identifier: Apache-2.0

//go:build linux

package main

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/RoaringBitmap/roaring/v2"
	"github.com/lynxbase/goaring"
)

func TestCompareAnswers(t *testing.T) {
	answers := map[string]string{}
	good := []string{"new and And 12", "new or Or 34"}
	if err := compareAnswers(answers, "a", good); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{
		{"new and And 12", "new or Or 35"},
		{"new and And 12", "new or Or 34", "new or HeapOr 35"},
		{"new and And 12"},
		{"new and And 12", "new or Or 34", "new xor Xor 0"},
	} {
		if err := compareAnswers(answers, "b", bad); err == nil {
			t.Errorf("no error for %q", bad)
		}
	}
	if err := compareAnswers(answers, "c", good); err != nil {
		t.Error(err)
	}
}

func readString(t *testing.T, lines ...string) (*results, error) {
	path := filepath.Join(t.TempDir(), "results.txt")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	return readResults(path)
}

func TestScores(t *testing.T) {
	// CRoaring's best is 100: the median of its second call without AVX-512.
	lines := []string{
		"RESULT 1 croaring-avx2 Real x new and and2 7 10 900 900",
		"RESULT 2 croaring-avx2 Real x new and and2 7 10 1000 1000",
		"RESULT 3 croaring-avx2 Real x new and and2 7 10 5000 5000",
		"RESULT 1 goaring-nogc Real x new and And 7 1 50 50", // has fewer rounds
	}
	for round := range 3 {
		for _, rest := range []string{
			"croaring Real x new and and 7 10 3000 3000",
			"goaring Real x new and And 7 1 50 50",
			"roaring-go Real x new and And 7 2 100 300",
			"roaring-rs Real x new and & 7 1 400 400",
		} {
			lines = append(lines, fmt.Sprintf("RESULT %d %s", round+1, rest))
		}
	}
	last := len(lines) - 1
	r, err := readString(t, lines...)
	if err != nil {
		t.Fatal(err)
	}
	for library, want := range map[string]float64{"goaring": 2, "croaring": 1, "roaring-rs": 0.25, "roaring-go": 1} {
		if got := r.score(library, "Real", "new", "and"); math.Abs(got-want) > 1e-9 {
			t.Errorf("%s has %v, want %v", library, got, want)
		}
	}
	with := func(line string) []string { return append(slices.Clone(lines[:last]), line) }
	for name, lines := range map[string][]string{
		"without a library":           slices.DeleteFunc(slices.Clone(lines), func(line string) bool { return strings.Contains(line, "roaring-rs") }),
		"without a round":             lines[:last],
		"with a round twice":          append(slices.Clone(lines), lines[last]),
		"for passes that did nothing": with("RESULT 3 roaring-rs Real x new and & 7 0 400 400"),
		"for a different answer":      with("RESULT 3 roaring-rs Real x new and & 8 1 400 400"),
	} {
		if _, err := readString(t, lines...); err == nil {
			t.Errorf("no error %s", name)
		}
	}
}

// Two results with as many values, and the same sum, are not the same.
func TestDigest(t *testing.T) {
	of := func(values ...uint32) uint64 {
		answer = fullAnswer
		defer func() { answer = noAnswer }()
		return goaringDigest(goaring.Of(values...))
	}
	seen := map[uint64][]uint32{}
	for _, values := range [][]uint32{{}, {0}, {1}, {1, 4}, {2, 3}, {0, 5}, {1, 40}, {2, 9}, {0, 1, 4}, {0, 2, 3}} {
		if other, ok := seen[of(values...)]; ok {
			t.Errorf("%v and %v have the same digest", values, other)
		}
		seen[of(values...)] = values
		if got := roaringDigestOf(values); got != of(values...) {
			t.Errorf("%v: the digests of the two Go libraries differ", values)
		}
	}
}

func roaringDigestOf(values []uint32) uint64 {
	answer = fullAnswer
	defer func() { answer = noAnswer }()
	return roaringDigest(roaring.BitmapOf(values...))
}
