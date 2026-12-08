package target

import (
	"encoding/json"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"
)

func TestMatch(t *testing.T) {
	cases := map[string]string{
		"GET /products":         "/products",
		"GET /products/":        "/products",
		"GET /products/42":      "/products/{id}",
		"GET /search?q=lamp":    "/search",
		"POST /checkout":        "/checkout",
		"GET /products/42/more": "",
		"GET /products//":       "",
		"DELETE /cart":          "",
		"GET /nowhere":          "",
	}
	for in, want := range cases {
		var method, path string
		for i := range in {
			if in[i] == ' ' {
				method, path = in[:i], in[i+1:]
				break
			}
		}
		rt := Match(method, path)
		got := ""
		if rt != nil {
			got = rt.Pattern
		}
		if got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func median(m Model, rt *Route, inFlight int) time.Duration {
	rng := rand.New(rand.NewPCG(1, 1))
	ds := make([]time.Duration, 2001)
	for i := range ds {
		ds[i] = m.Answer(rt, inFlight, rng).Took
	}
	sort.Slice(ds, func(i, j int) bool { return ds[i] < ds[j] })
	return ds[len(ds)/2]
}

func TestAnswerUnderLoad(t *testing.T) {
	rt := Match("GET", "/products")
	m := Model{Capacity: 64, Speed: 1}
	idle := median(m, rt, 0)
	if idle < 12*time.Millisecond || idle > 16*time.Millisecond {
		t.Fatalf("idle median %v", idle)
	}
	busy := median(m, rt, 60)
	over := median(m, rt, 160)
	if busy <= idle || over < 2*busy {
		t.Fatalf("median idle %v, busy %v, overloaded %v", idle, busy, over)
	}
	fast := median(Model{Capacity: 64, Speed: 2}, rt, 0)
	if fast > idle*6/10 {
		t.Fatalf("speed 2: %v against %v", fast, idle)
	}
}

func TestAnswerStatuses(t *testing.T) {
	rng := rand.New(rand.NewPCG(2, 2))
	count := func(rt *Route, inFlight int) map[int]int {
		out := map[int]int{}
		for range 5000 {
			out[Model{Capacity: 64, Speed: 1}.Answer(rt, inFlight, rng).Status]++
		}
		return out
	}
	idle := count(Match("POST", "/checkout"), 0)
	if idle[201] < 4850 || idle[500] == 0 || idle[503] != 0 {
		t.Fatalf("idle %v", idle)
	}
	over := count(Match("POST", "/checkout"), 200)
	if over[503] < 1000 {
		t.Fatalf("overloaded %v", over)
	}
	if got := count(Match("GET", "/products/1"), 0); got[404] < 50 {
		t.Fatalf("missing %v", got)
	}
	if a := DefaultModel.Answer(nil, 0, rng); a.Status != 404 {
		t.Fatalf("no route: %+v", a)
	}
}

func TestServer(t *testing.T) {
	s := New(Model{Capacity: 64, Speed: 50}, 1)
	var slept []time.Duration
	s.sleep = func(_ *http.Request, d time.Duration) { slept = append(slept, d) }
	for _, path := range []string{"/products", "/products/7", "/nope"} {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if path == "/nope" && rec.Code != 404 {
			t.Fatalf("%s: %d", path, rec.Code)
		}
		var v map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
			t.Fatalf("%s: %v: %s", path, err, rec.Body)
		}
		if rec.Header().Get("Server-Timing") == "" {
			t.Fatal("no Server-Timing")
		}
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/products", nil))
	if rec.Code == 200 && rec.Body.Len() < 2000 {
		t.Fatalf("body of %d bytes", rec.Body.Len())
	}
	if len(slept) != 4 {
		t.Fatalf("slept %d times", len(slept))
	}
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest("GET", "/_stats", nil))
	var st Stats
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || st.Served != 4 || st.Peak != 1 {
		t.Fatalf("stats %+v %v", st, err)
	}
}

func TestServerSleepsAndStops(t *testing.T) {
	s := New(Model{Capacity: 64, Speed: 1}, 3)
	srv := httptest.NewServer(s)
	defer srv.Close()
	began := time.Now()
	resp, err := http.Post(srv.URL+"/checkout", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if took := time.Since(began); took < 5*time.Millisecond {
		t.Fatalf("answered in %v", took)
	}
}
