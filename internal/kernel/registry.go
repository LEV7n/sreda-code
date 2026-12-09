// Package kernel implements the experimental process runtime, without product features.
package kernel

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"

	"github.com/LEV7n/sreda-code/internal/config"
	"github.com/LEV7n/sreda-code/sdk/draft"
)

type Spec struct {
	Manifest   draft.Manifest  `json:"manifest"`
	Executable string          `json:"executable"`
	Args       []string        `json:"args,omitempty"`
	Config     json.RawMessage `json:"config,omitempty"`
}
type Profile struct {
	Schema  string `json:"schema"`
	ID      string `json:"id"`
	Modules []Spec `json:"modules"`
}

func ReadProfile(path string) (Profile, error) {
	var p Profile
	raw, err := config.ReadFile(path)
	if err != nil {
		return p, err
	}
	doc, err := config.Parse(raw)
	if err != nil {
		return p, err
	}
	if err = config.Validate(doc); err != nil {
		return p, err
	}
	if err = json.Unmarshal(raw, &p); err != nil {
		return p, err
	}
	if p.Schema != draft.ProfileSchema || !draft.ValidName(p.ID) || len(p.Modules) > 256 {
		return p, errors.New("invalid profile")
	}
	base, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return p, err
	}
	seen := map[string]bool{}
	for i := range p.Modules {
		s := &p.Modules[i]
		if err = s.Manifest.Validate(); err != nil {
			return p, err
		}
		if seen[s.Manifest.ID] {
			return p, errors.New("duplicate module ID")
		}
		seen[s.Manifest.ID] = true
		if s.Executable == "" {
			return p, errors.New("empty executable")
		}
		if !filepath.IsAbs(s.Executable) {
			s.Executable = filepath.Join(base, s.Executable)
		}
	}
	return p, nil
}
func cloneSpec(s Spec) Spec {
	b, _ := json.Marshal(s)
	var out Spec
	_ = json.Unmarshal(b, &out)
	return out
}
func (r *Runtime) Register(s Spec) error {
	if err := s.Manifest.Validate(); err != nil {
		return err
	}
	if s.Executable == "" || len(s.Config) > draft.MaxPayload || len(s.Args) > 128 {
		return errors.New("invalid launch specification")
	}
	if s.Config != nil && !json.Valid(s.Config) {
		return errors.New("invalid module config")
	}
	r.op.Lock()
	defer r.op.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("runtime closed")
	}
	if len(r.entries) >= 256 {
		return errors.New("module limit")
	}
	if _, ok := r.entries[s.Manifest.ID]; ok {
		return errors.New("module already registered")
	}
	r.entries[s.Manifest.ID] = &entry{spec: cloneSpec(s), status: draft.ModuleStatus{ID: s.Manifest.ID, State: "registered"}}
	return nil
}
func (r *Runtime) plan(target string) ([]string, map[string][]string, error) {
	// Caller holds op; all catalog writes are serialized by it.
	ids := make([]string, 0, len(r.entries))
	for id := range r.entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	providers := map[draft.Contract][]string{}
	for _, id := range ids {
		for _, c := range r.entries[id].spec.Manifest.Provides {
			providers[c] = append(providers[c], id)
		}
	}
	deps := map[string][]string{}
	state := map[string]int{}
	var order []string
	var visit func(string) error
	visit = func(id string) error {
		e, ok := r.entries[id]
		if !ok {
			return fmt.Errorf("missing module %s", id)
		}
		if state[id] == 1 {
			return fmt.Errorf("dependency cycle at %s", id)
		}
		if state[id] == 2 {
			return nil
		}
		state[id] = 1
		unique := map[string]bool{}
		for _, d := range e.spec.Manifest.Dependencies {
			other, ok := r.entries[d.ID]
			if !ok || other.spec.Manifest.Version != d.Version {
				return fmt.Errorf("dependency %s@%s unavailable", d.ID, d.Version)
			}
			unique[d.ID] = true
		}
		for _, c := range e.spec.Manifest.Requires {
			if isBuiltin(c) {
				continue
			}
			matches := providers[c]
			if len(matches) != 1 {
				return fmt.Errorf("capability %s: expected one provider, found %d", c, len(matches))
			}
			if matches[0] == id {
				return fmt.Errorf("module %s requires its own unavailable capability %s", id, c)
			}
			unique[matches[0]] = true
		}
		for d := range unique {
			deps[id] = append(deps[id], d)
		}
		sort.Strings(deps[id])
		for _, d := range deps[id] {
			if err := visit(d); err != nil {
				return err
			}
		}
		state[id] = 2
		order = append(order, id)
		return nil
	}
	if err := visit(target); err != nil {
		return nil, nil, err
	}
	return order, deps, nil
}
func isBuiltin(c draft.Contract) bool {
	for _, b := range draft.Builtins() {
		if c == b {
			return true
		}
	}
	return false
}
