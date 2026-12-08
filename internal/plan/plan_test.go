package plan

import (
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

const sample = `{
  "name": "shop",
  "base": "http://127.0.0.1:8750/api/",
  "headers": {"Accept": "application/json"},
  "requests": [
    {"name": "list", "path": "/items?page={{int 1 5}}", "weight": 3},
    {"name": "create", "method": "post", "path": "/items", "body": "{\"id\":{{seq}}}", "expect": [201]}
  ],
  "stages": [
    {"duration": "10s", "rate": 100, "ramp": true},
    {"duration": "20s", "rate": 100},
    {"duration": 5, "rate": 300}
  ],
  "thresholds": ["p95 < 250ms", "errors <= 1%"]
}`

func TestParse(t *testing.T) {
	p, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if p.Model() != Open || p.Length() != 35*time.Second || p.Peak() != 300 {
		t.Fatalf("model %s length %v peak %v", p.Model(), p.Length(), p.Peak())
	}
	if p.URL().String() != "http://127.0.0.1:8750/api" {
		t.Fatalf("base %s", p.URL())
	}
	if p.Timeout.Duration != 10*time.Second || p.MaxInFlight != 1000 {
		t.Fatalf("defaults %v %d", p.Timeout, p.MaxInFlight)
	}
	r := p.Requests[1]
	if r.Method != "POST" || r.Weight != 1 || !r.Expected(201) || r.Expected(200) {
		t.Fatalf("request %+v", r)
	}
	if !p.Requests[0].Expected(302) || p.Requests[0].Expected(404) {
		t.Fatal("default success range")
	}
	if len(p.Checks()) != 2 || p.Checks()[1].Value != 0.01 {
		t.Fatalf("checks %+v", p.Checks())
	}
}

func TestLevel(t *testing.T) {
	p, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[time.Duration]float64{
		-time.Second:     0,
		0:                0,
		5 * time.Second:  50,
		10 * time.Second: 100,
		29 * time.Second: 100,
		31 * time.Second: 300,
		35 * time.Second: 0,
	}
	for at, want := range cases {
		if got := p.Level(at); got != want {
			t.Errorf("level at %v = %v, want %v", at, got, want)
		}
	}
}

func TestPick(t *testing.T) {
	p, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for i := range 400 {
		counts[p.Pick(float64(i)/400).Name]++
	}
	if counts["list"] != 300 || counts["create"] != 100 {
		t.Fatalf("mix %v", counts)
	}
	if p.Pick(0.9999999).Name != "create" {
		t.Fatal("edge of the range")
	}
}

func TestBuild(t *testing.T) {
	p, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	v := &Vars{Seq: 7, Rand: rand.New(rand.NewPCG(1, 1)), Now: time.Unix(1, 0)}
	req, err := p.Build(p.Requests[1], v)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(req.Body)
	if req.Method != "POST" || req.URL.String() != "http://127.0.0.1:8750/api/items" || string(b) != `{"id":7}` {
		t.Fatalf("%s %s %s", req.Method, req.URL, b)
	}
	if req.Header.Get("Content-Type") != "application/json" || req.Header.Get("Accept") != "application/json" {
		t.Fatalf("headers %v", req.Header)
	}
	req, err = p.Build(p.Requests[0], v)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`/api/items\?page=[1-5]$`).MatchString(req.URL.String()) {
		t.Fatalf("url %s", req.URL)
	}
	if req.Header.Get("Content-Type") != "" {
		t.Fatal("content type without a body")
	}
}

