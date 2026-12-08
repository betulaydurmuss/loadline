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
	"time"

	"github.com/betulaydurmuss/loadline/internal/engine"
	"github.com/betulaydurmuss/loadline/internal/guard"
	"github.com/betulaydurmuss/loadline/internal/plan"
	"github.com/betulaydurmuss/loadline/internal/report"
)

func init() {
	register(command{"run", "carry out a plan, or a quick test of one URL", runCmd})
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
