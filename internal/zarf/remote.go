// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package zarf

import (
	"context"
	"fmt"
	"os"

	bundleinternal "github.com/defenseunicorns/uds-cli/internal/bundle"
	udsoci "github.com/defenseunicorns/uds-cli/internal/oci"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/pkg/oci/spec"
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/zoci" //nolint:staticcheck // Package ingestion copies from an ORAS v2 source.
	zociv2 "github.com/zarf-dev/zarf/src/pkg/zoci/v2"
	zarfTypes "github.com/zarf-dev/zarf/src/types"
	"oras.land/oras-go/v2/registry"
)

var _ PackageSource = &remoteSource{}

// LoadPackageSpec resolves only the OCI root manifest and filtered zarf.yaml.
func (s *remoteSource) LoadPackageSpec(ctx context.Context, filter filters.ComponentFilterStrategy) (*PackageSpec, error) {
	remote, err := s.newZociRemote(ctx)
	if err != nil {
		return nil, fmt.Errorf("creating OCI remote for %q: %w: %w", s.ref, ErrCreateOCIRemote, err)
	}
	rootDesc, err := remote.ResolveRoot(ctx)
	if err != nil {
		return nil, fmt.Errorf("resolving root manifest for %q: %w: %w", s.ref, ErrResolveRootManifest, err)
	}
	s.resolvedRoot = &rootDesc
	root, err := remote.FetchManifest(ctx, rootDesc)
	if err != nil {
		return nil, fmt.Errorf("fetching root manifest for %q: %w: %w", s.ref, ErrFetchRootManifest, err)
	}
	definition, _, err := filteredPackageDefinition(ctx, &root.Manifest, remote, filter)
	if err != nil {
		return nil, fmt.Errorf("loading package specification for %q: %w", s.ref, err)
	}
	return packageSpecFromDefinition(definition, rootDesc.Digest.String()), nil
}

func (s *remoteSource) newZociRemote(ctx context.Context) (*zoci.Remote, error) {
	ref, err := s.resolvedReference()
	if err != nil {
		return nil, err
	}
	return s.newZociRemoteForRef(ctx, ref)
}

func (s *remoteSource) resolvedReference() (string, error) {
	if s.resolvedRoot == nil {
		return s.ref, nil
	}
	ref, err := registry.ParseReference(s.ref)
	if err != nil {
		return "", err
	}
	ref.Reference = s.resolvedRoot.Digest.String()
	return ref.String(), nil
}

func (s *remoteSource) newZociRemoteForRef(ctx context.Context, ref string) (*zoci.Remote, error) {
	platform := ocispec.Platform{Architecture: s.arch, OS: zociv2.MultiOS}
	plainHTTP, err := udsoci.ResolvePlainHTTP(ctx, ref, bundleinternal.ConfigOptions{PlainHTTP: s.opts.PlainHTTP, SkipTLSVerify: s.opts.SkipTLSVerify}, nil)
	if err != nil {
		return nil, err
	}
	cachePath, err := udsoci.PrepareBundleCache(s.opts.CacheDir)
	if err != nil {
		return nil, fmt.Errorf("preparing package OCI cache: %w", err)
	}
	// Zarf appends images/ and owns the cached package bytes. An empty path
	// disables caching at this layer rather than selecting Zarf's default cache.
	return zoci.NewRemote(ctx, ref, platform, zoci.RemoteClientOptions{
		CachePath: cachePath,
		RemoteOptions: zarfTypes.RemoteOptions{
			PlainHTTP:             plainHTTP,
			InsecureSkipTLSVerify: s.opts.SkipTLSVerify,
		},
	})
}

func (s *remoteSource) resolveFilteredLayers(ctx context.Context, filter filters.ComponentFilterStrategy) (*resolvedLayers, error) {
	remote, err := s.newZociRemote(ctx)
	if err != nil {
		return nil, fmt.Errorf("creating OCI remote for %q: %w: %w", s.ref, ErrCreateOCIRemote, err)
	}
	var rootDesc ocispec.Descriptor
	if s.resolvedRoot != nil {
		rootDesc = *s.resolvedRoot
	} else {
		rootDesc, err = remote.ResolveRoot(ctx)
		if err != nil {
			return nil, fmt.Errorf("resolving root manifest for %q: %w: %w", s.ref, ErrResolveRootManifest, err)
		}
	}
	s.resolvedRoot = &rootDesc
	remote, err = s.newZociRemote(ctx)
	if err != nil {
		return nil, fmt.Errorf("creating pinned OCI remote for %q: %w: %w", s.ref, ErrCreateOCIRemote, err)
	}
	root, err := remote.FetchManifest(ctx, rootDesc)
	if err != nil {
		return nil, fmt.Errorf("fetching root manifest for %q: %w: %w", s.ref, ErrFetchRootManifest, err)
	}

	layers := root.Layers
	isPartial := false
	if !spec.IsEmptyDescriptor(spec.LocateLayer(&root.Manifest, layout.ZarfYAML)) {
		layers, isPartial, err = selectZarfLayers(ctx, &root.Manifest, remote, filter)
		if err != nil {
			return nil, fmt.Errorf("resolving layers for %q: %w: %w", s.ref, ErrResolvePackageLayers, err)
		}
	}
	s.streams.Debug("resolved package layers", "ref", s.ref, "layers", len(layers), "partial", isPartial)
	return &resolvedLayers{remote: remote, rootDesc: rootDesc, layers: layers, isPartial: isPartial}, nil
}

