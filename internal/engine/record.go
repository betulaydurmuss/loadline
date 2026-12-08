// Package engine sends the load a plan describes and measures the answers.
package engine

import (
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/betulaydurmuss/loadline/internal/hist"
	"github.com/betulaydurmuss/loadline/internal/plan"
)

// Sample is one answered (or failed) request.
type Sample struct {
	// Due is when the request was meant to go, from the start of the run.
	Due time.Duration
	// Latency runs from Due to the end of the answer. In the open model it
	// includes any time the request waited to be sent, so a stalled server
	// cannot hide its stall by slowing the client down.
	Latency time.Duration
	// Service runs from the moment the request was sent.
	Service time.Duration
	// TTFB runs from sending to the first byte of the answer.
	TTFB   time.Duration
	Name   string
	Status int
	// Err classifies a request that got no answer; see Classify.
	Err    string
	OK     bool
	Bytes  int64
	Reused bool
}

// Percentiles summarise a histogram, in milliseconds.
type Percentiles struct {
	Min  float64 `json:"min"`
	Mean float64 `json:"mean"`
	P50  float64 `json:"p50"`
	P75  float64 `json:"p75"`
	P90  float64 `json:"p90"`
	P95  float64 `json:"p95"`
	P99  float64 `json:"p99"`
	P999 float64 `json:"p999"`
	Max  float64 `json:"max"`
}

func ms(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

// Of summarises a histogram.
func Of(h *hist.H) Percentiles {
	return Percentiles{
		Min: ms(h.Min()), Mean: ms(h.Mean()),
		P50: ms(h.Quantile(0.5)), P75: ms(h.Quantile(0.75)), P90: ms(h.Quantile(0.9)),
		P95: ms(h.Quantile(0.95)), P99: ms(h.Quantile(0.99)), P999: ms(h.Quantile(0.999)),
		Max: ms(h.Max()),
	}
}

// Second is what happened during one second of a run. Answers count in the
// second they arrived; drops in the second they were due.
type Second struct {
	T        int     `json:"t"`
	Level    float64 `json:"level"`
	Done     uint64  `json:"done"`
	OK       uint64  `json:"ok"`
	Failed   uint64  `json:"failed"`
	Dropped  uint64  `json:"dropped"`
	Bytes    int64   `json:"bytes"`
	InFlight int     `json:"in_flight"`
	P50      float64 `json:"p50"`
	P95      float64 `json:"p95"`
	P99      float64 `json:"p99"`
	Max      float64 `json:"max"`
}

type second struct {
	h        hist.H
	done     uint64
	ok       uint64
	failed   uint64
	dropped  uint64
	bytes    int64
	inFlight int
}

type reqStats struct {
	latency hist.H
	done    uint64
	failed  uint64
}

// Recorder collects samples. It is safe for concurrent use.
type Recorder struct {
	mu       sync.Mutex
	seconds  []*second
	latency  hist.H
	service  hist.H
	ttfb     hist.H
	byName   map[string]*reqStats
	statuses map[int]uint64
	errors   map[string]uint64
	done     uint64
	ok       uint64
	failed   uint64
	dropped  uint64
	bytes    int64
	fresh    uint64
	reused   uint64
}

// NewRecorder returns an empty recorder.
func NewRecorder() *Recorder {
	return &Recorder{byName: map[string]*reqStats{}, statuses: map[int]uint64{}, errors: map[string]uint64{}}
}

func (r *Recorder) at(d time.Duration) *second {
	i := max(int(d/time.Second), 0)
	for len(r.seconds) <= i {
		r.seconds = append(r.seconds, &second{})
	}
	return r.seconds[i]
}

// Add records a sample.
func (r *Recorder) Add(s Sample) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sec := r.at(s.Due + s.Latency)
	sec.h.Record(s.Latency)
	sec.done++
	sec.bytes += s.Bytes
	r.latency.Record(s.Latency)
	r.service.Record(s.Service)
	if s.Err == "" {
		r.ttfb.Record(s.TTFB)
		r.statuses[s.Status]++
		if s.Reused {
			r.reused++
		} else {
			r.fresh++
		}
	} else {
		r.errors[s.Err]++
	}
	rs := r.byName[s.Name]
	if rs == nil {
		rs = &reqStats{}
		r.byName[s.Name] = rs
	}
	rs.latency.Record(s.Latency)
	rs.done++
	r.done++
	r.bytes += s.Bytes
	if s.OK {
		sec.ok++
		r.ok++
	} else {
		sec.failed++
		rs.failed++
		r.failed++
	}
}

