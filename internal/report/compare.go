package report

import (
	"github.com/betulaydurmuss/loadline/internal/engine"
)

// Delta is one metric of two runs side by side.
type Delta struct {
	Metric string  `json:"metric"`
	Unit   string  `json:"unit"`
	Before float64 `json:"before"`
	After  float64 `json:"after"`
	// Change is relative: 0.1 is ten percent more.
	Change float64 `json:"change"`
	// Worse marks a change past the tolerance in the bad direction.
	Worse bool `json:"worse"`
	// Better marks a change past the tolerance in the good direction.
	Better bool `json:"better"`
}

// Comparison sets a run against an earlier one.
type Comparison struct {
	Before    *engine.Summary `json:"-"`
	After     *engine.Summary `json:"-"`
	BeforeID  string          `json:"before"`
	AfterID   string          `json:"after"`
	Tolerance float64         `json:"tolerance"`
	Deltas    []Delta         `json:"deltas"`
	Regressed bool            `json:"regressed"`
}

// Compare weighs run b against run a. A latency counts as worse when it
// grew by more than tolerance (0.1 for ten percent), throughput when it
// fell by more, and the error and drop rates when they rose by more than
// tolerance and by at least a tenth of a percentage point.
func Compare(a, b *engine.Summary, tolerance float64) *Comparison {
	c := &Comparison{Before: a, After: b, BeforeID: a.ID, AfterID: b.ID, Tolerance: tolerance}
	lat := func(name string, x, y float64) {
		c.add(Delta{Metric: name, Unit: "ms", Before: x, After: y}, false, tolerance, 0)
	}
	lat("p50", a.Latency.P50, b.Latency.P50)
	lat("p90", a.Latency.P90, b.Latency.P90)
	lat("p95", a.Latency.P95, b.Latency.P95)
	lat("p99", a.Latency.P99, b.Latency.P99)
	lat("p99.9", a.Latency.P999, b.Latency.P999)
	lat("max", a.Latency.Max, b.Latency.Max)
	c.add(Delta{Metric: "rps", Unit: "/s", Before: a.RPS, After: b.RPS}, true, tolerance, 0)
	c.add(Delta{Metric: "errors", Unit: "%", Before: a.Metric("errors"), After: b.Metric("errors")}, false, tolerance, 0.001)
	c.add(Delta{Metric: "drops", Unit: "%", Before: a.Metric("drops"), After: b.Metric("drops")}, false, tolerance, 0.001)
	for _, d := range c.Deltas {
		// The maximum is one request; it is shown but decides nothing.
		if d.Worse && d.Metric != "max" {
			c.Regressed = true
		}
	}
	return c
}

func (c *Comparison) add(d Delta, higherIsBetter bool, tol, floor float64) {
	switch {
	case d.Before != 0:
		d.Change = (d.After - d.Before) / d.Before
	case d.After != 0:
		d.Change = 1
	}
	up := d.Change > tol && d.After-d.Before > floor
	down := d.Change < -tol && d.Before-d.After > floor
	if higherIsBetter {
		d.Worse, d.Better = down, up
	} else {
		d.Worse, d.Better = up, down
	}
	c.Deltas = append(c.Deltas, d)
}
