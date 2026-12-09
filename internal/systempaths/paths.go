// Package systempaths centrally resolves the application's XDG paths without creating them.
package systempaths

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/LEV7n/sreda-code/sdk/draft"
)

const App = "sreda-code"

type Roots struct {
	Config       string   `json:"config"`
	Data         string   `json:"data"`
	Cache        string   `json:"cache"`
	State        string   `json:"state"`
	ConfigSearch []string `json:"config_search"`
	DataSearch   []string `json:"data_search"`
}

func Resolve() (Roots, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Roots{}, err
	}
	return ResolveEnv(home, os.Getenv)
}
func ResolveEnv(home string, getenv func(string) string) (Roots, error) {
	if !filepath.IsAbs(home) {
		return Roots{}, errors.New("home directory must be absolute")
	}
	base := func(key, fallback string) string {
		p := getenv(key)
		if !filepath.IsAbs(p) {
			p = filepath.Join(home, fallback)
		}
		return filepath.Join(p, App)
	}
	r := Roots{Config: base("XDG_CONFIG_HOME", ".config"), Data: base("XDG_DATA_HOME", ".local/share"), Cache: base("XDG_CACHE_HOME", ".cache"), State: base("XDG_STATE_HOME", ".local/state")}
	r.ConfigSearch = search(r.Config, getenv("XDG_CONFIG_DIRS"), "/etc/xdg")
	r.DataSearch = search(r.Data, getenv("XDG_DATA_DIRS"), "/usr/local/share:/usr/share")
	return r, nil
}
func search(user, value, fallback string) []string {
	if value == "" {
		value = fallback
	}
	out := []string{user}
	seen := map[string]bool{user: true}
	for _, base := range filepath.SplitList(value) {
		if !filepath.IsAbs(base) {
			continue
		}
		p := filepath.Join(base, App)
		if !seen[p] {
			out = append(out, p)
			seen[p] = true
		}
	}
	return out
}
func (r Roots) Validate() error {
	for _, p := range []string{r.Config, r.Data, r.Cache, r.State} {
		if !filepath.IsAbs(p) {
			return errors.New("system roots must be absolute")
		}
	}
	return nil
}
func (r Roots) Module(id string) (draft.ModulePaths, error) {
	if !draft.ValidName(id) || id == "." || id == ".." {
		return draft.ModulePaths{}, errors.New("invalid module path ID")
	}
	return draft.ModulePaths{ConfigFile: filepath.Join(r.Config, "modules", id+".json"), DataDir: filepath.Join(r.Data, "modules", id), CacheDir: filepath.Join(r.Cache, "modules", id), StateDir: filepath.Join(r.State, "modules", id)}, nil
}

// FindConfig chooses the first existing regular file; it never merges or writes system defaults.
func (r Roots) FindConfig(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
		return "", errors.New("invalid configuration filename")
	}
	for _, dir := range r.ConfigSearch {
		p := filepath.Join(dir, name)
		info, err := os.Stat(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", errors.New("configuration is not a regular file")
		}
		return p, nil
	}
	return "", os.ErrNotExist
}
