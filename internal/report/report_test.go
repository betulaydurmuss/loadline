package report

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/betulaydurmuss/loadline/internal/engine"
)

func summary() *engine.Summary {
	return &engine.Summary{
		ID: "a", Plan: "shop", Model: "open", Base: "http://127.0.0.1:8750", Elapsed: 60, Length: 60,
		Requests: 18213, OK: 18102, Failed: 111, RPS: 303.55, Bytes: 5 << 20,
		Latency:  engine.Percentiles{P50: 14.2, P90: 31, P95: 44.7, P99: 120.4, P999: 410, Max: 702},
		Service:  engine.Percentiles{P50: 14, P95: 40},
		TTFB:     engine.Percentiles{P50: 13},
		Statuses: map[string]uint64{"200": 18102, "500": 100},
		Errors:   map[string]uint64{"timeout": 11},
		PerRequest: []engine.RequestSummary{
			{Name: "list", Count: 15000, Failed: 50, Latency: engine.Percentiles{P50: 12, P95: 40, P99: 100}},
			{Name: "checkout", Count: 3213, Failed: 61, Latency: engine.Percentiles{P50: 60, P95: 90, P99: 300}},
		},
		Checks: []engine.Check{
			{Display: "44.7ms", Pass: true},
			{Display: "0.61%", Pass: false},
		},
	}
}

func TestText(t *testing.T) {
	s := summary()
	s.Checks[0].Raw, s.Checks[1].Raw = "p95 < 250ms", "errors < 0.5%"
	var b bytes.Buffer
	if err := Write(&b, s, "text"); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	for _, want := range []string{
		"shop  open model  http://127.0.0.1:8750  60.0s",
		"18 213 (303.6/s)", "failed 111 (0.61%)",
		"p50 14.2ms  p90 31.0ms  p95 44.7ms  p99 120.4ms  p99.9 410.0ms  max 702.0ms",
		"200 18 102   500 100", "timeout 11", "5.0 MB",
		"checkout", "pass   p95 < 250ms", "FAIL   errors < 0.5%", "\nFAIL\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	s.Stopped = true
	b.Reset()
	_ = Write(&b, s, "")
	if !strings.Contains(b.String(), "(stopped)") || !strings.HasSuffix(b.String(), "STOPPED\n") {
		t.Errorf("stopped run:\n%s", b.String())
	}
}

func TestMarkdownAndJSON(t *testing.T) {
	s := summary()
	s.Pass = true
	s.Checks = s.Checks[:1]
	s.Checks[0].Raw = "p95 < 250ms"
	var b bytes.Buffer
	if err := Write(&b, s, "markdown"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"### shop: PASS", "| latency | 14.2ms |", "| `checkout` |", "| `p95 < 250ms` | 44.7ms | pass |", "Errors: timeout 11"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("missing %q in\n%s", want, b.String())
		}
	}
	b.Reset()
	if err := Write(&b, s, "json"); err != nil {
		t.Fatal(err)
	}
	var back map[string]any
	if err := json.Unmarshal(b.Bytes(), &back); err != nil || back["plan"] != "shop" {
		t.Fatalf("json: %v %v", err, back["plan"])
	}
	if err := Write(&b, s, "yaml"); err == nil {
		t.Fatal("unknown format accepted")
	}
}

func TestCompare(t *testing.T) {
	a := summary()
	b := summary()
	b.ID = "b"
	b.Latency.P95 = 60   // +34%
	b.Latency.P50 = 14.5 // +2%, inside tolerance
	b.Latency.Max = 2000 // ignored
	b.RPS = 350          // better
	c := Compare(a, b, 0.1)
	if !c.Regressed {
		t.Fatal("p95 rise not a regression")
	}
	get := func(name string) Delta {
		for _, d := range c.Deltas {
			if d.Metric == name {
				return d
			}
		}
		t.Fatalf("no %s", name)
		return Delta{}
	}
	if d := get("p95"); !d.Worse || d.Change < 0.33 || d.Change > 0.35 {
		t.Errorf("p95 %+v", d)
	}
	if d := get("p50"); d.Worse || d.Better {
		t.Errorf("p50 %+v", d)
	}
	if d := get("rps"); !d.Better {
		t.Errorf("rps %+v", d)
	}

	// Only max got worse: not a regression.
	b = summary()
	b.Latency.Max = 5000
	if c := Compare(a, b, 0.1); c.Regressed {
		t.Error("max alone regressed")
	}
	// A tiny error rate from nothing is under the floor.
	z := summary()
	z.Failed = 0
	y := summary()
	y.Failed = 1
	if c := Compare(z, y, 0.1); c.Regressed {
		t.Error("one failure in 18k regressed")
	}
	y.Failed = 400
	if c := Compare(z, y, 0.1); !c.Regressed {
		t.Error("2% errors from none did not regress")
	}
}

func TestComparisonOutput(t *testing.T) {
	a, b := summary(), summary()
	b.ID = "b"
	b.Latency.P99 = 240
	c := Compare(a, b, 0.05)
	var buf bytes.Buffer
	if err := WriteComparison(&buf, c, "text"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"shop a -> shop b", "tolerance 5%", "p99", "+99.3%", "worse", "REGRESSED"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("missing %q in\n%s", want, buf.String())
		}
	}
	buf.Reset()
	if err := WriteComparison(&buf, Compare(a, a, 0.1), "markdown"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "no regression") || !strings.Contains(buf.String(), "| p95 | 44.7ms | 44.7ms | +0.0% |") {
		t.Errorf("markdown\n%s", buf.String())
	}
	buf.Reset()
	if err := WriteComparison(&buf, c, "json"); err != nil || !strings.Contains(buf.String(), `"regressed": true`) {
		t.Errorf("json %v\n%s", err, buf.String())
	}
}

func TestFormatting(t *testing.T) {
	if Count(999) != "999" || Count(1234) != "1234" || Count(12345) != "12 345" || Count(1234567) != "1 234 567" {
		t.Error("count", Count(12345), Count(1234567))
	}
	cases := map[float64]string{0: "0%", 0.00001: "<0.01%", 0.0061: "0.61%", 0.25: "25.0%"}
	for in, want := range cases {
		if Percent(in) != want {
			t.Errorf("percent %v: %s", in, Percent(in))
		}
	}
	if Bytes(10) != "10 B" || Bytes(2048) != "2.0 KB" || Bytes(3<<30) != "3.00 GB" {
		t.Error("bytes")
	}
}

func TestProgress(t *testing.T) {
	var b bytes.Buffer
	_ = Progress(&b, engine.Tick{Second: engine.Second{T: 4, Level: 200, Done: 199, P95: 20.5, P99: 40}, InFlight: 3})
	if got := b.String(); !strings.Contains(got, "    5s  rate   200/s  done    199  p95   20.5ms") || !strings.Contains(got, "in flight 3") {
		t.Errorf("%q", got)
	}
	b.Reset()
	_ = Progress(&b, engine.Tick{Second: engine.Second{T: 0}, Users: 12})
	if !strings.Contains(b.String(), "users   12") {
		t.Errorf("%q", b.String())
	}
}

type failing struct{}

func (failing) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestWriteErrors(t *testing.T) {
	s := summary()
	for _, f := range Formats {
		if err := Write(failing{}, s, f); err == nil {
			t.Errorf("%s: no error", f)
		}
	}
}
