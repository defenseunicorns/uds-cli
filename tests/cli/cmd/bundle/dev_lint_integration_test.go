// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

//go:build cli

package bundle_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/defenseunicorns/uds-cli/internal/cli"
	bundlecmd "github.com/defenseunicorns/uds-cli/internal/cli/bundle"
	"github.com/defenseunicorns/uds-cli/internal/mode"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func lintSource(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "bundle.uds.hcl"), []byte(`uds { bundle_api_version = "uds.dev/v1alpha1" }
metadata { name = "lint-test" }
package "app" {
  source = "oci://invalid.example.test/app:1"
  values_files = ["${sys.arch}.yaml"]
}
`), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "defaults.uds.hcl"), []byte("variables = {}\n"), 0o600))
	return root
}

func lintCLI(t *testing.T, args ...string) (string, error) {
	t.Helper()
	streams, _, out, errOut := iostreams.NewTestIOStreams()
	root := cli.NewRootCommand(streams, mode.FeatureSet{})
	root.SetArgs(args)
	err := root.ExecuteContext(t.Context())
	assert.Empty(t, errOut.String(), "only the executable should report final errors")
	return out.String(), err
}

func TestDevLintCommandChecksTemplateSyntaxWithoutEvaluation(t *testing.T) {
	root := lintSource(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "amd64.yaml"), []byte("host: {{ .vars.domain }}\n"), 0o600))

	output, err := lintCLI(t, "bundle", "dev", "lint", root, "--architecture", "amd64")
	require.NoError(t, err)
	assert.Equal(t, "No issues found.\n", output)

	require.NoError(t, os.WriteFile(filepath.Join(root, "amd64.yaml"), []byte("host: {{"), 0o600))
	output, err = lintCLI(t, "bundle", "dev", "lint", filepath.Join(root, "bundle.uds.hcl"), "-a", "amd64")
	require.ErrorIs(t, err, bundlecmd.ErrLintFailed)
	assert.Contains(t, output, "invalid values template syntax")
}

func TestDevLintCommandExplicitConfigAndWorkingDirectory(t *testing.T) {
	root := lintSource(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "amd64.yaml"), []byte("host: {{ .vars.domain }}"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "arm64.yaml"), []byte("{{"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "config.uds.hcl"), []byte("not valid HCL"), 0o600))
	configDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(configDir, "dev.hcl"), []byte("options { architecture = \"amd64\" }\nvariables = { domain = file(\"domain.txt\") }\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(configDir, "domain.txt"), []byte("dev.example.test"), 0o600))
	t.Chdir(configDir)

	output, err := lintCLI(t, "bundle", "--config", "dev.hcl", "dev", "lint", root)
	require.NoError(t, err)
	assert.Equal(t, "No issues found.\n", output)

	_, err = lintCLI(t, "bundle", "dev", "lint", root, "--config", "dev.hcl", "-a", "arm64")
	require.ErrorIs(t, err, bundlecmd.ErrLintFailed, "explicit architecture overrides config")

	output, err = lintCLI(t, "bundle", "dev", "lint", root, "-a", "amd64")
	require.NoError(t, err, "adjacent config is ignored and templates are not evaluated")
	assert.Equal(t, "No issues found.\n", output)
}

func TestDevLintCommandDefaultsToCurrentDirectoryAndDoesNotRecurse(t *testing.T) {
	root := lintSource(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, "amd64.yaml"), []byte("ok: true"), 0o600))
	require.NoError(t, os.Mkdir(filepath.Join(root, "nested"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "nested", "bundle.uds.hcl"), []byte("invalid"), 0o600))
	t.Chdir(root)
	output, err := lintCLI(t, "bundle", "dev", "lint", "-a", "amd64")
	require.NoError(t, err)
	assert.Equal(t, "No issues found.\n", output)
	output, err = lintCLI(t, "bundle", "dev", "lint", "nested")
	require.ErrorIs(t, err, bundlecmd.ErrLintFailed)
	assert.Contains(t, output, "nested/bundle.uds.hcl:1:")
	_, err = lintCLI(t, "bundle", "dev", "lint", filepath.Dir(root))
	require.Error(t, err, "parent must not discover the nested definition")
}

func TestDevLintCommandMasksSensitiveArchitecture(t *testing.T) {
	root := lintSource(t)
	config := filepath.Join(root, "selected.hcl")
	require.NoError(t, os.WriteFile(config, []byte(`options { architecture = sensitive("config-architecture") }`), 0o600))

	output, err := lintCLI(t, "bundle", "dev", "lint", root, "-a", "private-architecture", "--config", config)
	require.ErrorIs(t, err, bundlecmd.ErrLintFailed)
	assert.NotContains(t, output, "private-architecture")
	assert.Contains(t, output, "***.yaml")

	output, err = lintCLI(t, "bundle", "dev", "lint", root, "-a", "private-architecture")
	require.ErrorIs(t, err, bundlecmd.ErrLintFailed)
	assert.Contains(t, output, "private-architecture.yaml", "sensitive values must not carry over between commands")
}

func TestDevLintCommandRejectsInvalidInput(t *testing.T) {
	root := lintSource(t)
	for _, tt := range []struct {
		name string
		args []string
	}{
		{name: "empty bundle path", args: []string{"bundle", "dev", "lint", ""}},
		{name: "multiple bundle paths", args: []string{"bundle", "dev", "lint", root, root}},
		{name: "empty config path", args: []string{"bundle", "dev", "lint", root, "--config", ""}},
		{name: "missing config", args: []string{"bundle", "dev", "lint", root, "--config", filepath.Join(root, "absent.hcl")}},
		{name: "unsupported set flag", args: []string{"bundle", "dev", "lint", root, "--set", "value"}},
		{name: "JSON output", args: []string{"bundle", "dev", "lint", root, "--output", "json"}},
		{name: "YAML output", args: []string{"bundle", "dev", "lint", root, "--output", "yaml"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			output, err := lintCLI(t, tt.args...)
			require.Error(t, err)
			assert.Empty(t, output)
		})
	}
}
