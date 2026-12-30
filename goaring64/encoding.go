// SPDX-License-Identifier: Apache-2.0

package goaring64

import (
	"encoding"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"slices"

	"github.com/lynxbase/goaring"
	"github.com/lynxbase/goaring/internal/share"
)

// ErrFormat is wrapped by every error that reports invalid encoded data, for use with
// errors.Is. It is the same error as goaring.ErrFormat.
var ErrFormat = goaring.ErrFormat

var (
	errShort = fmt.Errorf("%w: unexpected end", ErrFormat)
	errExtra = fmt.Errorf("%w: extra bytes at the end", ErrFormat)
	errCount = fmt.Errorf("%w: too many parts", ErrFormat)
	errKeys  = fmt.Errorf("%w: parts out of order", ErrFormat)
)

var (
	_ encoding.BinaryAppender    = (*Bitmap)(nil)
	_ encoding.BinaryMarshaler   = (*Bitmap)(nil)
	_ encoding.BinaryUnmarshaler = (*Bitmap)(nil)
	_ io.WriterTo                = (*Bitmap)(nil)
)

// The portable format, all little-endian:
//
//	uint64  parts
//	for each part, by increasing key: uint32 key, then the part as package goaring has it
//
// See https://github.com/RoaringBitmap/RoaringFormatSpec, under "Extension for 64-bit
// implementations". It allows one part fewer than there are keys.
const (
	countSize = 8
	keySize   = 4
	maxParts  = math.MaxUint32
)

var le = binary.LittleEndian

// EncodedSize returns the number of bytes in the encoding of b.
func (b *Bitmap) EncodedSize() int {
	n := countSize + keySize*len(b.parts)
	for _, p := range b.parts {
		n += p.EncodedSize()
	}
	return n
}

// AppendBinary appends the encoding of b to dst and returns the extended slice. The error
// is always nil. It implements encoding.BinaryAppender.
func (b *Bitmap) AppendBinary(dst []byte) ([]byte, error) {
	dst = slices.Grow(dst, b.EncodedSize())
	dst = le.AppendUint64(dst, uint64(len(b.parts)))
	for i, p := range b.parts {
		dst = le.AppendUint32(dst, b.keys[i])
		dst, _ = p.AppendBinary(dst)
	}
	return dst, nil
}

// Integer is the types of values that FromSorted and AppendSorted take.
type Integer interface {
	~int | ~int8 | ~int16 | ~int32 | ~int64 | ~uint | ~uint8 | ~uint16 | ~uint32 | ~uint64 | ~uintptr
}

// AppendSorted appends the encoding of the set of the given values, which must be
// strictly increasing, and returns the extended slice. It gives the same bytes as
// FromSorted followed by AppendBinary, but it is faster because it makes no Bitmap. If
// the values are out of order or repeat, it returns dst as it was and an error.
//
// Values of another type than uint64 are converted to it first, and it is the results
// that must be increasing. So negative ones come after all others.
func AppendSorted[T Integer](dst []byte, values []T) ([]byte, error) {
	start := len(dst)
	out := le.AppendUint64(dst, 0) // the number of parts, once it is known
	parts := uint64(0)
	var lows []uint32
	for i := 0; i < len(values); {
		part := values[i : i+partEnd(values[i:])]
		key := uint32(uint64(part[0]) >> 32)
		before := len(out)
		out = le.AppendUint32(out, key)
		var sorted bool
		if len(part) <= smallPart {
			lows = slices.Grow(lows[:0], len(part))[:len(part)]
			if sorted = lowerHalves(lows, part, key); sorted {
				var err error
				out, err = goaring.AppendSorted(out, lows)
				sorted = err == nil
			}
		} else {
			first, last := uint32(part[0]), uint32(part[len(part)-1])
			most := min(len(part), max(int(last>>16)-int(first>>16), 0)+1)
			out, sorted = share.AppendLoaded(out, len(part), most, func(lows []uint32, i int) bool {
				return lowerHalves(lows, part[i:], key)
			})
		}
		if !sorted {
			return dst, notSorted(values)
		}
		parts++
		i += len(part)
		if left := len(values) - i; cap(out)-len(out) < min(left, len(out)-before) {
			out = slices.Grow(out, min(share.Rest(len(out)-start, i, left), mostBytes(values[i:])))
		}
	}
	le.PutUint64(out[start:], parts)
	return out, nil
}

// mostBytes returns as many bytes as the encodings of the parts of sorted values can take.
// Some values at the start can take far more than those after them, as when they are apart
// and the others are in a row, so what the rest will take cannot be told from them alone.
func mostBytes[T Integer](values []T) int {
	first, last := uint64(values[0])>>16, uint64(values[len(values)-1])>>16
	containers := min(last-first, uint64(len(values)-1)) + 1
	const besides = 32 // more than a container and a part take besides the data
	return int(min(besides*containers+min(2*uint64(len(values)), containers<<13), math.MaxInt))
}

// smallPart is up to how many values are copied together.
const smallPart = 1 << 16

// MarshalBinary returns the encoding of b. The error is always nil. It implements
// encoding.BinaryMarshaler.
func (b *Bitmap) MarshalBinary() ([]byte, error) { return b.AppendBinary(nil) }

// WriteTo writes the encoding of b to w, without first building all of it in memory if it
// is large. It implements io.WriterTo.
func (b *Bitmap) WriteTo(w io.Writer) (int64, error) {
	return share.WriteTo(w, b.EncodedSize(), b.writeTo)
}

