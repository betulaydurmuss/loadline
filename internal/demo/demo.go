// Package demo provides the plans and the history behind `loadline serve
// -demo`: five plans aimed at the pretend shop, and a week and a half of
// earlier runs worked out on a virtual clock.
package demo

import (
	"embed"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"path"
	"sort"
	"time"

	"github.com/betulaydurmuss/loadline/internal/engine"
	"github.com/betulaydurmuss/loadline/internal/plan"
	"github.com/betulaydurmuss/loadline/internal/store"
	"github.com/betulaydurmuss/loadline/internal/target"
)

//go:embed plans/*.json
var files embed.FS

// Plans returns the demo plans aimed at base (the shop's address), sorted
// by name.
func Plans(base string) ([]*plan.Plan, error) {
	names, err := fs.Glob(files, "plans/*.json")
	if err != nil {
		return nil, err
	}
	var out []*plan.Plan
	for _, name := range names {
		b, err := files.ReadFile(name)
		if err != nil {
			return nil, err
		}
		p, err := plan.Parse(b)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path.Base(name), err)
		}
		if base != "" {
			p.Base = base
			if err := p.Validate(); err != nil {
				return nil, err
			}
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Responder answers simulated requests the way the shop would.
func Responder(m target.Model) engine.Responder {
	return func(req *plan.Request, inFlight int, rng *rand.Rand) (time.Duration, int, string, int64) {
		rt := target.Match(req.Method, req.Path)
		a := m.Answer(rt, inFlight, rng)
		size := int64(40)
		if rt != nil && a.Status < 400 {
			size = int64(rt.Size)
		}
		return a.Took, a.Status, "", size
	}
}

// day is one entry of the invented history.
type day struct {
	ago   int // days before now
	hour  int
	plan  string
	model target.Model
}

// history: the shop is steady, then a release four days ago halves its
// capacity (the browse and breaking-point runs show it), and a fix two
// days later brings it back.
func history() []day {
	good := target.DefaultModel
	bad := target.Model{Capacity: good.Capacity * 3 / 8, Speed: good.Speed * 0.6}
	return []day{
		{10, 9, "smoke", good},
		{10, 10, "browse", good},
		{9, 14, "checkout", good},
		{8, 11, "breaking-point", good},
		{7, 9, "smoke", good},
		{7, 10, "browse", good},
		{6, 16, "spike", good},
		{5, 10, "checkout", good},
		{4, 9, "smoke", bad},
		{4, 10, "browse", bad},
		{4, 15, "breaking-point", bad},
		{3, 11, "checkout", bad},
		{2, 9, "smoke", good},
		{2, 10, "browse", good},
		{1, 13, "spike", good},
		{1, 15, "breaking-point", good},
		{0, 9, "browse", good},
	}
}

// Seed fills st with the invented history, ending at now.
func Seed(st *store.Store, plans []*plan.Plan, now time.Time, seed uint64) error {
	byName := map[string]*plan.Plan{}
	for _, p := range plans {
		byName[p.Name] = p
	}
	midnight := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	for i, d := range history() {
		p := byName[d.plan]
		if p == nil {
			return fmt.Errorf("demo history names plan %q", d.plan)
		}
		at := midnight.AddDate(0, 0, -d.ago).Add(time.Duration(d.hour)*time.Hour + time.Duration(i*7%50)*time.Minute)
		if !at.Before(now.Add(-p.Length())) {
			continue
		}
		s := engine.Simulate(p, at, seed+uint64(i)*7919, Responder(d.model))                         //nolint:gosec // i is small
		s.ID = fmt.Sprintf("%s-%06x", at.UTC().Format("20060102-150405"), (seed+uint64(i))&0xffffff) //nolint:gosec // i is small
		if err := st.Add(s); err != nil {
			return err
		}
	}
	return nil
}
