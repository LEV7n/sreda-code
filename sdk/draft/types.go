// Package draft is experimental. No stable API or wire contract is published.
package draft

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

const Protocol = "sreda.rpc.draft/0"
const Schema = "sreda.module.draft/0"
const ProfileSchema = "sreda.profile.draft/0"
const Version = "draft/0"
const MaxPayload = 64 << 10
const QueueSize = 64

type Contract struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func (c Contract) String() string { return c.Name + "@" + c.Version }
func (c Contract) Validate() error {
	if !ValidName(c.Name) || !strings.HasPrefix(c.Version, "draft/") || len(c.Version) > 40 || len(c.Version) <= 6 {
		return fmt.Errorf("invalid experimental contract %q", c.String())
	}
	if _, err := strconv.ParseUint(strings.TrimPrefix(c.Version, "draft/"), 10, 32); err != nil {
		return fmt.Errorf("invalid experimental version %q", c.Version)
	}
	return nil
}
func ValidName(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

var Diagnostics = Contract{"sreda.diagnostics", Version}
var Events = Contract{"sreda.events", Version}
var Commands = Contract{"sreda.commands", Version}
var Resources = Contract{"sreda.resources", Version}

func Builtins() []Contract {
	return []Contract{Diagnostics, Events, Commands, Resources, Paths, Configuration}
}

type Dependency struct {
	ID      string `json:"id"`
	Version string `json:"version"`
}
type Manifest struct {
	Schema       string       `json:"schema"`
	Protocol     string       `json:"protocol"`
	ID           string       `json:"id"`
	Version      string       `json:"version"`
	Dependencies []Dependency `json:"dependencies,omitempty"`
	Requires     []Contract   `json:"requires,omitempty"`
	Provides     []Contract   `json:"provides,omitempty"`
	Commands     []Contract   `json:"commands,omitempty"`
}

func (m Manifest) Validate() error {
	if m.Schema != Schema || m.Protocol != Protocol || !ValidName(m.ID) || m.Version == "" || len(m.Version) > 64 {
		return fmt.Errorf("invalid manifest %q", m.ID)
	}
	if len(m.Requires)+len(m.Provides)+len(m.Commands)+len(m.Dependencies) > 128 {
		return fmt.Errorf("manifest too large")
	}
	for _, list := range [][]Contract{m.Requires, m.Provides, m.Commands} {
		seen := map[Contract]bool{}
		for _, c := range list {
			if err := c.Validate(); err != nil {
				return err
			}
			if seen[c] {
				return fmt.Errorf("duplicate contract %s", c)
			}
			seen[c] = true
		}
	}
	seen := map[string]bool{}
	for _, d := range m.Dependencies {
		if !ValidName(d.ID) || d.Version == "" || d.ID == m.ID || seen[d.ID] {
			return fmt.Errorf("invalid dependency %q", d.ID)
		}
		seen[d.ID] = true
	}
	for _, c := range m.Provides {
		for _, b := range Builtins() {
			if c.Name == b.Name {
				return fmt.Errorf("reserved capability %s", c)
			}
		}
	}
	for _, c := range m.Commands {
		if !strings.HasPrefix(c.Name, m.ID+".") {
			return fmt.Errorf("command outside module namespace: %s", c)
		}
	}
	return nil
}

type Invocation struct {
	Contract Contract        `json:"contract"`
	Data     json.RawMessage `json:"data,omitempty"`
}
type Event struct {
	Topic    Contract        `json:"topic"`
	Sequence uint64          `json:"sequence"`
	Data     json.RawMessage `json:"data,omitempty"`
}
type Subscription struct {
	ID uint64 `json:"id"`
}
type TempResource struct {
	ID   uint64 `json:"id"`
	Path string `json:"path"`
}
type ModuleStatus struct {
	ID    string `json:"id"`
	State string `json:"state"`
	PID   int    `json:"pid,omitempty"`
	Error string `json:"error,omitempty"`
}
type Snapshot struct {
	Modules       []ModuleStatus            `json:"modules"`
	Resources     map[string]map[string]int `json:"resources"`
	Processes     int                       `json:"processes"`
	Connections   int                       `json:"connections"`
	Commands      int                       `json:"commands"`
	Capabilities  int                       `json:"capabilities"`
	Subscriptions int                       `json:"subscriptions"`
	Inflight      int                       `json:"inflight"`
	DroppedEvents uint64                    `json:"dropped_events"`
}

func Encode(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
