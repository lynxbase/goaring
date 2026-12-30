// SPDX-License-Identifier: Apache-2.0

package goaring

import (
	"bytes"
	"encoding"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"
	"unsafe"

	"github.com/lynxbase/goaring/internal/share"
)

// ErrFormat is wrapped by every error that reports invalid encoded data, for use
// with errors.Is.
var ErrFormat = errors.New("goaring: invalid bitmap data")

func formatError(what string) error { return fmt.Errorf("%w: %s", ErrFormat, what) }

var (
	errShort     = formatError("unexpected end")
	errExtra     = formatError("extra bytes at the end")
	errCookie    = formatError("not a Roaring bitmap")
	errCount     = formatError("too many containers")
	errKeys      = formatError("containers out of order")
	errPosition  = formatError("wrong container position")
	errNoRuns    = formatError("container without runs")
	errArray     = formatError("array values out of order")
	errBitsCount = formatError("wrong number of values in a bitset")
	errRuns      = formatError("runs out of order")
	errRunsCount = formatError("wrong number of values in runs")
)

// errOversized stops openInPlace. It never leaves the package.
var errOversized = errors.New("goaring: runs take more room than a bitset")

var (
	_ encoding.BinaryAppender    = (*Bitmap)(nil)
	_ encoding.BinaryMarshaler   = (*Bitmap)(nil)
	_ encoding.BinaryUnmarshaler = (*Bitmap)(nil)
	_ io.WriterTo                = (*Bitmap)(nil)
)

// The portable format, all little-endian:
//
//	if any container is runs:
//	    uint32  cookieRuns | (containers-1)<<16
//	    [(containers+7)/8]byte  a bit for each container, set if it is runs
//	otherwise:
//	    uint32  cookiePlain
//	    uint32  containers
//	for each container: uint16 key, uint16 values-1
//	unless some are runs and there are fewer than offsetsFrom containers:
//	    for each container: uint32 position of its data
//	for each container, its data:
//	    runs: uint16 count, then for each uint16 first, uint16 more
//	    up to arrayMax values: a uint16 for each
//	    otherwise: the bitset
//
// See https://github.com/RoaringBitmap/RoaringFormatSpec.
const (
	cookiePlain = 12346
	cookieRuns  = 12347
	offsetsFrom = 4

	// mostRuns is the most runs that take no more room than a bitset. The format allows
	// more, but no set keeps them. That bounds a container to bitsBytes, and all of them
	// to the 512 MiB that memory has numbers for.
	mostRuns = (bitsBytes - 2) / 4
)

var le = binary.LittleEndian

// layout is what the start of the encoded data says about the rest. It is small
// enough to stay in registers, which sets of a few values notice.
type layout struct {
	n     int // containers
	flags int // bytes of run flags, or 0 if no container is runs
}

func newLayout(n int, anyRuns bool) layout {
	if anyRuns {
		return layout{n, (n + 7) / 8}
	}
	return layout{n, 0}
}

// flagsAt is the position of the run flags, or of the descriptors if there are
// no flags.
func (l layout) flagsAt() int {
	if l.flags > 0 {
		return 4
	}
	return 8
}

func (l layout) hasOffsets() bool { return l.flags == 0 || l.n >= offsetsFrom }

// size is the bytes before the first container's data.
func (l layout) size() int {
	n := l.flagsAt() + l.flags + 4*l.n
	if l.hasOffsets() {
		n += 4 * l.n
	}
	return n
}

// layout returns the layout of the encoding of s, and the size of all of it.
func (s *set) layout() (l layout, size int) {
	data, runs := 0, 0
	for _, e := range s.entries() {
		data += e.size()
		runs += b2i(e.kind == runsKind)
	}
	l = newLayout(int(s.n), runs > 0)
	return l, l.size() + data + 2*runs
}

