// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package analysis

import (
	"bytes"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/defenseunicorns/uds-cli/internal/bundle"
)

var templatePosition = regexp.MustCompile(`^:(\d+)(?::(\d+))?:`)

func (d document) templateSyntaxDiagnostic() *Diagnostic {
	name := filepath.Base(d.path)
	_, err := bundle.ParseValuesTemplate(name, string(d.text))
	if err == nil {
		return nil
	}
	result := Diagnostic{Path: d.path, Message: "invalid values template syntax"}
	// Go templates expose positions in error text. Extract only coordinates so
	// diagnostics remain stable and never include source content.
	match := templatePosition.FindStringSubmatch(strings.TrimPrefix(err.Error(), "template: "+name))
	if match == nil {
		return &result
	}
	line, _ := strconv.Atoi(match[1])
	sourceLine := d.text
	for range line - 1 {
		_, next, ok := bytes.Cut(sourceLine, []byte{'\n'})
		if !ok {
			return &result
		}
		sourceLine = next
	}
	result.Line = line
	if match[2] != "" {
		lineText, _, _ := bytes.Cut(sourceLine, []byte{'\n'})
		column, _ := strconv.Atoi(match[2])
		result.Column = utf8.RuneCount(lineText[:min(column, len(lineText))]) + 1
	}
	return &result
}
