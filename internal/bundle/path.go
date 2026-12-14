// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"os"
	"path/filepath"
)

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

// sourceDir returns the directory the OS resolves for path. Unlike
// filepath.Dir, it does not collapse ".." lexically, so "link/../x.hcl" with
// link being a symlink resolves beside the file that is actually opened.
func sourceDir(path string) string {
	dir := path[:len(path)-len(filepath.Base(path))]
	if dir == "" {
		return "."
	}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		return resolved
	}
	return filepath.Dir(path)
}
