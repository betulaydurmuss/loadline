// Package demo provides the plans and the history behind `loadline serve
// -demo`: five plans aimed at the pretend shop, and a week and a half of
// earlier runs worked out on a virtual clock.
package demo

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"

	"github.com/betulaydurmuss/loadline/internal/plan"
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
