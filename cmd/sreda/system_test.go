package main

import (
	"bytes"
	"context"
	"github.com/LEV7n/sreda-code/internal/config"
	"github.com/LEV7n/sreda-code/internal/systempaths"
	"os"
	"path/filepath"
	"testing"
)

func isolatedPaths(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	for _, key := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_CONFIG_DIRS", "XDG_DATA_DIRS"} {
		t.Setenv(key, filepath.Join(root, key))
	}
}
func TestSystemCommands(t *testing.T) {
	isolatedPaths(t)
	var out bytes.Buffer
	for _, args := range [][]string{{"paths"}, {"doctor"}, {"config", "init"}, {"doctor"}} {
		out.Reset()
		handled, err := systemCommand(args, &out)
		if !handled || err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
	roots, _ := systempaths.Resolve()
	out.Reset()
	if _, err := systemCommand([]string{"config", "validate", filepath.Join(roots.Config, "config.json")}, &out); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(roots.Config, "config.json"), []byte(`{"schema":"unknown"}`), 0600)
	if _, err := systemCommand([]string{"doctor"}, &out); err == nil {
		t.Fatal("doctor hid invalid config")
	}
	for _, args := range [][]string{{"config", "import"}, {"sync"}, {"module", "install"}, {"file.go"}} {
		if _, err := systemCommand(args, &out); err == nil {
			t.Fatal("planned feature reported success", args)
		}
	}
}
func TestCoreSettingsPrecedence(t *testing.T) {
	isolatedPaths(t)
	roots, _ := systempaths.Resolve()
	store, _ := config.NewStore(roots.Config)
	if err := store.Init(context.Background()); err != nil {
		t.Fatal(err)
	}
	value, err := coreSettings(roots)
	if err != nil || value != 2000 {
		t.Fatal(value, err)
	}
}
