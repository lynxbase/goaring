// SPDX-License-Identifier: Apache-2.0

package main

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lynxbase/goaring"
)

// The real data sets that Roaring libraries are usually compared on. Each is a
// zip file of texts, and each text is one set, as numbers separated by commas.
const source = "https://raw.githubusercontent.com/RoaringBitmap/real-roaring-datasets/master/"

var names = []string{
	"census-income", "census-income_srt", "census1881", "census1881_srt",
	"dimension_003", "dimension_008", "dimension_033", "uscensus2000",
	"weather_sept_85", "weather_sept_85_srt", "wikileaks-noquotes", "wikileaks-noquotes_srt",
}

// prepare downloads the data sets and writes each to dir as one file of encoded
// sets, one after another.
func prepare(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, name := range names {
		path := filepath.Join(dir, name+".roaring")
		if _, err := os.Stat(path); err == nil {
			continue
		}
		data, err := convert(name)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "%s: %d bytes\n", name, len(data))
	}
	return nil
}

func convert(name string) ([]byte, error) {
	resp, err := http.Get(source + name + ".zip")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("download: %s", resp.Status)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, err
	}
	var out []byte
	for _, f := range archive.File {
		if f.FileInfo().IsDir() {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		text, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return nil, err
		}
		var values []uint32
		for field := range strings.SplitSeq(strings.TrimSpace(string(text)), ",") {
			v, err := strconv.ParseUint(strings.TrimSpace(field), 10, 32)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f.Name, err)
			}
			values = append(values, uint32(v))
		}
		set, err := goaring.FromSorted(values)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		if out, err = set.AppendBinary(out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// processor names the machine, from /proc/cpuinfo where there is one.
func processor() string {
	info, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return "unknown"
	}
	for line := range strings.Lines(string(info)) {
		key, value, _ := strings.Cut(line, ":")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch {
		case key == "model name":
			return value
		case key == "CPU part":
			if name, ok := map[string]string{
				"0xd0c": "Neoverse N1, as in Graviton2",
				"0xd40": "Neoverse V1, as in Graviton3",
				"0xd49": "Neoverse N2",
				"0xd4f": "Neoverse V2, as in Graviton4",
				"0xd84": "Neoverse V3, as in Graviton5",
			}[value]; ok {
				return name
			}
			return "ARM part " + value
		}
	}
	return "unknown"
}

// load reads the sets of one file. Each is copied from the file's bytes, so that
// neither library gains from where they happen to lie.
func load(path string) ([][]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out [][]byte
	for len(data) > 0 {
		_, rest, err := goaring.OpenPrefix(data)
		if err != nil {
			return nil, err
		}
		out = append(out, bytes.Clone(data[:len(data)-len(rest)]))
		data = rest
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: no sets", path)
	}
	return out, nil
}
