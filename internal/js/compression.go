package js

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"fmt"
	"io"
	"iter"
	"runtime"

	"github.com/dop251/goja"
)

// CompressionStream/DecompressionStream (Compression Streams spec) are a
// TransformStream in the API prelude over the codec natives here: the stdlib
// gzip/zlib/flate implementations, driven one chunk at a time.
//
// The stdlib decompressors pull their input from an io.Reader and treat running
// out of it as the end of the data, so a decompressor cannot be paused between
// chunks and resumed. Each DecompressionStream therefore runs its decompressor
// as a coroutine (iter.Pull): the reader it pulls from parks the coroutine when
// the chunk it was given is used up, and the loop goroutine resumes it with the
// next chunk. Only one side runs at a time, the coroutine never touches the
// runtime, and every native here is called by page JS, so all of it is on-loop.
//
// Page JS chooses the input, so a small chunk can expand without bound. Every
// piece of decompressed output is charged to the render's (or live dispatch's)
// download budget (ADR 0009) before it is copied out, and a stream also stops
// at maxInflateStream on its own, which bounds the paths with no budget (no
// networking, or --js-max-bytes 0 lifting it). Past either, the stream errors
// with a TypeError and the overflow is recorded in the render diagnostics;
// nothing beyond one inflatePiece is decoded past the limit.
const (
	// inflatePiece is the most decompressed output produced between two budget
	// charges — the size of one output chunk handed to page JS.
	inflatePiece = 16 << 10
	// maxInflateStream caps one stream's decompressed output, equal to the
	// default whole-render download budget.
	maxInflateStream = 64 << 20
)

var (
	errCodecTrailing  = errors.New("trailing data after the end of the compressed stream")
	errCodecTruncated = errors.New("the compressed input ended before the end of the stream")
	errCodecClosed    = errors.New("the stream was closed")
	errCodecStopped   = errors.New("decompression stopped")
)

// codecFormat reports whether format is one of the spec's CompressionFormat values.
func codecFormat(format string) bool {
	return format == "gzip" || format == "deflate" || format == "deflate-raw"
}

// installCompression binds __unblinkCodec(mode, format), which the API prelude
// captures and deletes. It returns a codec handle with push(buffer, offset,
// length) and finish(), each returning the output produced as an array of
// ArrayBuffers (throwing a TypeError on bad input), and close(), which releases
// it. The budget is read when output is charged, not here, so a prepared
// runtime binds it like any other page state.
func (b *bridge) installCompression() {
	vm := b.vm
	_ = vm.Set("__unblinkCodec", func(call goja.FunctionCall) goja.Value {
		mode, format := call.Argument(0).String(), call.Argument(1).String()
		if !codecFormat(format) {
			panic(vm.NewTypeError("Unsupported compression format: '%s'", format))
		}
		name := "CompressionStream"
		var c codec = &deflater{format: format}
		if mode == "decompress" {
			name = "DecompressionStream"
			c = newInflater(format, b.chargeInflate)
		}
		result := func(out [][]byte, err error) goja.Value {
			if err != nil {
				var budget *inflateBudgetError
				if errors.As(err, &budget) {
					b.recordError(fmt.Errorf("%s: %w", name, err))
				}
				panic(vm.NewTypeError("%s: %s", name, err.Error()))
			}
			arr := make([]interface{}, len(out))
			for i, p := range out {
				arr[i] = vm.NewArrayBuffer(p)
			}
			return vm.ToValue(arr)
		}
		h := vm.NewObject()
		_ = h.Set("push", func(call goja.FunctionCall) goja.Value {
			return result(c.push(codecInput(vm, call)))
		})
		_ = h.Set("finish", func(goja.FunctionCall) goja.Value { return result(c.finish()) })
		_ = h.Set("close", func(goja.FunctionCall) goja.Value { c.close(); return goja.Undefined() })
		return h
	})
}

