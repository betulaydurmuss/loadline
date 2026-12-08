// Package plan reads a load plan: where to send requests, which ones and in
// what mix, how hard to push over time, and what counts as a pass.
package plan

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Limits on what a plan may ask for.
const (
	MaxDuration = 24 * time.Hour
	MaxRate     = 100000
	MaxUsers    = 10000
	maxFile     = 4 << 20
)

// Models of load.
const (
	// Open sends requests at a set rate whether or not earlier ones have
	// been answered, the way independent clients arrive.
	Open = "open"
	// Closed keeps a set number of users, each sending its next request
	// when the last one is answered.
	Closed = "closed"
)

// Plan is a load test.
type Plan struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Base        string            `json:"base"`
	Headers     map[string]string `json:"headers,omitempty"`
	Timeout     Duration          `json:"timeout,omitzero"`
	Requests    []*Request        `json:"requests"`
	Stages      []Stage           `json:"stages"`
	// MaxInFlight bounds the requests waiting for an answer in the open
	// model. A request due while all are busy waits for one, and is counted
	// as dropped if it waited longer than the timeout.
	MaxInFlight int `json:"max_in_flight,omitempty"`
	// Think is the pause a user takes between requests in the closed model.
	Think      Duration `json:"think,omitzero"`
	Thresholds []string `json:"thresholds,omitempty"`
	Seed       uint64   `json:"seed,omitempty"`

	model  string
	base   *url.URL
	checks []Threshold
	total  int
}

