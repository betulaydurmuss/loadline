package plan

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Metrics a threshold can name. Latencies are compared in milliseconds,
// rates as fractions written as percentages.
var Metrics = map[string]string{
	"p50":    "latency",
	"p75":    "latency",
	"p90":    "latency",
	"p95":    "latency",
	"p99":    "latency",
	"p99.9":  "latency",
	"max":    "latency",
	"mean":   "latency",
	"errors": "percent",
	"drops":  "percent",
	"rps":    "number",
}

// Threshold is a condition the result must meet, like "p95 < 250ms".
type Threshold struct {
	Raw    string  `json:"raw"`
	Metric string  `json:"metric"`
	Op     string  `json:"op"`
	Value  float64 `json:"value"`
}

// ParseThreshold reads "metric op value".
func ParseThreshold(s string) (Threshold, error) {
	t := Threshold{Raw: strings.TrimSpace(s)}
	f := strings.Fields(t.Raw)
	if len(f) != 3 {
		return t, fmt.Errorf("%q: want metric, comparison and value, like \"p95 < 250ms\"", s)
	}
	t.Metric, t.Op = strings.ToLower(f[0]), f[1]
	kind, ok := Metrics[t.Metric]
	if !ok {
		return t, fmt.Errorf("%q: unknown metric %q", s, f[0])
	}
	switch t.Op {
	case "<", "<=", ">", ">=":
	default:
		return t, fmt.Errorf("%q: comparison %q, want <, <=, > or >=", s, t.Op)
	}
	v := f[2]
	var err error
	switch kind {
	case "latency":
		var d time.Duration
		if d, err = time.ParseDuration(v); err == nil {
			t.Value = float64(d) / float64(time.Millisecond)
		}
	case "percent":
		if !strings.HasSuffix(v, "%") {
			return t, fmt.Errorf("%q: %s is a percentage, like 1%%", s, t.Metric)
		}
		t.Value, err = strconv.ParseFloat(strings.TrimSuffix(v, "%"), 64)
		t.Value /= 100
	default:
		t.Value, err = strconv.ParseFloat(v, 64)
	}
	if err != nil {
		return t, fmt.Errorf("%q: value %q: %w", s, v, err)
	}
	if t.Value < 0 {
		return t, fmt.Errorf("%q: negative value", s)
	}
	return t, nil
}

// Holds tells whether an actual value meets the threshold.
func (t Threshold) Holds(actual float64) bool {
	switch t.Op {
	case "<":
		return actual < t.Value
	case "<=":
		return actual <= t.Value
	case ">":
		return actual > t.Value
	default:
		return actual >= t.Value
	}
}

// Format writes a value of the threshold's metric for people.
func (t Threshold) Format(v float64) string {
	switch Metrics[t.Metric] {
	case "latency":
		return FormatMillis(v)
	case "percent":
		return trim(strconv.FormatFloat(v*100, 'f', 2, 64)) + "%"
	default:
		return trim(strconv.FormatFloat(v, 'f', 1, 64))
	}
}

func trim(s string) string {
	if strings.Contains(s, ".") {
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	return s
}

// FormatMillis writes milliseconds the way people read latency.
func FormatMillis(ms float64) string {
	switch {
	case ms < 1:
		return strconv.FormatFloat(ms*1000, 'f', 0, 64) + "µs"
	case ms < 10:
		return strconv.FormatFloat(ms, 'f', 2, 64) + "ms"
	case ms < 1000:
		return strconv.FormatFloat(ms, 'f', 1, 64) + "ms"
	default:
		return strconv.FormatFloat(ms/1000, 'f', 2, 64) + "s"
	}
}
