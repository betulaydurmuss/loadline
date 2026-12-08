package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/betulaydurmuss/loadline/internal/guard"
	"github.com/betulaydurmuss/loadline/internal/plan"
)

func mustPlan(t *testing.T, js string) *plan.Plan {
	t.Helper()
	p, err := plan.Parse([]byte(js))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestOpenModel(t *testing.T) {
	var hits atomic.Int64
	var bodies sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		b, _ := io.ReadAll(r.Body)
		bodies.Store(string(b), true)
		if r.URL.Path == "/fail" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte("hello"))
	}))
	defer srv.Close()
	p := mustPlan(t, fmt.Sprintf(`{"name":"t","base":%q,
		"requests":[{"name":"ok","path":"/ok","weight":3},{"name":"fail","method":"POST","path":"/fail","body":"n={{seq}}"}],
		"stages":[{"duration":"1s","rate":200}],
		"thresholds":["errors < 50%%","p99 < 5s","rps > 1000"]}`, srv.URL))
	var ticks []Tick
	s, err := Run(context.Background(), p, Options{Seed: 1, Tick: func(tk Tick) { ticks = append(ticks, tk) }})
	if err != nil {
		t.Fatal(err)
	}
	if s.Requests < 190 || s.Requests > 201 || int64(s.Requests) != hits.Load() {
		t.Fatalf("requests %d, hits %d", s.Requests, hits.Load())
	}
	if s.Failed == 0 || s.Failed > s.Requests/2 || s.Statuses["500"] != s.Failed || s.Statuses["200"] != s.OK {
		t.Fatalf("failed %d of %d, statuses %v", s.Failed, s.Requests, s.Statuses)
	}
	if s.Bytes != int64(s.OK)*5 {
		t.Fatalf("bytes %d for %d ok", s.Bytes, s.OK)
	}
	if s.Model != plan.Open || s.Stopped || s.Latency.P50 <= 0 || s.Latency.Max < s.Latency.P50 {
		t.Fatalf("%+v", s.Latency)
	}
	if s.Connections.Reused == 0 {
		t.Fatal("no connection was reused")
	}
	if len(s.Checks) != 3 || !s.Checks[0].Pass || !s.Checks[1].Pass || s.Checks[2].Pass || s.Pass {
		t.Fatalf("checks %+v", s.Checks)
	}
	if len(s.PerRequest) != 2 || s.PerRequest[0].Name != "ok" || s.PerRequest[0].Count < s.PerRequest[1].Count {
		t.Fatalf("per request %+v", s.PerRequest)
	}
	if len(ticks) == 0 || ticks[len(ticks)-1].Totals.Done != s.Requests {
		t.Fatalf("ticks %d, last %+v", len(ticks), ticks)
	}
	if len(s.Spectrum) == 0 || s.Spectrum[len(s.Spectrum)-1].Ms != s.Latency.Max {
		t.Fatalf("spectrum %+v", s.Spectrum)
	}
	n := 0
	bodies.Range(func(k, _ any) bool {
		if strings.HasPrefix(k.(string), "n=") {
			n++
		}
		return true
	})
	if uint64(n) != s.PerRequest[1].Count {
		t.Fatalf("%d distinct bodies for %d posts", n, s.PerRequest[1].Count)
	}
	if _, err := json.Marshal(s); err != nil {
		t.Fatal(err)
	}
}

