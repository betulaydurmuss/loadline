package engine

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptrace"
	"sync"
	"sync/atomic"
	"time"

	"github.com/betulaydurmuss/loadline/internal/guard"
	"github.com/betulaydurmuss/loadline/internal/plan"
)

// maxBody is how much of an answer is read; the rest is left unread and
// the connection closed.
const maxBody = 64 << 20

// Tick reports a finished second while a run is going.
type Tick struct {
	Second   Second  `json:"second"`
	Elapsed  float64 `json:"elapsed"`
	Length   float64 `json:"length"`
	InFlight int     `json:"in_flight"`
	Users    int     `json:"users,omitempty"`
	Totals   Totals  `json:"totals"`
}

// Options configure Run.
type Options struct {
	// Policy decides where load may go; loopback only when nil.
	Policy *guard.Policy
	// Client sends the requests; one is built from the plan when nil.
	Client *http.Client
	// Insecure skips verification of the target's certificate.
	Insecure bool
	// Tick, when set, is called once a second from a single goroutine.
	Tick func(Tick)
	// Seed makes the request mix and template values repeatable; the
	// plan's seed is used when zero, and the clock when both are.
	Seed uint64
}

type run struct {
	p        *plan.Plan
	client   *http.Client
	rec      *Recorder
	start    time.Time
	ctx      context.Context
	inFlight atomic.Int64
	users    atomic.Int64
	seq      atomic.Uint64
	mu       sync.Mutex
	rng      *rand.Rand
	wg       sync.WaitGroup
}

// ErrNoTarget is returned when the plan's base fails the policy.
var ErrNoTarget = errors.New("target refused")

// Run carries out the plan and returns what it measured. Cancelling ctx
// stops the run early; the summary then covers what was done and is
// marked stopped.
func Run(ctx context.Context, p *plan.Plan, opt Options) (*Summary, error) {
	pol := opt.Policy
	if pol == nil {
		pol = guard.Loopback()
	}
	if err := pol.Check(p.URL()); err != nil {
		return nil, errors.Join(ErrNoTarget, err)
	}
	client := opt.Client
	if client == nil {
		client = NewClient(p, pol, opt.Insecure)
	}
	seed := opt.Seed
	if seed == 0 {
		seed = p.Seed
	}
	if seed == 0 {
		seed = uint64(time.Now().UnixNano()) //nolint:gosec // a seed, not a secret
	}
	r := &run{p: p, client: client, rec: NewRecorder(), rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))} //nolint:gosec // load mix, not a secret
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.ctx = runCtx
	r.start = time.Now()

	ticks := make(chan struct{})
	go func() {
		defer close(ticks)
		r.ticker(runCtx, opt.Tick)
	}()
	if p.Model() == plan.Closed {
		r.closed(runCtx)
	} else {
		r.open(runCtx)
	}
	r.wg.Wait()
	ended := time.Now()
	cancel()
	<-ticks
	s := r.rec.Summary(p, r.start, ended)
	s.Stopped = ctx.Err() != nil
	if opt.Tick != nil {
		last := int(ended.Sub(r.start) / time.Second)
		opt.Tick(r.tick(last, ended))
	}
	client.CloseIdleConnections()
	return s, nil
}

// NewClient builds the HTTP client for a plan: a connection pool as large
// as the plan can use, the plan's timeout, and the policy applied to every
// connection and redirect.
func NewClient(p *plan.Plan, pol *guard.Policy, insecure bool) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second, Control: pol.Control}
	conns := p.MaxInFlight
	if p.Model() == plan.Closed {
		conns = int(p.Peak())
	}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          conns,
		MaxIdleConnsPerHost:   conns,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: insecure}, //nolint:gosec // only when asked for
	}
	return &http.Client{Transport: tr, Timeout: p.Timeout.Duration, CheckRedirect: pol.Redirect}
}

// open sends requests at the plan's rate. Each one has a due time worked
// out from the rate alone; if the loop falls behind it sends the late ones
// at once, and their latency still counts from when they were due.
func (r *run) open(ctx context.Context) {
	length := r.p.Length()
	slots := make(chan struct{}, r.p.MaxInFlight)
	timer := time.NewTimer(0)
	defer timer.Stop()
	var due time.Duration
	for due < length {
		rate := r.p.Level(due)
		if rate <= 0 {
			due += 10 * time.Millisecond
			continue
		}
		if wait := time.Until(r.start.Add(due)); wait > 0 {
			timer.Reset(wait)
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
		} else if ctx.Err() != nil {
			return
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return
		}
		if time.Since(r.start.Add(due)) > r.p.Timeout.Duration {
			// It waited for a free slot longer than it would have
			// waited for an answer.
			<-slots
			r.rec.Drop(due)
		} else {
			r.wg.Add(1)
			go func(due time.Duration) {
				defer r.wg.Done()
				r.send(due)
				<-slots
			}(due)
		}
		due += time.Duration(float64(time.Second) / rate)
	}
}