// encodedSize is the bytes of the data in the format.
func (s *shape) encodedSize() int { return s.size() + 2*b2i(s.kind == runsKind) }

// EncodedSize returns the number of bytes in the encoding of b.
func (b *Bitmap) EncodedSize() int {
	_, size := b.layout()
	return size
}

// AppendBinary appends the encoding of b to dst and returns the extended slice.
// The error is always nil. It implements encoding.BinaryAppender.
func (b *Bitmap) AppendBinary(dst []byte) ([]byte, error) {
	start := len(dst)
	if b.n == 1 { // like every set below 65,536
		c := b.at(0)
		dst = extend(dst, oneHeader(c.kind)+c.size())
		c.putOne(dst[start:], b.keys()[0])
		return dst, nil
	}
	l, size := b.layout()
	dst = extend(dst, size)
	out, at := dst[start:], l.size()
	b.putHeader(out[:at], l)
	b.putAll(out[at:])
	return dst, nil
}

// extend returns dst with n more bytes, which hold anything.
func extend(dst []byte, n int) []byte {
	if len(dst) == 0 && cap(dst) < n {
		return uncleared(n) // slices.Grow would clear it
	}
	return slices.Grow(dst, n)[:len(dst)+n]
}

// oneHeader is the bytes before the values, or the runs, of a set with one container.
func oneHeader(k kind) int {
	if k == runsKind {
		return 11
	}
	return 16
}

// putOne writes the encoding of a set that has only c, with its key, to dst, which has
// just the size for it.
func (c *container) putOne(dst []byte, key uint16) {
	descriptor := uint32(key) | uint32(c.card-1)<<16
	if c.kind == runsKind {
		le.PutUint32(dst, cookieRuns)
		dst[4] = 1 // the flag for runs
		le.PutUint32(dst[5:], descriptor)
		c.putData(dst[9:]) // it starts with the number of runs
		return
	}
	le.PutUint32(dst, cookiePlain)
	le.PutUint32(dst[4:], 1)
	le.PutUint32(dst[8:], descriptor)
	le.PutUint32(dst[12:], 16) // the position of the data
	c.putData(dst[16:])
}

// AppendSorted appends the encoding of the set of the given values, which must be
// strictly increasing, and returns the extended slice. It gives the same bytes as
// FromSorted followed by AppendBinary, but it is faster because it makes no Bitmap. If
// the values are out of order or repeat, it returns dst as it was and an error.
func AppendSorted(dst []byte, values []uint32) ([]byte, error) {
	// The entries of s are complete but for their data. Instead, each has the position
	// of its first value.
	s := begin(nil, false)
	defer release(s)
	for at := 0; at < len(values); {
		n, runs, sorted := firstPart(values[at:])
		if !sorted {
			return dst, notSorted(values)
		}
		key, _ := split(values[at])
		s.addEntry(key, entry{uint32(at), shapeOf(n, runs)})
		at += n
	}
	l, size := s.layout()
	start := len(dst)
	dst = extend(dst, size)
	out, at := dst[start:], l.size()
	s.putHeader(out[:at], l)
	for _, e := range s.entries() {
		at += e.putValues(out[at:], values[e.off:][:e.card])
	}
	return dst, nil
}

func init() { share.AppendLoaded = appendLoaded }

