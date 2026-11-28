package js_test

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/christopherdavenport/unblink/internal/js"
)

// compressGo compresses data in format with the stdlib, for feeding page JS.
func compressGo(t *testing.T, format string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	var w io.WriteCloser
	switch format {
	case "gzip":
		w = gzip.NewWriter(&buf)
	case "deflate":
		w = zlib.NewWriter(&buf)
	default:
		w, _ = flate.NewWriter(&buf, flate.BestCompression)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func decompressGo(t *testing.T, format string, data []byte) []byte {
	t.Helper()
	var r io.Reader
	var err error
	switch format {
	case "gzip":
		r, err = gzip.NewReader(bytes.NewReader(data))
	case "deflate":
		r, err = zlib.NewReader(bytes.NewReader(data))
	default:
		r = flate.NewReader(bytes.NewReader(data))
	}
	if err != nil {
		t.Fatalf("%s header: %v", format, err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("%s: %v", format, err)
	}
	return out
}

// codecJS defines helpers for the compression tests: b64 → bytes and back, and
// run(), which writes chunks to a transform pair and resolves with its output.
const codecJS = `
	var fromB64 = function (s) { var bin = atob(s), u = new Uint8Array(bin.length); for (var i = 0; i < bin.length; i++) u[i] = bin.charCodeAt(i); return u; };
	var toB64 = function (u) { var s = ''; for (var i = 0; i < u.length; i++) s += String.fromCharCode(u[i]); return btoa(s); };
	var run = function (pair, chunks) {
		var w = pair.writable.getWriter();
		chunks.forEach(function (c) { w.write(c).catch(function () {}); });
		w.close().catch(function () {});
		return new Response(pair.readable).arrayBuffer().then(function (ab) { return new Uint8Array(ab); });
	};
	var fail = function (e) { done('ERR ' + (e && e.name) + ': ' + (e && e.message)); };
`

var codecFormats = []string{"gzip", "deflate", "deflate-raw"}

const codecText = "The quick brown fox jumps over the lazy dog. Ünïcödé ✓ — "

// Each format round-trips through the page's own streams, and each side
// interoperates with the stdlib: what the page compresses Go can read, and
// what Go compresses the page can read.
func TestCompressionStreamRoundTrip(t *testing.T) {
	text := strings.Repeat(codecText, 200)
	for _, f := range codecFormats {
		t.Run(f, func(t *testing.T) {
			got := evalJS(t, ``, codecJS+`
				var input = new TextEncoder().encode(`+"`"+text+"`"+`);
				run(new CompressionStream('`+f+`'), [input.subarray(0, 100), input.subarray(100)]).then(function (z) {
					return run(new DecompressionStream('`+f+`'), [z]).then(function (back) {
						done(new TextDecoder().decode(back) === `+"`"+text+"`"+` ? 'ok ' + toB64(z) : 'mismatch');
					});
				}).catch(fail);`)
			if !strings.HasPrefix(got, "ok ") {
				t.Fatalf("round trip: %q", got)
			}
			z, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(got, "ok "))
			if err != nil {
				t.Fatal(err)
			}
			if len(z) >= len(text) {
				t.Errorf("compressed %d bytes to %d: not compressed", len(text), len(z))
			}
			if back := decompressGo(t, f, z); string(back) != text {
				t.Errorf("stdlib could not read the page's %s output", f)
			}
			in := base64.StdEncoding.EncodeToString(compressGo(t, f, []byte(text)))
			got = evalJS(t, ``, codecJS+`
				run(new DecompressionStream('`+f+`'), [fromB64('`+in+`')]).then(function (out) {
					done(new TextDecoder().decode(out) === `+"`"+text+"`"+` ? 'ok' : 'mismatch');
				}).catch(fail);`)
			if got != "ok" {
				t.Errorf("decompress stdlib %s: %q", f, got)
			}
		})
	}
}

// Input split into single bytes decompresses the same as one chunk: the decoder
// resumes where each chunk left it.
func TestDecompressionStreamByteByByte(t *testing.T) {
	text := strings.Repeat(codecText, 20)
	for _, f := range codecFormats {
		t.Run(f, func(t *testing.T) {
			in := base64.StdEncoding.EncodeToString(compressGo(t, f, []byte(text)))
			got := evalJS(t, ``, codecJS+`
				var z = fromB64('`+in+`'), chunks = [];
				for (var i = 0; i < z.length; i++) chunks.push(z.slice(i, i + 1));
				chunks.splice(3, 0, new Uint8Array(0)); // an empty chunk is no input
				chunks.push(new DataView(new ArrayBuffer(0)));
				run(new DecompressionStream('`+f+`'), chunks).then(function (out) {
					done(new TextDecoder().decode(out) === `+"`"+text+"`"+` ? 'ok' : 'mismatch ' + out.length);
				}).catch(fail);`)
			if got != "ok" {
				t.Errorf("%s byte-by-byte: %q", f, got)
			}
		})
	}
}

func TestCompressionStreamConstruction(t *testing.T) {
	got := evalJS(t, ``, `
		var out = [];
		var tryNew = function (f) { try { f(); out.push('ok'); } catch (e) { out.push(e.name); } };
		tryNew(function () { new CompressionStream('br'); });
		tryNew(function () { new DecompressionStream('GZIP'); });
		tryNew(function () { new DecompressionStream(); });
		tryNew(function () { CompressionStream('gzip'); });
		tryNew(function () { new DecompressionStream('deflate-raw'); });
		var cs = new CompressionStream('gzip');
		out.push(cs.readable instanceof ReadableStream, cs.writable instanceof WritableStream, typeof DecompressionStream);
		return out.join(',');`)
	if want := "TypeError,TypeError,TypeError,TypeError,ok,true,true,function"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A chunk that is not a BufferSource, corrupt data, truncated input, an empty
// stream and data after the end each error the stream with a TypeError.
func TestDecompressionStreamBadInput(t *testing.T) {
	gz := compressGo(t, "gzip", []byte(codecText))
	df := compressGo(t, "deflate", []byte(codecText))
	corrupt := append([]byte(nil), df...)
	corrupt[len(corrupt)-2] ^= 0xff // breaks the Adler-32 trailer
	b := func(p []byte) string { return base64.StdEncoding.EncodeToString(p) }
	cases := []struct {
		name, format, chunks, want string
	}{
		{"string chunk", "gzip", `['not bytes']`, "not of type"},
		{"bad header", "gzip", `[new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12])]`, "invalid header"},
		{"bad checksum", "deflate", `[fromB64('` + b(corrupt) + `')]`, "invalid checksum"},
		{"truncated", "gzip", `[fromB64('` + b(gz[:len(gz)-6]) + `')]`, "ended before"},
		{"truncated raw", "deflate-raw", `[fromB64('` + b(compressGo(t, "deflate-raw", []byte(codecText))[:10]) + `')]`, "ended before"},
		{"empty", "deflate", `[]`, "ended before"},
		{"trailing in chunk", "gzip", `[fromB64('` + b(append(append([]byte(nil), gz...), 'x')) + `')]`, "trailing data"},
		{"trailing chunk", "deflate", `[fromB64('` + b(df) + `'), new Uint8Array([0])]`, "trailing data"},
		{"second gzip member", "gzip", `[fromB64('` + b(append(append([]byte(nil), gz...), gz...)) + `')]`, "trailing data"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := evalJS(t, ``, codecJS+`
				run(new DecompressionStream('`+c.format+`'), `+c.chunks+`).then(function (out) { done('resolved ' + out.length); }, fail);`)
			if !strings.HasPrefix(got, "ERR TypeError") || !strings.Contains(got, c.want) {
				t.Errorf("got %q, want a TypeError about %q", got, c.want)
			}
		})
	}
}

// Response.body pipes through a DecompressionStream like a browser's.
func TestDecompressionStreamPipeThroughResponseBody(t *testing.T) {
	in := base64.StdEncoding.EncodeToString(compressGo(t, "gzip", []byte(`{"state":"hydrated"}`)))
	got := evalJS(t, ``, codecJS+`
		var body = new Response(fromB64('`+in+`')).body.pipeThrough(new DecompressionStream('gzip'));
		new Response(body).json().then(function (j) { done(j.state); }).catch(fail);`)
	if got != "hydrated" {
		t.Errorf("got %q", got)
	}
	// The reverse direction, read with a reader as a page would.
	got = evalJS(t, ``, codecJS+`
		var r = new Blob(['abc'.repeat(1000)]).stream().pipeThrough(new CompressionStream('deflate')).pipeThrough(new DecompressionStream('deflate')).getReader();
		var n = 0;
		(function pump() { r.read().then(function (x) { if (x.done) { done(n); return; } n += x.value.length; pump(); }, fail); })();`)
	if got != "3000" {
		t.Errorf("round trip through Blob.stream: %q", got)
	}
}

// capTransport is a download budget of cap bytes with no network behind it.
type capTransport struct {
	mu      sync.Mutex
	cap     int64
	charged int64
}

func (c *capTransport) Do(_ context.Context, _ string, url string, _ map[string]string, _ []byte) (*js.Response, error) {
	return &js.Response{Status: 404, FinalURL: url}, nil
}

func (c *capTransport) ChargeBytes(n int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.charged >= c.cap {
		return errors.New("download budget exceeded")
	}
	c.charged += n
	return nil
}

// bomb is n zero bytes compressed: about a thousandth of n on the wire.
func bomb(t *testing.T, format string, n int) []byte {
	t.Helper()
	return compressGo(t, format, make([]byte, n))
}

// A decompression bomb stops at the byte budget: the stream errors with a
// TypeError, the overflow is in the render diagnostics, and the decoder ran
// only one piece past the budget.
func TestDecompressionStreamBombHitsBudget(t *testing.T) {
	const budget = 64 << 10
	in := base64.StdEncoding.EncodeToString(bomb(t, "gzip", 32<<20))
	tr := &capTransport{cap: budget}
	got, diag := evalIn(t, "", ``, codecJS+`
		run(new DecompressionStream('gzip'), [fromB64('`+in+`')]).then(function (out) { done('resolved ' + out.length); }, fail);`, js.Env{Transport: tr})
	if !strings.HasPrefix(got, "ERR TypeError") || !strings.Contains(got, "byte budget") {
		t.Errorf("got %q, want a byte-budget TypeError", got)
	}
	if tr.charged > budget+16<<10 {
		t.Errorf("charged %d bytes against a %d-byte budget", tr.charged, budget)
	}
	recorded := false
	for _, e := range diag.Errors {
		recorded = recorded || strings.Contains(e, "DecompressionStream") && strings.Contains(e, "byte budget")
	}
	if !recorded {
		t.Errorf("overflow not recorded in diagnostics: %v", diag.Errors)
	}
}

// The decoder allocates in proportion to what it was allowed to produce, not to
// what the input would expand to.
func TestDecompressionStreamBombAllocation(t *testing.T) {
	const budget = 64 << 10
	in := bomb(t, "deflate", 256<<20)
	charged := 0
	charge := func(n int) error {
		if charged >= budget {
			return errors.New("download budget exceeded")
		}
		charged += n
		return nil
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	n, err := js.InflateChunks("deflate", in, 4096, charge)
	runtime.ReadMemStats(&after)
	if err == nil || !strings.Contains(err.Error(), "byte budget") {
		t.Fatalf("err = %v, want the byte budget", err)
	}
	if n > budget+16<<10 {
		t.Errorf("produced %d bytes past a %d-byte budget", n, budget)
	}
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 4<<20 {
		t.Errorf("allocated %d bytes decoding a 256 MiB bomb under a 64 KiB budget", alloc)
	}
}

// Without a budget a single stream still stops at its own cap.
func TestDecompressionStreamPerStreamCap(t *testing.T) {
	in := bomb(t, "deflate-raw", 80<<20)
	n, err := js.InflateChunks("deflate-raw", in, len(in), func(int) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("err = %v, want the per-stream cap", err)
	}
	if n > 64<<20 {
		t.Errorf("produced %d bytes", n)
	}
}

// A stream the page drops mid-input, or cancels, does not keep its decoder.
func TestDecompressionStreamCancelReleases(t *testing.T) {
	half := compressGo(t, "gzip", []byte(strings.Repeat(codecText, 50)))
	in := base64.StdEncoding.EncodeToString(half[:len(half)/2])
	got := evalJS(t, ``, codecJS+`
		var ds = new DecompressionStream('gzip');
		var w = ds.writable.getWriter(), r = ds.readable.getReader();
		w.write(fromB64('`+in+`')).then(function () { return r.cancel('bored'); }).then(function () {
			return w.write(new Uint8Array([1]));
		}).then(function () { done('wrote after cancel'); }, function (e) { done('rejected ' + e.name); });`)
	if got != "rejected TypeError" {
		t.Errorf("got %q", got)
	}
}

// A decoder the page drops mid-stream, never finished or cancelled, does not
// leave its coroutine parked once the runtime lets go of it.
func TestDecompressionStreamAbandonedDecoderIsCollected(t *testing.T) {
	z := compressGo(t, "gzip", []byte(strings.Repeat(codecText, 50)))
	runtime.GC()
	base := runtime.NumGoroutine()
	for range 20 {
		if err := js.AbandonInflater("gzip", z[:len(z)/2]); err != nil {
			t.Fatal(err)
		}
	}
	if runtime.NumGoroutine() < base+20 {
		t.Skip("decoders did not park a goroutine each; nothing to collect")
	}
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > base && time.Now().Before(deadline) {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > base {
		t.Errorf("%d goroutines after collection, %d before the decoders", n, base)
	}
}
