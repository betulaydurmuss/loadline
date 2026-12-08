// Package server hosts the panel: a JSON API, a stream of the run in
// progress and the embedded page.
package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/betulaydurmuss/loadline/internal/engine"
	"github.com/betulaydurmuss/loadline/internal/guard"
	"github.com/betulaydurmuss/loadline/internal/plan"
	"github.com/betulaydurmuss/loadline/internal/report"
	"github.com/betulaydurmuss/loadline/internal/store"
)

// Meta describes the running instance to the panel.
type Meta struct {
	Version  string    `json:"version"`
	Started  time.Time `json:"started"`
	Mode     string    `json:"mode"`
	Plans    string    `json:"plans"`
	Target   string    `json:"target,omitempty"`
	Allowed  []string  `json:"allowed"`
	ReadOnly bool      `json:"read_only"`
}

// Options configure New.
type Options struct {
	// Plans lists the plans the panel can start; it is called for every
	// request that needs them, so a directory can be reread each time.
	Plans  func() ([]*plan.Plan, error)
	Store  *store.Store
	Runner *Runner
	Policy *guard.Policy
	Log    *slog.Logger
	// Token, when set, must accompany every API request as a bearer token
	// or a token query parameter.
	Token string
	// ReadOnly refuses starting, stopping and deleting runs.
	ReadOnly  bool
	Meta      Meta
	Heartbeat time.Duration
}

// Server is an http.Handler.
type Server struct {
	opt Options
	mux *http.ServeMux
}

// ActionHeader must be present on every request that changes something.
// A page on another site cannot add it to a form or image request, so it
// cannot make the panel start a run.
const ActionHeader = "X-Loadline-Action"

// New wires the routes.
func New(opt Options) *Server {
	if opt.Heartbeat <= 0 {
		opt.Heartbeat = 15 * time.Second
	}
	if opt.Policy == nil {
		opt.Policy = guard.Loopback()
	}
	opt.Meta.ReadOnly = opt.ReadOnly
	opt.Meta.Allowed = opt.Policy.Allowed()
	if opt.Meta.Allowed == nil {
		opt.Meta.Allowed = []string{}
	}
	s := &Server{opt: opt, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})
	s.mux.Handle("GET /api/meta", s.guard(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, s.opt.Meta) }))
	s.mux.Handle("GET /api/plans", s.guard(s.plans))
	s.mux.Handle("GET /api/runs", s.guard(s.runs))
	s.mux.Handle("GET /api/runs/{id}", s.guard(s.runOne))
	s.mux.Handle("GET /api/compare", s.guard(s.compare))
	s.mux.Handle("GET /api/live", s.guard(func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, s.opt.Runner.Live()) }))
	s.mux.Handle("GET /api/stream", s.guard(s.stream))
	s.mux.Handle("POST /api/runs", s.guard(s.action(s.start)))
	s.mux.Handle("POST /api/live/stop", s.guard(s.action(s.stop)))
	s.mux.Handle("DELETE /api/runs/{id}", s.guard(s.action(s.remove)))
	s.mux.Handle("GET /", uiHandler())
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	start := time.Now()
	s.mux.ServeHTTP(w, r)
	if s.opt.Log != nil && r.URL.Path != "/api/stream" {
		s.opt.Log.Debug("http", "method", r.Method, "path", r.URL.Path, "took", time.Since(start))
	}
}

func (s *Server) guard(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.opt.Token != "" {
			got := r.URL.Query().Get("token")
			if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
				got = v
			}
			if subtle.ConstantTimeCompare([]byte(got), []byte(s.opt.Token)) != 1 {
				w.Header().Set("WWW-Authenticate", `Bearer realm="loadline"`)
				writeError(w, http.StatusUnauthorized, "missing or wrong token")
				return
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		h(w, r)
	})
}

func (s *Server) action(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.opt.ReadOnly {
			writeError(w, http.StatusForbidden, "the panel is read-only")
			return
		}
		if r.Header.Get(ActionHeader) == "" {
			writeError(w, http.StatusForbidden, "missing "+ActionHeader+" header")
			return
		}
		h(w, r)
	}
}

// PlanView is a plan as the panel shows it.
type PlanView struct {
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Model       string        `json:"model"`
	Base        string        `json:"base"`
	Length      float64       `json:"length"`
	Peak        float64       `json:"peak"`
	Timeout     string        `json:"timeout"`
	Think       string        `json:"think,omitempty"`
	MaxInFlight int           `json:"max_in_flight"`
	Stages      []plan.Stage  `json:"stages"`
	Requests    []RequestView `json:"requests"`
	Thresholds  []string      `json:"thresholds"`
	Profile     [][2]float64  `json:"profile"`
	Allowed     bool          `json:"allowed"`
	Refusal     string        `json:"refusal,omitempty"`
	Last        *RunBrief     `json:"last,omitempty"`
}

