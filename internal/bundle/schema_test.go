// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseValuesSchema(t *testing.T) {
	tests := []struct {
		name    string
		schema  string
		wantErr error
	}{
		{
			name:   "draft-07",
			schema: `{"$schema":"http://json-schema.org/draft-07/schema#","type":"object"}`,
		},
		{
			name:   "draft-07 HTTPS URI",
			schema: `{"$schema":"https://json-schema.org/draft-07/schema","type":"object"}`,
		},
		{
			name:    "draft-04",
			schema:  `{"$schema":"http://json-schema.org/draft-04/schema#","type":"object"}`,
			wantErr: errUnsupportedValuesSchemaDraft,
		},
		{
			name:    "draft 2020-12",
			schema:  `{"$schema":"https://json-schema.org/draft/2020-12/schema","unevaluatedProperties":false}`,
			wantErr: errUnsupportedValuesSchemaDraft,
		},
		{
			name:    "trailing JSON",
			schema:  `{} {}`,
			wantErr: errInvalidValuesSchemaJSON,
		},
		{
			name:   "number outside float64 range",
			schema: `{"properties":{"count":{"type":"number","minimum":1e400}}}`,
		},
		{
			name:   "positive multiple below float64 range",
			schema: `{"properties":{"ratio":{"type":"number","multipleOf":1e-400}}}`,
		},
		{
			name:   "literal keys and values",
			schema: `{"properties":{"$ref":{"type":"string"}},"const":{"$ref":"literal"},"examples":[{"$ref":"literal"}]}`,
		},
		{
			name:    "nested reference",
			schema:  `{"properties":{"ports":{"items":{"allOf":[{"$ref":"#/definitions/port"}]}}}}`,
			wantErr: errUnsupportedValuesSchemaReference,
		},
		{
			name:    "reference under a property named ref",
			schema:  `{"properties":{"$ref":{"$ref":"#/definitions/port"}}}`,
			wantErr: errUnsupportedValuesSchemaReference,
		},
		{
			name:    "unsupported reference in a definition",
			schema:  `{"definitions":{"port":{"$dynamicRef":"#port"}}}`,
			wantErr: errUnsupportedValuesSchemaReference,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			compiled, err := ParseValuesSchema([]byte(tt.schema))
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				require.Nil(t, compiled)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, compiled)
		})
	}
}