// appendLoaded is what package share says. It does the same as AppendSorted, but looks at
// the values once, through a window. So it knows the size of the header only at the end.
func appendLoaded(dst []byte, n, most int, load func(lows []uint32, i int) bool) ([]byte, bool) {
	s := begin(nil, false)
	defer release(s)
	w := window{n: n, load: load, room: make([]uint32, min(n, containerSpan))}
	start := len(dst)
	guess := newLayout(most, false).size()
	out := slices.Grow(dst, guess)[:start+guess]
	next := uint64(0) // the lowest value that may follow
	for at := 0; at < n; {
		values, sorted := w.from(at)
		if !sorted || uint64(values[0]) < next {
			return dst, false
		}
		card, runs, sorted := firstPart(values)
		if !sorted {
			return dst, false
		}
		key, _ := split(values[0])
		e := entry{0, shapeOf(card, runs)}
		s.addEntry(key, e)
		next = uint64(values[card-1]) + 1
		at += card
		end, size := len(out), e.encodedSize()
		if cap(out)-end < size {
			remContainers := max(most-int(s.n), 0)
			remValues := n - at
			headExtra := max(newLayout(most, true).size()-guess, 0)
			mostRest := int(min(2*uint64(remValues), uint64(remContainers)*bitsBytes)) + headExtra
			out = slices.Grow(out, size+min(share.Rest(end-start-guess+size, at, remValues), mostRest))
		}
		out = out[:end+size]
		e.putValues(out[end:], values[:card])
	}
	l, size := s.layout()
	if head := l.size(); head != guess {
		out = slices.Grow(out, max(head-guess, 0))
		copy(out[start+head:start+size], out[start+guess:])
	}
	out = out[:start+size]
	s.putHeader(out[start:start+l.size()], l)
	return out, true
}

// window is the part of n values that is in memory.
type window struct {
	n      int
	load   func(lows []uint32, i int) bool
	room   []uint32 // for all n values, or as many as a container can have
	first  int      // the index of values[0]
	values []uint32
}

// from returns values from index i on, with at least all of those that share a key with
// the first, if they are sorted. It reports false if it finds that they are not.
func (w *window) from(i int) (values []uint32, sorted bool) {
	if at := i - w.first; at >= 0 && at < len(w.values) {
		values = w.values[at:]
		if i+len(values) == w.n || values[0]>>16 != values[len(values)-1]>>16 {
			return values, true
		}
	}
	w.first, w.values = i, w.room[:min(len(w.room), w.n-i)]
	return w.values, w.load(w.values, i)
}

// putValues writes the data of a container of shape s with the given values to the start
// of dst, and returns its size.
func (s *shape) putValues(dst []byte, values []uint32) int {
	at := 0
	if s.kind == runsKind {
		le.PutUint16(dst, s.len)
		at = 2
	}
	size := at + s.size()
	if native {
		c := container{unsafe.Pointer(&dst[at]), *s}
		c.setValues(values)
		return size
	}
	var room words // aligned, and large enough for any container
	c := container{unsafe.Pointer(&room), *s}
	c.setValues(values)
	copy(dst[at:size], c.bytes())
	toNative(dst[at:size], s.kind)
	return size
}

// MarshalBinary returns the encoding of b. The error is always nil. It
// implements encoding.BinaryMarshaler.
func (b *Bitmap) MarshalBinary() ([]byte, error) { return b.AppendBinary(nil) }

// putAll writes the data of every container to dst, which has just the size for it.
func (s *set) putAll(dst []byte) {
	// Containers other than runs are copied together with the next ones, if those
	// follow in memory as they do in the format. start and end are around the ones
	// that are still to be copied.
	at, start, end := 0, uint32(0), uint32(0)
	for _, e := range s.entries() {
		size := uint32(e.size())
		if e.kind != runsKind && e.off == end && native {
			end += size
			continue
		}
		at += copy(dst[at:], s.span(start, end))
		start, end = e.off, e.off+size
		if e.kind == runsKind || !native {
			c := container{unsafe.Add(s.mem.chunk, e.off), e.shape}
			at += c.putData(dst[at:])
			start = end
		}
	}
	copy(dst[at:], s.span(start, end))
}

// span returns the memory of s from start to end.
func (s *set) span(start, end uint32) []byte {
	if start == end {
		return nil // start may be past the end of the memory
	}
	return unsafe.Slice((*byte)(unsafe.Add(s.mem.chunk, start)), end-start)
}

