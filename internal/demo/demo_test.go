package demo

import (
	"strings"
	"testing"
	"time"

	"github.com/betulaydurmuss/loadline/internal/plan"
	"github.com/betulaydurmuss/loadline/internal/store"
)

func TestPlans(t *testing.T) {
	ps, err := Plans("http://127.0.0.1:9999")
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 5 || ps[0].Name != "breaking-point" {
		t.Fatalf("%d plans, first %s", len(ps), ps[0].Name)
	}
	for _, p := range ps {
		if p.URL().String() != "http://127.0.0.1:9999" || p.Description == "" {
			t.Errorf("%s: base %s", p.Name, p.URL())
		}
	}
	models := map[string]bool{}
	for _, p := range ps {
		models[p.Model()] = true
	}
	if !models[plan.Open] || !models[plan.Closed] {
		t.Fatal("demo plans should show both models")
	}
	if _, err := Plans(""); err != nil {
		t.Fatal(err)
	}
}

func TestSeed(t *testing.T) {
	ps, _ := Plans("")
	st, _ := store.Open("", 0)
	now := time.Date(2026, 5, 6, 18, 0, 0, 0, time.UTC)
	if err := Seed(st, ps, now, 1); err != nil {
		t.Fatal(err)
	}
	runs := st.List()
	if len(runs) != len(history()) {
		t.Fatalf("%d runs", len(runs))
	}
	byPlan := map[string][]float64{}
	for _, r := range runs {
		if !r.Simulated || r.Requests == 0 || !r.Ended.Before(now.Add(time.Second)) {
			t.Fatalf("%s: %+v", r.ID, r)
		}
		byPlan[r.Plan] = append(byPlan[r.Plan], r.Latency.P99)
	}
	// Newest first: browse today, two days ago, four days ago (the bad
	// release), seven and ten days ago.
	b := byPlan["browse"]
	if len(b) != 5 || b[2] < 1.5*b[1] || b[2] < 1.5*b[3] {
		t.Fatalf("browse p99 by run %v: the bad release should stand out", b)
	}
	var bp []string
	for _, r := range runs {
		if r.Plan == "breaking-point" {
			bp = append(bp, r.ID)
			if r.Pass {
				t.Errorf("breaking-point %s passed; it is meant to find the limit", r.ID)
			}
		}
	}
	if len(bp) != 3 {
		t.Fatalf("breaking-point runs %v", bp)
	}
	for _, r := range runs {
		if r.Plan == "smoke" && !r.Pass && !strings.HasPrefix(r.ID, now.AddDate(0, 0, -4).Format("20060102")) {
			t.Errorf("smoke %s failed: %+v", r.ID, r.Checks)
		}
	}
}
