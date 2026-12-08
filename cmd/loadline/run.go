package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/betulaydurmuss/loadline/internal/engine"
	"github.com/betulaydurmuss/loadline/internal/guard"
	"github.com/betulaydurmuss/loadline/internal/plan"
	"github.com/betulaydurmuss/loadline/internal/report"
	"github.com/betulaydurmuss/loadline/internal/store"
)

func init() {
	register(command{"run", "carry out a plan, or a quick test of one URL", runCmd})
	register(command{"check", "read plans and say what they would do", checkCmd})
}

// listFlag collects a comma-separated flag that may be given many times.
type listFlag []string

func (l *listFlag) String() string { return strings.Join(*l, ",") }

func (l *listFlag) Set(v string) error {
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			*l = append(*l, s)
		}
	}
	return nil
}

func allowFlag(fs *flag.FlagSet) *listFlag {
	var l listFlag
	fs.Var(&l, "allow", "a host, address or CIDR range besides loopback that may be loaded (repeatable)")
	return &l
}

func runCmd(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("run", stderr, "[plan.json]")
	target := fs.String("url", "", "load this URL instead of following a plan")
	method := fs.String("method", "GET", "method for -url")
	rate := fs.Float64("rate", 0, "requests per second for -url (open model)")
	users := fs.Int("users", 0, "users for -url, each waiting for its answer (closed model)")
	duration := fs.Duration("duration", 30*time.Second, "how long to hold the level for -url")
	ramp := fs.Duration("ramp", 0, "climb to the level over this long first, for -url")
	allow := allowFlag(fs)
	insecure := fs.Bool("insecure", false, "accept any certificate from the target")
	format := fs.String("format", "text", "report format: text, markdown or json")
	out := fs.String("out", "", "also write the full result as JSON to this file")
	save := fs.String("save", "", "also keep the result in this runs directory (the one serve uses)")
	quiet := fs.Bool("quiet", false, "no progress line every second")
	seed := fs.Uint64("seed", 0, "seed for the request mix and template values")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := report.CheckFormat(*format); err != nil {
		return err
	}
	var (
		p   *plan.Plan
		err error
	)
	switch {
	case *target != "" && fs.NArg() == 0:
		if *rate == 0 && *users == 0 {
			*rate = 10
		}
		p, err = plan.Quick(*target, *method, *rate, *users, *duration, *ramp)
	case *target == "" && fs.NArg() == 1:
		p, err = plan.Load(fs.Arg(0))
	default:
		fs.Usage()
		return errUsage
	}
	if err != nil {
		return err
	}
	pol, err := guard.New(*allow)
	if err != nil {
		return err
	}

	if err := pol.Check(p.URL()); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Fprintf(stderr, "loadline: %s, %s model, %s against %s (ctrl-c stops early)\n", p.Name, p.Model(), p.Length(), p.URL())
	opt := engine.Options{Policy: pol, Insecure: *insecure, Seed: *seed}
	if !*quiet {
		opt.Tick = func(t engine.Tick) { _ = report.Progress(stderr, t) }
	}
	sum, err := engine.Run(ctx, p, opt)
	if err != nil {
		return err
	}
	sum.ID = store.NewID(sum)
	if *save != "" {
		st, err := store.Open(*save, 0)
		if err != nil && st == nil {
			return err
		}
		if err := st.Add(sum); err != nil {
			return err
		}
	}
	if *out != "" {
		if err := writeFile(*out, func(w io.Writer) error { return report.Write(w, sum, "json") }); err != nil {
			return err
		}
	}
	fmt.Fprintln(stderr)
	if err := report.Write(stdout, sum, *format); err != nil {
		return err
	}
	if !sum.Pass || sum.Stopped {
		return errFailed
	}
	return nil
}

func writeFile(path string, fn func(io.Writer) error) error {
	f, err := os.Create(path) //nolint:gosec // the user names the file
	if err != nil {
		return err
	}
	if err := fn(f); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func checkCmd(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("check", stderr, "plan.json...")
	allow := allowFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return errUsage
	}
	pol, err := guard.New(*allow)
	if err != nil {
		return err
	}
	var bad []error
	for i, path := range fs.Args() {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		p, err := plan.Load(path)
		if err != nil {
			fmt.Fprintf(stdout, "%s: not valid\n  %s\n", path, strings.ReplaceAll(err.Error(), "\n", "\n  "))
			bad = append(bad, err)
			continue
		}
		describe(stdout, path, p)
		if err := pol.Check(p.URL()); err != nil {
			fmt.Fprintf(stdout, "  refused:    %v\n", err)
			bad = append(bad, err)
		}
	}
	if len(bad) > 0 {
		return errFailed
	}
	return nil
}

func describe(w io.Writer, path string, p *plan.Plan) {
	unit := "requests/s"
	if p.Model() == plan.Closed {
		unit = "users"
	}
	fmt.Fprintf(w, "%s: %s\n", path, p.Name)
	if p.Description != "" {
		fmt.Fprintf(w, "  %s\n", p.Description)
	}
	fmt.Fprintf(w, "  target:     %s, timeout %s\n", p.URL(), p.Timeout)
	fmt.Fprintf(w, "  model:      %s, %s in all, up to %g %s\n", p.Model(), p.Length(), p.Peak(), unit)
	for i, st := range p.Stages {
		how := "hold"
		if st.Ramp {
			how = "ramp to"
		}
		fmt.Fprintf(w, "  stage %d:    %-8s %s %g %s\n", i+1, st.Duration, how, st.Rate+float64(st.Users), unit)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	total := 0
	for _, r := range p.Requests {
		total += r.Weight
	}
	for i, r := range p.Requests {
		label := ""
		if i == 0 {
			label = "requests:"
		}
		fmt.Fprintf(tw, "  %s\t%3.0f%%\t%s\t%s\t%s\n", label, 100*float64(r.Weight)/float64(total), r.Name, r.Method, r.Path)
	}
	_ = tw.Flush()
	if len(p.Thresholds) > 0 {
		fmt.Fprintf(w, "  thresholds: %s\n", strings.Join(p.Thresholds, ", "))
	}
	if p.Model() == plan.Open {
		// The rate added up over the plan, a tenth of a second at a time.
		var n float64
		for at := time.Duration(0); at < p.Length(); at += 100 * time.Millisecond {
			n += p.Level(at) / 10
		}
		fmt.Fprintf(w, "  about %s requests\n", report.Count(uint64(n)))
	}
}
