// SPDX-License-Identifier: Apache-2.0

// Command lambda times goaring against github.com/RoaringBitmap/roaring on real
// data, on the machine it runs on. run.sh runs it on AWS Lambda.
//
//	lambda -prepare data   # once: download the data sets
//	lambda -data data      # time them here
//
// With no arguments on Lambda it answers each invocation with a report.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/RoaringBitmap/roaring/v2"
	"github.com/lynxbase/goaring"
)

func main() {
	log.SetFlags(0)
	to := flag.String("prepare", "", "download the data sets to this directory")
	dir := flag.String("data", "data", "directory of data sets")
	flag.Parse()
	var err error
	if api := os.Getenv("AWS_LAMBDA_RUNTIME_API"); api != "" {
		err = serve("http://"+api+"/2018-06-01/runtime/invocation/", *dir)
	} else if *to != "" {
		err = prepare(*to)
	} else {
		var r *report
		if r, err = measure(*dir); err == nil {
			err = json.NewEncoder(os.Stdout).Encode(r)
		}
	}
	if err != nil {
		log.Fatal(err)
	}
}

// serve answers invocations through Lambda's runtime interface.
func serve(api, dir string) error {
	for {
		resp, err := http.Get(api + "next")
		if err != nil {
			return err
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		id := resp.Header.Get("Lambda-Runtime-Aws-Request-Id")

		var body []byte
		path := "/response"
		r, err := measure(dir)
		if err == nil {
			body, err = json.Marshal(r)
		}
		if err != nil {
			path = "/error"
			body, _ = json.Marshal(map[string]string{"errorType": "Error", "errorMessage": err.Error()})
		}
		resp, err = http.Post(api+id+path, "application/json", bytes.NewReader(body))
		if err != nil {
			return err
		}
		resp.Body.Close()
	}
}

type report struct {
	Processor string `json:"processor"`
	Go        string `json:"go"`
	Arch      string `json:"arch"`
	// How many times faster goaring is, as geometric means over the rows.
	SetOperationsNew    float64 `json:"set_operations_new"`
	SetOperationsReused float64 `json:"set_operations_reused"`
	Counts              float64 `json:"counts"`
	Rows                []row   `json:"rows"`
}

// row holds the nanoseconds that one operation takes on a pair of sets.
type row struct {
	Data      string  `json:"data"`
	Operation string  `json:"operation"`
	Roaring   float64 `json:"roaring_ns"`
	New       float64 `json:"new_ns"`
	Reused    float64 `json:"reused_ns,omitempty"` // not for counts
}

var operations = []struct {
	name   string
	ours   func(dst, a, b *goaring.Bitmap) *goaring.Bitmap
	theirs func(a, b *roaring.Bitmap) *roaring.Bitmap
}{
	{"and", goaring.And, roaring.And},
	{"or", goaring.Or, roaring.Or},
	{"xor", goaring.Xor, roaring.Xor},
	{"andnot", goaring.AndNot, roaring.AndNot},
}

func measure(dir string) (*report, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.roaring"))
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no data sets in %s", dir)
	}
	r := &report{Processor: processor(), Go: runtime.Version(), Arch: runtime.GOARCH}
	var fresh, reused, counts []float64
	for _, f := range files {
		encoded, err := load(f)
		if err != nil {
			return nil, err
		}
		// Both libraries get their own copy in memory, as they lay it out.
		var ours []*goaring.Bitmap
		var theirs []*roaring.Bitmap
		for _, e := range encoded {
			a, x := new(goaring.Bitmap), roaring.New()
			if err := a.UnmarshalBinary(e); err != nil {
				return nil, err
			}
			if _, err := x.ReadFrom(bytes.NewReader(e)); err != nil {
				return nil, err
			}
			ours, theirs = append(ours, a), append(theirs, x)
		}
		name := filepath.Base(f[:len(f)-len(".roaring")])
		pairs := len(ours) - 1
		for _, o := range operations {
			for i := range pairs {
				if o.ours(nil, ours[i], ours[i+1]).Count() != o.theirs(theirs[i], theirs[i+1]).GetCardinality() {
					return nil, fmt.Errorf("%s: %s of pair %d differs", name, o.name, i)
				}
			}
			var dst goaring.Bitmap
			t := compare(pairs,
				func(i int) { o.theirs(theirs[i], theirs[i+1]) },
				func(i int) { o.ours(nil, ours[i], ours[i+1]) },
				func(i int) { o.ours(&dst, ours[i], ours[i+1]) })
			r.Rows = append(r.Rows, row{name, o.name, t[0], t[1], t[2]})
			fresh = append(fresh, t[0]/t[1])
			reused = append(reused, t[0]/t[2])
		}
		t := compare(pairs,
			func(i int) { theirs[i].AndCardinality(theirs[i+1]) },
			func(i int) { goaring.AndCount(ours[i], ours[i+1]) })
		r.Rows = append(r.Rows, row{Data: name, Operation: "and count", Roaring: t[0], New: t[1]})
		counts = append(counts, t[0]/t[1])
	}
	r.SetOperationsNew, r.SetOperationsReused, r.Counts = mean(fresh), mean(reused), mean(counts)
	return r, nil
}

const (
	samples    = 9
	sampleTime = 15 * time.Millisecond
)

// compare returns the median time in nanoseconds that each function takes for
// one pair. The functions take turns, so that a slow spell of the machine falls
// on all of them.
func compare(pairs int, fs ...func(pair int)) []float64 {
	passes := make([]int, len(fs)) // over all pairs, to fill sampleTime
	for i, f := range fs {
		n := 0
		for start := time.Now(); time.Since(start) < sampleTime; n++ {
			for p := range pairs {
				f(p)
			}
		}
		passes[i] = n
	}
	times := make([][]float64, len(fs))
	for range samples {
		for i, f := range fs {
			start := time.Now()
			for range passes[i] {
				for p := range pairs {
					f(p)
				}
			}
			times[i] = append(times[i], float64(time.Since(start).Nanoseconds())/float64(passes[i]*pairs))
		}
	}
	out := make([]float64, len(fs))
	for i, t := range times {
		slices.Sort(t)
		out[i] = math.Round(t[len(t)/2]*10) / 10
	}
	return out
}

func mean(x []float64) float64 {
	sum := 0.0
	for _, v := range x {
		sum += math.Log(v)
	}
	return math.Round(math.Exp(sum/float64(len(x)))*100) / 100
}
