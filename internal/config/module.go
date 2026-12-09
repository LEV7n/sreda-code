package config

import (
	"context"
	"encoding/json"
	"errors"
	"os"

	"github.com/LEV7n/sreda-code/sdk/draft"
)

func (s *Store) Module(ctx context.Context, id string, request draft.ConfigRequest) (Document, error) {
	if !draft.ValidName(id) || id == "." || id == ".." {
		return nil, errors.New("invalid module ID")
	}
	initial := Document{"schema": ModuleConfigSchema, "id": id, "settings": map[string]any{}}
	name := "modules/" + id + ".json"
	checkOwner := func(d Document) error {
		if d.Schema() != ModuleConfigSchema || d["id"] != id {
			return errors.New("module config schema or owner mismatch")
		}
		return nil
	}
	switch request.Action {
	case "read":
		d, err := s.Read(name)
		if os.IsNotExist(err) {
			return initial, nil
		}
		if err != nil {
			return nil, err
		}
		return d, checkOwner(d)
	case "update":
		patch, err := Parse(request.Patch)
		if err != nil {
			return nil, err
		}
		return s.Update(ctx, name, initial, func(d Document) error {
			if err := checkOwner(d); err != nil {
				return err
			}
			settings, ok := d["settings"].(map[string]any)
			if !ok {
				return errors.New("settings must be an object")
			}
			Merge(settings, patch)
			return nil
		})
	default:
		return nil, errors.New("config action must be read or update")
	}
}
func (s *Store) Timeout() (int64, error) {
	d, err := s.Read("config.json")
	if os.IsNotExist(err) {
		return 2000, nil
	}
	if err != nil {
		return 0, err
	}
	if d.Schema() != CoreSchema {
		return 0, errors.New("unexpected config.json schema")
	}
	runtime, _ := d["runtime"].(map[string]any)
	value, ok := runtime["timeout_ms"].(json.Number)
	if !ok {
		return 2000, nil
	}
	number, err := value.Float64()
	return int64(number), err
}
