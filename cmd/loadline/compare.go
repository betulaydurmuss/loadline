package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/betulaydurmuss/loadline/internal/engine"
	"github.com/betulaydurmuss/loadline/internal/report"
)

func init() {
	register(command{"compare", "set a run against an earlier one and flag regressions", compareCmd})
}

func compareCmd(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("compare", stderr, "before.json after.json")
	tolerance := fs.Float64("tolerance", 0.1, "how much worse a metric may get before it counts, as a fraction")
	format := fs.String("format", "text", "report format: text, markdown or json")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		fs.Usage()
		return errUsage
	}
	if err := report.CheckFormat(*format); err != nil {
		return err
	}
	if *tolerance < 0 {
		return fmt.Errorf("tolerance %v: must not be negative", *tolerance)
	}
	a, err := readRun(fs.Arg(0))
	if err != nil {
		return err
	}
	b, err := readRun(fs.Arg(1))
	if err != nil {
		return err
	}
	c := report.Compare(a, b, *tolerance)
	if err := report.WriteComparison(stdout, c, *format); err != nil {
		return err
	}
	if c.Regressed {
		return errFailed
	}
	return nil
}

// readRun reads a result written by `run -out` or kept in a runs
// directory.
func readRun(path string) (*engine.Summary, error) {
	b, err := os.ReadFile(path) //nolint:gosec // the user names the file
	if err != nil {
		return nil, err
	}
	var s engine.Summary
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if s.Plan == "" || s.Started.IsZero() {
		return nil, fmt.Errorf("%s: not a loadline result", path)
	}
	if s.ID == "" {
		s.ID = path
	}
	return &s, nil
}
