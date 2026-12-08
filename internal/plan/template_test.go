package plan

import (
	"math/rand/v2"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestTemplate(t *testing.T) {
	v := &Vars{Seq: 42, Rand: rand.New(rand.NewPCG(3, 4)), Now: time.UnixMilli(1700000000123)}
	tpl, err := Compile("/u/{{seq}}/n/{{ int 10 12 }}/c/{{pick red green}}/t/{{now}}")
	if err != nil {
		t.Fatal(err)
	}
	if tpl.Static() {
		t.Fatal("static")
	}
	re := regexp.MustCompile(`^/u/42/n/(1[0-2])/c/(red|green)/t/1700000000123$`)
	seen := map[string]bool{}
	for range 200 {
		out := tpl.Render(v)
		m := re.FindStringSubmatch(out)
		if m == nil {
			t.Fatalf("render %q", out)
		}
		seen[m[1]] = true
		seen[m[2]] = true
	}
	for _, want := range []string{"10", "11", "12", "red", "green"} {
		if !seen[want] {
			t.Errorf("never drew %s", want)
		}
	}
}

func TestTemplateUUID(t *testing.T) {
	tpl, err := Compile("{{uuid}}")
	if err != nil {
		t.Fatal(err)
	}
	v := &Vars{Rand: rand.New(rand.NewPCG(1, 2))}
	a, b := tpl.Render(v), tpl.Render(v)
	re := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	if !re.MatchString(a) || !re.MatchString(b) || a == b {
		t.Fatalf("%s %s", a, b)
	}
}

func TestTemplateStatic(t *testing.T) {
	for _, s := range []string{"", "/plain", "a } b { c"} {
		tpl, err := Compile(s)
		if err != nil {
			t.Fatal(err)
		}
		if !tpl.Static() || tpl.Render(&Vars{}) != s {
			t.Fatalf("%q", s)
		}
	}
}

func TestTemplateErrors(t *testing.T) {
	cases := map[string]string{
		"/{{seq":          "unclosed",
		"/{{}}":           "empty",
		"/{{seq 1}}":      "takes no arguments",
		"/{{int 1}}":      "two numbers",
		"/{{int 5 1}}":    "smaller first",
		"/{{int a b}}":    "whole numbers",
		"/{{pick}}":       "at least one word",
		"/{{random 1 2}}": "unknown placeholder",
	}
	for in, want := range cases {
		_, err := Compile(in)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", in, err, want)
		}
	}
}

func TestThresholds(t *testing.T) {
	cases := []struct {
		in     string
		metric string
		value  float64
		actual float64
		holds  bool
	}{
		{"p95 < 250ms", "p95", 250, 249.9, true},
		{"P99.9 <= 1s", "p99.9", 1000, 1000, true},
		{"errors < 0.5%", "errors", 0.005, 0.01, false},
		{"rps >= 100", "rps", 100, 99, false},
		{"drops > 0%", "drops", 0, 0.1, true},
		{"mean < 1.5ms", "mean", 1.5, 2, false},
	}
	for _, c := range cases {
		th, err := ParseThreshold(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if th.Metric != c.metric || th.Value != c.value {
			t.Errorf("%s: %+v", c.in, th)
		}
		if th.Holds(c.actual) != c.holds {
			t.Errorf("%s with %v: holds = %v", c.in, c.actual, !c.holds)
		}
	}
	for _, bad := range []string{"p95", "p96 < 1ms", "p95 = 1ms", "errors < 1", "p95 < fast", "rps > -1", "rps > x"} {
		if _, err := ParseThreshold(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestFormat(t *testing.T) {
	cases := map[float64]string{0.25: "250µs", 3.14159: "3.14ms", 123.45: "123.5ms", 2500: "2.50s"}
	for in, want := range cases {
		if got := FormatMillis(in); got != want {
			t.Errorf("%v: %s, want %s", in, got, want)
		}
	}
	th, _ := ParseThreshold("errors < 1%")
	if got := th.Format(0.0125); got != "1.25%" {
		t.Errorf("percent %s", got)
	}
	if got := th.Format(0.5); got != "50%" {
		t.Errorf("percent %s", got)
	}
	th, _ = ParseThreshold("rps > 1")
	if got := th.Format(120); got != "120" {
		t.Errorf("number %s", got)
	}
	th, _ = ParseThreshold("p50 < 1ms")
	if got := th.Format(12); got != "12.0ms" {
		t.Errorf("latency %s", got)
	}
}
