// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	bundlepkg "github.com/defenseunicorns/uds-cli/pkg/bundle"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type lintFailWriter struct{}

func (lintFailWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestDevLintReturnsOutputErrors(t *testing.T) {
	for _, tt := range []struct {
		name   string
		source string
	}{
		{name: "diagnostics", source: "broken {"},
		{name: "success", source: "uds { bundle_api_version = \"uds.dev/v1alpha1\" }\nmetadata { name = \"test\" }\npackage \"app\" { source = \"oci://invalid.example.test/app:1\" }\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(root, "bundle.uds.hcl"), []byte(tt.source), 0o600))
			defaults := NewConfigResolver().Defaults()
			o := NewDevLintOptions(iostreams.New(nil, lintFailWriter{}, nil))
			o.BundlePath = root
			o.Config = &bundlepkg.UDSBundleConfig{Options: &defaults}

			err := o.Run(t.Context())
			require.ErrorIs(t, err, io.ErrClosedPipe)
			assert.NotErrorIs(t, err, ErrLintFailed)
		})
	}
}
