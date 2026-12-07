// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

//go:build cli

package bundle_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/defenseunicorns/uds-cli/internal/cli"
	"github.com/defenseunicorns/uds-cli/internal/mode"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
)

func TestConfigRenderCLI(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "config.uds.hcl")
	original := []byte("variables = { secret = \"value\" }\n")
	require.NoError(t, os.WriteFile(input, original, 0o600))
	run := func(args ...string) (string, error) {
		streams, _, out, _ := iostreams.NewTestIOStreams()
		root := cli.NewRootCommand(streams, mode.FeatureSet{})
		root.SetArgs(append([]string{"bundle", "dev", "config", "render"}, args...))
		err := root.Execute()
		return out.String(), err
	}
	stdout, err := run(input)
	require.NoError(t, err)
	require.Contains(t, stdout, "secret")
	require.Contains(t, stdout, "value")

	output := filepath.Join(dir, "rendered.hcl")
	got, err := run(input, "--output-file", output)
	require.NoError(t, err)
	require.Empty(t, got)
	contents, err := os.ReadFile(output)
	require.NoError(t, err)
	require.Equal(t, stdout, string(contents))
	info, err := os.Stat(output)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	require.NoError(t, os.WriteFile(output, []byte("preserve"), 0o600))
	require.NoError(t, os.Chmod(output, 0o644)) //nolint:gosec // Verify --force replaces a file with broader permissions.
	_, err = run(input, "--output-file", output)
	require.Error(t, err)
	contents, err = os.ReadFile(output)
	require.NoError(t, err)
	require.Equal(t, "preserve", string(contents))
	_, err = run(input, "--output-file", output, "--force")
	require.NoError(t, err)
	info, err = os.Stat(output)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	bad := filepath.Join(dir, "bad.hcl")
	require.NoError(t, os.WriteFile(bad, []byte("variables = {"), 0o600))
	before, err := os.ReadFile(output)
	require.NoError(t, err)
	got, err = run(bad, "--output-file", output, "--force")
	require.Error(t, err)
	require.Empty(t, got)
	contents, err = os.ReadFile(output)
	require.NoError(t, err)
	require.Equal(t, before, contents)
	got, err = run(bad)
	require.Error(t, err)
	require.Empty(t, got)
	_, err = run()
	require.Error(t, err)
	_, err = run(input, "--output-file=")
	require.Error(t, err)
	got, err = run(input, "--include-sensitive")
	require.ErrorContains(t, err, "--include-sensitive requires --output-file")
	require.Empty(t, got)
}

func TestConfigRenderSensitiveOutput(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "config.uds.hcl")
	output := filepath.Join(dir, "rendered.hcl")
	const secret = "sensitive-render-canary"
	require.NoError(t, os.WriteFile(input, []byte(`variables = { nested = [{ token = sensitive("`+secret+`") }] }`), 0o600))
	run := func(args ...string) (string, string, error) {
		streams, _, stdout, stderr := iostreams.NewTestIOStreams()
		root := cli.NewRootCommand(streams, mode.FeatureSet{})
		root.SetArgs(append([]string{"bundle", "dev", "config", "render", input}, args...))
		err := root.ExecuteContext(t.Context())
		return stdout.String(), stderr.String(), err
	}

	for _, tc := range []struct {
		name string
		args []string
	}{
		{"stdout", nil},
		{"file without opt-in", []string{"--output-file", output}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, err := run(tc.args...)
			require.ErrorContains(t, err, "use --include-sensitive and --output-file")
			require.NotContains(t, err.Error(), secret)
			require.NotContains(t, stderr, secret)
			require.Empty(t, stdout)
			_, err = os.Stat(output)
			require.ErrorIs(t, err, os.ErrNotExist)
		})
	}

	require.NoError(t, os.WriteFile(output, []byte("preserve"), 0o600))
	stdout, _, err := run("--output-file", output, "--force")
	require.ErrorContains(t, err, "use --include-sensitive and --output-file")
	require.Empty(t, stdout)
	contents, err := os.ReadFile(output)
	require.NoError(t, err)
	require.Equal(t, "preserve", string(contents))

	stdout, stderr, err := run("--include-sensitive", "--output-file", output, "--force")
	require.NoError(t, err)
	require.Empty(t, stdout)
	require.NotContains(t, stderr, secret)
	contents, err = os.ReadFile(output)
	require.NoError(t, err)
	require.Contains(t, string(contents), `"token" = sensitive("`+secret+`")`)
	info, err := os.Stat(output)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}

func TestConfigRenderRejectsInheritedOutput(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "config.uds.hcl")
	require.NoError(t, os.WriteFile(input, []byte("variables = { secret = \"value\" }\n"), 0o600))
	output := filepath.Join(dir, "rendered.hcl")
	for _, args := range [][]string{
		{"bundle", "--output", output, "dev", "config", "render", input},
		{"bundle", "dev", "--output", output, "config", "render", input},
		{"bundle", "dev", "config", "--output", output, "render", input},
		{"bundle", "-o", output, "dev", "config", "render", input, "--output-file", filepath.Join(dir, "other.hcl")},
		{"bundle", "dev", "config", "render", input, "--output", output},
	} {
		streams, _, out, _ := iostreams.NewTestIOStreams()
		root := cli.NewRootCommand(streams, mode.FeatureSet{})
		root.SetArgs(args)
		err := root.Execute()
		require.ErrorContains(t, err, "--output is not supported by config render; use --output-file")
		require.Empty(t, out.String())
		_, err = os.Stat(output)
		require.ErrorIs(t, err, os.ErrNotExist)
	}
}

func TestConfigRenderHelp(t *testing.T) {
	streams, _, out, _ := iostreams.NewTestIOStreams()
	root := cli.NewRootCommand(streams, mode.FeatureSet{})
	root.SetArgs([]string{"bundle", "dev", "config", "render", "--help"})
	require.NoError(t, root.Execute())
	for _, text := range []string{"bundle dev config render", "static HCL", "without merging defaults", "file()", "plaintext secrets", "--include-sensitive", "--output-file"} {
		require.Contains(t, out.String(), text)
	}
}

func TestConfigRenderInvalidOptionDoesNotExposeFileContents(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "config.uds.hcl")
	const secret = "security-regression-secret-78319"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "secret.txt"), []byte(secret), 0o600))
	require.NoError(t, os.WriteFile(input, []byte("options { log_level = file(\"secret.txt\") }\n"), 0o600))

	streams, _, stdout, stderr := iostreams.NewTestIOStreams()
	root := cli.NewRootCommand(streams, mode.FeatureSet{})
	root.SetArgs([]string{"bundle", "dev", "config", "render", input})
	err := root.ExecuteContext(t.Context())
	require.ErrorContains(t, err, "log level")
	require.NotContains(t, err.Error(), secret)
	require.NotContains(t, stderr.String(), secret)
	require.Empty(t, stdout.String())
}