// codecInput is the byte range push was called with: an ArrayBuffer, an offset
// and a length (the prelude passes a view's buffer, so no copy is made). The
// bytes alias page memory and are only read during the call.
func codecInput(vm *goja.Runtime, call goja.FunctionCall) []byte {
	ab, ok := call.Argument(0).Export().(goja.ArrayBuffer)
	if !ok {
		panic(vm.NewTypeError("The provided value is not of type '(ArrayBuffer or ArrayBufferView)'"))
	}
	buf := ab.Bytes()
	off, n := call.Argument(1).ToInteger(), call.Argument(2).ToInteger()
	if off < 0 || n < 0 || off > int64(len(buf)) || n > int64(len(buf))-off {
		panic(vm.NewTypeError("The provided ArrayBufferView is out of bounds"))
	}
	return buf[off : off+n]
}

// inflateBudgetError is a stream stopped by the byte budget or the per-stream cap.
type inflateBudgetError struct{ err error }

func (e *inflateBudgetError) Error() string {
	return "decompressed output exceeds the JavaScript byte budget: " + e.err.Error()
}

// chargeInflate charges n decompressed bytes to the page's download budget.
func (b *bridge) chargeInflate(n int) error { return chargeBytes(b.transport, int64(n)) }

type codec interface {
	push(in []byte) ([][]byte, error)
	finish() ([][]byte, error)
	close()
}

// deflater is a CompressionStream's encoder. Compression output is no larger
// than its input plus framing, so it is not charged to the budget.
type deflater struct {
	format string
	buf    bytes.Buffer
	w      io.WriteCloser
	done   bool
}

func (d *deflater) open() {
	if d.w != nil {
		return
	}
	switch d.format {
	case "gzip":
		d.w = gzip.NewWriter(&d.buf)
	case "deflate":
		d.w = zlib.NewWriter(&d.buf)
	default:
		d.w, _ = flate.NewWriter(&d.buf, flate.DefaultCompression) // only fails on a bad level
	}
}

func (d *deflater) push(in []byte) ([][]byte, error) {
	if d.done {
		return nil, errCodecClosed
	}
	d.open()
	_, _ = d.w.Write(in) // a bytes.Buffer never fails a write
	return d.take(), nil
}

func (d *deflater) finish() ([][]byte, error) {
	if d.done {
		return nil, errCodecClosed
	}
	d.open()
	_ = d.w.Close()
	out := d.take()
	d.close()
	return out, nil
}

func (d *deflater) close() { d.done, d.w = true, nil }

func (d *deflater) take() [][]byte {
	if d.buf.Len() == 0 {
		return nil
	}
	out := bytes.Clone(d.buf.Bytes())
	d.buf.Reset()
	return [][]byte{out}
}

// inflateEvent is one step of a decompressor coroutine.
type inflateEvent struct {
	out  []byte // decompressed bytes, valid until the coroutine is resumed
	err  error  // the input is not valid compressed data
	need bool   // the current chunk is used up
	end  bool   // the compressed stream ended
}

// inflateFeed is the reader a decompressor coroutine pulls from. It hands out
// the chunk the loop goroutine supplied and parks the coroutine when that runs
// out. ReadByte makes it a flate.Reader, so no decompressor wraps it in a
// read-ahead buffer: bytes left in it after the stream ends are trailing data.
type inflateFeed struct {
	in      []byte
	eof     bool // finish was called: no more input will come
	yield   func(inflateEvent) bool
	stopped bool
}

func (f *inflateFeed) emit(ev inflateEvent) bool {
	if f.stopped || !f.yield(ev) {
		f.stopped = true
		return false
	}
	return true
}

func (f *inflateFeed) fill() error {
	for len(f.in) == 0 {
		if f.eof {
			return io.EOF
		}
		if !f.emit(inflateEvent{need: true}) {
			return errCodecStopped
		}
	}
	return nil
}

func (f *inflateFeed) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := f.fill(); err != nil {
		return 0, err
	}
	n := copy(p, f.in)
	f.in = f.in[n:]
	return n, nil
}

func (f *inflateFeed) ReadByte() (byte, error) {
	if err := f.fill(); err != nil {
		return 0, err
	}
	c := f.in[0]
	f.in = f.in[1:]
	return c, nil
}

