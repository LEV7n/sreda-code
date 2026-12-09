package config

import (
	"embed"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"sync"
)

//go:embed schemas/*.json
var schemaFiles embed.FS
var schemaOnce sync.Once
var schemas map[string]map[string]any
var schemaErr error
var patterns = map[string]*regexp.Regexp{}

func loadSchemas() {
	schemas = map[string]map[string]any{}
	files, err := schemaFiles.ReadDir("schemas")
	if err != nil {
		schemaErr = err
		return
	}
	for _, file := range files {
		raw, err := schemaFiles.ReadFile("schemas/" + file.Name())
		if err != nil {
			schemaErr = err
			return
		}
		d, err := Parse(raw)
		if err != nil {
			schemaErr = err
			return
		}
		properties, _ := d["properties"].(map[string]any)
		schema, _ := properties["schema"].(map[string]any)
		id, _ := schema["const"].(string)
		if id == "" {
			schemaErr = fmt.Errorf("schema %s has no version ID", file.Name())
			return
		}
		if _, exists := schemas[id]; exists {
			schemaErr = fmt.Errorf("duplicate schema ID %s", id)
			return
		}
		if err := auditSchema(d); err != nil {
			schemaErr = err
			return
		}
		schemas[id] = d
	}
}
func SchemaIDs() ([]string, error) {
	schemaOnce.Do(loadSchemas)
	if schemaErr != nil {
		return nil, schemaErr
	}
	var ids []string
	for id := range schemas {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, nil
}
func Validate(d Document) error {
	schemaOnce.Do(loadSchemas)
	if schemaErr != nil {
		return schemaErr
	}
	schema := schemas[d.Schema()]
	if schema == nil {
		return fmt.Errorf("unsupported schema %q; file left unchanged", d.Schema())
	}
	return validate(schema, map[string]any(d), "$", schema)
}

// The validator implements exactly the documented JSON Schema keywords used by
// bundled schemas, not the entire 2020-12 standard. No remote references are fetched.
func validate(s map[string]any, value any, path string, root map[string]any) error {
	if ref, ok := s["$ref"].(string); ok {
		const prefix = "#/$defs/"
		if len(ref) <= len(prefix) || ref[:len(prefix)] != prefix {
			return fmt.Errorf("unsupported schema reference %s", ref)
		}
		defs, _ := root["$defs"].(map[string]any)
		target, ok := defs[ref[len(prefix):]].(map[string]any)
		if !ok {
			return fmt.Errorf("missing schema reference %s", ref)
		}
		return validate(target, value, path, root)
	}
	if expected, ok := s["const"]; ok && !reflect.DeepEqual(expected, value) {
		return fmt.Errorf("%s: expected %v", path, expected)
	}
	if options, ok := s["enum"].([]any); ok {
		found := false
		for _, option := range options {
			if reflect.DeepEqual(option, value) {
				found = true
			}
		}
		if !found {
			return fmt.Errorf("%s: unsupported value", path)
		}
	}
	kind, _ := s["type"].(string)
	switch kind {
	case "object":
		object, ok := value.(map[string]any)
		if !ok {
			return fmt.Errorf("%s: expected object", path)
		}
		if required, ok := s["required"].([]any); ok {
			for _, name := range required {
				if _, present := object[name.(string)]; !present {
					return fmt.Errorf("%s: missing %s", path, name)
				}
			}
		}
		props, _ := s["properties"].(map[string]any)
		for key, child := range object {
			if childSchema, ok := props[key].(map[string]any); ok {
				if err := validate(childSchema, child, path+"."+key, root); err != nil {
					return err
				}
			} else if additional, ok := s["additionalProperties"].(bool); ok && !additional {
				return fmt.Errorf("%s: unknown field %s", path, key)
			}
		}
	case "array":
		array, ok := value.([]any)
		if !ok {
			return fmt.Errorf("%s: expected array", path)
		}
		if maximum, ok := s["maxItems"].(json.Number); ok {
			max, _ := strconv.Atoi(maximum.String())
			if len(array) > max {
				return fmt.Errorf("%s: too many items", path)
			}
		}
		if unique, ok := s["uniqueItems"].(bool); ok && unique {
			seen := map[string]bool{}
			for _, item := range array {
				b, _ := json.Marshal(item)
				key := string(b)
				if seen[key] {
					return fmt.Errorf("%s: duplicate item", path)
				}
				seen[key] = true
			}
		}
		if itemSchema, ok := s["items"].(map[string]any); ok {
			for i, child := range array {
				if err := validate(itemSchema, child, fmt.Sprintf("%s[%d]", path, i), root); err != nil {
					return err
				}
			}
		}
	case "string":
		str, ok := value.(string)
		if !ok {
			return fmt.Errorf("%s: expected string", path)
		}
		if pattern, ok := s["pattern"].(string); ok {
			r := patterns[pattern]
			if !r.MatchString(str) {
				return fmt.Errorf("%s: invalid string format", path)
			}
		}
		if min, ok := s["minLength"].(json.Number); ok {
			n, _ := strconv.Atoi(min.String())
			if len([]rune(str)) < n {
				return fmt.Errorf("%s: string too short", path)
			}
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return fmt.Errorf("%s: expected boolean", path)
		}
	case "integer":
		num, ok := value.(json.Number)
		if !ok {
			return fmt.Errorf("%s: expected integer", path)
		}
		n, err := num.Float64()
		if err != nil || math.IsInf(n, 0) || math.Trunc(n) != n {
			return fmt.Errorf("%s: expected integer", path)
		}
		if min, ok := s["minimum"].(json.Number); ok {
			bound, _ := min.Float64()
			if n < bound {
				return fmt.Errorf("%s: below minimum", path)
			}
		}
		if max, ok := s["maximum"].(json.Number); ok {
			bound, _ := max.Float64()
			if n > bound {
				return fmt.Errorf("%s: above maximum", path)
			}
		}
		exact, ok := new(big.Rat).SetString(num.String())
		if !ok || !exact.IsInt() {
			return fmt.Errorf("%s: expected exact mathematical integer", path)
		}

	case "":
	default:
		return fmt.Errorf("unsupported schema type %s", kind)
	}
	return nil
}

func auditSchema(s map[string]any) error {
	allowed := map[string]bool{"$schema": true, "$id": true, "title": true, "description": true, "type": true, "properties": true, "required": true, "const": true, "enum": true, "items": true, "maxItems": true, "uniqueItems": true, "minLength": true, "pattern": true, "minimum": true, "maximum": true, "additionalProperties": true, "$ref": true, "$defs": true}
	for key := range s {
		if !allowed[key] {
			return fmt.Errorf("unsupported bundled schema keyword %s", key)
		}
	}
	if pattern, ok := s["pattern"].(string); ok {
		r, err := regexp.Compile(pattern)
		if err != nil {
			return err
		}
		patterns[pattern] = r
	}
	for _, key := range []string{"properties", "$defs"} {
		if values, ok := s[key].(map[string]any); ok {
			for _, value := range values {
				child, ok := value.(map[string]any)
				if !ok {
					return fmt.Errorf("unsupported schema node in %s", key)
				}
				if err := auditSchema(child); err != nil {
					return err
				}
			}
		}
	}
	if item, ok := s["items"].(map[string]any); ok {
		if err := auditSchema(item); err != nil {
			return err
		}
	}
	if additional, exists := s["additionalProperties"]; exists {
		if _, ok := additional.(bool); !ok {
			return fmt.Errorf("only boolean additionalProperties is implemented")
		}
	}
	return nil
}