func (b *Bitmap) writeTo(w share.Buffer) (int64, error) {
	head := share.Room(w, countSize)
	le.PutUint64(head, uint64(len(b.parts)))
	n, err := w.Write(head)
	written := int64(n)
	for i := 0; i < len(b.parts) && err == nil; i++ {
		key := share.Room(w, keySize)
		le.PutUint32(key, b.keys[i])
		if n, err = w.Write(key); err == nil {
			var size int64
			size, err = b.parts[i].WriteTo(w)
			written += size
		}
		written += int64(n)
	}
	return written, err
}

// Open returns a Bitmap that reads its values from data where they lie. It only needs
// memory for an index, of about 14 bytes for each block of 65,536 values that has any and
// 100 bytes for each upper half. data must not change while the Bitmap is in use. Clone
// the Bitmap to be free of data.
//
// Any data is safe to pass. Open returns an error that wraps ErrFormat if data is not the
// encoding of one set, or if anything follows it. The format has no checksum, so a change
// that makes it the encoding of another set gives no error.
//
// On the few platforms that cannot use the format's layout directly, such as big-endian
// ones, Open copies the values. It also does so for a part with runs that take more room
// than a bitset would.
func Open(data []byte) (*Bitmap, error) {
	b, rest, err := OpenPrefix(data)
	if err == nil && len(rest) > 0 {
		return nil, errExtra
	}
	return b, err
}

// OpenPrefix is Open for a set that other data may follow. It returns the data after the
// set.
func OpenPrefix(data []byte) (b *Bitmap, rest []byte, err error) {
	b = new(Bitmap)
	if rest, err = b.Reopen(data); err != nil {
		return nil, nil, err
	}
	return b, rest, nil
}

// Reopen is OpenPrefix into b. It reuses b's memory, which suits a reader that opens one
// set after another. If it returns an error, b is not changed.
func (b *Bitmap) Reopen(data []byte) (rest []byte, err error) {
	r := begin(b, true)
	r.opened = true
	rest, err = eachPart(data, func(key uint32, data []byte) (rest []byte, err error) {
		p := r.take()
		if p == nil {
			p, rest, err = goaring.OpenPrefix(data)
		} else {
			rest, err = p.Reopen(data)
		}
		if p != nil {
			r.addOpened(key, p, err)
		}
		return rest, err
	})
	if err != nil {
		r.abandon()
		return nil, err
	}
	r.finish()
	return rest, nil
}

// addOpened adds a part, unless there was an error and it still has old values.
func (r *result) addOpened(key uint32, p *goaring.Bitmap, err error) {
	if err != nil {
		r.spare = append(r.spare, p)
		return
	}
	r.add(key, p)
}

// UnmarshalBinary decodes data into b, reusing b's memory. Unlike Reopen it copies the
// values, and it does not allow anything to follow the set. If it returns an error, b is
// not changed. It implements encoding.BinaryUnmarshaler.
func (b *Bitmap) UnmarshalBinary(data []byte) error {
	r := begin(b, true)
	var opened goaring.Bitmap
	rest, err := eachPart(data, func(key uint32, data []byte) ([]byte, error) {
		rest, err := opened.Reopen(data)
		if err == nil {
			r.copy(key, &opened)
		}
		return rest, err
	})
	if err == nil && len(rest) > 0 {
		err = errExtra
	}
	if err != nil {
		r.abandon()
		return err
	}
	r.finish()
	return nil
}

// eachPart calls open with each key in data, and with the data after it. open returns
// what follows the part. The parts may be empty: Apache Iceberg's Java library writes one
// for each key without values below the largest. They are left out of the set.
func eachPart(data []byte, open func(key uint32, data []byte) ([]byte, error)) (rest []byte, err error) {
	if len(data) < countSize {
		return nil, errShort
	}
	n := le.Uint64(data)
	if n > maxParts {
		return nil, errCount
	}
	data = data[countSize:]
	next := uint64(0) // the lowest key that may follow
	for range n {
		if len(data) < keySize {
			return nil, errShort
		}
		key := le.Uint32(data)
		if uint64(key) < next {
			return nil, errKeys
		}
		next = uint64(key) + 1
		if data, err = open(key, data[keySize:]); err != nil {
			return nil, err
		}
	}
	return data, nil
}

// Decode reads the encoding of one set from r into dst, reusing its memory, or into a new
// Bitmap if dst is nil. It never reads past the end of the set, so that sets can follow
// each other in a stream. It makes several small reads, so r should be buffered.
//
// Decode returns io.EOF if r is already at its end, and io.ErrUnexpectedEOF if r ends
// partway through the set. The memory it uses grows with what it has read, whatever sizes
// the data claims, and is at most 512 KiB ahead of that. If it fails, it returns nil and
// leaves dst empty.
//
// It is not a ReadFrom method because io.ReaderFrom promises to read until the end of the
// stream.
func Decode(dst *Bitmap, r io.Reader) (*Bitmap, error) {
	s := begin(dst, false)
	if err := s.decode(r); err != nil {
		s.abandon()
		return nil, err
	}
	return s.finish(), nil
}

func (s *result) decode(r io.Reader) error {
	head := make([]byte, countSize)
	if _, err := io.ReadFull(r, head); err != nil {
		return err // io.EOF only if there was nothing at all
	}
	n := le.Uint64(head)
	if n > maxParts {
		return errCount
	}
	next := uint64(0)
	for range n {
		if _, err := io.ReadFull(r, head[:keySize]); err != nil {
			return unexpected(err)
		}
		key := le.Uint32(head)
		if uint64(key) < next {
			return errKeys
		}
		next = uint64(key) + 1
		p, err := goaring.Decode(s.take(), r)
		if err != nil {
			return unexpected(err)
		}
		s.add(key, p)
	}
	return nil
}

// unexpected returns err for a place where the end of the data is always unexpected.
func unexpected(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}
