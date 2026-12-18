// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package zarf

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	bundleinternal "github.com/defenseunicorns/uds-cli/internal/bundle"
	udsoci "github.com/defenseunicorns/uds-cli/internal/oci"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/api"
	zarfoci "github.com/zarf-dev/zarf/src/pkg/oci" //nolint:staticcheck // The legacy Zarf layer helpers require this manifest type.
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/zoci" //nolint:staticcheck // Package reads and copies use the ORAS v2 SDK.
	"oras.land/oras-go/v2/content"
)

// PackageSource abstracts local and OCI package retrieval.
type PackageSource interface {
	// LoadPackageSpec reads only the package identity needed for resume.
	LoadPackageSpec(context.Context, filters.ComponentFilterStrategy) (*PackageSpec, error)
	// PullFiltered retrieves a deployable layout using the supplied filter.
	PullFiltered(context.Context, string, layout.PackageLayoutOptions) (*layout.PackageLayout, error)
	// IngestFiltered copies filtered package content into an OCI store.
	IngestFiltered(context.Context, filters.ComponentFilterStrategy, *udsoci.Store) ([]ocispec.Descriptor, error)
	// VerifyAndIngestFiltered verifies the retrieved package before ingestion.
	VerifyAndIngestFiltered(context.Context, string, layout.PackageLayoutOptions, *udsoci.Store) ([]ocispec.Descriptor, error)
}
type localSource struct {
	path      string
	arch      string
	bundleDir string
	tmpDir    string
	streams   iostreams.IOStreams
}
type remoteSource struct {
	ref          string
	arch         string
	opts         bundleinternal.ConfigOptions
	streams      iostreams.IOStreams
	resolvedRoot *ocispec.Descriptor
}
type resolvedLayers struct {
	remote    *zoci.Remote
	rootDesc  ocispec.Descriptor
	layers    []ocispec.Descriptor
	isPartial bool
}
type layerIdentity struct {
	digest string
	title  string
}

// NewPackageSource returns a PackageSource for the given source string.
// OCI references use the Zarf registry client; everything else is treated as a local
// path resolved against bundleDir.
// streams carries the leveled logger used for ingest/pull diagnostics.
func NewPackageSource(source string, opts bundleinternal.ConfigOptions, bundleDir string, streams iostreams.IOStreams) PackageSource {
	if udsoci.IsOCIReference(source) {
		return &remoteSource{
			ref:     udsoci.TrimScheme(source),
			arch:    opts.Architecture,
			opts:    opts,
			streams: streams,
		}
	}
	return &localSource{
		path:      source,
		arch:      opts.Architecture,
		bundleDir: bundleDir,
		tmpDir:    opts.TmpDir,
		streams:   streams,
	}
}

// isZarfPackage checks if the directory is a Zarf package by looking for zarf.yaml
func isZarfPackage(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "zarf.yaml"))
	return err == nil
}

// selectZarfLayers asks Zarf to select the complete package graph for the
// requested components before any package content is copied.
func selectZarfLayers(ctx context.Context, root *ocispec.Manifest, fetcher content.Fetcher, filter filters.ComponentFilterStrategy) ([]ocispec.Descriptor, bool, error) {
	filteredPackage, componentCount, err := filteredPackageDefinition(ctx, root, fetcher, filter)
	if err != nil {
		return nil, false, err
	}
	pkg := filteredPackage
	components := pkg.Components
	selection := zoci.AllLayerSelection()
	selection.RequestedComponents = append([]api.Component{}, components...)
	layers, err := zoci.AssembleLayers(ctx, &zarfoci.Manifest{Manifest: *root}, fetcher, selection)
	if err != nil {
		return nil, false, fmt.Errorf("%w for package %q: %w", ErrAssemblePackageLayers, pkg.Metadata.Name, err)
	}
	return layers, len(components) < componentCount, nil
}

// filteredPackageDefinition reads only zarf.yaml and applies the deployment component filter.
func filteredPackageDefinition(ctx context.Context, root *ocispec.Manifest, fetcher content.Fetcher, filter filters.ComponentFilterStrategy) (api.Package, int, error) {
	pkg, err := zoci.FetchZarfYAML(ctx, &zarfoci.Manifest{Manifest: *root}, fetcher)
	if err != nil {
		return api.Package{}, 0, fmt.Errorf("fetching zarf.yaml: %w: %w", ErrFetchPackageMetadata, err)
	}
	filtered, err := filters.Apply(pkg, filter)
	if err != nil {
		return api.Package{}, 0, fmt.Errorf("%w for package %q: %w", ErrApplyComponentFilter, pkg.Metadata.Name, err)
	}
	return filtered, len(pkg.Components), nil
}

func packageSpecFromDefinition(definition api.Package, digest string) *PackageSpec {
	pkg := definition
	components := make([]string, len(pkg.Components))
	for i, component := range pkg.Components {
		components[i] = component.Name
	}
	return &PackageSpec{Name: pkg.Metadata.Name, Digest: digest, Components: components}
}

// BuildComponentFilter creates a component filter strategy from optional component names.
// When optionalComponents is empty, only Required and Default Zarf components are included.
// When optionalComponents lists component names, those are explicitly included alongside
// Required components. Use the "-name" prefix to explicitly exclude a component.
func BuildComponentFilter(optionalComponents []string) filters.ComponentFilterStrategy {
	return filters.ForDeploy(strings.Join(optionalComponents, ","))
}
