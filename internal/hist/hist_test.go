package hist

import (
	"encoding/json"
	"math/rand/v2"
	"sort"
	"testing"
	"time"
)

func TestIndexBounds(t *testing.T) {
	prev := -1
	for v := uint64(0); v < 1<<20; v += 1 + v/97 {
		i := index(v)
		if i < prev {
			t.Fatalf("index(%d) = %d went backwards from %d", v, i, prev)
		}
		prev = i
		lo, hi := bounds(i)
		if v < lo || v > hi {
			t.Fatalf("value %d in bucket %d [%d, %d]", v, i, lo, hi)
		}
		if v >= 128 && float64(hi-lo) > float64(v)*0.016 {
			t.Fatalf("bucket %d [%d, %d] is wider than 1.6%% of %d", i, lo, hi, v)
		}
	}
	if index(maxValue) > 2048 {
		t.Fatalf("an hour needs %d buckets", index(maxValue))
	}
}

func TestQuantiles(t *testing.T) {
	var h H
	for i := 1; i <= 1000; i++ {
		h.Record(time.Duration(i) * time.Millisecond)
	}
	cases := map[float64]time.Duration{
		0.5:  500 * time.Millisecond,
		0.9:  900 * time.Millisecond,
		0.99: 990 * time.Millisecond,
	}
	for q, want := range cases {
		got := h.Quantile(q)
		if diff := got - want; diff < -want/60 || diff > want/60 {
			t.Errorf("q%.2f = %v, want about %v", q, got, want)
		}
	}
	if h.Quantile(0) != time.Millisecond || h.Quantile(1) != time.Second {
		t.Errorf("extremes %v %v", h.Quantile(0), h.Quantile(1))
	}
	if h.Count() != 1000 {
		t.Errorf("count %d", h.Count())
	}
	if m := h.Mean(); m < 500*time.Millisecond || m > 501*time.Millisecond {
		t.Errorf("mean %v", m)
	}
}

func TestQuantileAgainstSort(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	var h H
	vals := make([]time.Duration, 20000)
	for i := range vals {
		vals[i] = time.Duration(rng.ExpFloat64()*20e3) * time.Microsecond
		h.Record(vals[i])
	}
	sort.Slice(vals, func(i, j int) bool { return vals[i] < vals[j] })
	for _, q := range []float64{0.5, 0.75, 0.9, 0.95, 0.99, 0.999} {
		want := vals[int(q*float64(len(vals)))-1]
		got := h.Quantile(q)
		if diff := float64(got-want) / float64(want); diff < -0.02 || diff > 0.02 {
			t.Errorf("q%v = %v, exact %v", q, got, want)
		}
	}
}

func TestEmptyAndClamp(t *testing.T) {
	var h H
	if h.Quantile(0.5) != 0 || h.Mean() != 0 || h.Buckets(10) != nil {
		t.Fatal("empty histogram answered")
	}
	h.Record(-time.Second)
	h.Record(3 * time.Hour)
	if h.Min() != 0 || h.Max() != time.Hour {
		t.Fatalf("min %v max %v", h.Min(), h.Max())
	}
}

func TestMergeCloneReset(t *testing.T) {
	var a, b H
	a.RecordN(time.Millisecond, 3)
	b.RecordN(10*time.Second, 1)
	c := a.Clone()
	c.Merge(&b)
	c.Merge(nil)
	if c.Count() != 4 || c.Max() != 10*time.Second || c.Min() != time.Millisecond {
		t.Fatalf("merged %d %v %v", c.Count(), c.Min(), c.Max())
	}
	if a.Count() != 3 {
		t.Fatal("clone shares state")
	}
	c.Reset()
	if c.Count() != 0 || c.Quantile(0.5) != 0 {
		t.Fatal("reset kept values")
	}
	var empty H
	empty.Merge(&b)
	if empty.Min() != 10*time.Second {
		t.Fatalf("merge into empty: min %v", empty.Min())
	}
}

func TestBuckets(t *testing.T) {
	var h H
	for i := 1; i <= 100; i++ {
		h.Record(time.Duration(i) * time.Millisecond)
	}
	bs := h.Buckets(12)
	if len(bs) != 12 {
		t.Fatalf("%d buckets", len(bs))
	}
	var total uint64
	for i, b := range bs {
		total += b.Count
		if i > 0 && b.From < bs[i-1].From {
			t.Fatal("buckets out of order")
		}
	}
	if total != 100 {
		t.Fatalf("buckets hold %d", total)
	}
	var one H
	one.RecordN(5*time.Millisecond, 7)
	if bs := one.Buckets(5); len(bs) != 1 || bs[0].Count != 7 {
		t.Fatalf("single value: %+v", bs)
	}
}

func TestJSON(t *testing.T) {
	var h H
	for i := 0; i < 500; i++ {
		h.Record(time.Duration(i*i) * time.Microsecond)
	}
	b, err := json.Marshal(&h)
	if err != nil {
		t.Fatal(err)
	}
	var back H
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	for _, q := range []float64{0, 0.5, 0.99, 1} {
		if back.Quantile(q) != h.Quantile(q) {
			t.Fatalf("q%v: %v != %v", q, back.Quantile(q), h.Quantile(q))
		}
	}
	if back.Mean() != h.Mean() {
		t.Fatal("mean changed")
	}
	for _, bad := range []string{`{"n":2,"counts":[[1,1]]}`, `{"n":1,"counts":[[999999,1]]}`, `[`} {
		if err := json.Unmarshal([]byte(bad), &back); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
}
