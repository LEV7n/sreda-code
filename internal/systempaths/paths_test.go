package systempaths

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}
func TestDefaultsAndNoFilesystemEffects(t *testing.T) {
	home := filepath.Join(t.TempDir(), "not-created")
	r, err := ResolveEnv(home, env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if r.Config != filepath.Join(home, ".config/sreda-code") || r.Data != filepath.Join(home, ".local/share/sreda-code") || r.Cache != filepath.Join(home, ".cache/sreda-code") || r.State != filepath.Join(home, ".local/state/sreda-code") {
		t.Fatal(r)
	}
	if _, err = os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("resolver created directories")
	}
}
func TestXDGOverridesAndSearchOrder(t *testing.T) {
	r, err := ResolveEnv("/home/example", env(map[string]string{"XDG_CONFIG_HOME": "/cfg", "XDG_DATA_HOME": "/data", "XDG_CACHE_HOME": "relative", "XDG_STATE_HOME": "", "XDG_CONFIG_DIRS": "/system:/cfg:relative:/system:/other", "XDG_DATA_DIRS": "/extra"}))
	if err != nil {
		t.Fatal(err)
	}
	if r.Config != "/cfg/sreda-code" || r.Data != "/data/sreda-code" || r.Cache != "/home/example/.cache/sreda-code" || r.State != "/home/example/.local/state/sreda-code" {
		t.Fatal(r)
	}
	if !reflect.DeepEqual(r.ConfigSearch, []string{"/cfg/sreda-code", "/system/sreda-code", "/other/sreda-code"}) {
		t.Fatal(r.ConfigSearch)
	}
	if _, err = ResolveEnv("relative", env(nil)); err == nil {
		t.Fatal("relative home accepted")
	}
}
func TestModulePathsAndTraversal(t *testing.T) {
	r, _ := ResolveEnv("/home/example", env(nil))
	for _, id := range []string{"../outside", "a/b", ".", "..", ""} {
		if _, err := r.Module(id); err == nil {
			t.Fatal("unsafe ID accepted", id)
		}
	}
	m, err := r.Module("third-party.keys")
	if err != nil || m.ConfigFile != "/home/example/.config/sreda-code/modules/third-party.keys.json" {
		t.Fatalf("%+v %v", m, err)
	}
}
func TestFindConfigPrecedence(t *testing.T) {
	base := t.TempDir()
	a, b := filepath.Join(base, "user"), filepath.Join(base, "system")
	os.MkdirAll(a, 0700)
	os.MkdirAll(b, 0700)
	os.WriteFile(filepath.Join(a, "config.json"), []byte("a"), 0600)
	os.WriteFile(filepath.Join(b, "config.json"), []byte("b"), 0600)
	r := Roots{ConfigSearch: []string{a, b}}
	p, err := r.FindConfig("config.json")
	if err != nil || p != filepath.Join(a, "config.json") {
		t.Fatal(p, err)
	}
	os.Remove(p)
	p, err = r.FindConfig("config.json")
	if err != nil || p != filepath.Join(b, "config.json") {
		t.Fatal(p, err)
	}
	if _, err = r.FindConfig("../secret"); err == nil {
		t.Fatal("traversal accepted")
	}
}