// inflateSeq is the decompressor coroutine's body. It captures only the feed —
// not the inflater — so an inflater page JS dropped without closing becomes
// unreachable and its cleanup can stop the coroutine.
func inflateSeq(format string, feed *inflateFeed) iter.Seq[inflateEvent] {
	return func(yield func(inflateEvent) bool) {
		feed.yield = yield
		var r io.Reader
		switch format {
		case "gzip":
			zr, err := gzip.NewReader(feed)
			if err != nil {
				feed.emit(inflateEvent{err: err})
				return
			}
			zr.Multistream(false) // a second member is trailing data, as in browsers
			r = zr
		case "deflate":
			zr, err := zlib.NewReader(feed)
			if err != nil {
				feed.emit(inflateEvent{err: err})
				return
			}
			r = zr
		default:
			r = flate.NewReader(feed)
		}
		buf := make([]byte, inflatePiece)
		for {
			n, err := r.Read(buf)
			if n > 0 && !feed.emit(inflateEvent{out: buf[:n]}) {
				return
			}
			switch {
			case err == io.EOF:
				feed.emit(inflateEvent{end: true})
				return
			case err != nil:
				feed.emit(inflateEvent{err: err})
				return
			}
		}
	}
}

// inflater is a DecompressionStream's decoder.
type inflater struct {
	format string
	charge func(n int) error
	feed   *inflateFeed
	next   func() (inflateEvent, bool)
	stop   func()
	total  int64
	ended  bool
	failed error
}

func newInflater(format string, charge func(int) error) *inflater {
	return &inflater{format: format, charge: charge, feed: &inflateFeed{}}
}

// start creates the coroutine on first use, so a stream that is never written
// to costs nothing.
func (z *inflater) start() {
	if z.next != nil {
		return
	}
	z.next, z.stop = iter.Pull(inflateSeq(z.format, z.feed))
	runtime.AddCleanup(z, func(stop func()) { stop() }, z.stop)
}

func (z *inflater) push(in []byte) ([][]byte, error) {
	if z.failed != nil {
		return nil, z.failed
	}
	if len(in) == 0 {
		return nil, nil
	}
	if z.ended {
		return nil, z.fail(errCodecTrailing)
	}
	z.start()
	z.feed.in = in
	defer func() { z.feed.in = nil }() // never keep page memory past the call
	return z.drain()
}

func (z *inflater) finish() ([][]byte, error) {
	if z.failed != nil {
		return nil, z.failed
	}
	if z.ended {
		return nil, nil
	}
	z.start()
	z.feed.eof = true
	out, err := z.drain()
	if err != nil {
		return nil, err
	}
	if !z.ended {
		return nil, z.fail(errCodecTruncated)
	}
	return out, nil
}

func (z *inflater) close() {
	if z.stop != nil {
		z.stop()
	}
	if z.failed == nil && !z.ended {
		z.failed = errCodecClosed
	}
}

// drain resumes the coroutine until it has used up the current input (or, after
// finish, reached the end), collecting the output it produces.
func (z *inflater) drain() ([][]byte, error) {
	var out [][]byte
	for {
		ev, ok := z.next()
		switch {
		case !ok:
			return nil, z.fail(errCodecClosed)
		case ev.need:
			return out, nil
		case ev.err != nil:
			if errors.Is(ev.err, io.ErrUnexpectedEOF) || errors.Is(ev.err, io.EOF) {
				return nil, z.fail(errCodecTruncated)
			}
			return nil, z.fail(ev.err)
		case ev.end:
			z.ended = true
			z.stop()
			if len(z.feed.in) > 0 {
				return nil, z.fail(errCodecTrailing)
			}
			return out, nil
		}
		z.total += int64(len(ev.out))
		if z.total > maxInflateStream {
			return nil, z.fail(&inflateBudgetError{fmt.Errorf("one stream may produce at most %d bytes", maxInflateStream)})
		}
		if err := z.charge(len(ev.out)); err != nil {
			return nil, z.fail(&inflateBudgetError{err})
		}
		out = append(out, bytes.Clone(ev.out))
	}
}

func (z *inflater) fail(err error) error {
	z.failed = err
	if z.stop != nil {
		z.stop()
	}
	return err
}
