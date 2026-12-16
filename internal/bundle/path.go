// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ResolveValuesFilePath joins relative values paths to the bundle directory.
// Absolute paths are used as supplied.
func ResolveValuesFilePath(bundleDir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(bundleDir, path)
}

// ResolveBundlePath resolves a user-provided bundle reference to the path of
// the bundle.uds.hcl file. If ref is a directory, the bundle file inside it is
// returned; otherwise ref is returned as-is.
//
// Assumes the path has already been validated with ValidateBundlePath.
func ResolveBundlePath(ref string) string {
	info, err := os.Stat(ref)
	if err != nil {
		return ref
	}
	if info.IsDir() {
		return filepath.Join(ref, BundleFileName)
	}
	return ref
}

func resolveConfigPath(path string) (string, error) {
	rawDir, name := filepath.Split(path)
	if name == "" || !strings.Contains(filepath.ToSlash(rawDir), "/../") {
		return path, nil
	}
	// Check traversal permissions on the original path before resolving its directory.
	_, err := os.Stat(path)
	if err == nil {
		rawDir, err = filepath.EvalSymlinks(rawDir)
	}
	if err != nil {
		var pathErr *os.PathError
		if errors.As(err, &pathErr) {
			err = pathErr.Err
		}
		return "", &os.PathError{Op: "open", Path: path, Err: err}
	}
	return filepath.Join(rawDir, name), nil
}
