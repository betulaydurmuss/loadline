// Package report writes runs and comparisons for people and for other
// tools: plain text, Markdown or JSON.
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/betulaydurmuss/loadline/internal/engine"
	"github.com/betulaydurmuss/loadline/internal/plan"
)

// Formats Write knows.
var Formats = []string{"text", "markdown", "json"}

// CheckFormat rejects an unknown format.
func CheckFormat(f string) error {
	for _, k := range Formats {
		if f == k {
			return nil
		}
	}
	return fmt.Errorf("format %q: want text, markdown or json", f)
}

// Write writes a run.
func Write(w io.Writer, s *engine.Summary, format string) error {
	switch format {
	case "json":
		return writeJSON(w, s)
	case "markdown":
		return markdown(w, s)
	case "text", "":
		return text(w, s)
	}
	return CheckFormat(format)
}

// WriteComparison writes a comparison.
func WriteComparison(w io.Writer, c *Comparison, format string) error {
	switch format {
	case "json":
		return writeJSON(w, c)
	case "markdown":
		return comparisonMarkdown(w, c)
	case "text", "":
		return comparisonText(w, c)
	}
	return CheckFormat(format)
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// Millis writes a latency.
func Millis(v float64) string { return plan.FormatMillis(v) }

// Count writes a whole number with thin groups: 18 213.
func Count(n uint64) string {
	s := strconv.FormatUint(n, 10)
	if len(s) <= 4 {
		return s
	}
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// Percent writes a fraction as a percentage.
func Percent(f float64) string {
	switch {
	case f == 0:
		return "0%"
	case f < 0.0001:
		return "<0.01%"
	case f < 0.1:
		return strconv.FormatFloat(f*100, 'f', 2, 64) + "%"
	}
	return strconv.FormatFloat(f*100, 'f', 1, 64) + "%"
}

// Bytes writes a size.
func Bytes(n int64) string {
	switch {
	case n < 1<<10:
		return strconv.FormatInt(n, 10) + " B"
	case n < 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KB"
	case n < 1<<30:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MB"
	}
	return strconv.FormatFloat(float64(n)/(1<<30), 'f', 2, 64) + " GB"
}

// Verdict is PASS or FAIL, or STOPPED for a run cut short.
func Verdict(s *engine.Summary) string {
	switch {
	case s.Stopped:
		return "STOPPED"
	case s.Pass:
		return "PASS"
	}
	return "FAIL"
}

func percentiles(p engine.Percentiles) string {
	return fmt.Sprintf("p50 %s  p90 %s  p95 %s  p99 %s  p99.9 %s  max %s",
		Millis(p.P50), Millis(p.P90), Millis(p.P95), Millis(p.P99), Millis(p.P999), Millis(p.Max))
}

// keys returns a map's keys, numbers before words.
func keys(m map[string]uint64) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func counts(m map[string]uint64) string {
	var parts []string
	for _, k := range keys(m) {
		parts = append(parts, k+" "+Count(m[k]))
	}
	if len(parts) == 0 {
		return "none"
	}
	return strings.Join(parts, "   ")
}

func text(w io.Writer, s *engine.Summary) error {
	ew := &errWriter{w: w}
	ew.printf("%s  %s model  %s  %.1fs", s.Plan, s.Model, s.Base, s.Elapsed)
	if s.Stopped {
		ew.printf(" of %.0fs (stopped)", s.Length)
	}
	ew.printf("\n\n")
	tw := tabwriter.NewWriter(ew, 0, 0, 3, ' ', 0)
	fmt.Fprintf(tw, "requests\t%s (%.1f/s)   ok %s   failed %s (%s)   dropped %s\n",
		Count(s.Requests), s.RPS, Count(s.OK), Count(s.Failed), Percent(s.Metric("errors")), Count(s.Dropped))
	fmt.Fprintf(tw, "latency\t%s\n", percentiles(s.Latency))
	fmt.Fprintf(tw, "service\t%s\n", percentiles(s.Service))
	fmt.Fprintf(tw, "first byte\tp50 %s  p95 %s  p99 %s\n", Millis(s.TTFB.P50), Millis(s.TTFB.P95), Millis(s.TTFB.P99))
	fmt.Fprintf(tw, "statuses\t%s\n", counts(s.Statuses))
	if len(s.Errors) > 0 {
		fmt.Fprintf(tw, "errors\t%s\n", counts(s.Errors))
	}
	fmt.Fprintf(tw, "received\t%s over %s new and %s reused connections\n", Bytes(s.Bytes), Count(s.Connections.New), Count(s.Connections.Reused))
	_ = tw.Flush()
	if len(s.PerRequest) > 1 {
		ew.printf("\n")
		tw = tabwriter.NewWriter(ew, 0, 0, 2, ' ', tabwriter.AlignRight)
		fmt.Fprintf(tw, "request\tcount\tfailed\tp50\tp95\tp99\t\n")
		for _, r := range s.PerRequest {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t\n", r.Name, Count(r.Count), Count(r.Failed), Millis(r.Latency.P50), Millis(r.Latency.P95), Millis(r.Latency.P99))
		}
		_ = tw.Flush()
	}
	if len(s.Checks) > 0 {
		ew.printf("\n")
		tw = tabwriter.NewWriter(ew, 0, 0, 3, ' ', 0)
		for _, c := range s.Checks {
			mark := "pass"
			if !c.Pass {
				mark = "FAIL"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\n", mark, c.Raw, c.Display)
		}
		_ = tw.Flush()
	}
	ew.printf("\n%s\n", Verdict(s))
	return ew.err
}

func markdown(w io.Writer, s *engine.Summary) error {
	ew := &errWriter{w: w}
	ew.printf("### %s: %s\n\n", s.Plan, Verdict(s))
	ew.printf("%s requests in %.1fs against `%s` (%s model), %.1f per second, %s failed, %s dropped.\n\n",
		Count(s.Requests), s.Elapsed, s.Base, s.Model, s.RPS, Percent(s.Metric("errors")), Count(s.Dropped))
	ew.printf("| | p50 | p90 | p95 | p99 | p99.9 | max |\n|---|---:|---:|---:|---:|---:|---:|\n")
	row := func(name string, p engine.Percentiles) {
		ew.printf("| %s | %s | %s | %s | %s | %s | %s |\n", name, Millis(p.P50), Millis(p.P90), Millis(p.P95), Millis(p.P99), Millis(p.P999), Millis(p.Max))
	}
	row("latency", s.Latency)
	for _, r := range s.PerRequest {
		if len(s.PerRequest) > 1 {
			row("`"+r.Name+"`", r.Latency)
		}
	}
	if len(s.Checks) > 0 {
		ew.printf("\n| threshold | actual | |\n|---|---:|---|\n")
		for _, c := range s.Checks {
			mark := "pass"
			if !c.Pass {
				mark = "**fail**"
			}
			ew.printf("| `%s` | %s | %s |\n", c.Raw, c.Display, mark)
		}
	}
	if len(s.Errors) > 0 {
		ew.printf("\nErrors: %s\n", counts(s.Errors))
	}
	return ew.err
}

func formatDelta(d Delta, v float64) string {
	switch d.Unit {
	case "ms":
		return Millis(v)
	case "%":
		return Percent(v)
	}
	return strconv.FormatFloat(v, 'f', 1, 64)
}

func change(d Delta) string {
	if d.Before == 0 && d.After == 0 {
		return "="
	}
	if d.Before == 0 {
		return "new"
	}
	return fmt.Sprintf("%+.1f%%", d.Change*100)
}

func mark(d Delta) string {
	switch {
	case d.Worse:
		return "worse"
	case d.Better:
		return "better"
	}
	return ""
}

func comparisonText(w io.Writer, c *Comparison) error {
	ew := &errWriter{w: w}
	ew.printf("%s %s -> %s %s  (tolerance %.0f%%)\n\n", c.Before.Plan, c.BeforeID, c.After.Plan, c.AfterID, c.Tolerance*100)
	tw := tabwriter.NewWriter(ew, 0, 0, 3, ' ', 0)
	fmt.Fprintf(tw, "metric\tbefore\tafter\tchange\t\n")
	for _, d := range c.Deltas {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", d.Metric, formatDelta(d, d.Before), formatDelta(d, d.After), change(d), mark(d))
	}
	_ = tw.Flush()
	if c.Regressed {
		ew.printf("\nREGRESSED\n")
	} else {
		ew.printf("\nno regression\n")
	}
	return ew.err
}

func comparisonMarkdown(w io.Writer, c *Comparison) error {
	ew := &errWriter{w: w}
	verdict := "no regression"
	if c.Regressed {
		verdict = "**regressed**"
	}
	ew.printf("### %s: %s\n\n`%s` against `%s`, tolerance %.0f%%.\n\n", c.After.Plan, verdict, c.AfterID, c.BeforeID, c.Tolerance*100)
	ew.printf("| metric | before | after | change | |\n|---|---:|---:|---:|---|\n")
	for _, d := range c.Deltas {
		ew.printf("| %s | %s | %s | %s | %s |\n", d.Metric, formatDelta(d, d.Before), formatDelta(d, d.After), change(d), mark(d))
	}
	return ew.err
}

// Progress writes one line for a second of a running test.
func Progress(w io.Writer, t engine.Tick) error {
	s := t.Second
	level := fmt.Sprintf("rate %5.0f/s", s.Level)
	if t.Users > 0 {
		level = fmt.Sprintf("users %4d", t.Users)
	}
	_, err := fmt.Fprintf(w, "%5ds  %s  done %6s  p95 %8s  p99 %8s  failed %4s  dropped %4s  in flight %d\n",
		s.T+1, level, Count(s.Done), Millis(s.P95), Millis(s.P99), Count(s.Failed), Count(s.Dropped), t.InFlight)
	return err
}

type errWriter struct {
	w   io.Writer
	err error
}

func (e *errWriter) Write(p []byte) (int, error) {
	if e.err != nil {
		return 0, e.err
	}
	n, err := e.w.Write(p)
	e.err = err
	return n, err
}

func (e *errWriter) printf(format string, args ...any) {
	_, _ = fmt.Fprintf(e, format, args...)
}
