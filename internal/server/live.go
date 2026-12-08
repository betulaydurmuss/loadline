package server

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/betulaydurmuss/loadline/internal/engine"
	"github.com/betulaydurmuss/loadline/internal/guard"
	"github.com/betulaydurmuss/loadline/internal/plan"
	"github.com/betulaydurmuss/loadline/internal/store"
)

// ErrBusy is returned when a run is already going.
var ErrBusy = errors.New("a run is already going; stop it first")

// Event is something the panel hears about as it happens.
type Event struct {
	Kind string `json:"kind"` // started, tick, finished, failed
	Data any    `json:"data"`
}

// Live is the run in progress, if any.
type Live struct {
	Running bool          `json:"running"`
	Plan    *PlanView     `json:"plan,omitempty"`
	Started time.Time     `json:"started,omitzero"`
	Ticks   []engine.Tick `json:"ticks"`
	// Last is the id of the run that finished most recently.
	Last string `json:"last,omitempty"`
	// Error is why the last run could not start or finish.
	Error string `json:"error,omitempty"`
}

// Runner starts one run at a time and tells subscribers what it does.
type Runner struct {
	store  *store.Store
	policy *guard.Policy
	log    *slog.Logger
	// run is engine.Run, replaced in tests.
	run func(context.Context, *plan.Plan, engine.Options) (*engine.Summary, error)

	mu     sync.Mutex
	live   Live
	cancel context.CancelFunc
	done   chan struct{}
	subs   map[chan Event]struct{}
}

// NewRunner returns an idle runner.
func NewRunner(st *store.Store, pol *guard.Policy, log *slog.Logger) *Runner {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Runner{store: st, policy: pol, log: log, run: engine.Run, subs: map[chan Event]struct{}{}, live: Live{Ticks: []engine.Tick{}}}
}

// Start begins a run of p in the background.
func (r *Runner) Start(p *plan.Plan) error {
	if err := r.policy.Check(p.URL()); err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.live.Running {
		return ErrBusy
	}
	ctx, cancel := context.WithCancel(context.Background())
	view := viewPlan(p)
	r.live = Live{Running: true, Plan: &view, Started: time.Now().UTC(), Ticks: []engine.Tick{}, Last: r.live.Last}
	r.cancel = cancel
	r.done = make(chan struct{})
	r.publish(Event{Kind: "started", Data: r.live})
	r.log.Info("run started", "plan", p.Name, "model", p.Model(), "length", p.Length())
	go r.carry(ctx, p, r.done)
	return nil
}

func (r *Runner) carry(ctx context.Context, p *plan.Plan, done chan struct{}) {
	defer close(done)
	sum, err := r.run(ctx, p, engine.Options{Policy: r.policy, Tick: r.tick})
	if err == nil {
		err = r.store.Add(sum)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.live.Running = false
	r.cancel = nil
	if err != nil {
		r.live.Error = err.Error()
		r.log.Warn("run failed", "plan", p.Name, "err", err)
		r.publish(Event{Kind: "failed", Data: map[string]string{"plan": p.Name, "error": err.Error()}})
		return
	}
	r.live.Last = sum.ID
	r.log.Info("run finished", "plan", p.Name, "id", sum.ID, "requests", sum.Requests, "pass", sum.Pass, "stopped", sum.Stopped)
	r.publish(Event{Kind: "finished", Data: brief(sum)})
}

func (r *Runner) tick(t engine.Tick) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.live.Running {
		return
	}
	// The last tick of a run repeats the second it ends in.
	if n := len(r.live.Ticks); n > 0 && r.live.Ticks[n-1].Second.T == t.Second.T {
		r.live.Ticks[n-1] = t
	} else {
		r.live.Ticks = append(r.live.Ticks, t)
	}
	r.publish(Event{Kind: "tick", Data: t})
}

// Stop cuts the current run short. It returns once the run's summary is
// stored, or after the timeout.
func (r *Runner) Stop(timeout time.Duration) bool {
	r.mu.Lock()
	cancel, done := r.cancel, r.done
	r.mu.Unlock()
	if cancel == nil {
		return false
	}
	cancel()
	select {
	case <-done:
	case <-time.After(timeout):
	}
	return true
}

// Live returns a copy of the current state.
func (r *Runner) Live() Live {
	r.mu.Lock()
	defer r.mu.Unlock()
	l := r.live
	l.Ticks = append([]engine.Tick{}, r.live.Ticks...)
	return l
}

// Subscribe returns a channel of events and a function to stop them. A
// subscriber that falls behind misses events rather than slowing the run.
func (r *Runner) Subscribe() (<-chan Event, func()) {
	ch := make(chan Event, 64)
	r.mu.Lock()
	r.subs[ch] = struct{}{}
	r.mu.Unlock()
	return ch, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if _, ok := r.subs[ch]; ok {
			delete(r.subs, ch)
			close(ch)
		}
	}
}

// publish sends to every subscriber. The caller holds the lock.
func (r *Runner) publish(ev Event) {
	for ch := range r.subs {
		select {
		case ch <- ev:
		default:
		}
	}
}
