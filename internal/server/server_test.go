package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/betulaydurmuss/loadline/internal/demo"
	"github.com/betulaydurmuss/loadline/internal/engine"
	"github.com/betulaydurmuss/loadline/internal/guard"
	"github.com/betulaydurmuss/loadline/internal/plan"
	"github.com/betulaydurmuss/loadline/internal/store"
	"github.com/betulaydurmuss/loadline/internal/target"
)

type fixture struct {
	srv    *httptest.Server
	store  *store.Store
	runner *Runner
	plans  []*plan.Plan
	// release lets a fake run finish.
	release chan struct{}
}

func setup(t *testing.T, opt Options) *fixture {
	t.Helper()
	ps, err := demo.Plans("")
	if err != nil {
		t.Fatal(err)
	}
	away, err := plan.Parse([]byte(`{"name":"elsewhere","base":"http://example.com","requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1}]}`))
	if err != nil {
		t.Fatal(err)
	}
	ps = append(ps, away)
	st, _ := store.Open("", 0)
	for _, s := range seeded(t, ps) {
		if err := st.Add(s); err != nil {
			t.Fatal(err)
		}
	}
	f := &fixture{store: st, plans: ps, release: make(chan struct{})}
	f.runner = NewRunner(st, guard.Loopback(), nil)
	f.runner.run = func(ctx context.Context, p *plan.Plan, o engine.Options) (*engine.Summary, error) {
		for i := range 3 {
			o.Tick(engine.Tick{Second: engine.Second{T: i, Level: 10, Done: 10}, Length: p.Length().Seconds()})
		}
		select {
		case <-f.release:
		case <-ctx.Done():
		}
		s := engine.Simulate(p, time.Now(), 5, demo.Responder(target.DefaultModel))
		s.Stopped = ctx.Err() != nil
		return s, nil
	}
	opt.Plans = func() ([]*plan.Plan, error) { return ps, nil }
	opt.Store = st
	opt.Runner = f.runner
	opt.Heartbeat = 50 * time.Millisecond
	f.srv = httptest.NewServer(New(opt))
	t.Cleanup(f.srv.Close)
	return f
}

// seeded works out the demo history once for all tests.
var seeded = func() func(*testing.T, []*plan.Plan) []*engine.Summary {
	var (
		once sync.Once
		runs []*engine.Summary
		err  error
	)
	return func(t *testing.T, ps []*plan.Plan) []*engine.Summary {
		once.Do(func() {
			st, _ := store.Open("", 0)
			err = demo.Seed(st, ps, time.Now(), 1)
			runs = st.List()
		})
		if err != nil {
			t.Fatal(err)
		}
		return runs
	}
}()

