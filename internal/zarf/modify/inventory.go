// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package modify

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/opencontainers/go-digest"
	"golang.org/x/text/encoding"
	"golang.org/x/text/transform"
)

// FileRecord identifies one source file or symbolic link. A link's size and
// digest describe its target string.
type FileRecord struct {
	Path   string `json:"-"`
	Size   int64  `json:"size"`
	Kind   string `json:"kind"`
	Digest string `json:"digest"`
	Target string `json:"target,omitempty"`
}

func inventory(ctx context.Context, root *os.Root) ([]FileRecord, error) {
	records := make([]FileRecord, 0)
	var walk func(string) error
	walk = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := readInventoryDir(root, dir)
		if err != nil {
			return fmt.Errorf("reading source directory %q: %w", dir, err)
		}
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := path.Join(dir, entry.Name())
			if excludedPath(name) {
				continue
			}
			if !validInventoryPath(name) {
				return fmt.Errorf("source path %q cannot be recorded; use a relative path without backslashes", name)
			}
			if entry.IsDir() {
				if err := walk(name); err != nil {
					return err
				}
				continue
			}
			record, err := inventoryEntry(ctx, root, name, entry)
			if err != nil {
				return fmt.Errorf("inventorying %q: %w", name, err)
			}
			records = append(records, record)
		}
		return nil
	}
	if err := walk("."); err != nil {
		return nil, fmt.Errorf("inventorying source tree: %w", err)
	}
	slices.SortFunc(records, func(a, b FileRecord) int { return strings.Compare(a.Path, b.Path) })
	return records, nil
}

// Unlike root.FS(), rooted file methods accept raw filename bytes on Unix.
func readInventoryDir(root *os.Root, name string) ([]fs.DirEntry, error) {
	dir, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.ReadDir(-1)
}

func inventoryEntry(ctx context.Context, root *os.Root, name string, entry fs.DirEntry) (FileRecord, error) {
	info, err := entry.Info()
	if err != nil {
		return FileRecord{}, err
	}
	record := FileRecord{Path: name}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		record.Kind = "symlink"
		record.Target, err = root.Readlink(name)
		if err == nil && !utf8.ValidString(record.Target) {
			err = fmt.Errorf("symbolic link target is not valid UTF-8; use a UTF-8 target so its identity can be recorded")
		}
		record.Size = int64(len(record.Target))
		record.Digest = digest.FromString(record.Target).String()
	case info.Mode().IsRegular():
		record.Kind, record.Digest, record.Size, err = inventoryFile(ctx, root, name)
	default:
		err = fmt.Errorf("unsupported file type %s", info.Mode().Type())
	}
	return record, err
}

func excludedPath(name string) bool {
	if name == disassemblyMetadataDir || strings.HasPrefix(name, disassemblyMetadataDir+"/") {
		return true
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == ".git" {
			return true
		}
	}
	return false
}

func inventoryFile(ctx context.Context, root *os.Root, name string) (kind, checksum string, size int64, err error) {
	file, err := root.Open(name)
	if err != nil {
		return "", "", 0, err
	}
	defer file.Close()
	return inventoryContents(ctx, file)
}

func inventoryContents(ctx context.Context, file io.Reader) (kind, checksum string, size int64, err error) {
	hash := sha256.New()
	var classifier textClassifier
	buffer := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return "", "", 0, err
		}
		n, readErr := file.Read(buffer)
		if _, err := hash.Write(buffer[:n]); err != nil {
			return "", "", 0, err
		}
		classifier.add(buffer[:n])
		size += int64(n)
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", "", 0, readErr
		}
	}
	kind = "text"
	if classifier.binary || len(classifier.tail) > 0 {
		kind = "binary"
	}
	return kind, digest.NewDigest(digest.SHA256, hash).String(), size, nil
}

// Text is valid UTF-8 without NUL bytes, over the entire file. A partial rune
// survives chunk boundaries; binary content is hashed without retaining it.
type textClassifier struct {
	tail   []byte
	binary bool
}

func (c *textClassifier) add(p []byte) {
	if c.binary {
		return
	}
	data := p
	if len(c.tail) > 0 {
		data = append(c.tail, p...)
	}
	_, end, err := encoding.UTF8Validator.Transform(data, data, false)
	c.binary = bytes.IndexByte(data, 0) >= 0 || err != nil && !errors.Is(err, transform.ErrShortSrc)
	if c.binary {
		return
	}
	c.tail = bytes.Clone(data[end:])
}

func validInventoryPath(name string) bool {
	// Keep the relative-component rules of fs.ValidPath without its UTF-8 check.
	if name == "" || strings.ContainsAny(name, "\\\x00") || excludedPath(name) {
		return false
	}
	for part := range strings.SplitSeq(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}