// Request is one kind of request in the mix.
type Request struct {
	Name    string            `json:"name"`
	Method  string            `json:"method,omitempty"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
	Weight  int               `json:"weight,omitempty"`
	// Expect lists the status codes that count as success; by default
	// anything below 400.
	Expect []int `json:"expect,omitempty"`

	path    *Template
	body    *Template
	headers map[string]*Template
}

// Stage is a stretch of the test. Each stage sets either a rate or a
// number of users; with Ramp it moves there in a straight line from where
// the stage before it ended (or from nothing).
type Stage struct {
	Duration Duration `json:"duration"`
	Rate     float64  `json:"rate,omitempty"`
	Users    int      `json:"users,omitempty"`
	Ramp     bool     `json:"ramp,omitempty"`
}

// Duration is a time.Duration written as "1m30s" in JSON.
type Duration struct{ time.Duration }

// MarshalJSON writes the duration as a string.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

// UnmarshalJSON reads "1m30s", or a number of seconds.
func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		var secs float64
		if json.Unmarshal(b, &secs) != nil {
			return fmt.Errorf("duration: want a string like \"30s\", got %s", b)
		}
		d.Duration = time.Duration(secs * float64(time.Second))
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	d.Duration = v
	return nil
}

// Load reads and checks a plan file.
func Load(path string) (*Plan, error) {
	f, err := os.Open(path) //nolint:gosec // the user names the plan
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if st.Size() > maxFile {
		return nil, fmt.Errorf("%s: larger than %d MB", path, maxFile>>20)
	}
	b := make([]byte, st.Size())
	if _, err := f.Read(b); err != nil && st.Size() > 0 {
		return nil, err
	}
	p, err := Parse(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if p.Name == "" {
		p.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	return p, nil
}

// Parse reads and checks a plan.
func Parse(b []byte) (*Plan, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var p Plan
	if err := dec.Decode(&p); err != nil {
		return nil, err
	}
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return &p, nil
}

// Validate checks the plan, fills in defaults and compiles templates. It
// is called by Load and Parse; call it again after changing a plan.
func (p *Plan) Validate() error {
	var errs []error
	bad := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	u, err := url.Parse(p.Base)
	switch {
	case p.Base == "":
		bad("base: missing; give the scheme and host, like http://127.0.0.1:8080")
	case err != nil:
		bad("base: %v", err)
	case u.Scheme != "http" && u.Scheme != "https":
		bad("base %q: want an http or https URL", p.Base)
	case u.Host == "":
		bad("base %q: no host", p.Base)
	case u.RawQuery != "" || u.Fragment != "":
		bad("base %q: a query or fragment belongs in the request path", p.Base)
	default:
		u.Path = strings.TrimSuffix(u.Path, "/")
		p.base = u
	}
	if p.Timeout.Duration == 0 {
		p.Timeout.Duration = 10 * time.Second
	}
	if p.Timeout.Duration < 0 || p.Timeout.Duration > 10*time.Minute {
		bad("timeout %v: want between 0 and 10m", p.Timeout)
	}
	if p.Think.Duration < 0 {
		bad("think: negative")
	}
	if p.MaxInFlight < 0 {
		bad("max_in_flight: negative")
	}
	if p.MaxInFlight == 0 {
		p.MaxInFlight = 1000
	}
	for k := range p.Headers {
		if !validHeader(k) {
			bad("header %q: not a valid name", k)
		}
	}

	if len(p.Requests) == 0 {
		bad("requests: at least one is needed")
	}
	names := map[string]bool{}
	p.total = 0
	for i, r := range p.Requests {
		if r == nil {
			bad("requests[%d]: empty", i)
			continue
		}
		if err := r.compile(); err != nil {
			bad("requests[%d] %s: %v", i, r.Name, err)
			continue
		}
		if names[r.Name] {
			bad("requests[%d]: name %q used twice", i, r.Name)
		}
		names[r.Name] = true
		p.total += r.Weight
	}

	p.model = ""
	var length time.Duration
	if len(p.Stages) == 0 {
		bad("stages: at least one is needed")
	}
	for i, s := range p.Stages {
		switch {
		case s.Duration.Duration <= 0:
			bad("stages[%d]: duration must be positive", i)
		case s.Rate != 0 && s.Users != 0:
			bad("stages[%d]: set a rate or users, not both", i)
		case s.Rate < 0 || s.Rate > MaxRate || math.IsNaN(s.Rate):
			bad("stages[%d]: rate %v outside 0..%d per second", i, s.Rate, MaxRate)
		case s.Users < 0 || s.Users > MaxUsers:
			bad("stages[%d]: users %d outside 0..%d", i, s.Users, MaxUsers)
		}
		m := Open
		if s.Users > 0 {
			m = Closed
		}
		if s.Rate == 0 && s.Users == 0 {
			m = p.model // a pause fits either
		}
		if m != "" && p.model != "" && m != p.model {
			bad("stages[%d]: mixes a rate and users; a plan uses one or the other", i)
		}
		if p.model == "" {
			p.model = m
		}
		length += s.Duration.Duration
	}
	if p.model == "" && len(p.Stages) > 0 {
		bad("stages: every stage is empty; give a rate or users")
	}
	if length > MaxDuration {
		bad("stages: %v in all, longer than %v", length, MaxDuration)
	}

	p.checks = p.checks[:0]
	for _, t := range p.Thresholds {
		c, err := ParseThreshold(t)
		if err != nil {
			bad("thresholds: %v", err)
			continue
		}
		p.checks = append(p.checks, c)
	}
	return errors.Join(errs...)
}

func (r *Request) compile() error {
	if r.Method == "" {
		r.Method = http.MethodGet
	}
	r.Method = strings.ToUpper(r.Method)
	if !validMethod(r.Method) {
		return fmt.Errorf("method %q: not a valid method", r.Method)
	}
	if !strings.HasPrefix(r.Path, "/") {
		return fmt.Errorf("path %q: must start with / (it is added to base)", r.Path)
	}
	if r.Name == "" {
		r.Name = r.Method + " " + r.Path
	}
	if r.Weight == 0 {
		r.Weight = 1
	}
	if r.Weight < 0 || r.Weight > 1000 {
		return fmt.Errorf("weight %d: want 1..1000", r.Weight)
	}
	for _, c := range r.Expect {
		if c < 100 || c > 599 {
			return fmt.Errorf("expect: %d is not a status code", c)
		}
	}
	var err error
	if r.path, err = Compile(r.Path); err != nil {
		return fmt.Errorf("path: %w", err)
	}
	if r.body, err = Compile(r.Body); err != nil {
		return fmt.Errorf("body: %w", err)
	}
	r.headers = map[string]*Template{}
	for k, v := range r.Headers {
		if !validHeader(k) {
			return fmt.Errorf("header %q: not a valid name", k)
		}
		if r.headers[k], err = Compile(v); err != nil {
			return fmt.Errorf("header %s: %w", k, err)
		}
	}
	return nil
}

func validMethod(m string) bool {
	if m == "" {
		return false
	}
	for _, c := range m {
		if c < 'A' || c > 'Z' {
			return false
		}
	}
	return true
}

func validHeader(k string) bool {
	if k == "" {
		return false
	}
	for _, c := range k {
		if c <= ' ' || c >= 0x7f || strings.ContainsRune(`"(),/:;<=>?@[\]{}`, c) {
			return false
		}
	}
	return true
}