// Drop records a request that was due but could not be sent.
func (r *Recorder) Drop(due time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.at(due).dropped++
	r.dropped++
}

// Gauge notes how many requests were waiting for an answer in a second.
func (r *Recorder) Gauge(t time.Duration, inFlight int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sec := r.at(t)
	sec.inFlight = max(sec.inFlight, inFlight)
}

func (s *second) view(t int, level float64) Second {
	return Second{
		T: t, Level: level, Done: s.done, OK: s.ok, Failed: s.failed, Dropped: s.dropped,
		Bytes: s.bytes, InFlight: s.inFlight,
		P50: ms(s.h.Quantile(0.5)), P95: ms(s.h.Quantile(0.95)), P99: ms(s.h.Quantile(0.99)), Max: ms(s.h.Max()),
	}
}

// Second returns second t so far.
func (r *Recorder) Second(t int, level float64) Second {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t < 0 || t >= len(r.seconds) {
		return Second{T: t, Level: level}
	}
	return r.seconds[t].view(t, level)
}

// Totals are the counts so far.
type Totals struct {
	Done    uint64      `json:"done"`
	OK      uint64      `json:"ok"`
	Failed  uint64      `json:"failed"`
	Dropped uint64      `json:"dropped"`
	Bytes   int64       `json:"bytes"`
	Latency Percentiles `json:"latency"`
}

// Totals returns the counts so far.
func (r *Recorder) Totals() Totals {
	r.mu.Lock()
	defer r.mu.Unlock()
	return Totals{Done: r.done, OK: r.ok, Failed: r.failed, Dropped: r.dropped, Bytes: r.bytes, Latency: Of(&r.latency)}
}

// Summary is the result of a run.
type Summary struct {
	ID          string            `json:"id"`
	Plan        string            `json:"plan"`
	Description string            `json:"description,omitempty"`
	Model       string            `json:"model"`
	Base        string            `json:"base"`
	Started     time.Time         `json:"started"`
	Ended       time.Time         `json:"ended"`
	Length      float64           `json:"length"` // seconds the plan asked for
	Elapsed     float64           `json:"elapsed"`
	Stopped     bool              `json:"stopped,omitempty"`
	Simulated   bool              `json:"simulated,omitempty"`
	Stages      []plan.Stage      `json:"stages"`
	Requests    uint64            `json:"requests"`
	OK          uint64            `json:"ok"`
	Failed      uint64            `json:"failed"`
	Dropped     uint64            `json:"dropped"`
	RPS         float64           `json:"rps"`
	Bytes       int64             `json:"bytes"`
	Latency     Percentiles       `json:"latency"`
	Service     Percentiles       `json:"service"`
	TTFB        Percentiles       `json:"ttfb"`
	Statuses    map[string]uint64 `json:"statuses"`
	Errors      map[string]uint64 `json:"errors"`
	Connections Connections       `json:"connections"`
	PerRequest  []RequestSummary  `json:"per_request"`
	Seconds     []Second          `json:"seconds"`
	Spectrum    []Point           `json:"spectrum"`
	Checks      []Check           `json:"checks"`
	Pass        bool              `json:"pass"`
	Histogram   *hist.H           `json:"histogram"`
}

// Connections counts how answers were carried.
type Connections struct {
	New    uint64 `json:"new"`
	Reused uint64 `json:"reused"`
}

// RequestSummary is one request of the mix.
type RequestSummary struct {
	Name    string      `json:"name"`
	Method  string      `json:"method"`
	Path    string      `json:"path"`
	Weight  int         `json:"weight"`
	Count   uint64      `json:"count"`
	Failed  uint64      `json:"failed"`
	Latency Percentiles `json:"latency"`
}

