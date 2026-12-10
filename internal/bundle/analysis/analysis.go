// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

// Package analysis checks saved Next bundle sources without building or deploying.
package analysis

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/defenseunicorns/uds-cli/internal/bundle"
	"github.com/defenseunicorns/uds-cli/internal/redact"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
)

// Diagnostic describes an error in a saved source file.
type Diagnostic struct {
	Path    string
	Line    int
	Column  int
	Message string
}

// Lint checks one bundle definition, accepting its directory or definition path.
func Lint(ctx context.Context, bundlePath, architecture string) ([]Diagnostic, error) {
	scope := redact.FromContext(ctx)
	if scope == nil {
		ctx, scope = redact.WithScope(ctx)
	}
	if err := ctx.Err(); err != nil {
		return nil, scope.Error(err)
	}
	filename, err := definitionPath(bundlePath)
	if err != nil {
		return nil, scope.Error(err)
	}
	var diagnostics []Diagnostic

	bundleDir := filepath.Dir(filename)
	defaultsPath := filepath.Join(bundleDir, bundle.BundleDefaultsFileName)
	defaults, err := loadDocument(defaultsPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// Adjacent defaults are optional.
	case err != nil:
		diagnostics = append(diagnostics, Diagnostic{Path: defaultsPath, Message: "cannot read defaults file"})
	default:
		if _, _, err := bundle.ParseDefaultsFileContent(ctx, defaults.path, defaults.text); err != nil {
			diagnostics = append(diagnostics, defaults.diagnostics(err, "invalid defaults variables")...)
		}
	}

	definition, err := loadDocument(filename)
	if err != nil {
		return nil, scope.Error(fmt.Errorf("read bundle definition: %w", err))
	}
	if parsed, err := bundle.NewHCLParser(architecture, iostreams.IOStreams{}).ParseBundleContent(ctx, definition.text, definition.path, bundleDir); err != nil {
		diagnostics = append(diagnostics, definition.diagnostics(err, "cannot evaluate bundle definition")...)
	} else {
		diagnostics = append(diagnostics, definition.validationDiagnostics(parsed.Validate())...)
		if _, err := bundle.BuildDependencyGraph(ctx, iostreams.IOStreams{}, parsed); errors.Is(err, bundle.ErrDependencyCycle) {
			// Unknown references are already reported by domain validation.
			diagnostics = append(diagnostics, Diagnostic{Path: definition.path, Message: "package dependencies contain a cycle"})
		}
		for _, pkg := range parsed.Packages {
			for _, valuesPath := range pkg.ValuesFiles {
				if err := ctx.Err(); err != nil {
					return nil, scope.Error(err)
				}
				resolvedPath := bundle.ResolveValuesFilePath(bundleDir, valuesPath)
				if scope.Replace(valuesPath) != valuesPath {
					scope.Add(resolvedPath)
				}
				values, err := loadDocument(resolvedPath)
				if err != nil {
					diagnostics = append(diagnostics, Diagnostic{
						Path:    definition.path,
						Message: fmt.Sprintf("package %q: cannot read referenced values file %q", pkg.Name, valuesPath),
					})
					continue
				}
				if diagnostic := values.templateSyntaxDiagnostic(); diagnostic != nil {
					diagnostic.Message = fmt.Sprintf("package %q: %s", pkg.Name, diagnostic.Message)
					diagnostics = append(diagnostics, *diagnostic)
				}
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, scope.Error(err)
	}

	for i := range diagnostics {
		diagnostics[i].Path = scope.Replace(diagnostics[i].Path)
		diagnostics[i].Message = scope.Replace(diagnostics[i].Message)
	}
	slices.SortFunc(diagnostics, func(a, b Diagnostic) int {
		return cmp.Or(
			cmp.Compare(a.Path, b.Path),
			cmp.Compare(a.Line, b.Line),
			cmp.Compare(a.Column, b.Column),
			cmp.Compare(a.Message, b.Message),
		)
	})
	diagnostics = slices.Compact(diagnostics) // possible for duplicate errors when options are duplicated like optional_components

	return diagnostics, nil
}

func definitionPath(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("bundle path must not be empty: %w", ErrInvalidInput)
	}
	// Validate the supplied source before using the same selection and
	// normalization that source deployment uses.
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("access bundle path: %w", err)
	}
	if !info.IsDir() && filepath.Base(path) != bundle.BundleFileName {
		return "", fmt.Errorf("expected %s: %w", bundle.BundleFileName, ErrInvalidInput)
	}
	return bundle.ResolveBundlePath(path), nil
}
