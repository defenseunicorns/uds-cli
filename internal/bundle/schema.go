// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xeipuuv/gojsonschema"
)

// ValuesSchemaFileName is the required name of a bundle values schema file.
const ValuesSchemaFileName = "values.schema.json"

// ReadValuesSchemaFile reads the values schema adjacent to bundle.uds.hcl.
func ReadValuesSchemaFile(bundleDir string) ([]byte, error) {
	path := filepath.Join(bundleDir, ValuesSchemaFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w %q: %w", ErrReadValuesSchemaFile, path, err)
	}
	return data, nil
}

// ParseValuesSchema checks and compiles a draft-07 bundle values schema.
func ParseValuesSchema(data []byte) (*gojsonschema.Schema, error) {
	// The bytes loader decodes one value, so check the entire document first.
	if !json.Valid(data) {
		return nil, errInvalidValuesSchemaJSON
	}

	document := gojsonschema.NewBytesLoader(data)
	decoded, err := document.LoadJSON()
	if err != nil {
		return nil, fmt.Errorf("decoding values schema: %w", err)
	}
	schema, ok := decoded.(map[string]any)
	if !ok {
		return nil, errors.New("values schema must be a JSON object")
	}

	if err := checkValuesSchemaKeywords(schema); err != nil {
		return nil, err
	}

	loader := gojsonschema.NewSchemaLoader()
	loader.AutoDetect = false
	loader.Draft = gojsonschema.Draft7
	compiled, err := loader.Compile(document)
	if err != nil {
		return nil, fmt.Errorf("compiling values schema: %w", err)
	}

	return compiled, nil
}

// checkValuesSchemaKeywords visits subschemas, leaving instance data and
// schema-map keys (such as property names) alone.
func checkValuesSchemaKeywords(node any) error {
	if schemas, ok := node.([]any); ok {
		for _, child := range schemas {
			if err := checkValuesSchemaKeywords(child); err != nil {
				return err
			}
		}
		return nil
	}

	schema, _ := node.(map[string]any)
	for key, child := range schema {
		switch key {
		case "$schema":
			dialect, _ := child.(string)
			dialect = strings.TrimSuffix(dialect, "#")
			if dialect != "http://json-schema.org/draft-07/schema" &&
				dialect != "https://json-schema.org/draft-07/schema" {
				return errUnsupportedValuesSchemaDraft
			}
		case "$ref", "$dynamicRef", "$recursiveRef":
			return fmt.Errorf("%w: %s", errUnsupportedValuesSchemaReference, key)
		case "definitions", "properties", "patternProperties", "dependencies":
			namedSchemas, _ := child.(map[string]any)
			for _, subschema := range namedSchemas {
				if err := checkValuesSchemaKeywords(subschema); err != nil {
					return err
				}
			}
		case "additionalItems", "additionalProperties", "allOf", "anyOf", "contains",
			"else", "if", "items", "not", "oneOf", "propertyNames", "then":
			if err := checkValuesSchemaKeywords(child); err != nil {
				return err
			}
		}
	}

	return nil
}
