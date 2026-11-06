package tools

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

type schema struct {
	Type                 string                    `json:"type"`
	Properties           map[string]propertySchema `json:"properties"`
	Required             []string                  `json:"required"`
	AdditionalProperties *bool                     `json:"additionalProperties"`
}

type propertySchema struct {
	Type string `json:"type"`
}

func validateArguments(rawSchema, rawArgs json.RawMessage) error {
	var definition schema
	if err := json.Unmarshal(rawSchema, &definition); err != nil {
		return fmt.Errorf("invalid tool schema: %w", err)
	}
	if definition.Type != "object" {
		return fmt.Errorf("only object tool schemas are supported")
	}
	decoder := json.NewDecoder(bytes.NewReader(rawArgs))
	decoder.UseNumber()
	var args map[string]any
	if err := decoder.Decode(&args); err != nil {
		return fmt.Errorf("arguments must be a JSON object: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("arguments must contain one JSON object")
	}
	if args == nil {
		args = map[string]any{}
	}
	for _, name := range definition.Required {
		if _, ok := args[name]; !ok {
			return fmt.Errorf("missing required argument %q", name)
		}
	}
	for name, value := range args {
		property, ok := definition.Properties[name]
		if !ok {
			if definition.AdditionalProperties != nil && !*definition.AdditionalProperties {
				return fmt.Errorf("unknown argument %q", name)
			}
			continue
		}
		if !matchesType(value, property.Type) {
			return fmt.Errorf("argument %q must be %s", name, property.Type)
		}
	}
	return nil
}

func matchesType(value any, expected string) bool {
	switch expected {
	case "string":
		_, ok := value.(string)
		return ok
	case "boolean":
		_, ok := value.(bool)
		return ok
	case "number":
		_, ok := value.(json.Number)
		return ok
	case "integer":
		number, ok := value.(json.Number)
		if !ok {
			return false
		}
		_, err := number.Int64()
		return err == nil
	case "array":
		_, ok := value.([]any)
		return ok
	case "object":
		_, ok := value.(map[string]any)
		return ok
	default:
		return false
	}
}

func canonicalJSON(raw string) string {
	var value any
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return raw
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return string(encoded)
}
