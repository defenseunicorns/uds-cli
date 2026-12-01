// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package modify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/defenseunicorns/pkg/helpers/v2"
	"github.com/opencontainers/go-digest"
)

// BaselineDir is the worktree-relative directory containing original text files.
const BaselineDir = disassemblyMetadataDir + "/baseline"

func captureBaseline(ctx context.Context, sourceDir, architecture, flavor, packageDigest, source string) error {
	root, err := os.OpenRoot(sourceDir)
	if err != nil {
		return fmt.Errorf("opening staged source: %w", err)
	}
	defer root.Close()
	records, err := inventory(ctx, root)
	if err != nil {
		return err
	}
	metadata := disassemblyMetadata{
		FormatVersion: disassemblyFormatVersion,
		Architecture:  architecture, Flavor: flavor,
		PackageDigest: packageDigest, SourceHint: sanitizedSourceHint(source), Files: records,
	}
	if err := validateDisassemblyMetadata(metadata); err != nil {
		return err
	}
	if err := root.MkdirAll(BaselineDir, helpers.ReadWriteExecuteUser); err != nil {
		return fmt.Errorf("creating private baseline: %w", err)
	}
	for _, record := range records {
		if record.Kind != "text" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// Recheck bytes while copying so a changed source cannot publish a
		// baseline that disagrees with its inventory.
		var contents bytes.Buffer
		if err := verifyRecordedText(ctx, root, record, &contents); err != nil {
			return fmt.Errorf("capturing baseline: %w", err)
		}
		name := path.Join(BaselineDir, record.Path)
		if err := root.MkdirAll(path.Dir(name), helpers.ReadWriteExecuteUser); err != nil {
			return fmt.Errorf("creating baseline parent for %q: %w", record.Path, err)
		}
		if err := root.WriteFile(name, contents.Bytes(), helpers.ReadWriteUser); err != nil {
			return fmt.Errorf("writing baseline for %q: %w", record.Path, err)
		}
	}
	contents, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling disassembly metadata: %w", err)
	}
	if err := root.WriteFile(path.Join(disassemblyMetadataDir, disassemblyMetadataFile), append(contents, '\n'), helpers.ReadWriteUser); err != nil {
		return fmt.Errorf("writing disassembly metadata: %w", err)
	}
	return nil
}

func sanitizedSourceHint(source string) string {
	if strings.Contains(source, "://") {
		parsed, err := url.Parse(source)
		if err != nil {
			return ""
		}
		return (&url.URL{Scheme: parsed.Scheme, Host: parsed.Host, Path: "/" + path.Base(parsed.Path)}).String()
	}
	return filepath.Base(source)
}

func validateDisassemblyMetadata(metadata disassemblyMetadata) error {
	if metadata.FormatVersion != disassemblyFormatVersion {
		return fmt.Errorf("disassembly metadata format %q has no diff baseline; disassemble the original package with this CLI in a separate directory", metadata.FormatVersion)
	}
	if err := digest.Digest(metadata.PackageDigest).Validate(); err != nil {
		return fmt.Errorf("invalid source package digest in disassembly metadata: %w", err)
	}
	if metadata.Files == nil {
		return errors.New("disassembly metadata file inventory is required; use the original disassembly metadata")
	}
	seen := make(map[string]bool, len(metadata.Files))
	previous := ""
	for _, record := range metadata.Files {
		if !validInventoryPath(record.Path) || record.Path <= previous {
			return fmt.Errorf("invalid or unsorted inventory path %q in disassembly metadata", record.Path)
		}
		for parent := path.Dir(record.Path); parent != "."; parent = path.Dir(parent) {
			if seen[parent] {
				return fmt.Errorf("inventory file %q is also a parent directory", parent)
			}
		}
		if record.Size < 0 || digest.Digest(record.Digest).Validate() != nil || !strings.HasPrefix(record.Digest, "sha256:") {
			return fmt.Errorf("invalid size or SHA-256 digest for inventory path %q", record.Path)
		}
		switch record.Kind {
		case "text", "binary":
			if record.Target != "" {
				return fmt.Errorf("unexpected link target for inventory path %q", record.Path)
			}
		case "symlink":
			if record.Target == "" || !utf8.ValidString(record.Target) || strings.ContainsRune(record.Target, 0) || record.Size != int64(len(record.Target)) || record.Digest != digest.FromString(record.Target).String() {
				return fmt.Errorf("invalid symbolic link record for inventory path %q", record.Path)
			}
		default:
			return fmt.Errorf("invalid file kind %q for inventory path %q", record.Kind, record.Path)
		}
		seen[record.Path] = true
		previous = record.Path
	}
	return nil
}

// verifyRecordedText checks the recorded file without retaining its contents
// unless the caller supplies a destination for the verified bytes.
func verifyRecordedText(ctx context.Context, root *os.Root, record FileRecord, dst io.Writer) error {
	info, err := root.Lstat(record.Path)
	if err != nil {
		return fmt.Errorf("reading text file %q: %w", record.Path, err)
	}
	if !info.Mode().IsRegular() || info.Size() != record.Size {
		return fmt.Errorf("text file %q does not match its recorded type or size", record.Path)
	}
	file, err := root.Open(record.Path)
	if err != nil {
		return fmt.Errorf("opening text file %q: %w", record.Path, err)
	}
	defer file.Close()
	reader := io.LimitReader(file, record.Size)
	if dst != nil {
		reader = io.TeeReader(reader, dst)
	}
	kind, checksum, size, err := inventoryContents(ctx, reader)
	if err != nil {
		return fmt.Errorf("reading text file %q: %w", record.Path, err)
	}
	// Probe separately so a file growing after Lstat cannot defeat the size
	// check, and the read limit does not need to add one to a persisted int64.
	var extra [1]byte
	n, err := io.ReadFull(file, extra[:])
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("reading text file %q: %w", record.Path, err)
	}
	if n != 0 || size != record.Size || checksum != record.Digest || kind != "text" {
		return fmt.Errorf("text file %q does not match its recorded digest, size, or classification", record.Path)
	}
	return nil
}