func TestValidateErrors(t *testing.T) {
	cases := map[string]string{
		`{"requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1}]}`:                                               "base: missing",
		`{"base":"ftp://x","requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1}]}`:                              "want an http or https URL",
		`{"base":"http://x?a=1","requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1}]}`:                         "query or fragment",
		`{"base":"http://x","stages":[{"duration":"1s","rate":1}]}`:                                                       "at least one is needed",
		`{"base":"http://x","requests":[{"path":"x"}],"stages":[{"duration":"1s","rate":1}]}`:                             "must start with /",
		`{"base":"http://x","requests":[{"path":"/","method":"g t"}],"stages":[{"duration":"1s","rate":1}]}`:              "not a valid method",
		`{"base":"http://x","requests":[{"path":"/","weight":-1}],"stages":[{"duration":"1s","rate":1}]}`:                 "weight",
		`{"base":"http://x","requests":[{"path":"/","expect":[42]}],"stages":[{"duration":"1s","rate":1}]}`:               "not a status code",
		`{"base":"http://x","requests":[{"path":"/{{nope}}"}],"stages":[{"duration":"1s","rate":1}]}`:                     "unknown placeholder",
		`{"base":"http://x","requests":[{"path":"/"},{"path":"/"}],"stages":[{"duration":"1s","rate":1}]}`:                "used twice",
		`{"base":"http://x","requests":[{"path":"/"}],"stages":[]}`:                                                       "stages: at least one",
		`{"base":"http://x","requests":[{"path":"/"}],"stages":[{"duration":"0s","rate":1}]}`:                             "must be positive",
		`{"base":"http://x","requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1,"users":2}]}`:                   "not both",
		`{"base":"http://x","requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1},{"duration":"1s","users":2}]}`: "one or the other",
		`{"base":"http://x","requests":[{"path":"/"}],"stages":[{"duration":"1s"}]}`:                                      "every stage is empty",
		`{"base":"http://x","requests":[{"path":"/"}],"stages":[{"duration":"25h","rate":1}]}`:                            "longer than",
		`{"base":"http://x","requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1e9}]}`:                           "outside 0..",
		`{"base":"http://x","requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1}],"thresholds":["p95 ~ 1ms"]}`:  "comparison",
		`{"base":"http://x","headers":{"a b":"c"},"requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1}]}`:       "not a valid name",
		`{"base":"http://x","requests":[{"path":"/"}],"stages":[{"duration":"soon","rate":1}]}`:                           "invalid duration",
		`{"base":"http://x","requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1}],"extra":1}`:                   "unknown field",
	}
	for in, want := range cases {
		_, err := Parse([]byte(in))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\n  got %v, want %q", in, err, want)
		}
	}
}

func TestClosedModel(t *testing.T) {
	p, err := Parse([]byte(`{"base":"http://x","requests":[{"path":"/"}],"think":"100ms",
		"stages":[{"duration":"2s","users":10,"ramp":true},{"duration":"1s"},{"duration":"1s","users":4}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.Model() != Closed || p.Level(time.Second) != 5 || p.Level(2500*time.Millisecond) != 0 || p.Level(3500*time.Millisecond) != 4 {
		t.Fatalf("model %s levels %v %v", p.Model(), p.Level(time.Second), p.Level(3500*time.Millisecond))
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "checkout.json")
	if err := os.WriteFile(path, []byte(strings.Replace(sample, `"name": "shop",`, "", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "checkout" {
		t.Fatalf("name %q", p.Name)
	}
	if _, err := Load(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing file loaded")
	}
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte(`{"base":"x"}`), 0o600)
	if _, err := Load(bad); err == nil || !strings.Contains(err.Error(), "bad.json") {
		t.Fatalf("error %v does not name the file", err)
	}
}

func TestQuick(t *testing.T) {
	p, err := Quick("http://localhost:8080/health?full=1", "", 50, 0, 10*time.Second, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "localhost:8080" || p.Requests[0].Path != "/health?full=1" || p.Length() != 15*time.Second || p.Model() != Open {
		t.Fatalf("%+v", p)
	}
	if p.Requests[0].Name != "GET /health?full=1" {
		t.Fatalf("name %q", p.Requests[0].Name)
	}
	if _, err := Quick("http://localhost/", "", 0, 0, time.Second, 0); err == nil {
		t.Fatal("no level accepted")
	}
}

func TestNext(t *testing.T) {
	p, err := Parse([]byte(`{"base":"http://x","requests":[{"path":"/"}],"stages":[{"duration":"10s","rate":100,"ramp":true},{"duration":"1s"},{"duration":"2s","rate":100}]}`))
	if err != nil {
		t.Fatal(err)
	}
	near := func(got, want time.Duration) bool {
		return got > want-15*time.Millisecond && got < want+15*time.Millisecond
	}
	// On the ramp the rate at t is 10t, so the first request is due when
	// 5t² = 1.
	if got := p.Next(0, 1); !near(got, 447*time.Millisecond) {
		t.Errorf("first on the ramp at %v", got)
	}
	if got := p.Next(9*time.Second, 1); !near(got, 9*time.Second+11*time.Millisecond) {
		t.Errorf("late on the ramp: %v", got)
	}
	// The pause is skipped, and the steady stage spaces requests 10ms apart.
	if got := p.Next(10*time.Second-time.Millisecond, 1); !near(got, 11*time.Second) {
		t.Errorf("across the pause: %v", got)
	}
	if got := p.Next(11*time.Second, 1); got != 11*time.Second+10*time.Millisecond {
		t.Errorf("steady: %v", got)
	}
	if got := p.Next(13*time.Second-time.Millisecond, 1); got < p.Length() {
		t.Errorf("past the end: %v", got)
	}
}
