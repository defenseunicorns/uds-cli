// Copyright 2024-2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

// Package sources contains Zarf packager sources
package sources

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/defenseunicorns/pkg/oci"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/bundler/fetcher"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/cache"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/config"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/types"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/utils"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/utils/boci"
	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/api"
	zarfoci "github.com/zarf-dev/zarf/src/pkg/oci"
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/signing"
	"github.com/zarf-dev/zarf/src/pkg/zoci"
	"oras.land/oras-go/v2/content/file"
)

// RemoteBundle is a package source for remote bundles that implements Zarf's packager.PackageSource
type RemoteBundle struct {
	Pkg                     types.Package
	PkgManifestDigest       digest.Digest
	TmpDir                  string
	VerifyBlobOptions       *signing.VerifyBlobOptions
	Remote                  *zarfoci.OrasRemote
	nsOverrides             NamespaceOverrideMap
	bundleCfg               types.BundleConfig
	SkipSignatureValidation bool
}

// openOverrideRepoForResume opens the resolved package digest in its own repository, not the bundle's.
func (r *RemoteBundle) openOverrideRepoForResume(ctx context.Context) (*zoci.Remote, error) {
	if _, overridden := r.bundleCfg.DevDeployOpts.Ref[r.Pkg.Name]; !config.Dev || !r.bundleCfg.DeployOpts.Resume || !overridden {
		return nil, nil
	}
	platform := ocispec.Platform{Architecture: config.GetArch(), OS: oci.MultiOS}
	return fetcher.NewZarfOCIRemote(ctx, r.Pkg.Repository+"@"+r.PkgManifestDigest.String(), platform)
}

// LoadPackage loads a Zarf package from a remote bundle
func (r *RemoteBundle) LoadPackage(ctx context.Context, filter filters.ComponentFilterStrategy) (*layout.PackageLayout, []string, error) {
	packageRemote, err := r.openOverrideRepoForResume(ctx)
	if err != nil {
		return nil, nil, err
	}
	if packageRemote != nil {
		root, err := packageRemote.FetchRoot(ctx)
		if err != nil {
			return nil, nil, err
		}
		if _, err := packageRemote.PullPackage(ctx, r.TmpDir, config.CommonOptions.OCIConcurrency, root.Layers...); err != nil {
			return nil, nil, err
		}
	} else if config.Dev {
		if _, ok := r.bundleCfg.DevDeployOpts.Ref[r.Pkg.Name]; ok {
			// create new oras remote for package
			platform := ocispec.Platform{
				Architecture: config.GetArch(),
				OS:           oci.MultiOS,
			}
			// get remote client
			repoUrl := fmt.Sprintf("%s:%s", r.Pkg.Repository, r.Pkg.Ref)
			remote, _ := fetcher.NewZarfOCIRemote(ctx, repoUrl, platform)
			_, err = remote.PullPackage(ctx, r.TmpDir, config.CommonOptions.OCIConcurrency)
		} else {
			_, err = r.downloadPkgFromRemoteBundle()
		}
	} else {
		_, err = r.downloadPkgFromRemoteBundle()
	}

	if err != nil {
		return nil, nil, err
	}

	pkg, err := utils.ReadPackageYAML(filepath.Join(r.TmpDir, layout.ZarfYAML))
	if err != nil {
		return nil, nil, err
	}

	// if in dev mode and package is a zarf init config, return an empty package
	if config.Dev && pkg.Kind == api.ZarfInitConfig {
		return nil, nil, nil
	}

	// filter pkg components and determine if its a partial pkg
	filteredComps, isPartialPkg, err := handleFilter(pkg, filter)
	if err != nil {
		return nil, nil, err
	}
	pkg.Components = filteredComps

	layoutOpts := layout.PackageLayoutOptions{
		VerifyBlobOptions:    r.VerifyBlobOptions,
		VerificationStrategy: utils.GetPackageVerificationStrategy(r.SkipSignatureValidation),
		IsPartial:            isPartialPkg,
		Filter:               filter,
	}

	pkgLayout, err := loadPackageFromDir(ctx, r.TmpDir, layoutOpts, r.PkgManifestDigest)
	if err != nil {
		return nil, nil, err
	}

	addNamespaceOverrides(pkgLayout, r.nsOverrides)

	// ensure we're using the correct package name as specified by the bundle
	pkgLayout.SetName(r.Pkg.Name)
	return pkgLayout, nil, err
}