// RequestView is one request of a plan's mix.
type RequestView struct {
	Name   string `json:"name"`
	Method string `json:"method"`
	Path   string `json:"path"`
	Weight int    `json:"weight"`
	Body   bool   `json:"body,omitempty"`
}

func viewPlan(p *plan.Plan) PlanView {
	v := PlanView{
		Name: p.Name, Description: p.Description, Model: p.Model(), Base: p.URL().String(),
		Length: p.Length().Seconds(), Peak: p.Peak(), Timeout: p.Timeout.String(),
		MaxInFlight: p.MaxInFlight, Stages: p.Stages, Thresholds: p.Thresholds, Allowed: true,
	}
	if v.Thresholds == nil {
		v.Thresholds = []string{}
	}
	if p.Think.Duration > 0 {
		v.Think = p.Think.String()
	}
	if p.Model() == plan.Closed {
		v.MaxInFlight = 0
	}
	for _, r := range p.Requests {
		v.Requests = append(v.Requests, RequestView{Name: r.Name, Method: r.Method, Path: r.Path, Weight: r.Weight, Body: r.Body != ""})
	}
	// The profile: the level at every stage boundary, and at both ends of
	// a step, so the panel can draw it with straight lines.
	var at time.Duration
	v.Profile = [][2]float64{{0, p.Level(0)}}
	for _, st := range p.Stages {
		at += st.Duration.Duration
		end := at - time.Millisecond
		v.Profile = append(v.Profile, [2]float64{end.Seconds(), p.Level(end)})
		if lv := p.Level(at); at < p.Length() {
			v.Profile = append(v.Profile, [2]float64{at.Seconds(), lv})
		}
	}
	return v
}

func (s *Server) loadPlans() ([]*plan.Plan, error) {
	if s.opt.Plans == nil {
		return nil, nil
	}
	return s.opt.Plans()
}

func (s *Server) findPlan(name string) (*plan.Plan, error) {
	ps, err := s.loadPlans()
	if err != nil {
		return nil, err
	}
	for _, p := range ps {
		if p.Name == name {
			return p, nil
		}
	}
	return nil, nil
}

func (s *Server) plans(w http.ResponseWriter, _ *http.Request) {
	ps, err := s.loadPlans()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	latest := map[string]*engine.Summary{}
	for _, r := range s.opt.Store.List() {
		if latest[r.Plan] == nil {
			latest[r.Plan] = r
		}
	}
	out := []PlanView{}
	for _, p := range ps {
		v := viewPlan(p)
		if err := s.opt.Policy.Check(p.URL()); err != nil {
			v.Allowed, v.Refusal = false, err.Error()
		}
		if r := latest[p.Name]; r != nil {
			b := brief(r)
			v.Last = &b
		}
		out = append(out, v)
	}
	writeJSON(w, http.StatusOK, out)
}

// RunBrief is a run without its detail.
type RunBrief struct {
	ID        string    `json:"id"`
	Plan      string    `json:"plan"`
	Model     string    `json:"model"`
	Started   time.Time `json:"started"`
	Elapsed   float64   `json:"elapsed"`
	Requests  uint64    `json:"requests"`
	RPS       float64   `json:"rps"`
	P50       float64   `json:"p50"`
	P95       float64   `json:"p95"`
	P99       float64   `json:"p99"`
	Errors    float64   `json:"errors"`
	Dropped   uint64    `json:"dropped"`
	Pass      bool      `json:"pass"`
	Stopped   bool      `json:"stopped,omitempty"`
	Simulated bool      `json:"simulated,omitempty"`
	// Trace is p95 latency per second, thinned to at most 60 points.
	Trace []float64 `json:"trace"`
}

func brief(s *engine.Summary) RunBrief {
	b := RunBrief{
		ID: s.ID, Plan: s.Plan, Model: s.Model, Started: s.Started, Elapsed: s.Elapsed,
		Requests: s.Requests, RPS: s.RPS, P50: s.Latency.P50, P95: s.Latency.P95, P99: s.Latency.P99,
		Errors: s.Metric("errors"), Dropped: s.Dropped, Pass: s.Pass, Stopped: s.Stopped, Simulated: s.Simulated,
		Trace: []float64{},
	}
	step := max(1, (len(s.Seconds)+59)/60)
	for i := 0; i < len(s.Seconds); i += step {
		var m float64
		for _, sec := range s.Seconds[i:min(i+step, len(s.Seconds))] {
			m = max(m, sec.P95)
		}
		b.Trace = append(b.Trace, m)
	}
	return b
}

