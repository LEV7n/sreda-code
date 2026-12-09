//go:build linux

package kernel

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/LEV7n/sreda-code/internal/systempaths"
	"github.com/LEV7n/sreda-code/sdk/draft"
)

func TestModuleSystemContractsPersistAcrossDetach(t *testing.T) {
	root := t.TempDir()
	roots, _ := systempaths.ResolveEnv(root, func(string) string { return "" })
	r, err := NewWithPaths(time.Second, roots)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	register(t, r, spec("keys", "good"), spec("other", "good"))
	attach(t, r, "keys")
	var paths draft.ModulePaths
	if err = json.Unmarshal(call(t, r, "keys", "paths"), &paths); err != nil {
		t.Fatal(err)
	}
	if paths.ConfigFile != filepath.Join(roots.Config, "modules/keys.json") {
		t.Fatal(paths)
	}
	var initial map[string]any
	if err = json.Unmarshal(call(t, r, "keys", "config-read"), &initial); err != nil || initial["id"] != "keys" {
		t.Fatal(initial, err)
	}
	if _, err = os.Stat(paths.ConfigFile); !os.IsNotExist(err) {
		t.Fatal("read created config file")
	}
	patch := draft.Encode(map[string]any{"bindings": map[string]any{"save": "Ctrl-S", "future": true}})
	if _, err = r.Command(context.Background(), draft.Contract{Name: "keys.config-update", Version: draft.Version}, patch); err != nil {
		t.Fatal(err)
	}
	if err = r.Detach(context.Background(), "keys"); err != nil {
		t.Fatal(err)
	}
	assertEmpty(t, r)
	if _, err = os.Stat(paths.ConfigFile); err != nil {
		t.Fatal("Detach removed persistent configuration", err)
	}
	attach(t, r, "keys")
	saved := call(t, r, "keys", "config-read")
	var doc struct {
		Settings map[string]json.RawMessage `json:"settings"`
	}
	if err = json.Unmarshal(saved, &doc); err != nil || doc.Settings["bindings"] == nil {
		t.Fatal(string(saved), err)
	}
	attach(t, r, "other")
	other := call(t, r, "other", "config-read")
	if string(other) == string(saved) {
		t.Fatal("another module read owner config")
	}
	beforeOther, _ := os.ReadFile(paths.ConfigFile)
	if _, err = r.Command(context.Background(), draft.Contract{Name: "other.config-update", Version: draft.Version}, draft.Encode(map[string]any{"id": "keys", "settings": "pretend owner"})); err != nil {
		t.Fatal(err)
	}
	// The attempted owner field is ordinary settings data and cannot change storage ownership.
	persisted, _ := os.ReadFile(paths.ConfigFile)
	if string(persisted) != string(beforeOther) {
		t.Fatal("owner isolation failed")
	}
}
func TestUndeclaredSystemContractDenied(t *testing.T) {
	r := setup(t)
	s := spec("restricted", "good")
	s.Manifest.Requires = []draft.Contract{draft.Events, draft.Resources}
	s = childSpec(s.Manifest, "good")
	register(t, r, s)
	attach(t, r, "restricted")
	for _, name := range []string{"paths", "config-read", "config-update"} {
		if _, err := r.Command(context.Background(), draft.Contract{Name: "restricted." + name, Version: draft.Version}, draft.Encode(map[string]any{})); err == nil {
			t.Fatal("undeclared system capability accepted", name)
		}
	}
}