// packed returns the data of the n containers from i on, which must exist, if they are
// in memory as they are in the format. That includes having nothing between them.
func (s *set) packed(i int) (data []byte, n int) {
	if !native {
		return nil, 0
	}
	entries := s.entries()[i:]
	start := entries[0].off
	end := start
	for n < len(entries) && entries[n].kind != runsKind && entries[n].off == end {
		end += uint32(entries[n].size())
		n++
	}
	return unsafe.Slice((*byte)(unsafe.Add(s.mem.chunk, start)), end-start), n
}

// putHeader writes all that comes before the containers' data to dst, which has
// just the size for it.
func (s *set) putHeader(dst []byte, l layout) {
	entries, keys := s.entries(), s.keys()
	if l.flags > 0 {
		le.PutUint32(dst, cookieRuns|uint32(l.n-1)<<16)
		flags := dst[4:][:l.flags]
		clear(flags)
		for i := range entries {
			flags[i/8] |= uint8(b2i(entries[i].kind == runsKind)) << (i % 8)
		}
	} else {
		le.PutUint32(dst, cookiePlain)
		le.PutUint32(dst[4:], uint32(l.n))
	}
	descriptors := dst[l.flagsAt()+l.flags:]
	for i, k := range keys {
		le.PutUint32(descriptors[4*i:], uint32(k)|uint32(entries[i].card-1)<<16)
	}
	if l.hasOffsets() {
		offsets, at := descriptors[4*l.n:], len(dst)
		for i := range entries {
			le.PutUint32(offsets[4*i:], uint32(at))
			at += entries[i].encodedSize()
		}
	}
}

// putData writes the data of c to the start of dst and returns its size.
func (c *container) putData(dst []byte) int {
	at := 0
	if c.kind == runsKind {
		le.PutUint16(dst, c.len)
		at = 2
	}
	n := at + copy(dst[at:], c.bytes())
	if !native {
		toNative(dst[at:n], c.kind)
	}
	return n
}

// toNative converts container data between the format and memory, in place. It
// is its own inverse, and does nothing on a little-endian machine.
func toNative(data []byte, k kind) {
	if k == bitsKind {
		for ; len(data) > 0; data = data[8:] {
			binary.NativeEndian.PutUint64(data, le.Uint64(data))
		}
		return
	}
	for ; len(data) > 0; data = data[2:] {
		binary.NativeEndian.PutUint16(data, le.Uint16(data))
	}
}

// WriteTo writes the encoding of b to w, without first building all of it in
// memory if it is large. It implements io.WriterTo.
func (b *Bitmap) WriteTo(w io.Writer) (int64, error) {
	l, size := b.layout()
	return share.WriteTo(w, size, func(w share.Buffer) (int64, error) { return b.writeTo(w, l) })
}

// writeTo writes the encoding of s, with layout l, to w.
func (s *set) writeTo(w share.Buffer, l layout) (int64, error) {
	head := share.Room(w, l.size())
	s.putHeader(head, l)
	n, err := w.Write(head)
	written := int64(n)
	for i := 0; i < int(s.n) && err == nil; {
		data, count := s.packed(i)
		if count == 0 {
			c := s.at(i)
			data, count = share.Room(w, c.encodedSize()), 1
			c.putData(data)
		}
		n, err = w.Write(data)
		written += int64(n)
		i += count
	}
	return written, err
}

// Open returns a Bitmap that reads its values from data where they lie. It only
// needs memory for an index, of about 14 bytes for each block of 65,536 values
// that has any. data must not change while the Bitmap is in use. Clone the Bitmap
// to be free of data.
//
// Any data is safe to pass. Open returns an error that wraps ErrFormat if data is
// not the encoding of one set, or if anything follows it. The format has no
// checksum, so a change that makes it the encoding of another set gives no error.
//
// On the few platforms that cannot use the format's layout directly, such as
// big-endian ones, Open copies the values. It also does so if data has runs that
// take more room than a bitset would.
func Open(data []byte) (*Bitmap, error) {
	b, rest, err := OpenPrefix(data)
	if err == nil && len(rest) > 0 {
		return nil, errExtra
	}
	return b, err
}