func (s *Server) runs(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("plan")
	limit := intParam(r, "limit", 200, 1, 1000)
	out := []RunBrief{}
	for _, sum := range s.opt.Store.List() {
		if name != "" && sum.Plan != name {
			continue
		}
		out = append(out, brief(sum))
		if len(out) == limit {
			break
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// RunDetail is a run with its neighbours.
type RunDetail struct {
	*engine.Summary
	Previous   string             `json:"previous,omitempty"`
	Buckets    []BucketView       `json:"buckets"`
	StatusList []Count            `json:"status_list"`
	ErrorList  []Count            `json:"error_list"`
	Verdict    string             `json:"verdict"`
	Against    *report.Comparison `json:"against,omitempty"`
}

// BucketView is a bar of the latency distribution.
type BucketView struct {
	From  float64 `json:"from"`
	To    float64 `json:"to"`
	Count uint64  `json:"count"`
}

// Count is a label and how often it happened.
type Count struct {
	Label string `json:"label"`
	N     uint64 `json:"n"`
}

func counts(m map[string]uint64) []Count {
	out := []Count{}
	for k, n := range m {
		out = append(out, Count{k, n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].N != out[j].N {
			return out[i].N > out[j].N
		}
		return out[i].Label < out[j].Label
	})
	return out
}

func (s *Server) runOne(w http.ResponseWriter, r *http.Request) {
	sum, err := s.opt.Store.Get(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	d := RunDetail{Summary: sum, Buckets: []BucketView{}, StatusList: counts(sum.Statuses), ErrorList: counts(sum.Errors), Verdict: report.Verdict(sum)}
	if prev := s.opt.Store.Previous(sum); prev != nil {
		d.Previous = prev.ID
		d.Against = report.Compare(prev, sum, 0.1)
	}
	if sum.Histogram != nil {
		for _, b := range sum.Histogram.Buckets(40) {
			d.Buckets = append(d.Buckets, BucketView{From: msOf(b.From), To: msOf(b.To), Count: b.Count})
		}
	}
	writeJSON(w, http.StatusOK, d)
}

func msOf(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func (s *Server) compare(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	a, errA := s.opt.Store.Get(q.Get("a"))
	b, errB := s.opt.Store.Get(q.Get("b"))
	if errA != nil || errB != nil {
		writeError(w, http.StatusNotFound, "compare needs two runs: ?a=older&b=newer")
		return
	}
	tol := 0.1
	if v := q.Get("tolerance"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || f < 0 || f > 10 {
			writeError(w, http.StatusBadRequest, "tolerance: want a fraction such as 0.1")
			return
		}
		tol = f
	}
	c := report.Compare(a, b, tol)
	writeJSON(w, http.StatusOK, struct {
		*report.Comparison
		A         RunBrief       `json:"a"`
		B         RunBrief       `json:"b"`
		SpectrumA []engine.Point `json:"spectrum_a"`
		SpectrumB []engine.Point `json:"spectrum_b"`
	}{c, brief(a), brief(b), nonNil(a.Spectrum), nonNil(b.Spectrum)})
}

func (s *Server) start(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Plan string `json:"plan"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "want {\"plan\": \"name\"}")
		return
	}
	p, err := s.findPlan(body.Plan)
	switch {
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	case p == nil:
		writeError(w, http.StatusNotFound, fmt.Sprintf("no plan named %q", body.Plan))
		return
	}
	switch err := s.opt.Runner.Start(p); {
	case errors.Is(err, ErrBusy):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, guard.ErrRefused):
		writeError(w, http.StatusForbidden, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	default:
		writeJSON(w, http.StatusAccepted, s.opt.Runner.Live())
	}
}

func (s *Server) stop(w http.ResponseWriter, _ *http.Request) {
	if !s.opt.Runner.Stop(10 * time.Second) {
		writeError(w, http.StatusConflict, "nothing is running")
		return
	}
	writeJSON(w, http.StatusAccepted, s.opt.Runner.Live())
}

func (s *Server) remove(w http.ResponseWriter, r *http.Request) {
	if err := s.opt.Store.Delete(r.PathValue("id")); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, store.ErrNotFound) {
			code = http.StatusNotFound
		}
		writeError(w, code, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	events, cancel := s.opt.Runner.Subscribe()
	defer cancel()
	if err := sse(w, "hello", map[string]bool{"running": s.opt.Runner.Live().Running}); err != nil {
		return
	}
	fl.Flush()
	beat := time.NewTicker(s.opt.Heartbeat)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			if _, err := fmt.Fprint(w, ": beat\n\n"); err != nil {
				return
			}
		case ev, ok := <-events:
			if !ok {
				return
			}
			if err := sse(w, ev.Kind, ev.Data); err != nil {
				return
			}
		}
		fl.Flush()
	}
}

func sse(w http.ResponseWriter, event string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
	return err
}

func intParam(r *http.Request, name string, def, lo, hi int) int {
	v, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil {
		return def
	}
	return min(max(v, lo), hi)
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}