// Point is a place on the percentile spectrum: the fraction Q of requests
// answered within Ms milliseconds.
type Point struct {
	Q  float64 `json:"q"`
	Ms float64 `json:"ms"`
}

// Check is a threshold and how the run fared against it.
type Check struct {
	plan.Threshold
	Actual  float64 `json:"actual"`
	Display string  `json:"display"`
	Pass    bool    `json:"pass"`
}

// spectrum is where the percentile curve is sampled: evenly on a scale of
// nines, from the median to 99.99%.
var spectrum = []float64{0, 0.25, 0.5, 0.6, 0.7, 0.75, 0.8, 0.85, 0.9, 0.925, 0.95, 0.96, 0.97, 0.98, 0.99, 0.995, 0.999, 0.9995, 0.9999, 1}

// Summary builds the result. Thresholds are checked against it.
func (r *Recorder) Summary(p *plan.Plan, started, ended time.Time) *Summary {
	r.mu.Lock()
	defer r.mu.Unlock()
	elapsed := ended.Sub(started)
	s := &Summary{
		Plan: p.Name, Description: p.Description, Model: p.Model(), Base: p.URL().String(),
		Started: started.UTC(), Ended: ended.UTC(),
		Length: p.Length().Seconds(), Elapsed: elapsed.Seconds(), Stages: p.Stages,
		Requests: r.done, OK: r.ok, Failed: r.failed, Dropped: r.dropped, Bytes: r.bytes,
		Latency: Of(&r.latency), Service: Of(&r.service), TTFB: Of(&r.ttfb),
		Statuses:    map[string]uint64{},
		Errors:      map[string]uint64{},
		Connections: Connections{New: r.fresh, Reused: r.reused},
		Histogram:   r.latency.Clone(),
	}
	if elapsed > 0 {
		s.RPS = float64(r.done) / elapsed.Seconds()
	}
	for code, n := range r.statuses {
		s.Statuses[strconv.Itoa(code)] = n
	}
	for e, n := range r.errors {
		s.Errors[e] = n
	}
	for _, req := range p.Requests {
		rs := RequestSummary{Name: req.Name, Method: req.Method, Path: req.Path, Weight: req.Weight}
		if st := r.byName[req.Name]; st != nil {
			rs.Count, rs.Failed, rs.Latency = st.done, st.failed, Of(&st.latency)
		}
		s.PerRequest = append(s.PerRequest, rs)
	}
	sort.SliceStable(s.PerRequest, func(i, j int) bool { return s.PerRequest[i].Count > s.PerRequest[j].Count })
	s.Seconds = []Second{}
	for t := range r.seconds {
		s.Seconds = append(s.Seconds, r.seconds[t].view(t, p.Level(time.Duration(t)*time.Second+time.Second/2)))
	}
	if r.done > 0 {
		for _, q := range spectrum {
			s.Spectrum = append(s.Spectrum, Point{Q: q, Ms: ms(r.latency.Quantile(q))})
		}
	}
	s.check(p.Checks())
	return s
}

// Metric returns the value a threshold names.
func (s *Summary) Metric(name string) float64 {
	switch name {
	case "p50":
		return s.Latency.P50
	case "p75":
		return s.Latency.P75
	case "p90":
		return s.Latency.P90
	case "p95":
		return s.Latency.P95
	case "p99":
		return s.Latency.P99
	case "p99.9":
		return s.Latency.P999
	case "max":
		return s.Latency.Max
	case "mean":
		return s.Latency.Mean
	case "errors":
		if s.Requests == 0 {
			return 0
		}
		return float64(s.Failed) / float64(s.Requests)
	case "drops":
		if s.Requests+s.Dropped == 0 {
			return 0
		}
		return float64(s.Dropped) / float64(s.Requests+s.Dropped)
	case "rps":
		return s.RPS
	}
	return 0
}

func (s *Summary) check(ths []plan.Threshold) {
	s.Pass = s.Requests > 0
	s.Checks = []Check{}
	for _, th := range ths {
		v := s.Metric(th.Metric)
		c := Check{Threshold: th, Actual: v, Display: th.Format(v), Pass: th.Holds(v)}
		s.Checks = append(s.Checks, c)
		s.Pass = s.Pass && c.Pass
	}
}
