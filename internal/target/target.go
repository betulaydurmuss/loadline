// Package target is a pretend shop API to point loadline at. It answers
// after a delay drawn from a model of a real service: most answers quick,
// a few slow, and everything slower and less reliable as more requests
// arrive at once than it has room for.
package target

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Route is one endpoint and how it behaves.
type Route struct {
	Method  string `json:"method"`
	Pattern string `json:"pattern"`
	// Median is the typical time to answer when the service is idle.
	Median time.Duration `json:"median"`
	// Spread widens the log-normal distribution around the median.
	Spread float64 `json:"spread"`
	// Tail is the chance of an answer several times slower than usual.
	Tail float64 `json:"tail"`
	// Fail is the chance of a 500 when the service is not overloaded.
	Fail float64 `json:"fail"`
	// Missing is the chance of a 404.
	Missing float64 `json:"missing"`
	Size    int     `json:"size"`
}

// Routes are the endpoints of the shop.
var Routes = []*Route{
	{Method: "GET", Pattern: "/health", Median: 300 * time.Microsecond, Spread: 0.2, Size: 16},
	{Method: "GET", Pattern: "/products", Median: 14 * time.Millisecond, Spread: 0.45, Tail: 0.01, Size: 2400},
	{Method: "GET", Pattern: "/products/{id}", Median: 4 * time.Millisecond, Spread: 0.35, Tail: 0.005, Missing: 0.02, Size: 380},
	{Method: "GET", Pattern: "/search", Median: 28 * time.Millisecond, Spread: 0.8, Tail: 0.03, Size: 1800},
	{Method: "POST", Pattern: "/cart", Median: 18 * time.Millisecond, Spread: 0.5, Tail: 0.01, Fail: 0.003, Size: 220},
	{Method: "POST", Pattern: "/checkout", Median: 60 * time.Millisecond, Spread: 0.6, Tail: 0.02, Fail: 0.01, Size: 310},
}

// Match finds the route for a method and path; the query is ignored.
func Match(method, path string) *Route {
	path, _, _ = strings.Cut(path, "?")
	for _, rt := range Routes {
		if rt.Method == method && matches(rt.Pattern, path) {
			return rt
		}
	}
	return nil
}

func matches(pattern, path string) bool {
	ps, xs := strings.Split(pattern, "/"), strings.Split(strings.TrimSuffix(path, "/"), "/")
	if len(ps) != len(xs) {
		return false
	}
	for i := range ps {
		if strings.HasPrefix(ps[i], "{") {
			if xs[i] == "" {
				return false
			}
			continue
		}
		if ps[i] != xs[i] {
			return false
		}
	}
	return true
}

// Model is how the whole service copes with load.
type Model struct {
	// Capacity is how many requests it works on at once without slowing
	// down much. Past it, requests queue.
	Capacity int `json:"capacity"`
	// Speed divides every delay; 2 makes the shop twice as fast.
	Speed float64 `json:"speed"`
}

// turn is how long a worker of the shop is busy with a request, on average.
const turn = 12 * time.Millisecond

// DefaultModel is the shop as the demo runs it.
var DefaultModel = Model{Capacity: 16, Speed: 1}

// Answer is what the model decides for one request.
type Answer struct {
	Took   time.Duration
	Status int
}

// Answer draws the time and status for a request to rt while inFlight
// others are being worked on.
func (m Model) Answer(rt *Route, inFlight int, rng *rand.Rand) Answer {
	if rt == nil {
		return Answer{Took: 200 * time.Microsecond, Status: http.StatusNotFound}
	}
	d := float64(rt.Median) * math.Exp(rng.NormFloat64()*rt.Spread)
	if rng.Float64() < rt.Tail {
		d *= 3 + rng.Float64()*3
	}
	capacity := float64(max(m.Capacity, 1))
	u := float64(inFlight) / capacity
	// Contention: shared locks and caches slow everything as load grows.
	d *= 1 + 0.3*math.Pow(math.Min(u, 1.5), 2)
	// Past capacity the extra requests wait their turn: one worker comes
	// free about every turn/capacity.
	if over := float64(inFlight) - capacity; over > 0 {
		d += over / capacity * float64(turn)
	}
	status := http.StatusOK
	if rt.Method == http.MethodPost {
		status = http.StatusCreated
	}
	fail := rt.Fail
	if u > 1 {
		fail += math.Min((u-1)*0.1, 0.5)
	}
	switch r := rng.Float64(); {
	case r < fail && u > 1:
		status = http.StatusServiceUnavailable
		d *= 0.3
	case r < fail:
		status = http.StatusInternalServerError
	case r < fail+rt.Missing:
		status = http.StatusNotFound
	}
	speed := m.Speed
	if speed <= 0 {
		speed = 1
	}
	return Answer{Took: time.Duration(d / speed), Status: status}
}

// Stats are what the target has served.
type Stats struct {
	Served   uint64 `json:"served"`
	InFlight int64  `json:"in_flight"`
	Peak     int64  `json:"peak"`
}

// Server is the shop over HTTP.
type Server struct {
	model    Model
	mu       sync.Mutex
	rng      *rand.Rand
	inFlight atomic.Int64
	peak     atomic.Int64
	served   atomic.Uint64
	sleep    func(*http.Request, time.Duration)
}

// New returns the shop.
func New(m Model, seed uint64) *Server {
	return &Server{
		model: m,
		rng:   rand.New(rand.NewPCG(seed, seed^0xa5a5)), //nolint:gosec // pretend delays
		sleep: func(r *http.Request, d time.Duration) {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-t.C:
			case <-r.Context().Done():
			}
		},
	}
}

// Stats reports what has been served.
func (s *Server) Stats() Stats {
	return Stats{Served: s.served.Load(), InFlight: s.inFlight.Load(), Peak: s.peak.Load()}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/_stats" {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.Stats())
		return
	}
	n := s.inFlight.Add(1)
	defer s.inFlight.Add(-1)
	for {
		p := s.peak.Load()
		if n <= p || s.peak.CompareAndSwap(p, n) {
			break
		}
	}
	rt := Match(r.Method, r.URL.Path)
	s.mu.Lock()
	a := s.model.Answer(rt, int(n-1), s.rng)
	s.mu.Unlock()
	s.sleep(r, a.Took)
	s.served.Add(1)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Server-Timing", "app;dur="+strconv.FormatFloat(float64(a.Took)/float64(time.Millisecond), 'f', 2, 64))
	w.WriteHeader(a.Status)
	size := 40
	if rt != nil && a.Status < 400 {
		size = rt.Size
	}
	_, _ = w.Write(body(a.Status, size))
}

// body is a JSON object of roughly size bytes.
func body(status, size int) []byte {
	b := []byte(`{"status":` + strconv.Itoa(status) + `,"data":"`)
	for len(b) < size-2 {
		b = append(b, 'x')
	}
	return append(b, `"}`...)
}
