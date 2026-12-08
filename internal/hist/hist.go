// Package hist records latencies in a log-linear histogram: exact below
// 128 microseconds and within about 1.5% above, in a few kilobytes however
// many values it holds.
package hist

import (
	"encoding/json"
	"fmt"
	"math"
	"math/bits"
	"time"
)

// sub is the number of buckets per doubling above the exact range.
const sub = 64

// maxValue caps what is recorded, in microseconds: one hour.
const maxValue = uint64(time.Hour / time.Microsecond)

// H is a latency histogram. The zero value is ready to use. It is not safe
// for concurrent use.
type H struct {
	counts []uint64
	n      uint64
	sum    float64 // microseconds
	min    uint64
	max    uint64
}

func index(v uint64) int {
	if v < 2*sub {
		return int(v)
	}
	e := bits.Len64(v) - 7
	return e*sub + int(v>>uint(e)) //nolint:gosec // e is small and positive
}

// bounds returns the smallest and largest value that land in bucket i.
func bounds(i int) (lo, hi uint64) {
	if i < 2*sub {
		return uint64(i), uint64(i) //nolint:gosec // i is not negative
	}
	e := uint(i/sub - 1)        //nolint:gosec // i >= 128
	m := uint64(i - int(e)*sub) //nolint:gosec // m is in [64, 128)
	return m << e, (m+1)<<e - 1
}

func micros(d time.Duration) uint64 {
	if d <= 0 {
		return 0
	}
	v := uint64(d / time.Microsecond) //nolint:gosec // d is positive
	return min(v, maxValue)
}

// Record adds one value.
func (h *H) Record(d time.Duration) { h.RecordN(d, 1) }

// RecordN adds the same value n times.
func (h *H) RecordN(d time.Duration, n uint64) {
	if n == 0 {
		return
	}
	v := micros(d)
	i := index(v)
	if i >= len(h.counts) {
		grown := make([]uint64, i+1)
		copy(grown, h.counts)
		h.counts = grown
	}
	h.counts[i] += n
	if h.n == 0 || v < h.min {
		h.min = v
	}
	if v > h.max {
		h.max = v
	}
	h.n += n
	h.sum += float64(v) * float64(n)
}

// Merge adds every value of o.
func (h *H) Merge(o *H) {
	if o == nil || o.n == 0 {
		return
	}
	if len(o.counts) > len(h.counts) {
		grown := make([]uint64, len(o.counts))
		copy(grown, h.counts)
		h.counts = grown
	}
	for i, c := range o.counts {
		h.counts[i] += c
	}
	if h.n == 0 || o.min < h.min {
		h.min = o.min
	}
	h.max = max(h.max, o.max)
	h.n += o.n
	h.sum += o.sum
}

// Reset empties the histogram and keeps its memory.
func (h *H) Reset() {
	clear(h.counts)
	h.n, h.sum, h.min, h.max = 0, 0, 0, 0
}

// Clone returns an independent copy.
func (h *H) Clone() *H {
	c := *h
	c.counts = append([]uint64(nil), h.counts...)
	return &c
}

// Count is the number of values recorded.
func (h *H) Count() uint64 { return h.n }

// Min is the smallest value recorded.
func (h *H) Min() time.Duration { return dur(h.min) }

// Max is the largest value recorded.
func (h *H) Max() time.Duration { return dur(h.max) }

// Mean is the average value.
func (h *H) Mean() time.Duration {
	if h.n == 0 {
		return 0
	}
	return time.Duration(h.sum / float64(h.n) * float64(time.Microsecond))
}

// Quantile returns the value below which a fraction q of the values lie,
// q in [0, 1]. It answers with the middle of the bucket that holds it,
// kept within the recorded minimum and maximum.
func (h *H) Quantile(q float64) time.Duration {
	if h.n == 0 {
		return 0
	}
	if q <= 0 {
		return dur(h.min)
	}
	if q >= 1 {
		return dur(h.max)
	}
	rank := uint64(math.Ceil(q * float64(h.n)))
	var seen uint64
	for i, c := range h.counts {
		seen += c
		if seen >= rank {
			lo, hi := bounds(i)
			v := lo + (hi-lo)/2
			return dur(min(max(v, h.min), h.max))
		}
	}
	return dur(h.max)
}

// Bucket is a range of values and how many fell in it.
type Bucket struct {
	From  time.Duration `json:"from"`
	To    time.Duration `json:"to"`
	Count uint64        `json:"count"`
}

// Buckets regroups the histogram into about n buckets of equal width on a
// logarithmic scale between the minimum and maximum, for drawing.
func (h *H) Buckets(n int) []Bucket {
	if h.n == 0 || n <= 0 {
		return nil
	}
	lo := math.Log(float64(max(h.min, 1)))
	hi := math.Log(float64(max(h.max, 1)) + 1)
	if h.min == h.max {
		return []Bucket{{From: dur(h.min), To: dur(h.max), Count: h.n}}
	}
	step := (hi - lo) / float64(n)
	out := make([]Bucket, n)
	for i := range out {
		out[i].From = dur(uint64(math.Exp(lo + step*float64(i))))
		out[i].To = dur(uint64(math.Exp(lo + step*float64(i+1))))
	}
	for i, c := range h.counts {
		if c == 0 {
			continue
		}
		a, b := bounds(i)
		mid := float64(max(a+(b-a)/2, 1))
		k := int((math.Log(mid) - lo) / step)
		out[min(max(k, 0), n-1)].Count += c
	}
	return out
}

func dur(us uint64) time.Duration {
	return time.Duration(us) * time.Microsecond //nolint:gosec // capped at one hour
}

// wire is the JSON form: the sum and extremes, and the buckets that are
// not empty as index and count pairs.
type wire struct {
	N      uint64      `json:"n"`
	Sum    float64     `json:"sum"`
	Min    uint64      `json:"min"`
	Max    uint64      `json:"max"`
	Counts [][2]uint64 `json:"counts"`
}

// MarshalJSON writes the histogram compactly.
func (h *H) MarshalJSON() ([]byte, error) {
	w := wire{N: h.n, Sum: h.sum, Min: h.min, Max: h.max, Counts: [][2]uint64{}}
	for i, c := range h.counts {
		if c > 0 {
			w.Counts = append(w.Counts, [2]uint64{uint64(i), c}) //nolint:gosec // i is not negative
		}
	}
	return json.Marshal(w)
}

// UnmarshalJSON reads what MarshalJSON wrote.
func (h *H) UnmarshalJSON(b []byte) error {
	var w wire
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*h = H{n: w.N, sum: w.Sum, min: w.Min, max: w.Max}
	var total uint64
	for _, p := range w.Counts {
		if p[0] > uint64(index(maxValue)) { //nolint:gosec // an index is never negative
			return fmt.Errorf("histogram bucket %d out of range", p[0])
		}
		i := int(p[0]) //nolint:gosec // checked above
		if i >= len(h.counts) {
			grown := make([]uint64, i+1)
			copy(grown, h.counts)
			h.counts = grown
		}
		h.counts[i] += p[1]
		total += p[1]
	}
	if total != h.n {
		return fmt.Errorf("histogram holds %d values but says %d", total, h.n)
	}
	return nil
}