func TestOpenModelCountsWaitingTime(t *testing.T) {
	// The server answers one request at a time, slowly, and the client
	// may have only two waiting. Requests queue in the client, and their
	// latency counts from when they were due, so it climbs far above the
	// time the server spent on each.
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		time.Sleep(20 * time.Millisecond)
		mu.Unlock()
	}))
	defer srv.Close()
	p := mustPlan(t, fmt.Sprintf(`{"base":%q,"requests":[{"path":"/"}],"stages":[{"duration":"400ms","rate":100}],"max_in_flight":2}`, srv.URL))
	s, err := Run(context.Background(), p, Options{Seed: 2})
	if err != nil {
		t.Fatal(err)
	}
	if s.Dropped != 0 {
		t.Fatalf("%d dropped", s.Dropped)
	}
	if s.Latency.P99 < 5*s.Service.P50 {
		t.Fatalf("latency p99 %.1fms against service p50 %.1fms", s.Latency.P99, s.Service.P50)
	}

	// With a short timeout, the ones that wait longer than it are dropped.
	p = mustPlan(t, fmt.Sprintf(`{"base":%q,"timeout":"100ms","requests":[{"path":"/"}],"stages":[{"duration":"400ms","rate":100}],"max_in_flight":2}`, srv.URL))
	s, err = Run(context.Background(), p, Options{Seed: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got := s.Metric("drops"); got <= 0 || got >= 1 {
		t.Fatalf("drops %v (%d dropped, %d sent)", got, s.Dropped, s.Requests)
	}
}

func TestClosedModel(t *testing.T) {
	var peak, now atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := now.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		now.Add(-1)
	}))
	defer srv.Close()
	p := mustPlan(t, fmt.Sprintf(`{"base":%q,"requests":[{"path":"/"}],"stages":[{"duration":"600ms","users":4}],"think":"1ms"}`, srv.URL))
	var users int
	s, err := Run(context.Background(), p, Options{Tick: func(tk Tick) { users = max(users, tk.Users) }})
	if err != nil {
		t.Fatal(err)
	}
	if peak.Load() > 4 || peak.Load() < 2 {
		t.Fatalf("server saw %d at once with 4 users", peak.Load())
	}
	if s.Model != plan.Closed || s.Requests < 100 || s.Dropped != 0 {
		t.Fatalf("model %s, %d requests, %d dropped", s.Model, s.Requests, s.Dropped)
	}
}

func TestStop(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(50 * time.Millisecond):
		}
	}))
	defer srv.Close()
	p := mustPlan(t, fmt.Sprintf(`{"base":%q,"requests":[{"path":"/"}],"stages":[{"duration":"1m","rate":50}]}`, srv.URL))
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	began := time.Now()
	s, err := Run(ctx, p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(began) > 5*time.Second || !s.Stopped {
		t.Fatalf("stopped %v after %v", s.Stopped, time.Since(began))
	}
	if s.Errors[ErrCanceled] != 0 || s.Failed != 0 {
		t.Fatalf("stopping counted as failure: %v", s.Errors)
	}
}

func TestTimeoutAndRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer srv.Close()
	p := mustPlan(t, fmt.Sprintf(`{"base":%q,"timeout":"30ms","requests":[{"path":"/"}],"stages":[{"duration":"200ms","rate":20}]}`, srv.URL))
	s, err := Run(context.Background(), p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Errors[ErrTimeout] == 0 || s.OK != 0 {
		t.Fatalf("errors %v ok %d", s.Errors, s.OK)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	p = mustPlan(t, fmt.Sprintf(`{"base":"http://%s","requests":[{"path":"/"}],"stages":[{"duration":"100ms","rate":20}]}`, addr))
	s, err = Run(context.Background(), p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Errors[ErrRefused] == 0 {
		t.Fatalf("errors %v", s.Errors)
	}
}

func TestPolicy(t *testing.T) {
	p := mustPlan(t, `{"base":"http://example.com","requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1}]}`)
	_, err := Run(context.Background(), p, Options{})
	if !errors.Is(err, guard.ErrRefused) {
		t.Fatalf("err %v", err)
	}
	// A redirect off the machine is refused too.
	srv := httptest.NewServer(http.RedirectHandler("http://example.com/", http.StatusFound))
	defer srv.Close()
	p = mustPlan(t, fmt.Sprintf(`{"base":%q,"requests":[{"path":"/"}],"stages":[{"duration":"100ms","rate":20}]}`, srv.URL))
	s, err := Run(context.Background(), p, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Errors[ErrBlocked] == 0 {
		t.Fatalf("errors %v", s.Errors)
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]error{
		"":          nil,
		ErrBlocked:  fmt.Errorf("dial: %w", guard.ErrRefused),
		ErrCanceled: context.Canceled,
		ErrTimeout:  fmt.Errorf("x: %w", context.DeadlineExceeded),
		ErrDNS:      &net.DNSError{Err: "no such host", Name: "x"},
		ErrRefused:  &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED},
		ErrReset:    errors.New("read: connection reset by peer"),
		ErrClosed:   io.ErrUnexpectedEOF,
		ErrTLS:      errors.New("remote error: tls: bad certificate"),
		ErrOther:    errors.New("something else"),
	}
	for want, err := range cases {
		if got := Classify(err); got != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
	}
}

func TestRecorderSeconds(t *testing.T) {
	r := NewRecorder()
	r.Add(Sample{Due: 100 * time.Millisecond, Latency: 50 * time.Millisecond, OK: true, Status: 200, Name: "a"})
	r.Add(Sample{Due: 900 * time.Millisecond, Latency: 200 * time.Millisecond, Status: 503, Name: "a"})
	r.Add(Sample{Due: 1500 * time.Millisecond, Latency: time.Millisecond, Err: ErrReset, Name: "a"})
	r.Drop(2500 * time.Millisecond)
	r.Gauge(1200*time.Millisecond, 3)
	s0, s1, s2 := r.Second(0, 1), r.Second(1, 2), r.Second(2, 3)
	if s0.Done != 1 || s1.Done != 2 || s1.Failed != 2 || s2.Dropped != 1 || s1.InFlight != 3 || s1.Level != 2 {
		t.Fatalf("%+v %+v %+v", s0, s1, s2)
	}
	if out := r.Second(9, 0); out.Done != 0 || out.T != 9 {
		t.Fatalf("%+v", out)
	}
	tot := r.Totals()
	if tot.Done != 3 || tot.OK != 1 || tot.Failed != 2 || tot.Dropped != 1 {
		t.Fatalf("%+v", tot)
	}
}

func TestSimulate(t *testing.T) {
	p := mustPlan(t, `{"name":"sim","base":"http://127.0.0.1:1","requests":[{"name":"a","path":"/a","weight":4},{"name":"b","path":"/b"}],
		"stages":[{"duration":"30s","rate":400,"ramp":true},{"duration":"30s","rate":400}],"thresholds":["p95 < 100ms"]}`)
	respond := func(req *plan.Request, inFlight int, rng *rand.Rand) (time.Duration, int, string, int64) {
		d := time.Duration(5+rng.IntN(10)) * time.Millisecond
		if req.Name == "b" {
			d *= 3
		}
		return d + time.Duration(inFlight)*time.Millisecond, 200, "", 120
	}
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	a := Simulate(p, start, 9, respond)
	b := Simulate(p, start, 9, respond)
	if a.Requests != b.Requests || a.Latency != b.Latency {
		t.Fatal("same seed, different result")
	}
	if a.Requests < 17000 || a.Requests > 19000 || !a.Simulated || a.Elapsed != 60 {
		t.Fatalf("%d requests over %vs", a.Requests, a.Elapsed)
	}
	if len(a.Seconds) < 60 || a.Seconds[10].Level < 130 || a.Seconds[10].Level > 145 {
		t.Fatalf("%d seconds, level at 10s %v", len(a.Seconds), a.Seconds[10].Level)
	}
	if !a.Pass || a.PerRequest[0].Name != "a" {
		t.Fatalf("pass %v %+v", a.Pass, a.PerRequest)
	}

	c := mustPlan(t, `{"base":"http://127.0.0.1:1","requests":[{"path":"/"}],"think":"40ms","stages":[{"duration":"10s","users":10}]}`)
	cs := Simulate(c, start, 1, respond)
	// Ten users each taking about 50ms a round trip: about 200 a second.
	if cs.RPS < 120 || cs.RPS > 260 {
		t.Fatalf("closed simulation at %.0f rps", cs.RPS)
	}
	slow := func(*plan.Request, int, *rand.Rand) (time.Duration, int, string, int64) {
		return time.Minute, 200, "", 0
	}
	ts := Simulate(c, start, 1, slow)
	if ts.Errors[ErrTimeout] == 0 {
		t.Fatalf("errors %v", ts.Errors)
	}
}