func (s *remoteSource) concurrency() int {
	if s.opts.Concurrency > 0 {
		return s.opts.Concurrency
	}
	return zociv2.DefaultConcurrency
}

// PullFiltered pulls only the Zarf layers selected for the requested components.
func (s *remoteSource) PullFiltered(ctx context.Context, tmpDir string, loadOptions layout.PackageLayoutOptions) (*layout.PackageLayout, error) {
	pkgLayout, _, digest, err := s.pullFilteredWithSelection(ctx, tmpDir, loadOptions)
	if err == nil {
		pkgLayout.SetRegistryDigest(digest)
	}
	return pkgLayout, err
}

func (s *remoteSource) pullFilteredWithSelection(ctx context.Context, tmpDir string, loadOptions layout.PackageLayoutOptions) (*layout.PackageLayout, []ocispec.Descriptor, string, error) {
	// Zarf captures the logger when constructing the remote and uses it for pull progress.
	ctx = newZarfLoggerContext(ctx, s.streams)
	resolved, err := s.resolveFilteredLayers(ctx, loadOptions.Filter)
	if err != nil {
		return nil, nil, "", err
	}
	if _, err := resolved.remote.PullPackage(ctx, tmpDir, s.concurrency(), resolved.layers...); err != nil {
		return nil, nil, "", fmt.Errorf("pulling package %q: %w: %w", s.ref, ErrPullPackage, err)
	}
	loadOptions.IsPartial = resolved.isPartial
	pkgLayout, err := layout.LoadFromDir(ctx, tmpDir, loadOptions)
	if err != nil {
		return nil, nil, "", fmt.Errorf("loading package layout for %q: %w: %w", s.ref, ErrLoadPackage, err)
	}
	return pkgLayout, resolved.layers, resolved.rootDesc.Digest.String(), nil
}

// VerifyAndIngestFiltered verifies one downloaded layout and copies those exact
// bytes into the bundle's ORAS content store.
func (s *remoteSource) VerifyAndIngestFiltered(ctx context.Context, tmpDir string, loadOptions layout.PackageLayoutOptions, store *udsoci.Store) ([]ocispec.Descriptor, error) {
	pkgLayout, selectedLayers, _, err := s.pullFilteredWithSelection(ctx, tmpDir, loadOptions)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err := pkgLayout.Cleanup(); err != nil {
			s.streams.Warn("failed to remove verified package layout", "path", pkgLayout.DirPath(), "error", err)
		}
	}()
	if err := validatePackageFileChecksums(pkgLayout.Definition()); err != nil {
		return nil, fmt.Errorf("validating package %q for ingestion: %w", s.ref, err)
	}
	desc, err := copySelectedPackage(ctx, pkgLayout, selectedLayers, store)
	if err != nil {
		return nil, fmt.Errorf("ingesting verified package %q: %w: %w", s.ref, ErrIngestPackage, err)
	}
	return []ocispec.Descriptor{desc}, nil
}

// IngestFiltered downloads the selected package once and copies its canonical
// Zarf v0.83 OCI representation into the bundle store.
func (s *remoteSource) IngestFiltered(ctx context.Context, filter filters.ComponentFilterStrategy, store *udsoci.Store) ([]ocispec.Descriptor, error) {
	tmpDir, err := os.MkdirTemp(s.opts.TmpDir, "uds-package-ingest-*")
	if err != nil {
		return nil, fmt.Errorf("creating package ingest workspace: %w: %w", ErrCreatePackageWorkspace, err)
	}
	pkgLayout, selectedLayers, _, err := s.pullFilteredWithSelection(ctx, tmpDir, layout.PackageLayoutOptions{
		Filter:               filter,
		VerificationStrategy: layout.VerifyNever,
	})
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return nil, err
	}
	defer func() {
		if err := pkgLayout.Cleanup(); err != nil {
			s.streams.Warn("failed to remove package layout", "path", pkgLayout.DirPath(), "error", err)
		}
	}()
	if err := validatePackageFileChecksums(pkgLayout.Definition()); err != nil {
		return nil, fmt.Errorf("validating package %q for ingestion: %w", s.ref, err)
	}
	desc, err := copySelectedPackage(ctx, pkgLayout, selectedLayers, store)
	if err != nil {
		return nil, fmt.Errorf("ingesting package %q: %w: %w", s.ref, ErrIngestPackage, err)
	}
	return []ocispec.Descriptor{desc}, nil
}
