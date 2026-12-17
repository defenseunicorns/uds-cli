// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/defenseunicorns/uds-cli/internal/artifact"
	bundleinternal "github.com/defenseunicorns/uds-cli/internal/bundle"
	"github.com/defenseunicorns/uds-cli/internal/logger"
	"github.com/defenseunicorns/uds-cli/internal/redact"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
)

// CreateOptions holds configuration for the top-level bundle create operation.
type CreateOptions struct {
	Config  *UDSBundleConfig
	Streams iostreams.IOStreams
	Signing SigningOptions
}

// CreateResult represents the output of a bundle create operation.
type CreateResult struct {
	BundleName string `json:"bundleName" yaml:"bundleName" text:"Bundle Name"`
	OutputPath string `json:"outputPath" yaml:"outputPath" text:"Output Path"`
}

// Create creates a UDS bundle tar.zst from the given bundle definition file.
// It parses and validates the bundle, ingests all packages, and writes the
// resulting archive next to the bundle file.
func Create(ctx context.Context, bundleFile string, opts CreateOptions) (*CreateResult, error) {
	ctx, scope := redact.Bind(ctx, &opts.Streams)
	if err := opts.Validate(); err != nil {
		return nil, scope.Error(err)
	}
	if bundleFile == "" {
		return nil, scope.Errorf("bundle file is required: %w", ErrBundleFileRequired)
	}

	s := logger.Bind(opts.Streams, opts.Config.Options.LogLevel)

	s.Info("reading bundle definition", "source", bundleFile)
	s.Debug("parsing bundle file", "path", bundleFile)
	b, bundleHCL, err := parseAndMaterializeBundleFile(ctx, opts.Config.Options.Architecture, s, bundleFile)
	if err != nil {
		return nil, scope.Errorf("%w from %q: %w", ErrCreateBundle, bundleFile, err)
	}
	s.Debug("bundle parsed", "name", b.Metadata.Name, "packages", len(b.Packages))

	if err := artifact.ValidateBundleForCreate(b); err != nil {
		return nil, scope.Errorf("%w from %q: %w", ErrCreateBundle, bundleFile, err)
	}
	s.Debug("bundle validated")
	s.Info("building bundle artifact", "name", b.Metadata.Name, "packages", len(b.Packages))

	srcDir := filepath.Dir(bundleFile)
	var defaultsHCL []byte
	defaultsPath := filepath.Join(srcDir, bundleDefaultsFileName)
	if _, err := os.Stat(defaultsPath); err == nil {
		defaultsHCL, err = bundleinternal.MaterializeDefaultsFile(ctx, defaultsPath)
		if err != nil {
			return nil, scope.Errorf("%w: materializing defaults HCL: %w", ErrCreateBundle, err)
		}
	} else if !os.IsNotExist(err) {
		return nil, scope.Errorf("%w: accessing defaults HCL: %w", ErrCreateBundle, err)
	}

	var valuesSchema []byte
	if b.Metadata.Values.Schema != "" {
		valuesSchema, err = bundleinternal.ReadValuesSchemaFile(srcDir)
		if err != nil {
			return nil, scope.Errorf("%w: accessing values schema: %w", ErrCreateBundle, err)
		}
		if _, err := bundleinternal.ParseValuesSchema(valuesSchema); err != nil {
			return nil, scope.Errorf("%w: %w: %w", ErrCreateBundle, ErrInvalidConfig, err)
		}
	}

	result, err := artifact.Create(ctx, artifact.CreateOptions{
		Config:       toInternalConfig(opts.Config),
		Bundle:       b,
		BundleHCL:    bundleHCL,
		DefaultsHCL:  defaultsHCL,
		ValuesSchema: valuesSchema,
		BundleDir:    srcDir,
		Streams:      s,
	})
	if err != nil {
		return nil, scope.Errorf("%w from %q: %w", ErrCreateBundle, bundleFile, err)
	}
	if opts.Signing.Mode == "" || opts.Signing.Mode == SigningModeUnsigned {
		s.Warn("bundle is unsigned; its integrity and origin are not established")
	} else if err := Sign(ctx, SignOptions{Source: result.OutputPath, Signing: opts.Signing, Config: opts.Config, TmpDir: opts.Config.Options.TmpDir, Streams: s}); err != nil {
		if removeErr := os.Remove(result.OutputPath); removeErr != nil && !os.IsNotExist(removeErr) {
			return nil, scope.Errorf("%w: signing created bundle and removing unsigned output: %w", ErrCreateBundle, errors.Join(err, removeErr))
		}
		return nil, scope.Errorf("%w: signing created bundle: %w", ErrCreateBundle, err)
	}
	return &CreateResult{BundleName: b.Metadata.Name, OutputPath: result.OutputPath}, nil
}
