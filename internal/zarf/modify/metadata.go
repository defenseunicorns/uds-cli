// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package modify

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/zarf-dev/zarf/src/api"
)

const (
	disassembleVersionSuffix       = "disassembled"
	legacyDisassemblyFormatVersion = "v1alpha1"
	disassemblyFormatVersion       = "v1alpha2"
	disassemblyMetadataDir         = ".uds"
	disassemblyMetadataFile        = "disassembly.json"
)

type disassemblyMetadata struct {
	FormatVersion string       `json:"formatVersion"`
	Architecture  string       `json:"architecture"`
	Flavor        string       `json:"flavor"`
	PackageDigest string       `json:"packageDigest"`
	SourceHint    string       `json:"sourceHint"`
	Files         []FileRecord `json:"-"`
}

// Keep path bytes in FileRecord; only the on-disk JSON chooses an encoding.
type disassemblyMetadataJSON struct {
	disassemblyMetadata
	Files []fileRecordJSON `json:"files"`
}

type fileRecordJSON struct {
	FileRecord
	Path      *string `json:"path,omitempty"`
	PathBytes *string `json:"pathBytes,omitempty"`
}

func marshalDisassemblyMetadata(metadata disassemblyMetadata) ([]byte, error) {
	wire := disassemblyMetadataJSON{disassemblyMetadata: metadata}
	if metadata.Files != nil {
		wire.Files = make([]fileRecordJSON, 0, len(metadata.Files))
		for _, record := range metadata.Files {
			entry := fileRecordJSON{FileRecord: record}
			if utf8.ValidString(record.Path) {
				entry.Path = new(record.Path)
			} else {
				entry.PathBytes = new(base64.StdEncoding.EncodeToString([]byte(record.Path)))
			}
			wire.Files = append(wire.Files, entry)
		}
	}
	return json.MarshalIndent(wire, "", "  ")
}

func normalizeMetadata(metadata *api.PackageMetadata) {
	if metadata.Version == "" {
		metadata.Version = disassembleVersionSuffix
	} else if !strings.HasSuffix(metadata.Version, disassembleVersionSuffix) {
		metadata.Version += "-" + disassembleVersionSuffix
	}
}

func readDisassemblyMetadata(root *os.Root) (disassemblyMetadata, error) {
	contents, err := root.ReadFile(filepath.Join(disassemblyMetadataDir, disassemblyMetadataFile))
	if err != nil {
		return disassemblyMetadata{}, fmt.Errorf("reading disassembly metadata: %w; use a source directory produced by disassembly with its original .uds directory", err)
	}
	if !utf8.Valid(contents) {
		return disassemblyMetadata{}, errors.New("decoding disassembly metadata: expected UTF-8 JSON; restore the original .uds/disassembly.json")
	}

	decoder := json.NewDecoder(bytes.NewReader(contents))
	decoder.DisallowUnknownFields()
	var wire disassemblyMetadataJSON
	if err := decoder.Decode(&wire); err != nil {
		return disassemblyMetadata{}, fmt.Errorf("decoding disassembly metadata: %w; restore the original .uds/disassembly.json", err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return disassemblyMetadata{}, errors.New("decoding disassembly metadata: unexpected trailing content; restore the original .uds/disassembly.json")
	}
	metadata := wire.disassemblyMetadata
	switch metadata.FormatVersion {
	case legacyDisassemblyFormatVersion, disassemblyFormatVersion:
	default:
		return disassemblyMetadata{}, fmt.Errorf("unsupported disassembly metadata format version %q; use a matching CLI version", metadata.FormatVersion)
	}
	if strings.TrimSpace(metadata.Architecture) == "" {
		return disassemblyMetadata{}, errors.New("disassembly metadata architecture is required")
	}
	if wire.Files != nil {
		metadata.Files = make([]FileRecord, 0, len(wire.Files))
		for i, entry := range wire.Files {
			name, err := entry.decodePath()
			if err != nil {
				return disassemblyMetadata{}, fmt.Errorf("decoding inventory path at entry %d: %w; restore the original .uds/disassembly.json", i+1, err)
			}
			entry.FileRecord.Path = name
			metadata.Files = append(metadata.Files, entry.FileRecord)
		}
	}
	return metadata, nil
}

func (e fileRecordJSON) decodePath() (string, error) {
	if (e.Path == nil) == (e.PathBytes == nil) {
		return "", errors.New("expected exactly one of path or pathBytes")
	}
	if e.Path != nil {
		return *e.Path, nil
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(*e.PathBytes)
	if err != nil {
		return "", fmt.Errorf("invalid base64 pathBytes: %w", err)
	}
	if utf8.Valid(raw) {
		return "", errors.New("use path instead of pathBytes for valid UTF-8 filenames")
	}
	return string(raw), nil
}

func validateOutputDir(outputDir string) error {
	info, err := os.Stat(outputDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("checking output directory: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("output path is not a directory: %s", outputDir)
	}
	entries, err := os.ReadDir(outputDir)
	if err != nil {
		return fmt.Errorf("reading output directory: %w", err)
	}
	if len(entries) > 0 {
		return fmt.Errorf("output directory must be empty: %s", outputDir)
	}
	return nil
}