func (f *fixture) do(t *testing.T, method, path string, body string, action bool) (*http.Response, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, f.srv.URL+path, strings.NewReader(body))
	if action {
		req.Header.Set(ActionHeader, "1")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

func TestReadEndpoints(t *testing.T) {
	f := setup(t, Options{Meta: Meta{Version: "test", Mode: "demo"}})
	resp, b := f.do(t, "GET", "/api/meta", "", false)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"mode":"demo"`) || !strings.Contains(string(b), `"allowed":[]`) {
		t.Fatalf("meta %d %s", resp.StatusCode, b)
	}
	if resp.Header.Get("Content-Security-Policy") == "" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("headers")
	}

	_, b = f.do(t, "GET", "/api/plans", "", false)
	var plans []PlanView
	if err := json.Unmarshal(b, &plans); err != nil {
		t.Fatal(err)
	}
	if len(plans) != 6 {
		t.Fatalf("%d plans", len(plans))
	}
	for _, p := range plans {
		switch p.Name {
		case "elsewhere":
			if p.Allowed || !strings.Contains(p.Refusal, "example.com") {
				t.Errorf("elsewhere allowed: %+v", p)
			}
		case "spike":
			// 100, then a step to 800, then back: the profile has the
			// corners of each step.
			want := [][2]float64{{0, 100}, {29.999, 100}, {30, 800}, {39.999, 800}, {40, 100}, {79.999, 100}}
			if len(p.Profile) != len(want) {
				t.Fatalf("spike profile %v", p.Profile)
			}
			for i := range want {
				if p.Profile[i] != want[i] {
					t.Fatalf("spike profile %v", p.Profile)
				}
			}
			if p.Last == nil || p.Last.Plan != "spike" {
				t.Errorf("spike last run %+v", p.Last)
			}
		case "checkout":
			if p.Model != "closed" || p.Think != "200ms" || p.MaxInFlight != 0 {
				t.Errorf("checkout %+v", p)
			}
		}
	}

	_, b = f.do(t, "GET", "/api/runs?plan=browse&limit=3", "", false)
	var runs []RunBrief
	_ = json.Unmarshal(b, &runs)
	if len(runs) != 3 || runs[0].Plan != "browse" || len(runs[0].Trace) == 0 || len(runs[0].Trace) > 60 {
		t.Fatalf("runs %+v", runs)
	}

	resp, b = f.do(t, "GET", "/api/runs/"+runs[0].ID, "", false)
	var d struct {
		ID       string       `json:"id"`
		Previous string       `json:"previous"`
		Buckets  []BucketView `json:"buckets"`
		Status   []Count      `json:"status_list"`
		Verdict  string       `json:"verdict"`
		Against  *struct {
			Before string `json:"before"`
		} `json:"against"`
		Seconds []engine.Second `json:"seconds"`
	}
	if err := json.Unmarshal(b, &d); err != nil || resp.StatusCode != 200 {
		t.Fatalf("%d %v", resp.StatusCode, err)
	}
	if d.Previous != runs[1].ID || d.Against == nil || d.Against.Before != runs[1].ID || len(d.Buckets) != 40 || len(d.Status) == 0 || d.Verdict == "" || len(d.Seconds) < 180 {
		t.Fatalf("detail %+v", d)
	}
	if resp, _ := f.do(t, "GET", "/api/runs/nope", "", false); resp.StatusCode != 404 {
		t.Fatalf("missing run %d", resp.StatusCode)
	}

	resp, b = f.do(t, "GET", "/api/compare?a="+runs[1].ID+"&b="+runs[0].ID+"&tolerance=0.2", "", false)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"tolerance":0.2`) || !strings.Contains(string(b), `"spectrum_a":[{`) {
		t.Fatalf("compare %d %s", resp.StatusCode, b[:min(len(b), 300)])
	}
	for _, q := range []string{"?a=x&b=y", "?a=" + runs[0].ID + "&b=" + runs[1].ID + "&tolerance=lots"} {
		if resp, _ := f.do(t, "GET", "/api/compare"+q, "", false); resp.StatusCode < 400 {
			t.Errorf("compare%s: %d", q, resp.StatusCode)
		}
	}

	resp, b = f.do(t, "GET", "/", "", false)
	if resp.StatusCode != 200 || !strings.Contains(string(b), "<!doctype html>") {
		t.Fatalf("page %d", resp.StatusCode)
	}
}

func TestToken(t *testing.T) {
	f := setup(t, Options{Token: "s3cret"})
	if resp, _ := f.do(t, "GET", "/api/runs", "", false); resp.StatusCode != 401 {
		t.Fatalf("no token: %d", resp.StatusCode)
	}
	if resp, _ := f.do(t, "GET", "/api/runs?token=s3cret", "", false); resp.StatusCode != 200 {
		t.Fatalf("query token: %d", resp.StatusCode)
	}
	req, _ := http.NewRequest("GET", f.srv.URL+"/api/meta", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("bearer: %v %d", err, resp.StatusCode)
	}
	_ = resp.Body.Close()
	if resp, _ := f.do(t, "GET", "/healthz", "", false); resp.StatusCode != 200 {
		t.Fatal("healthz behind the token")
	}
}

