package js

// InflateChunks runs a DecompressionStream's decoder over in, fed chunk bytes at
// a time, charging each output piece to charge. It returns the number of bytes
// decompressed. Test-only: lets a test bound the decoder's allocations without a
// whole render around it.
func InflateChunks(format string, in []byte, chunk int, charge func(int) error) (int, error) {
	z := newInflater(format, charge)
	total := 0
	count := func(out [][]byte) {
		for _, p := range out {
			total += len(p)
		}
	}
	for len(in) > 0 {
		n := min(chunk, len(in))
		out, err := z.push(in[:n])
		if err != nil {
			return total, err
		}
		count(out)
		in = in[n:]
	}
	out, err := z.finish()
	count(out)
	return total, err
}

// AbandonInflater pushes in to a fresh decoder and drops it without finishing
// or closing it, as a page that loses interest in a stream does.
func AbandonInflater(format string, in []byte) error {
	_, err := newInflater(format, func(int) error { return nil }).push(in)
	return err
}
