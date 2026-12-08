// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package analysis

import (
	"path/filepath"

	"github.com/defenseunicorns/uds-cli/internal/bundle"
)

func (d document) templateSyntaxDiagnostic() *Diagnostic {
	_, err := bundle.ParseValuesTemplate(filepath.Base(d.path), string(d.text))
	if err == nil {
		return nil
	}
	return &Diagnostic{Path: d.path, Message: "invalid values template syntax"}
}