func TestStartStop(t *testing.T) {
	f := setup(t, Options{})
	before := f.store.Len()
	if resp, _ := f.do(t, "POST", "/api/runs", `{"plan":"smoke"}`, false); resp.StatusCode != 403 {
		t.Fatalf("no action header: %d", resp.StatusCode)
	}
	for body, code := range map[string]int{`{"plan":"nope"}`: 404, `{"plan":"elsewhere"}`: 403, `not json`: 400} {
		if resp, b := f.do(t, "POST", "/api/runs", body, true); resp.StatusCode != code {
			t.Errorf("%s: %d %s", body, resp.StatusCode, b)
		}
	}

	events, cancel := f.runner.Subscribe()
	defer cancel()
	resp, b := f.do(t, "POST", "/api/runs", `{"plan":"smoke"}`, true)
	if resp.StatusCode != 202 || !strings.Contains(string(b), `"running":true`) {
		t.Fatalf("start %d %s", resp.StatusCode, b)
	}
	if resp, _ := f.do(t, "POST", "/api/runs", `{"plan":"browse"}`, true); resp.StatusCode != 409 {
		t.Fatalf("second start: %d", resp.StatusCode)
	}
	kinds := map[string]int{}
	deadline := time.After(5 * time.Second)
	for kinds["tick"] < 3 {
		select {
		case ev := <-events:
			kinds[ev.Kind]++
		case <-deadline:
			t.Fatalf("events %v", kinds)
		}
	}
	live := f.runner.Live()
	if !live.Running || len(live.Ticks) != 3 || live.Plan.Name != "smoke" {
		t.Fatalf("live %+v", live)
	}
	resp, b = f.do(t, "POST", "/api/live/stop", "", true)
	if resp.StatusCode != 202 || !strings.Contains(string(b), `"running":false`) {
		t.Fatalf("stop %d %s", resp.StatusCode, b)
	}
	if f.store.Len() != before+1 {
		t.Fatal("stopped run not kept")
	}
	last, _ := f.store.Get(f.runner.Live().Last)
	if last == nil || !last.Stopped {
		t.Fatalf("last run %+v", last)
	}
	if resp, _ := f.do(t, "POST", "/api/live/stop", "", true); resp.StatusCode != 409 {
		t.Fatalf("stop when idle: %d", resp.StatusCode)
	}

	// A run that ends by itself.
	if resp, _ := f.do(t, "POST", "/api/runs", `{"plan":"spike"}`, true); resp.StatusCode != 202 {
		t.Fatal("restart")
	}
	close(f.release)
	for {
		select {
		case ev := <-events:
			if ev.Kind == "finished" {
				b := ev.Data.(RunBrief)
				if b.Plan != "spike" {
					continue // the stopped smoke run
				}
				if b.Stopped {
					t.Fatalf("finished %+v", b)
				}
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no finished event")
		}
	}
}

func TestDeleteAndReadOnly(t *testing.T) {
	f := setup(t, Options{})
	id := f.store.List()[0].ID
	if resp, _ := f.do(t, "DELETE", "/api/runs/"+id, "", true); resp.StatusCode != 204 {
		t.Fatalf("delete %d", resp.StatusCode)
	}
	if resp, _ := f.do(t, "DELETE", "/api/runs/"+id, "", true); resp.StatusCode != 404 {
		t.Fatalf("delete again %d", resp.StatusCode)
	}

	ro := setup(t, Options{ReadOnly: true})
	if resp, b := ro.do(t, "POST", "/api/runs", `{"plan":"smoke"}`, true); resp.StatusCode != 403 || !strings.Contains(string(b), "read-only") {
		t.Fatalf("read-only start %d %s", resp.StatusCode, b)
	}
}

func TestStream(t *testing.T) {
	f := setup(t, Options{})
	resp, err := http.Get(f.srv.URL + "/api/stream")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatal(resp.Header)
	}
	lines := bufio.NewScanner(resp.Body)
	want := []string{"event: hello", "event: started", "event: tick"}
	started := false
	for _, w := range want {
		for {
			if !lines.Scan() {
				t.Fatalf("stream ended before %q", w)
			}
			line := lines.Text()
			if line == "event: hello" && !started {
				started = true
				go func() {
					req, _ := http.NewRequest("POST", f.srv.URL+"/api/runs", strings.NewReader(`{"plan":"smoke"}`))
					req.Header.Set(ActionHeader, "1")
					if r, err := http.DefaultClient.Do(req); err == nil {
						_ = r.Body.Close()
					}
				}()
			}
			if line == w {
				break
			}
		}
	}
	f.runner.Stop(5 * time.Second)
}
