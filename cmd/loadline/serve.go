package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/betulaydurmuss/loadline/internal/demo"
	"github.com/betulaydurmuss/loadline/internal/guard"
	"github.com/betulaydurmuss/loadline/internal/logging"
	"github.com/betulaydurmuss/loadline/internal/plan"
	"github.com/betulaydurmuss/loadline/internal/server"
	"github.com/betulaydurmuss/loadline/internal/store"
	"github.com/betulaydurmuss/loadline/internal/target"
)

func init() {
	register(command{"serve", "host the panel: start plans, watch them live, compare runs", serveCmd})
	register(command{"target", "run the pretend shop, something safe to load", targetCmd})
}

func serveCmd(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("serve", stderr, "")
	addr := fs.String("addr", "127.0.0.1:8749", "panel listen address")
	listenAny := fs.Bool("listen-any", false, "permit a panel address other than loopback")
	token := fs.String("token", os.Getenv("LOADLINE_TOKEN"), "API token (default $LOADLINE_TOKEN)")
	readOnly := fs.Bool("read-only", false, "show runs but refuse to start, stop or delete any")
	plansDir := fs.String("plans", "plans", "directory of plan files, reread whenever the panel asks")
	data := fs.String("data", "loadline-runs", "directory for finished runs (empty keeps them in memory)")
	keep := fs.Int("keep", store.DefaultKeep, "runs kept")
	allow := allowFlag(fs)
	demoMode := fs.Bool("demo", false, "start the pretend shop, its plans and a week and a half of earlier runs")
	targetAddr := fs.String("target-addr", "127.0.0.1:8750", "where the pretend shop listens in demo mode")
	logFormat := fs.String("log-format", "text", "log format: text or json")
	logLevel := fs.String("log-level", "info", "log level")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		fs.Usage()
		return errUsage
	}
	if err := checkListen(*addr, *listenAny); err != nil {
		return err
	}
	if *listenAny && *token == "" {
		return errors.New("-listen-any needs -token (or $LOADLINE_TOKEN): the panel can start load")
	}
	log, err := logging.New(stderr, *logFormat, *logLevel)
	if err != nil {
		return err
	}
	pol, err := guard.New(*allow)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	meta := server.Meta{Version: version, Started: time.Now().UTC(), Mode: "live"}
	var (
		plans func() ([]*plan.Plan, error)
		st    *store.Store
		shop  *http.Server
	)
	if *demoMode {
		if err := checkListen(*targetAddr, false); err != nil {
			return err
		}
		ln, err := net.Listen("tcp", *targetAddr)
		if err != nil {
			return fmt.Errorf("pretend shop: %w", err)
		}
		base := "http://" + ln.Addr().String()
		shop = &http.Server{Handler: target.New(target.DefaultModel, uint64(time.Now().UnixNano())), ReadHeaderTimeout: 5 * time.Second} //nolint:gosec // seed only
		go func() { _ = shop.Serve(ln) }()
		ps, err := demo.Plans(base)
		if err != nil {
			return err
		}
		plans = func() ([]*plan.Plan, error) { return ps, nil }
		if st, err = store.Open("", *keep); err != nil {
			return err
		}
		if err := demo.Seed(st, ps, time.Now(), uint64(time.Now().Unix())); err != nil { //nolint:gosec // seed only
			return err
		}
		meta.Mode, meta.Plans, meta.Target = "demo", "demo://shop", base
	} else {
		plans = dirPlans(*plansDir, log)
		if st, err = store.Open(*data, *keep); err != nil {
			if st == nil {
				return err
			}
			log.Warn("some runs could not be read", "err", err)
		}
		meta.Plans = *plansDir
	}

	runner := server.NewRunner(st, pol, log)
	srv := &http.Server{
		Addr: *addr,
		Handler: server.New(server.Options{
			Plans: plans, Store: st, Runner: runner, Policy: pol, Log: log,
			Token: *token, ReadOnly: *readOnly, Meta: meta,
		}),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	link := panelURL(ln.Addr().String(), *token)
	log.Info("panel", "url", link, "mode", meta.Mode, "runs", st.Len())
	fmt.Fprintf(stdout, "panel: %s\n", link)
	if shop != nil {
		fmt.Fprintf(stdout, "pretend shop: %s\n", meta.Target)
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err = <-errc:
	case <-ctx.Done():
	}
	runner.Stop(5 * time.Second)
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if shop != nil {
		_ = shop.Shutdown(shutdown)
	}
	if e := srv.Shutdown(shutdown); err == nil || errors.Is(err, http.ErrServerClosed) {
		err = e
	}
	return err
}

// dirPlans reads every plan in dir each time it is called. Plans that do
// not load are left out and logged once until their file changes.
func dirPlans(dir string, log *slog.Logger) func() ([]*plan.Plan, error) {
	var (
		mu     sync.Mutex
		warned = map[string]time.Time{}
	)
	return func() ([]*plan.Plan, error) {
		names, err := filepath.Glob(filepath.Join(dir, "*.json"))
		if err != nil {
			return nil, err
		}
		sort.Strings(names)
		var out []*plan.Plan
		seen := map[string]bool{}
		for _, name := range names {
			p, err := plan.Load(name)
			if err != nil {
				mu.Lock()
				if fi, statErr := os.Stat(name); statErr == nil && !warned[name].Equal(fi.ModTime()) {
					warned[name] = fi.ModTime()
					log.Warn("plan left out", "file", name, "err", strings.ReplaceAll(err.Error(), "\n", "; "))
				}
				mu.Unlock()
				continue
			}
			if seen[p.Name] {
				log.Warn("plan left out: name used twice", "file", name, "name", p.Name)
				continue
			}
			seen[p.Name] = true
			out = append(out, p)
		}
		return out, nil
	}
}

func targetCmd(args []string, stdout, stderr io.Writer) error {
	fs := newFlags("target", stderr, "")
	addr := fs.String("addr", "127.0.0.1:8750", "listen address")
	listenAny := fs.Bool("listen-any", false, "permit an address other than loopback")
	capacity := fs.Int("capacity", target.DefaultModel.Capacity, "requests worked on at once before the rest queue")
	speed := fs.Float64("speed", 1, "divide every delay by this")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if err := checkListen(*addr, *listenAny); err != nil {
		return err
	}
	if *capacity < 1 || *speed <= 0 {
		return errors.New("-capacity and -speed must be positive")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	shop := target.New(target.Model{Capacity: *capacity, Speed: *speed}, uint64(time.Now().UnixNano())) //nolint:gosec // seed only
	srv := &http.Server{Handler: shop, ReadHeaderTimeout: 5 * time.Second}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "pretend shop on http://%s/ (capacity %d, speed %g)\n", ln.Addr(), *capacity, *speed)
	for _, rt := range target.Routes {
		fmt.Fprintf(stdout, "  %-5s %-16s about %s\n", rt.Method, rt.Pattern, rt.Median)
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st := shop.Stats()
	fmt.Fprintf(stdout, "served %d requests, at most %d at once\n", st.Served, st.Peak)
	return srv.Shutdown(shutdown)
}

// checkListen refuses an address outside loopback unless allowed.
func checkListen(addr string, any bool) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("listen address %q: %w", addr, err)
	}
	if any || strings.EqualFold(host, "localhost") {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("refusing to listen on %q: use a loopback address or pass -listen-any", addr)
}

func panelURL(addr, token string) string {
	u := url.URL{Scheme: "http", Host: addr, Path: "/"}
	if token != "" {
		u.RawQuery = url.Values{"token": {token}}.Encode()
	}
	return u.String()
}