// OpenPrefix is Open for a set that other data may follow. It returns the data
// after the set.
func OpenPrefix(data []byte) (b *Bitmap, rest []byte, err error) {
	l, err := parseStart(data)
	if err != nil {
		return nil, nil, err
	}
	if len(data) < l.size() { // it may claim to have far more containers
		return nil, nil, errShort
	}
	b = newBitmap(l.n, 0)
	if rest, err = b.open(l, data); err != nil {
		return nil, nil, err
	}
	return b, rest, nil
}

// opening holds sets to open bytes with. They are not from scratch, because
// opening bytes loses the memory that a set has for data.
var opening = sync.Pool{New: func() any { return new(set) }}

func releaseOpening(s *set) { putSet(&opening, s) }

// Reopen is OpenPrefix into b. It reuses b's memory, which suits a reader that
// opens one set after another. If it returns an error, b is not changed.
func (b *Bitmap) Reopen(data []byte) (rest []byte, err error) {
	l, err := parseStart(data)
	if err != nil {
		return nil, err
	}
	s := opening.Get().(*set)
	defer releaseOpening(s)
	if rest, err = s.open(l, data); err != nil {
		return nil, err
	}
	b.swap(s)
	return rest, nil
}

// UnmarshalBinary decodes data into b, reusing b's memory. Unlike Reopen it
// copies the values, and it does not allow anything to follow the set. If it
// returns an error, b is not changed. It implements encoding.BinaryUnmarshaler.
func (b *Bitmap) UnmarshalBinary(data []byte) error {
	l, err := parseStart(data)
	if err != nil {
		return err
	}
	if native && b.index == nil && b.mem.chunk == nil {
		// There is nothing to reuse, nor to keep if there is an error.
		if err := b.load(l, data); err != nil {
			b.set = set{}
			return err
		}
		return nil
	}
	s := opening.Get().(*set)
	defer releaseOpening(s)
	rest, err := s.open(l, data)
	if err == nil && len(rest) > 0 {
		err = errExtra
	}
	if err != nil {
		return err
	}
	b.set.copyFrom(s)
	return nil
}

// load is UnmarshalBinary into a set without memory. If it returns an error, s is
// not fit for use.
func (s *set) load(l layout, data []byte) error {
	if len(data) < l.size() {
		return errShort
	}
	size := len(data) - l.size()
	aligned := size >= bitsBytes && l.anyBits(data)
	if aligned {
		size += dataAlign * l.n
	}
	s.allocate(l.n, size)
	room := s.mem
	rest, err := s.open(l, data)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return errExtra
	}
	if !s.mem.opened { // copied already, and room is far too large
		from := *s
		*s = set{}
		s.copyFrom(&from)
		return nil
	}
	s.mem = room
	if aligned {
		s.gather(unsafe.Pointer(unsafe.SliceData(data)), s.dataSize())
		return nil
	}
	// Only bitsets gain from being aligned, so the rest can be copied at once.
	s.mem.keep(copy(s.mem.free(), data[l.size():]))
	move(s.entries(), -uint32(l.size()))
	return nil
}

// open makes s, which is empty, the set at the start of data, which has layout l.
// If it returns an error, s is not fit for use until it is reset.
func (s *set) open(l layout, data []byte) (rest []byte, err error) {
	rest, err = s.openInPlace(l, data)
	if err != errOversized {
		return rest, err
	}
	s.reset()
	r := bytes.NewReader(data)
	if err := s.decode(r); err == io.ErrUnexpectedEOF {
		return nil, errShort
	} else if err != nil {
		return nil, err
	}
	return data[len(data)-r.Len():], nil
}