// Model is Open or Closed.
func (p *Plan) Model() string { return p.model }

// URL is the base address.
func (p *Plan) URL() *url.URL { return p.base }

// Checks are the parsed thresholds.
func (p *Plan) Checks() []Threshold { return p.checks }

// Length is how long the plan runs.
func (p *Plan) Length() time.Duration {
	var d time.Duration
	for _, s := range p.Stages {
		d += s.Duration.Duration
	}
	return d
}

func (s Stage) level() float64 {
	if s.Users > 0 {
		return float64(s.Users)
	}
	return s.Rate
}

// Level is the rate (open model) or number of users (closed model) the
// plan asks for at t after the start; zero once it is over.
func (p *Plan) Level(t time.Duration) float64 {
	if t < 0 {
		return 0
	}
	from := 0.0
	for _, s := range p.Stages {
		d := s.Duration.Duration
		if t < d {
			if !s.Ramp {
				return s.level()
			}
			return from + (s.level()-from)*float64(t)/float64(d)
		}
		t -= d
		from = s.level()
	}
	return 0
}

// Next returns when the next request is due after one due at t: the
// moment the rate, added up from t, comes to n requests (1 for evenly
// spaced requests). It returns Length or later when none is left.
func (p *Plan) Next(t time.Duration, n float64) time.Duration {
	const step = 10 * time.Millisecond
	length := p.Length()
	for t < length {
		r := p.Level(t)
		if r > 0 && n/r <= step.Seconds() {
			return t + time.Duration(n/r*float64(time.Second))
		}
		n -= r * step.Seconds()
		t += step
	}
	return t
}

// Peak is the highest level any stage reaches.
func (p *Plan) Peak() float64 {
	var m float64
	for _, s := range p.Stages {
		m = max(m, s.level())
	}
	return m
}

// Pick chooses a request in proportion to the weights; u is uniform in
// [0, 1).
func (p *Plan) Pick(u float64) *Request {
	n := int(u * float64(p.total))
	for _, r := range p.Requests {
		if n < r.Weight {
			return r
		}
		n -= r.Weight
	}
	return p.Requests[len(p.Requests)-1]
}

// Expected tells whether a status code counts as success.
func (r *Request) Expected(code int) bool {
	if len(r.Expect) == 0 {
		return code >= 200 && code < 400
	}
	for _, c := range r.Expect {
		if c == code {
			return true
		}
	}
	return false
}

// Build makes the HTTP request for the n-th send.
func (p *Plan) Build(r *Request, v *Vars) (*http.Request, error) {
	target := p.base.String() + r.path.Render(v)
	var body *strings.Reader
	if b := r.body.Render(v); b != "" {
		body = strings.NewReader(b)
	}
	var req *http.Request
	var err error
	if body != nil {
		req, err = http.NewRequest(r.Method, target, body)
	} else {
		req, err = http.NewRequest(r.Method, target, http.NoBody)
	}
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "loadline")
	for k, val := range p.Headers {
		req.Header.Set(k, val)
	}
	for k, t := range r.headers {
		req.Header.Set(k, t.Render(v))
	}
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", sniff(r.Body))
	}
	return req, nil
}

func sniff(body string) string {
	t := strings.TrimSpace(body)
	if strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		return "application/json"
	}
	return "text/plain; charset=utf-8"
}

// Quick builds a one-request plan from the command line: a URL, a level
// held for d, and an optional ramp up to it first.
func Quick(rawURL, method string, rate float64, users int, d, ramp time.Duration) (*Plan, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}
	p := &Plan{
		Name:     u.Host,
		Base:     u.Scheme + "://" + u.Host,
		Requests: []*Request{{Name: strings.ToUpper(cmp(method, "GET")) + " " + path, Method: method, Path: path}},
	}
	if ramp > 0 {
		p.Stages = append(p.Stages, Stage{Duration: Duration{ramp}, Rate: rate, Users: users, Ramp: true})
	}
	p.Stages = append(p.Stages, Stage{Duration: Duration{d}, Rate: rate, Users: users})
	if err := p.Validate(); err != nil {
		return nil, err
	}
	return p, nil
}

func cmp(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
