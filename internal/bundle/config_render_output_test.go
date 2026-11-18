// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPublishRenderedConfigLinkFailure(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input")
	output := filepath.Join(dir, "output")
	require.NoError(t, os.WriteFile(input, []byte("input"), 0o600))
	warning, err := publishRenderedConfig(input, output, []byte("rendered"), false,
		func(stage, _ string) error {
			info, err := os.Stat(stage)
			require.NoError(t, err)
			require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
			return errors.ErrUnsupported
		}, os.Remove)
	require.ErrorIs(t, err, errors.ErrUnsupported)
	require.NoError(t, warning)
	require.NoFileExists(t, output)
	matches, err := filepath.Glob(filepath.Join(dir, ".uds-config-render-*"))
	require.NoError(t, err)
	require.Empty(t, matches)
}

func TestPublishRenderedConfigCleanupWarning(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input")
	output := filepath.Join(dir, "output")
	require.NoError(t, os.WriteFile(input, []byte("input"), 0o600))
	cleanupErr := errors.New("cleanup failed")
	warning, err := publishRenderedConfig(input, output, []byte("rendered"), false, os.Link,
		func(string) error { return cleanupErr })
	require.NoError(t, err)
	require.ErrorIs(t, warning, cleanupErr)
	require.ErrorContains(t, warning, "published")
	contents, err := os.ReadFile(output)
	require.NoError(t, err)
	require.Equal(t, "rendered", string(contents))
}

func TestPublishRenderedConfigStagesInResolvedParent(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input")
	parent := filepath.Join(dir, "actual")
	nested := filepath.Join(parent, "nested")
	link := filepath.Join(dir, "link")
	require.NoError(t, os.WriteFile(input, []byte("input"), 0o600))
	require.NoError(t, os.MkdirAll(nested, 0o700))
	require.NoError(t, os.Symlink(nested, link))

	// Join would remove the ".." before the filesystem resolves the symlink.
	sep := string(os.PathSeparator)
	output := link + sep + ".." + sep + "rendered.hcl"
	resolvedParent, err := filepath.EvalSymlinks(parent)
	require.NoError(t, err)
	warning, err := publishRenderedConfig(input, output, []byte("rendered"), false,
		func(stage, destination string) error {
			require.Equal(t, resolvedParent, filepath.Dir(stage))
			require.Equal(t, filepath.Join(resolvedParent, "rendered.hcl"), destination)
			return os.Link(stage, destination)
		}, os.Remove)
	require.NoError(t, err)
	require.NoError(t, warning)
	contents, err := os.ReadFile(filepath.Join(parent, "rendered.hcl"))
	require.NoError(t, err)
	require.Equal(t, "rendered", string(contents))
	require.NoFileExists(t, filepath.Join(dir, "rendered.hcl"))
}

func TestPublishRenderedConfigRejectsAliases(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "input")
	require.NoError(t, os.WriteFile(input, []byte("input"), 0o600))
	hardlink := filepath.Join(dir, "hardlink")
	symlink := filepath.Join(dir, "symlink")
	require.NoError(t, os.Link(input, hardlink))
	require.NoError(t, os.Symlink(input, symlink))
	for _, pair := range [][2]string{{input, input}, {input, hardlink}, {input, symlink}, {symlink, input}} {
		warning, err := PublishRenderedConfig(pair[0], pair[1], []byte("rendered"), true)
		require.Error(t, err)
		require.NoError(t, warning)
		contents, err := os.ReadFile(input)
		require.NoError(t, err)
		require.Equal(t, "input", string(contents))
	}
}
