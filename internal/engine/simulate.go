package engine

import (
	"container/heap"
	"math"
	"math/rand/v2"
	"time"

	"github.com/betulaydurmuss/loadline/internal/plan"
)

// Responder stands in for a target in a simulated run. inFlight is how
// many requests the target is already working on. It returns how long the
// answer took, its status, and an error class when there was no answer.
type Responder func(req *plan.Request, inFlight int, rng *rand.Rand) (took time.Duration, status int, err string, bytes int64)

// Simulate runs the plan on a virtual clock against a model of a target
// and returns the summary a real run would have produced. Nothing is sent;
// it takes milliseconds however long the plan is.
func Simulate(p *plan.Plan, started time.Time, seed uint64, respond Responder) *Summary {
	rng := rand.New(rand.NewPCG(seed, seed+1)) //nolint:gosec // demo data
	rec := NewRecorder()
	length := p.Length()
	ends := &endHeap{}
	var seq uint64
	one := func(due time.Duration) time.Duration {
		for ends.Len() > 0 && (*ends)[0] <= due {
			heap.Pop(ends)
		}
		// In the open model a request waits for a free slot, as in Run.
		sent := due
		for p.Model() == plan.Open && ends.Len() >= p.MaxInFlight {
			sent = max(sent, heap.Pop(ends).(time.Duration))
		}
		if sent-due > p.Timeout.Duration {
			rec.Drop(due)
			return 0
		}
		inFlight := ends.Len()
		rec.Gauge(sent, inFlight+1)
		seq++
		req := p.Pick(rng.Float64())
		took, status, errClass, bytes := respond(req, inFlight, rng)
		if took > p.Timeout.Duration {
			took, status, errClass, bytes = p.Timeout.Duration, 0, ErrTimeout, 0
		}
		heap.Push(ends, sent+took)
		rec.Add(Sample{
			Due: due, Latency: sent - due + took, Service: took, TTFB: took * 9 / 10,
			Name: req.Name, Status: status, Err: errClass,
			OK:    errClass == "" && req.Expected(status),
			Bytes: bytes, Reused: seq > 8 && rng.Float64() > 0.002,
		})
		return took
	}

	if p.Model() == plan.Closed {
		// Each user sends its next request when the last one is answered
		// (plus the think time); users come and go every 100ms.
		var next []time.Duration
		const slice = 100 * time.Millisecond
		for at := time.Duration(0); at < length; at += slice {
			want := int(math.Round(p.Level(at)))
			for len(next) < want {
				next = append(next, at+time.Duration(rng.Int64N(int64(slice))))
			}
			next = next[:want]
			for i := range next {
				for next[i] < at+slice && next[i] < length {
					took := one(next[i])
					next[i] += took + p.Think.Duration
				}
			}
		}
	} else {
		for due := time.Duration(0); due < length; {
			rate := p.Level(due)
			if rate <= 0 {
				due += 10 * time.Millisecond
				continue
			}
			one(due)
			gap := time.Duration(rng.ExpFloat64() * float64(time.Second) / rate)
			due += max(gap, time.Microsecond)
		}
	}
	s := rec.Summary(p, started, started.Add(length))
	s.Simulated = true
	return s
}

type endHeap []time.Duration

func (h endHeap) Len() int           { return len(h) }
func (h endHeap) Less(i, j int) bool { return h[i] < h[j] }
func (h endHeap) Swap(i, j int)      { h[i], h[j] = h[j], h[i] }
func (h *endHeap) Push(x any)        { *h = append(*h, x.(time.Duration)) }
func (h *endHeap) Pop() any {
	old := *h
	v := old[len(old)-1]
	*h = old[:len(old)-1]
	return v
}
