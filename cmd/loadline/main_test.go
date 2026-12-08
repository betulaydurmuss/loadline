package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/betulaydurmuss/loadline/internal/engine"
	"github.com/betulaydurmuss/loadline/internal/target"
)

func call(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

func TestUsage(t *testing.T) {
	code, _, stderr := call()
	if code != 2 || !strings.Contains(stderr, "commands:") || !strings.Contains(stderr, "compare") {
		t.Fatalf("%d %s", code, stderr)
	}
	if code, _, stderr := call("fly"); code != 2 || !strings.Contains(stderr, `unknown command "fly"`) {
		t.Fatalf("%d %s", code, stderr)
	}
	if code, out, _ := call("version"); code != 0 || out != "loadline dev\n" {
		t.Fatalf("%d %q", code, out)
	}
	if code, _, _ := call("run"); code != 2 {
		t.Fatalf("run without a plan: %d", code)
	}
	if code, _, _ := call("run", "-url", "http://127.0.0.1/", "plan.json"); code != 2 {
		t.Fatalf("run with both: %d", code)
	}
}

func TestCheck(t *testing.T) {
	code, out, _ := call("check", "../../internal/demo/plans/browse.json", "../../internal/demo/plans/checkout.json")
	if code != 0 {
		t.Fatalf("%d\n%s", code, out)
	}
	for _, want := range []string{"browse", "ramp to 300 requests/s", "53%  one product", "about 44 985 requests", "closed, 1m30s in all, up to 40 users"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte(`{"base":"http://x","requests":[],"stages":[]}`), 0o600)
	away := filepath.Join(dir, "away.json")
	_ = os.WriteFile(away, []byte(`{"base":"http://example.com","requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1}]}`), 0o600)
	code, out, _ = call("check", bad, away)
	if code != 1 || !strings.Contains(out, "not valid") || !strings.Contains(out, "refused:") {
		t.Fatalf("%d\n%s", code, out)
	}
	if code, _, _ := call("check", "-allow", "example.com", away); code != 0 {
		t.Fatalf("allowed: %d", code)
	}
}

func TestRunAndCompare(t *testing.T) {
	shop := httptest.NewServer(target.New(target.Model{Capacity: 64, Speed: 20}, 1))
	defer shop.Close()
	dir := t.TempDir()
	plan := filepath.Join(dir, "shop.json")
	_ = os.WriteFile(plan, []byte(fmt.Sprintf(`{"base":%q,"requests":[{"path":"/products"},{"path":"/products/{{int 1 9}}","expect":[200,404]}],
		"stages":[{"duration":"500ms","rate":100}],"thresholds":["errors < 5%%"]}`, shop.URL)), 0o600)
	a, b := filepath.Join(dir, "a.json"), filepath.Join(dir, "b.json")
	runs := filepath.Join(dir, "runs")
	code, out, stderr := call("run", "-out", a, "-save", runs, plan)
	if code != 0 || !strings.Contains(out, "PASS") || !strings.Contains(stderr, "shop, open model") || !strings.Contains(stderr, "1s  rate") {
		t.Fatalf("%d\n%s\n%s", code, out, stderr)
	}
	files, _ := filepath.Glob(filepath.Join(runs, "*.json"))
	if len(files) != 1 {
		t.Fatalf("saved %d", len(files))
	}
	var s engine.Summary
	raw, _ := os.ReadFile(a)
	if err := json.Unmarshal(raw, &s); err != nil || s.ID == "" || s.Requests == 0 {
		t.Fatalf("result file: %v %+v", err, s.ID)
	}
	if code, out, _ := call("run", "-quiet", "-format", "json", "-out", b, plan); code != 0 || !strings.HasPrefix(out, "{") {
		t.Fatalf("json run %d", code)
	}
	code, out, _ = call("compare", "-tolerance", "10", a, b)
	if code != 0 || !strings.Contains(out, "no regression") {
		t.Fatalf("compare %d\n%s", code, out)
	}

	// Make b look much slower.
	raw, _ = os.ReadFile(b)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	lat := m["latency"].(map[string]any)
	for k, v := range lat {
		lat[k] = v.(float64) * 10
	}
	raw, _ = json.Marshal(m)
	_ = os.WriteFile(b, raw, 0o600)
	code, out, _ = call("compare", "-format", "markdown", a, b)
	if code != 1 || !strings.Contains(out, "**regressed**") {
		t.Fatalf("regression %d\n%s", code, out)
	}
	_ = os.WriteFile(b, []byte(`{}`), 0o600)
	if code, _, stderr := call("compare", a, b); code != 1 || !strings.Contains(stderr, "not a loadline result") {
		t.Fatalf("bad file %d %s", code, stderr)
	}
}

func TestRunFailsThresholds(t *testing.T) {
	shop := httptest.NewServer(target.New(target.Model{Capacity: 64, Speed: 20}, 1))
	defer shop.Close()
	dir := t.TempDir()
	plan := filepath.Join(dir, "slow.json")
	_ = os.WriteFile(plan, []byte(fmt.Sprintf(`{"base":%q,"requests":[{"path":"/products"}],
		"stages":[{"duration":"300ms","rate":50}],"thresholds":["p50 < 1us"]}`, shop.URL)), 0o600)
	code, out, _ := call("run", "-quiet", plan)
	if code != 1 || !strings.Contains(out, "FAIL   p50 < 1us") {
		t.Fatalf("%d\n%s", code, out)
	}
	if code, _, stderr := call("run", "-url", "http://example.com/"); code != 1 || !strings.Contains(stderr, "-allow example.com") {
		t.Fatalf("refused: %d %s", code, stderr)
	}
	if code, _, stderr := call("run", "-format", "xml", plan); code != 1 || !strings.Contains(stderr, "format") {
		t.Fatalf("format: %d %s", code, stderr)
	}
}

func TestListenChecks(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:1", "localhost:1", "[::1]:1"} {
		if err := checkListen(ok, false); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"0.0.0.0:1", ":1", "nonsense"} {
		if err := checkListen(bad, false); err == nil {
			t.Errorf("%s allowed", bad)
		}
	}
	if code, _, stderr := call("serve", "-addr", "0.0.0.0:0", "-listen-any"); code != 1 || !strings.Contains(stderr, "needs -token") {
		t.Fatalf("%d %s", code, stderr)
	}
	if code, _, stderr := call("target", "-addr", "0.0.0.0:0"); code != 1 || !strings.Contains(stderr, "refusing") {
		t.Fatalf("%d %s", code, stderr)
	}
	if got := panelURL("127.0.0.1:8749", "a b"); got != "http://127.0.0.1:8749/?token=a+b" {
		t.Fatal(got)
	}
}

func TestDirPlans(t *testing.T) {
	dir := t.TempDir()
	good := `{"name":"%s","base":"http://127.0.0.1:1","requests":[{"path":"/"}],"stages":[{"duration":"1s","rate":1}]}`
	_ = os.WriteFile(filepath.Join(dir, "a.json"), []byte(fmt.Sprintf(good, "one")), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "b.json"), []byte(fmt.Sprintf(good, "one")), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "c.json"), []byte(`{`), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "d.json"), []byte(fmt.Sprintf(good, "two")), 0o600)
	var logs bytes.Buffer
	log := newTestLogger(&logs)
	ps, err := dirPlans(dir, log)()
	if err != nil || len(ps) != 2 || ps[0].Name != "one" || ps[1].Name != "two" {
		t.Fatalf("%v %d", err, len(ps))
	}
	if !strings.Contains(logs.String(), "name used twice") || !strings.Contains(logs.String(), "c.json") {
		t.Fatalf("logs %s", logs.String())
	}
}

func newTestLogger(w *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, nil))
}
