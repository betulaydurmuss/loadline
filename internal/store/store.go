// Package store keeps finished runs, one JSON file each, so they can be
// listed and compared later.
package store

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/betulaydurmuss/loadline/internal/engine"
)

// DefaultKeep is how many runs are kept unless told otherwise.
const DefaultKeep = 200

// ErrNotFound is returned for an unknown run.
var ErrNotFound = errors.New("no such run")

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// Store holds runs in a directory, or in memory when it has none.
type Store struct {
	dir  string
	keep int
	mu   sync.RWMutex
	runs map[string]*engine.Summary
}

// Open reads the runs already in dir, creating it if need be. An empty dir
// keeps runs in memory only. Files that cannot be read are skipped and
// reported together in the error, with the store still usable.
func Open(dir string, keep int) (*Store, error) {
	if keep <= 0 {
		keep = DefaultKeep
	}
	s := &Store{dir: dir, keep: keep, runs: map[string]*engine.Summary{}}
	if dir == "" {
		return s, nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, err
	}
	names, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, name := range names {
		b, err := os.ReadFile(name) //nolint:gosec // inside the store's own directory
		if err != nil {
			errs = append(errs, err)
			continue
		}
		var sum engine.Summary
		if err := json.Unmarshal(b, &sum); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", filepath.Base(name), err))
			continue
		}
		if sum.ID != strings.TrimSuffix(filepath.Base(name), ".json") || !validID.MatchString(sum.ID) {
			errs = append(errs, fmt.Errorf("%s: id %q does not match the file name", filepath.Base(name), sum.ID))
			continue
		}
		s.runs[sum.ID] = &sum
	}
	return s, errors.Join(errs...)
}

// NewID makes an id from the start time and a random suffix.
func NewID(sum *engine.Summary) string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return sum.Started.UTC().Format("20060102-150405") + "-" + hex.EncodeToString(b[:])
}

// Add keeps a run, giving it an id if it has none, and drops the oldest
// runs past the limit.
func (s *Store) Add(sum *engine.Summary) error {
	if sum.ID == "" {
		sum.ID = NewID(sum)
	}
	if !validID.MatchString(sum.ID) {
		return fmt.Errorf("run id %q: want lower-case letters, digits and dashes", sum.ID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dir != "" {
		if err := s.write(sum); err != nil {
			return err
		}
	}
	s.runs[sum.ID] = sum
	for _, old := range s.sorted()[min(s.keep, len(s.runs)):] {
		delete(s.runs, old.ID)
		if s.dir != "" {
			_ = os.Remove(filepath.Join(s.dir, old.ID+".json"))
		}
	}
	return nil
}

func (s *Store) write(sum *engine.Summary) error {
	b, err := json.Marshal(sum)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".run-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.dir, sum.ID+".json"))
}

// sorted lists runs newest first. The caller holds the lock.
func (s *Store) sorted() []*engine.Summary {
	out := make([]*engine.Summary, 0, len(s.runs))
	for _, r := range s.runs {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Started.Equal(out[j].Started) {
			return out[i].Started.After(out[j].Started)
		}
		return out[i].ID > out[j].ID
	})
	return out
}

// List returns the runs, newest first.
func (s *Store) List() []*engine.Summary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sorted()
}

// Get returns a run by id.
func (s *Store) Get(id string) (*engine.Summary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if r, ok := s.runs[id]; ok {
		return r, nil
	}
	return nil, ErrNotFound
}

// Previous returns the latest run of the same plan that started before
// the given one, or nil.
func (s *Store) Previous(sum *engine.Summary) *engine.Summary {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.sorted() {
		if r.Plan == sum.Plan && r.ID != sum.ID && r.Started.Before(sum.Started) {
			return r
		}
	}
	return nil
}

// Delete forgets a run.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.runs[id]; !ok {
		return ErrNotFound
	}
	if s.dir != "" {
		if err := os.Remove(filepath.Join(s.dir, id+".json")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	delete(s.runs, id)
	return nil
}

// Len is the number of runs kept.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.runs)
}