// openInPlace is open, except that it fails with errOversized if there are more than
// mostRuns runs in a container.
func (s *set) openInPlace(l layout, data []byte) (rest []byte, err error) {
	at := l.size()
	if len(data) < at {
		return nil, errShort
	}
	header := data[:at]
	if err := s.openHeader(l, header); err != nil {
		return nil, err
	}
	if native {
		s.mem = memory{chunk: unsafe.Pointer(unsafe.SliceData(data)), opened: true}
	}
	entries := s.entries()
	for i := range entries {
		c := container{shape: entries[i].shape}
		if !l.hasPosition(header, i, at) {
			return nil, errPosition
		}
		if c.kind == runsKind {
			if len(data)-at < 2 {
				return nil, errShort
			}
			c.len = le.Uint16(data[at:])
			if c.len == 0 {
				return nil, errNoRuns
			}
			if c.len > mostRuns {
				return nil, errOversized
			}
			at += 2
		}
		size := c.size()
		if len(data)-at < size {
			return nil, errShort
		}
		if native {
			c.data = unsafe.Pointer(&data[at])
		} else {
			c.data = s.mem.grab(size, dataAlign)
			copy(c.bytes(), data[at:])
			toNative(c.bytes(), c.kind)
			s.mem.keep(size)
		}
		entries[i] = s.mem.entry(&c)
		if err := c.check(); err != nil {
			return nil, err
		}
		at += size
	}
	return data[at:], nil
}

// Decode reads the encoding of one set from r into dst, reusing its memory, or
// into a new Bitmap if dst is nil. It never reads past the end of the set, so
// that sets can follow each other in a stream. It makes several small reads, so
// r should be buffered.
//
// Decode returns io.EOF if r is already at its end, and io.ErrUnexpectedEOF if r
// ends partway through the set. The memory it uses grows with what it has read,
// whatever sizes the data claims, and is at most 512 KiB ahead of that. If it
// fails, it returns nil and leaves dst empty.
//
// It is not a ReadFrom method because io.ReaderFrom promises to read until the
// end of the stream.
func Decode(dst *Bitmap, r io.Reader) (*Bitmap, error) {
	s := begin(dst, dst != nil)
	if err := s.decode(r); err != nil {
		if dst == nil {
			release(s)
		} else {
			s.reset()
		}
		return nil, err
	}
	return finish(dst, s), nil
}

// decode is open for a stream.
func (s *set) decode(r io.Reader) error {
	head := make([]byte, 4, 64)
	if _, err := io.ReadFull(r, head); err != nil {
		return err // io.EOF only if there was nothing at all
	}
	if uint16(le.Uint32(head)) != cookieRuns {
		var err error
		if head, err = readMore(r, head, 4); err != nil {
			return err
		}
	}
	l, err := parseStart(head)
	if err != nil {
		return err
	}
	if head, err = readMore(r, head, l.size()-len(head)); err != nil {
		return err
	}
	if err := s.openHeader(l, head); err != nil {
		return err
	}
	at := len(head)
	entries := s.entries()
	for i := range entries {
		c := container{shape: entries[i].shape}
		if !l.hasPosition(head, i, at) {
			return errPosition
		}
		if c.kind == runsKind {
			count := head[:2] // over the cookie, which has been read
			if err := readFull(r, count); err != nil {
				return err
			}
			c.len = le.Uint16(count)
			if c.len == 0 {
				return errNoRuns
			}
			at += 2
		}
		size := c.size()
		var oversized []run
		switch {
		case c.kind == runsKind && c.len > mostRuns:
			oversized = s.mem.grabRuns(int(c.len))
			c.data = unsafe.Pointer(unsafe.SliceData(oversized))
		case c.kind == bitsKind:
			c.data = s.mem.grab(size, bitsAlign)
		default:
			c.data = s.mem.grab(size, dataAlign)
		}
		if err := readFull(r, c.bytes()); err != nil {
			return err
		}
		if !native {
			toNative(c.bytes(), c.kind)
		}
		if err := c.check(); err != nil {
			return err
		}
		if oversized != nil {
			c = s.mem.storeRuns(oversized, len(oversized), int(c.card))
		} else {
			s.mem.keep(size)
		}
		entries[i] = s.mem.entry(&c)
		at += size
	}
	return nil
}

