package draft

import (
	"context"
	"encoding/json"
)

var Paths = Contract{"sreda.paths", Version}
var Configuration = Contract{"sreda.config", Version}

// ModulePaths is resolved by the host for the calling module. Persistent directories
// are not removed on Detach. This is path coordination, not filesystem sandboxing.
type ModulePaths struct {
	ConfigFile string `json:"config_file"`
	DataDir    string `json:"data_dir"`
	CacheDir   string `json:"cache_dir"`
	StateDir   string `json:"state_dir"`
}
type ConfigRequest struct {
	Action string          `json:"action"`
	Patch  json.RawMessage `json:"patch,omitempty"`
}

func (h *Host) Paths(ctx context.Context) (ModulePaths, error) {
	var out ModulePaths
	err := h.peer.Call(ctx, "host.capability", Invocation{Contract: Paths}, &out)
	return out, err
}
func (h *Host) Config(ctx context.Context) (json.RawMessage, error) {
	return h.Call(ctx, Configuration, ConfigRequest{Action: "read"})
}

// UpdateConfig recursively merges an explicit settings patch. Unmentioned fields survive.
// Deletion and array-element patching are intentionally not part of this draft.
func (h *Host) UpdateConfig(ctx context.Context, patch json.RawMessage) (json.RawMessage, error) {
	return h.Call(ctx, Configuration, ConfigRequest{Action: "update", Patch: patch})
}
