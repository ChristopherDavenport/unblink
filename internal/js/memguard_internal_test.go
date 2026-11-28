package js

import (
	"runtime/metrics"
	"testing"
	"time"
)

// The guard's decision on fake readings: a reading over the threshold is
// confirmed after a collection, and only a heap still over it counts.
func TestMemGuardOverLimitConfirmsAfterCollecting(t *testing.T) {
	const limit = 100 << 20
	threshold := uint64(limit / 10 * 9)
	cases := []struct {
		name     string
		readings []uint64 // successive samples
		ok       bool     // whether the gauge is available
		want     bool
		collects int
	}{
		{"under the threshold", []uint64{threshold}, true, false, 0},
		{"garbage: under after collecting", []uint64{threshold + 1, threshold - 1}, true, false, 1},
		{"live: still over after collecting", []uint64{2 * limit, threshold + 1}, true, true, 1},
		{"gauge unavailable", []uint64{2 * limit}, false, false, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			i, collects := 0, 0
			g := &memGuard{limit: limit, threshold: threshold,
				sample: func() (uint64, bool) {
					v := c.readings[min(i, len(c.readings)-1)]
					i++
					return v, c.ok
				},
				collect: func() { collects++ },
			}
			if got := g.overLimit(); got != c.want {
				t.Errorf("overLimit = %v, want %v", got, c.want)
			}
			if collects != c.collects {
				t.Errorf("collected %d times, want %d", collects, c.collects)
			}
		})
	}
}

// collectGarbage forces at most one collection per sample interval across the
// process, however many guards ask.
func TestCollectGarbageIsRateLimited(t *testing.T) {
	forced := func() uint64 {
		s := []metrics.Sample{{Name: "/gc/cycles/forced:gc-cycles"}}
		metrics.Read(s)
		return s[0].Value.Uint64()
	}
	forcedGC.mu.Lock()
	forcedGC.last = time.Time{}
	forcedGC.mu.Unlock()

	before := forced()
	for range 3 {
		collectGarbage()
	}
	if n := forced() - before; n != 1 {
		t.Errorf("three calls within an interval forced %d collections, want 1", n)
	}
	forcedGC.mu.Lock()
	forcedGC.last = time.Now().Add(-memGuardSampleInterval)
	forcedGC.mu.Unlock()
	collectGarbage()
	if n := forced() - before; n != 2 {
		t.Errorf("a call after the interval did not collect: %d forced, want 2", n)
	}
}
