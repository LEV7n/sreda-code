// Package config provides versioned, lossless JSON documents and atomic file updates.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

const MaxSize = 1 << 20
const CoreSchema = "sreda.config.draft/0"
const ModulesSchema = "sreda.modules.draft/0"
const LockSchema = "sreda.modules-lock.draft/0"
const RepositoriesSchema = "sreda.repositories.draft/0"
const ModuleConfigSchema = "sreda.module-config.draft/0"
const EnvironmentProfileSchema = "sreda.environment-profile.draft/0"

// Document preserves unknown fields, including nested objects and exact JSON numbers.
type Document map[string]any

func Parse(raw []byte) (Document, error) {
	if len(raw) > MaxSize {
		return nil, errors.New("JSON exceeds 1 MiB")
	}
	if !utf8.Valid(raw) {
		return nil, errors.New("invalid UTF-8")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	value, err := readValue(decoder, 0)
	if err != nil {
		return nil, err
	}
	if _, err = decoder.Token(); err != io.EOF {
		return nil, errors.New("trailing JSON data")
	}
	obj, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("JSON root must be an object")
	}
	return Document(obj), nil
}
func readValue(d *json.Decoder, depth int) (any, error) {
	if depth > 64 {
		return nil, errors.New("JSON nesting exceeds 64")
	}
	token, err := d.Token()
	if err != nil {
		return nil, err
	}
	delim, compound := token.(json.Delim)
	if !compound {
		return token, nil
	}
	switch delim {
	case '{':
		out := map[string]any{}
		for d.More() {
			key, err := d.Token()
			if err != nil {
				return nil, err
			}
			name, ok := key.(string)
			if !ok {
				return nil, errors.New("invalid object key")
			}
			if _, exists := out[name]; exists {
				return nil, fmt.Errorf("duplicate JSON key %q", name)
			}
			value, err := readValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			out[name] = value
		}
		_, err = d.Token()
		return out, err
	case '[':
		out := []any{}
		for d.More() {
			value, err := readValue(d, depth+1)
			if err != nil {
				return nil, err
			}
			out = append(out, value)
		}
		_, err = d.Token()
		return out, err
	default:
		return nil, errors.New("unexpected JSON delimiter")
	}
}
func (d Document) Bytes() ([]byte, error) {
	b, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		return nil, err
	}
	b = append(b, '\n')
	if len(b) > MaxSize {
		return nil, errors.New("formatted JSON exceeds 1 MiB")
	}
	return b, nil
}
func (d Document) Schema() string { s, _ := d["schema"].(string); return s }

// Merge retains fields at every unmentioned object level. Arrays/scalars are explicit replacements.
func Merge(dst map[string]any, patch map[string]any) {
	for key, value := range patch {
		object, ok := value.(map[string]any)
		old, exists := dst[key].(map[string]any)
		if ok && exists {
			Merge(old, object)
		} else {
			dst[key] = value
		}
	}
}