// readFull is io.ReadFull where the end of r is always unexpected.
func readFull(r io.Reader, buf []byte) error {
	_, err := io.ReadFull(r, buf)
	if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	return err
}

// readMore appends n bytes from r to buf. It reads a little at a time so that a
// false claim of a large size does not cost much memory.
func readMore(r io.Reader, buf []byte, n int) ([]byte, error) {
	for n > 0 {
		k := min(n, 4096)
		at := len(buf)
		buf = append(buf, make([]byte, k)...)
		if err := readFull(r, buf[at:]); err != nil {
			return nil, err
		}
		n -= k
	}
	return buf, nil
}

// parseStart reads the cookie and the number of containers.
func parseStart(data []byte) (layout, error) {
	if len(data) < 4 {
		return layout{}, errShort
	}
	cookie := le.Uint32(data)
	if uint16(cookie) == cookieRuns {
		return newLayout(int(cookie>>16)+1, true), nil
	}
	if cookie != cookiePlain {
		return layout{}, errCookie
	}
	if len(data) < 8 {
		return layout{}, errShort
	}
	n := le.Uint32(data[4:])
	if n > containerSpan {
		return layout{}, errCount
	}
	return newLayout(int(n), false), nil
}

// openHeader gives s, which is empty, the containers that the header describes.
// Their data has no place yet, and those of runs have no length, which is not in the
// header.
func (s *set) openHeader(l layout, header []byte) error {
	s.reserve(l.n)
	entries, keys := s.extend(l.n)
	flags := header[4:][:l.flags]
	descriptors := header[l.flagsAt()+l.flags:]
	last := -1
	for i := range entries {
		d := le.Uint32(descriptors[4*i:])
		key := int(uint16(d))
		if key <= last {
			return errKeys
		}
		last = key
		keys[i] = uint16(key)

		c := shape{card: int32(d>>16) + 1}
		switch {
		case len(flags) > 0 && flags[i/8]>>(i%8)&1 != 0:
			c.kind = runsKind
		case c.card <= arrayMax:
			c.kind, c.len = arrayKind, uint16(c.card)
		default:
			c.kind, c.len = bitsKind, bitsWords
		}
		entries[i] = entry{shape: c}
	}
	return nil
}

// anyBits reports whether the data, which starts with a whole header, says that it
// has a bitset.
func (l layout) anyBits(data []byte) bool {
	flags := data[4:][:l.flags]
	descriptors := data[l.flagsAt()+l.flags:][:4*l.n]
	for i := range l.n {
		if int(le.Uint16(descriptors[4*i+2:])) >= arrayMax &&
			(len(flags) == 0 || flags[i/8]>>(i%8)&1 == 0) {
			return true
		}
	}
	return false
}

// hasPosition reports whether the header agrees that the data of container i
// starts at the given position.
func (l layout) hasPosition(header []byte, i, at int) bool {
	return !l.hasOffsets() || uint64(le.Uint32(header[l.size()-4*(l.n-i):])) == uint64(at)
}

// check reports whether the data of c, which came from outside, is in order and
// has the number of values that the header said.
func (c *container) check() error {
	switch c.kind {
	case arrayKind:
		if !increasing(c.array()) {
			return errArray
		}
	case bitsKind:
		if popcount(c.bits()[:]) != int(c.card) {
			return errBitsCount
		}
	default:
		card, ok := checkRuns(c.runs())
		if !ok {
			return errRuns
		}
		if card != int(c.card) {
			return errRunsCount
		}
	}
	return nil
}
