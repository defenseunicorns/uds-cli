// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// PublishRenderedConfig stages owner-only output before publishing it. Without
// force, the destination must not exist and the filesystem must support links.
// A cleanup warning means the output was published but the staged name remains.
func PublishRenderedConfig(input, output string, content []byte, force bool) (cleanupWarning, err error) {
	return publishRenderedConfig(input, output, content, force, os.Link, os.Remove)
}

func publishRenderedConfig(input, output string, content []byte, force bool, link func(string, string) error, remove func(string) error) (cleanupWarning, err error) {
	// Split without cleaning so a ".." after a symlink is resolved by the
	// filesystem, not removed before we find the actual parent.
	parent, name := filepath.Split(output)
	if name == "" {
		return nil, fmt.Errorf("output %q must name a file", output)
	}
	if parent == "" {
		parent = "."
	}
	parent, err = filepath.EvalSymlinks(parent)
	if err != nil {
		return nil, fmt.Errorf("resolve output directory: %w", err)
	}
	output = filepath.Join(parent, name)
	if err := checkRenderDestination(input, output, force); err != nil {
		return nil, err
	}
	tmp, err := os.CreateTemp(parent, ".uds-config-render-*")
	if err != nil {
		return nil, fmt.Errorf("create temporary output: %w", err)
	}
	removeStage := true
	defer func() {
		if !removeStage {
			return
		}
		if cleanupErr := remove(tmp.Name()); cleanupErr != nil && !errors.Is(cleanupErr, os.ErrNotExist) {
			if err == nil {
				cleanupWarning = fmt.Errorf("published %q but could not remove temporary output %q: %w", output, tmp.Name(), cleanupErr)
			} else {
				err = errors.Join(err, fmt.Errorf("remove temporary output %q: %w", tmp.Name(), cleanupErr))
			}
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("set temporary output permissions: %w", err)
	}
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("write temporary output: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("close temporary output: %w", err)
	}
	if force {
		// Recheck before rename. Force still requires a directory that other
		// processes cannot modify between this check and replacement.
		if err := checkRenderDestination(input, output, true); err != nil {
			return nil, err
		}
		if err := os.Rename(tmp.Name(), output); err != nil {
			return nil, fmt.Errorf("replace rendered config: %w", err)
		}
		removeStage = false
	} else if err := link(tmp.Name(), output); err != nil {
		return nil, fmt.Errorf("publish rendered config without replacement: %w", err)
	}
	return nil, nil
}

func checkRenderDestination(input, output string, force bool) error {
	inputInfo, err := os.Stat(input)
	if err != nil {
		return fmt.Errorf("stat config input: %w", err)
	}
	info, err := os.Lstat(output)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat output: %w", err)
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return fmt.Errorf("output %q is a symbolic link", output)
	case os.SameFile(inputInfo, info):
		return errors.New("output must not be the input file")
	case !info.Mode().IsRegular():
		return fmt.Errorf("output %q is not a regular file", output)
	case !force:
		return fmt.Errorf("output %q already exists; use --force to replace it", output)
	default:
		return nil
	}
}
