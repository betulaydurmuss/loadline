package store

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/betulaydurmuss/loadline/internal/engine"
	"github.com/betulaydurmuss/loadline/internal/hist"
)

func run(plan string, at time.Time) *engine.Summary {
	h := &hist.H{}
	h.Record(12 * time.Millisecond)
	return &engine.Summary{Plan: plan, Started: at, Ended: at.Add(time.Minute), Requests: 1, Histogram: h}
}

var t0 = time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)

func TestAddListGet(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runs")
	s, err := Open(dir, 3)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		if err := s.Add(run("shop", t0.Add(time.Duration(i)*time.Hour))); err != nil {
			t.Fatal(err)
		}
	}
	list := s.List()
	if len(list) != 3 || s.Len() != 3 || !list[0].Started.Equal(t0.Add(4*time.Hour)) {
		t.Fatalf("%d runs, newest %v", len(list), list[0].Started)
	}
	if !regexp.MustCompile(`^20260304-140000-[0-9a-f]{6}$`).MatchString(list[0].ID) {
		t.Fatalf("id %q", list[0].ID)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	if len(files) != 3 {
		t.Fatalf("%d files", len(files))
	}
	got, err := s.Get(list[1].ID)
	if err != nil || got != list[1] {
		t.Fatalf("get %v", err)
	}
	if _, err := s.Get("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}

	again, err := Open(dir, 3)
	if err != nil {
		t.Fatal(err)
	}
	back, err := again.Get(list[0].ID)
	if err != nil || back.Histogram.Quantile(0.5) != list[0].Histogram.Quantile(0.5) {
		t.Fatalf("reopened: %v", err)
	}
}

func TestPreviousAndDelete(t *testing.T) {
	s, _ := Open("", 0)
	a, b, c := run("shop", t0), run("other", t0.Add(time.Hour)), run("shop", t0.Add(2*time.Hour))
	for _, r := range []*engine.Summary{a, b, c} {
		if err := s.Add(r); err != nil {
			t.Fatal(err)
		}
	}
	if s.Previous(c) != a || s.Previous(a) != nil || s.Previous(b) != nil {
		t.Fatal("previous run")
	}
	if err := s.Delete(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(a.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
	if s.Previous(c) != nil {
		t.Fatal("deleted run still previous")
	}
}

func TestDeleteFile(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, 0)
	r := run("shop", t0)
	_ = s.Add(r)
	if err := s.Delete(r.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, r.ID+".json")); !os.IsNotExist(err) {
		t.Fatalf("file left: %v", err)
	}
}

func TestBadFiles(t *testing.T) {
	dir := t.TempDir()
	s, _ := Open(dir, 0)
	good := run("shop", t0)
	_ = s.Add(good)
	_ = os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "renamed.json"), []byte(`{"id":"other"}`), 0o600)
	again, err := Open(dir, 0)
	if err == nil || !strings.Contains(err.Error(), "broken.json") || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("err %v", err)
	}
	if again.Len() != 1 {
		t.Fatalf("%d runs", again.Len())
	}
}

func TestBadID(t *testing.T) {
	s, _ := Open("", 0)
	r := run("shop", t0)
	r.ID = "../escape"
	if err := s.Add(r); err == nil {
		t.Fatal("bad id accepted")
	}
}