// closed keeps the plan's number of users busy, checking ten times a
// second how many there should be.
func (r *run) closed(ctx context.Context) {
	length := r.p.Length()
	var stops []chan struct{}
	every := time.NewTicker(100 * time.Millisecond)
	defer every.Stop()
	defer func() {
		for _, s := range stops {
			close(s)
		}
	}()
	for {
		at := time.Since(r.start)
		if at >= length {
			return
		}
		want := int(math.Round(r.p.Level(at)))
		for len(stops) < want {
			stop := make(chan struct{})
			stops = append(stops, stop)
			r.wg.Add(1)
			go r.user(ctx, stop, length)
		}
		for len(stops) > want {
			close(stops[len(stops)-1])
			stops = stops[:len(stops)-1]
		}
		r.users.Store(int64(len(stops)))
		select {
		case <-ctx.Done():
			return
		case <-every.C:
		}
	}
}

func (r *run) user(ctx context.Context, stop chan struct{}, length time.Duration) {
	defer r.wg.Done()
	var pause *time.Timer
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop:
			return
		default:
		}
		due := time.Since(r.start)
		if due >= length {
			return
		}
		r.send(due)
		if think := r.p.Think.Duration; think > 0 {
			if pause == nil {
				pause = time.NewTimer(think)
			} else {
				pause.Reset(think)
			}
			select {
			case <-ctx.Done():
				return
			case <-stop:
				return
			case <-pause.C:
			}
		}
	}
}

func (r *run) send(due time.Duration) {
	n := r.inFlight.Add(1)
	defer r.inFlight.Add(-1)
	r.rec.Gauge(time.Since(r.start), int(n))

	r.mu.Lock()
	req := r.p.Pick(r.rng.Float64())
	httpReq, err := r.p.Build(req, &plan.Vars{Seq: r.seq.Add(1), Rand: r.rng, Now: time.Now()})
	r.mu.Unlock()
	s := Sample{Due: due, Name: req.Name}
	if err != nil {
		s.Err = ErrOther
		r.rec.Add(s)
		return
	}
	// The transport may call these from its own goroutines.
	var sent, first atomic.Int64
	var reused atomic.Bool
	trace := &httptrace.ClientTrace{
		GotConn:              func(info httptrace.GotConnInfo) { reused.Store(info.Reused) },
		WroteRequest:         func(httptrace.WroteRequestInfo) { sent.Store(time.Now().UnixNano()) },
		GotFirstResponseByte: func() { first.Store(time.Now().UnixNano()) },
	}
	began := time.Now()
	resp, err := r.client.Do(httpReq.WithContext(httptrace.WithClientTrace(r.ctx, trace)))
	if err == nil {
		s.Status = resp.StatusCode
		s.Bytes, err = io.Copy(io.Discard, io.LimitReader(resp.Body, maxBody))
		_ = resp.Body.Close()
	}
	end := time.Now()
	if err != nil {
		s.Err = Classify(err)
		if s.Err == ErrCanceled && r.ctx.Err() != nil {
			return // stopped by the caller; not a failure of the target
		}
	}
	s.OK = s.Err == "" && req.Expected(s.Status)
	s.Latency = end.Sub(r.start.Add(due))
	s.Service = end.Sub(began)
	s.Reused = reused.Load()
	if f, w := first.Load(), sent.Load(); f > 0 && w > 0 && f >= w {
		s.TTFB = time.Duration(f - w)
	}
	r.rec.Add(s)
}

func (r *run) ticker(ctx context.Context, fn func(Tick)) {
	if fn == nil {
		<-ctx.Done()
		return
	}
	next := 1
	timer := time.NewTimer(time.Until(r.start.Add(time.Second)))
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-timer.C:
			fn(r.tick(next-1, now))
			next++
			timer.Reset(time.Until(r.start.Add(time.Duration(next) * time.Second)))
		}
	}
}

func (r *run) tick(t int, now time.Time) Tick {
	level := r.p.Level(time.Duration(t)*time.Second + time.Second/2)
	return Tick{
		Second:   r.rec.Second(t, level),
		Elapsed:  now.Sub(r.start).Seconds(),
		Length:   r.p.Length().Seconds(),
		InFlight: int(r.inFlight.Load()),
		Users:    int(r.users.Load()),
		Totals:   r.rec.Totals(),
	}
}
