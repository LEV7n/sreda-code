package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/LEV7n/sreda-code/internal/config"
	"github.com/LEV7n/sreda-code/internal/systempaths"
)

func systemCommand(args []string, out io.Writer) (bool, error) {
	if len(args) == 0 {
		return false, nil
	}
	if args[0] == "" {
		return true, errors.New("empty command")
	}
	if args[0][0] == '-' {
		return false, nil
	}
	name := args[0]
	if name != "paths" && name != "doctor" && name != "config" {
		return true, fmt.Errorf("%s: this command/interface is not implemented; use -profile for the runtime CLI (see docs/SYSTEM_CONTRACTS.md)", name)
	}
	roots, err := systempaths.Resolve()
	if err != nil {
		return true, err
	}
	store, err := config.NewStore(roots.Config)
	if err != nil {
		return true, err
	}
	write := func(v any) error {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(v)
	}
	switch name {
	case "paths":
		if len(args) != 1 {
			return true, errors.New("usage: sreda paths")
		}
		return true, write(roots)
	case "doctor":
		if len(args) != 1 {
			return true, errors.New("usage: sreda doctor")
		}
		type check struct {
			File   string `json:"file"`
			Status string `json:"status"`
			Error  string `json:"error,omitempty"`
		}
		checks := []check{}
		invalid := false
		for _, file := range []string{"config.json", "modules.json", "modules.lock.json", "repositories.json"} {
			d, err := store.Read(file)
			row := check{File: file, Status: "valid"}
			if os.IsNotExist(err) {
				row.Status = "missing (defaults; no files created)"
			} else if err != nil {
				row.Status = "invalid"
				row.Error = err.Error()
				invalid = true
			} else if d.Schema() != config.Defaults()[file].Schema() {
				row.Status = "wrong schema"
				invalid = true
			}
			checks = append(checks, row)
		}
		if err := write(map[string]any{"paths": roots, "configuration": checks, "scope": "local JSON only; packages, trust and live daemon are not checked"}); err != nil {
			return true, err
		}
		if invalid {
			return true, errors.New("configuration errors found; existing files were not changed")
		}
		return true, nil
	case "config":
		if len(args) < 2 {
			return true, errors.New("usage: sreda config init | validate FILE")
		}
		switch args[1] {
		case "init":
			if len(args) != 2 {
				return true, errors.New("usage: sreda config init")
			}
			if err := store.Init(context.Background()); err != nil {
				return true, err
			}
			return true, write(map[string]string{"status": "initialized", "directory": roots.Config})
		case "validate":
			if len(args) != 3 {
				return true, errors.New("usage: sreda config validate FILE")
			}
			raw, err := config.ReadFile(args[2])
			if err != nil {
				return true, err
			}
			d, err := config.Parse(raw)
			if err != nil {
				return true, err
			}
			if err = config.Validate(d); err != nil {
				return true, err
			}
			return true, write(map[string]string{"status": "valid", "schema": d.Schema()})
		default:
			return true, errors.New("config export/import and package management are designed but not implemented; see docs/SYSTEM_CONTRACTS.md")
		}
	}
	return true, nil
}
func coreSettings(roots systempaths.Roots) (int64, error) {
	path, err := roots.FindConfig("config.json")
	if os.IsNotExist(err) {
		return 2000, nil
	}
	if err != nil {
		return 0, err
	}
	store, err := config.NewStore(filepath.Dir(path))
	if err != nil {
		return 0, err
	}
	return store.Timeout()
}