// LoadPackageMetadata loads a Zarf package's metadata from a remote bundle
func (r *RemoteBundle) LoadPackageMetadata(ctx context.Context, _ bool, _ bool) (api.Package, []string, error) {
	remote := r.Remote
	packageRemote, err := r.openOverrideRepoForResume(ctx)
	if err != nil {
		return api.Package{}, nil, err
	}
	if packageRemote != nil {
		remote = packageRemote.OrasRemote
	}
	pkgManifest, err := remote.FetchRoot(ctx)
	if err != nil {
		return api.Package{}, nil, err
	}
	if packageRemote == nil {
		pkgManifestDesc := pkgManifest.Locate(r.PkgManifestDigest.Encoded())
		if oci.IsEmptyDescriptor(pkgManifestDesc) {
			return api.Package{}, nil, fmt.Errorf("zarf package %s with manifest digest %s not found", r.Pkg.Name, r.PkgManifestDigest)
		}
		pkgManifest, err = remote.FetchManifest(ctx, pkgManifestDesc)
		if err != nil {
			return api.Package{}, nil, err
		}
	}

	var zarfYAMLDesc ocispec.Descriptor
	for _, layer := range pkgManifest.Layers {
		if layer.Annotations[ocispec.AnnotationTitle] == config.ZarfYAML {
			zarfYAMLDesc = layer
			break
		}
	}
	pkgBytes, err := remote.FetchLayer(ctx, zarfYAMLDesc)
	if err != nil {
		return api.Package{}, nil, err
	}
	if err = os.WriteFile(filepath.Join(r.TmpDir, layout.ZarfYAML), pkgBytes, 0600); err != nil {
		return api.Package{}, nil, err
	}

	pkg, err := utils.ReadPackageYAMLBytes(pkgBytes)
	if err != nil {
		return api.Package{}, nil, err
	}

	// grab checksums.txt so we can validate pkg integrity
	for _, layer := range pkgManifest.Layers {
		if layer.Annotations[ocispec.AnnotationTitle] == config.ChecksumsTxt {
			checksumBytes, err := remote.FetchLayer(ctx, layer)
			if err != nil {
				return api.Package{}, nil, err
			}
			err = os.WriteFile(filepath.Join(r.TmpDir, layout.Checksums), checksumBytes, 0600)
			if err != nil {
				return api.Package{}, nil, err
			}
			break
		}
	}

	// grab signature(s) if present (key-based: zarf.yaml.sig, keyless: zarf.bundle.sig)
	for _, layer := range pkgManifest.Layers {
		switch layer.Annotations[ocispec.AnnotationTitle] {
		case config.LegacySignature:
			signatureBytes, err := remote.FetchLayer(ctx, layer)
			if err != nil {
				return api.Package{}, nil, err
			}
			if err = os.WriteFile(filepath.Join(r.TmpDir, config.LegacySignature), signatureBytes, 0600); err != nil {
				return api.Package{}, nil, err
			}
		case layout.Bundle:
			bundleSigBytes, err := remote.FetchLayer(ctx, layer)
			if err != nil {
				return api.Package{}, nil, err
			}
			if err = os.WriteFile(filepath.Join(r.TmpDir, layout.Bundle), bundleSigBytes, 0600); err != nil {
				return api.Package{}, nil, err
			}
		}
	}

	// ensure we're using the correct package name as specified by the bundle
	pkg.Metadata.Name = r.Pkg.Name
	return pkg, nil, err
}

// downloadPkgFromRemoteBundle downloads a Zarf package from a remote bundle
func (r *RemoteBundle) downloadPkgFromRemoteBundle() ([]ocispec.Descriptor, error) {
	ctx := context.TODO()
	rootManifest, err := r.Remote.FetchRoot(ctx)
	if err != nil {
		return nil, err
	}

	pkgManifestDesc := rootManifest.Locate(r.PkgManifestDigest.Encoded())
	if oci.IsEmptyDescriptor(pkgManifestDesc) {
		return nil, fmt.Errorf("package %s does not exist in this bundle", r.PkgManifestDigest)
	}
	// hack Zarf media type so that FetchManifest works
	pkgManifestDesc.MediaType = layout.ZarfLayerMediaTypeBlob
	pkgManifest, err := r.Remote.FetchManifest(ctx, pkgManifestDesc)
	if err != nil || pkgManifest == nil {
		return nil, err
	}

	estimatedBytes := int64(0)
	layersToPull := []ocispec.Descriptor{pkgManifestDesc}
	layersInBundle := []ocispec.Descriptor{pkgManifestDesc}

	// get pkg layers that we want to pull
	pkgLayers, _, err := boci.FindBundledPkgLayers(ctx, r.Pkg, rootManifest, r.Remote)
	if err != nil {
		return nil, err
	}

	// todo: we seem to need to specifically pull the layers from the pkgManifest here, but not in the
	// other location that FindBundledPkgLayers is called. Why is that?
	// I believe it's bc here we are going to iterate through those layers and fill out a layout with
	// the annotations from each desc (only pkgManifest layers contain the necessary annotations)

	// correlate descs in pkg root manifest with the pkg layers to pull
	for _, manifestLayer := range pkgManifest.Layers {
		for _, pkgLayer := range pkgLayers {
			if pkgLayer.Digest.Encoded() == manifestLayer.Digest.Encoded() {
				layersInBundle = append(layersInBundle, manifestLayer)
				digest := manifestLayer.Digest.Encoded()

				// if it's an image layer and is in the cache, use it
				if strings.Contains(manifestLayer.Annotations[ocispec.AnnotationTitle], config.BlobsDir) && cache.Exists(digest) {
					dst := filepath.Join(r.TmpDir, "images", config.BlobsDir)
					err = cache.Use(digest, dst)
					if err != nil {
						return nil, err
					}
				} else {
					// not in cache, so pull
					layersToPull = append(layersToPull, manifestLayer)
					estimatedBytes += manifestLayer.Size
				}
				break // if layer is found, break out of inner loop
			}
		}
	}

	// create local file target for pkg layers
	target, err := file.New(r.TmpDir)
	if err != nil {
		return nil, err
	}
	defer target.Close()
	_, err = boci.CopyLayers(layersToPull, estimatedBytes, r.TmpDir, r.Remote.Repo(), target, r.Pkg.Name)
	if err != nil {
		return nil, err
	}

	return layersInBundle, nil
}
