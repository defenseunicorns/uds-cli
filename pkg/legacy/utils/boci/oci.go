// Copyright 2024-2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

// Package boci (bundle OCI) provides OCI utility functions for bundles
package boci

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/defenseunicorns/pkg/helpers/v2"
	"github.com/defenseunicorns/pkg/oci"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/config"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/message"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/types"
	"github.com/defenseunicorns/uds-cli/pkg/legacy/utils"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/v1alpha1"    //nolint:staticcheck // Legacy OCI handling supports the v1alpha1 resource layout.
	zarfoci "github.com/zarf-dev/zarf/src/pkg/oci" //nolint:staticcheck // Preserve the Legacy ORAS v2 integration.
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	"github.com/zarf-dev/zarf/src/pkg/transform"
	"github.com/zarf-dev/zarf/src/pkg/zoci" //nolint:staticcheck // Preserve the Legacy ORAS v2 integration.
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	ocistore "oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
)

// ToOCIStore takes an arbitrary type, typically a struct, marshals it into JSON and store it in a local OCI store
func ToOCIStore(t any, mediaType string, store *ocistore.Store) (ocispec.Descriptor, error) {
	b, err := json.Marshal(t)
	if err != nil {
		return ocispec.Descriptor{}, err
	}
	desc := content.NewDescriptorFromBytes(mediaType, b)
	if exists, _ := store.Exists(context.Background(), desc); exists {
		return desc, nil
	}
	if err := store.Push(context.TODO(), desc, bytes.NewReader(b)); err != nil {
		return ocispec.Descriptor{}, err
	}
	return desc, nil
}

// ToOCIRemote takes an arbitrary type, typically a struct, marshals it into JSON and store it in a remote OCI store
func ToOCIRemote(t any, mediaType string, destination RepositoryProvider) (*ocispec.Descriptor, error) {
	ctx := context.TODO()
	b, err := json.Marshal(t)
	if err != nil {
		return &ocispec.Descriptor{}, err
	}

	var layerDesc *ocispec.Descriptor
	// if image manifest media type, push to Manifests(), otherwise normal pushLayer()
	if mediaType == ocispec.MediaTypeImageManifest {
		descriptorFromBytes := content.NewDescriptorFromBytes(ocispec.MediaTypeImageManifest, b)
		layerDesc = &descriptorFromBytes
		if err := destination.Repo().Manifests().PushReference(ctx, descriptorFromBytes, bytes.NewReader(b), destination.Repo().Reference.String()); err != nil {
			return &ocispec.Descriptor{}, fmt.Errorf("failed to push manifest: %w", err)
		}
	} else {
		desc := content.NewDescriptorFromBytes(mediaType, b)
		layerDesc = &desc
		err = destination.Repo().Push(ctx, desc, bytes.NewReader(b))
		if err != nil {
			return &ocispec.Descriptor{}, err
		}
	}

	message.Successf("Published %s [%s]", destination.Repo().Reference.String(), layerDesc.MediaType)
	return layerDesc, nil
}

// PushLayer pushes raw layer bytes to a registry.
func PushLayer(ctx context.Context, destination RepositoryProvider, data []byte, mediaType string) (*ocispec.Descriptor, error) {
	desc := content.NewDescriptorFromBytes(mediaType, data)
	if err := destination.Repo().Push(ctx, desc, bytes.NewReader(data)); err != nil {
		return nil, err
	}
	return &desc, nil
}

// CreateCopyOpts creates the ORAS CopyOpts struct to use when copying OCI artifacts
func CreateCopyOpts(layersToPull []ocispec.Descriptor, concurrency int) oras.CopyOptions {
	var copyOpts oras.CopyOptions
	copyOpts.Concurrency = concurrency
	requestedDigests := map[string]struct{}{}
	for _, layer := range layersToPull {
		if layer.Digest != "" {
			requestedDigests[layer.Digest.String()] = struct{}{}
		}
	}
	copyOpts.FindSuccessors = func(ctx context.Context, fetcher content.Fetcher, desc ocispec.Descriptor) ([]ocispec.Descriptor, error) {
		var nodes []ocispec.Descriptor
		_, hasTitleAnnotation := desc.Annotations[ocispec.AnnotationTitle]
		_, isRequested := requestedDigests[desc.Digest.String()]

		if desc.MediaType == ocispec.MediaTypeImageIndex && !isRequested {
			// This block is triggered when ORAS initially hits the OCI repo and gets the image index (index.json)
			// and it grabs the bundle root manifest corresponding to the proper arch. Embedded image indexes
			// are included in requestedDigests and must retain all requested platform manifests.

			// get contents of the index.json from its desc
			successors, err := content.Successors(ctx, fetcher, desc)
			if err != nil {
				return nil, err
			}

			// grab the proper bundle root manifest, based on arch
			for _, node := range successors {
				if node.Platform.Architecture == config.GetArch() {
					return []ocispec.Descriptor{node}, nil
				}
			}
		} else if desc.MediaType == layout.ZarfLayerMediaTypeBlob && !hasTitleAnnotation {
			// This if block is for used for finding successors from bundle root manifests during bundle pull/publish ops;
			// note that ptrs to the Zarf pkg image manifests won't have title annotations, and will follow this code path
			// adopted from the content.Successors() fn in oras
			layerBytes, err := content.FetchAll(ctx, fetcher, desc)
			if err != nil {
				return nil, err
			}
			var manifest oci.Manifest
			if err := json.Unmarshal(layerBytes, &manifest); err != nil {
				return nil, err
			}
			if manifest.Subject != nil {
				nodes = append(nodes, *manifest.Subject)
			}
			nodes = append(nodes, manifest.Config)
			nodes = append(nodes, manifest.Layers...)
		} else {
			// this block is meant for pulling Zarf OCI pkgs directly, it also gets called as ORAS navigates the bundle root manifest
			successors, err := content.Successors(ctx, fetcher, desc)
			if err != nil {
				return nil, err
			}
			nodes = append(nodes, successors...)
		}
		var ret []ocispec.Descriptor
		for _, node := range nodes {
			_, isRequested := requestedDigests[node.Digest.String()]
			if node.Size != 0 && isRequested {
				ret = append(ret, node)
			}
		}
		return ret, nil
	}
	return copyOpts
}

// createIndex creates an OCI index and pushes it to a remote based on ref
func createIndex(bundle *types.UDSBundle, rootManifestDesc ocispec.Descriptor) *ocispec.Index {
	var index ocispec.Index
	index.MediaType = ocispec.MediaTypeImageIndex
	index.SchemaVersion = 2
	index.Manifests = []ocispec.Descriptor{
		{
			MediaType: ocispec.MediaTypeImageManifest,
			Digest:    rootManifestDesc.Digest,
			Size:      rootManifestDesc.Size,
			Platform: &ocispec.Platform{
				Architecture: bundle.Metadata.Architecture,
				OS:           oci.MultiOS,
			},
		},
	}
	return &index
}

// addToIndex adds or replaces a bundle root manifest to an OCI index
func addToIndex(index *ocispec.Index, bundle *types.UDSBundle, newManifestDesc ocispec.Descriptor) *ocispec.Index {
	manifestExists := false
	for i, manifest := range index.Manifests {
		// if existing manifest has the same arch as the bundle, don't append new bundle root manifest to index
		if manifest.Platform != nil && manifest.Platform.Architecture == bundle.Metadata.Architecture {
			// update digest and size in case they changed with the new bundle root manifest
			index.Manifests[i].Digest = newManifestDesc.Digest
			index.Manifests[i].Size = newManifestDesc.Size
			manifestExists = true
		}
	}
	if !manifestExists {
		newManifestDesc.Platform = &ocispec.Platform{
			Architecture: bundle.Metadata.Architecture,
			OS:           oci.MultiOS,
		}
		index.Manifests = append(index.Manifests, newManifestDesc)
	}
	return index
}

func pushIndex(index *ocispec.Index, remote RepositoryProvider, ref string) error {
	indexBytes, err := json.Marshal(index)
	if err != nil {
		return err
	}
	indexDesc := content.NewDescriptorFromBytes(ocispec.MediaTypeImageIndex, indexBytes)
	err = remote.Repo().Manifests().PushReference(context.TODO(), indexDesc, bytes.NewReader(indexBytes), ref)
	if err != nil {
		return err
	}
	return nil
}

// UpdateIndex updates or creates a new OCI index based on the index arg, then pushes to the remote OCI repo
func UpdateIndex(index *ocispec.Index, remote RepositoryProvider, bundle *types.UDSBundle, newManifestDesc ocispec.Descriptor) error {
	var newIndex *ocispec.Index
	ref := bundle.Metadata.Version
	if index == nil {
		newIndex = createIndex(bundle, newManifestDesc)
	} else {
		newIndex = addToIndex(index, bundle, newManifestDesc)
	}
	err := pushIndex(newIndex, remote, ref)
	if err != nil {
		return err
	}
	return nil
}

// GetIndex gets the OCI index from a remote repository if the index exists, otherwise returns a
func GetIndex(remote RepositoryProvider, ref string) (*ocispec.Index, error) {
	ctx := context.TODO()
	var index *ocispec.Index
	existingRootDesc, err := remote.Repo().Resolve(ctx, ref)
	if err != nil {
		// ErrNotFound indicates that the repo hasn't been created yet, expected for brand new repos in a registry
		// if the err isn't of type ErrNotFound, it's a real error so return it
		if !errors.Is(err, errdef.ErrNotFound) {
			return nil, err
		}
	}
	// if an index exists, save it so we can update it after pushing the bundle's root manifest
	if existingRootDesc.MediaType == ocispec.MediaTypeImageIndex {
		rc, err := remote.Repo().Fetch(ctx, existingRootDesc)
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		b, err := content.ReadAll(rc, existingRootDesc)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &index); err != nil {
			return nil, err
		}
		if index != nil && utils.IsNextBundleIndex(*index) {
			return nil, utils.ErrNextBundle
		}
	}
	return index, nil
}

// EnsureOCIPrefix ensures oci prefix is part of provided remote source path, and adds it if it's not
func EnsureOCIPrefix(source string) string {
	var ociPrefix = "oci://"
	if !strings.Contains(source, ociPrefix) {
		return ociPrefix + source
	}
	return source
}

// FindPkgLayers finds the necessary Zarf pkg layers from a remote OCI registry
func FindPkgLayers(remote zoci.Remote, pkgRootManifest *zarfoci.Manifest, optionalComponents []string) ([]ocispec.Descriptor, error) {
	ctx := context.TODO()
	zarfPkg, err := remote.FetchZarfYAML(ctx)
	if err != nil {
		return nil, err
	}

	// ensure we're only pulling required components and optional components and images
	var components []api.Component
	for _, c := range zarfPkg.Components {
		if !c.Optional || slices.Contains(optionalComponents, c.Name) {
			components = append(components, c)
		}
	}

	// Get all the layers for relevant components, exclude images if it's a skeleton package.
	selection := zoci.AllLayerSelection()
	selection.RequestedComponents = append([]api.Component{}, components...)
	if zarfPkg.Build.Architecture == v1alpha1.SkeletonArch || strings.HasSuffix(remote.Repo().Reference.Reference, v1alpha1.SkeletonArch) {
		selection.IncludeImages = false
	}
	layersFromComponents, err := remote.AssembleLayers(ctx, selection)
	if err != nil {
		return nil, err
	}

	// get the layers that are always pulled
	var metadataLayers []ocispec.Descriptor
	for _, path := range zoci.PackageAlwaysPull {
		layer := pkgRootManifest.Locate(path)
		if !oci.IsEmptyDescriptor(layer) {
			metadataLayers = append(metadataLayers, layer)
		}
	}
	layersToCopy := append(layersFromComponents, metadataLayers...)
	layersToCopy = append(layersToCopy, pkgRootManifest.Config)
	return layersToCopy, err
}

// FilterImageIndex filters out optional components from the images index
func FilterImageIndex(components []api.Component, imgIndex ocispec.Index) ([]ocispec.Descriptor, error) {
	// include only images that are in the components using a map to dedup manifests
	manifestIncludeMap := map[string]ocispec.Descriptor{}
	for _, manifest := range imgIndex.Manifests {
		for _, component := range components {
			for _, imgName := range component.GetImages() {
				refInfo, err := transform.ParseImageRef(imgName)
				if err != nil {
					return nil, fmt.Errorf("failed to parse image ref %q: %w", imgName, err)
				}

				// include backwards compatibility shim for older Zarf versions that would leave docker.io off of image annotations
				dockerShimPath := refInfo.Host + "/" + refInfo.Path + refInfo.TagOrDigest
				annotationBaseImageName := manifest.Annotations[ocispec.AnnotationBaseImageName]
				if annotationBaseImageName == imgName ||
					(refInfo.Host == "docker.io" && annotationBaseImageName == dockerShimPath) ||
					annotationBaseImageName == refInfo.Reference {
					manifestIncludeMap[manifest.Digest.Hex()] = manifest
				}
			}
		}
	}
	// convert map to list and rewrite the index manifests
	var manifestsToInclude []ocispec.Descriptor
	for _, manifest := range manifestIncludeMap {
		manifestsToInclude = append(manifestsToInclude, manifest)
	}

	return manifestsToInclude, nil
}

// BundleRootManifest locates descriptors in a bundle's root manifest.
type BundleRootManifest interface {
	Locate(string) ocispec.Descriptor
}

// BundleLayerFetcher fetches layers by descriptor from a remote bundle.
type BundleLayerFetcher interface {
	FetchLayer(context.Context, ocispec.Descriptor) ([]byte, error)
}

// RepositoryProvider exposes the underlying remote OCI repository.
type RepositoryProvider interface {
	Repo() *remote.Repository
}

// BundleRemote fetches layers and exposes the remote bundle repository.
type BundleRemote interface {
	BundleLayerFetcher
	RepositoryProvider
}

// FindBundledPkgLayers finds the necessary Zarf pkg layers from a remote bundle
func FindBundledPkgLayers(ctx context.Context, pkg types.Package, rootManifest BundleRootManifest, remote BundleRemote) ([]ocispec.Descriptor, int64, error) {
	var layersToPull []ocispec.Descriptor
	estPkgBytes := int64(0)

	// grab sha of zarf image manifest and pull it down
	sha := strings.Split(pkg.Ref, "@sha256:")[1] // this is where we use the SHA appended to the Zarf pkg inside the bundle
	manifestDesc := rootManifest.Locate(sha)
	manifestBytes, err := remote.FetchLayer(ctx, manifestDesc)
	if err != nil {
		return nil, 0, err
	}

	// unmarshal the zarf image manifest and add it to the layers to pull
	var manifest oci.Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return nil, 0, err
	}

	layersToPull = append(layersToPull, manifestDesc)
	if manifest.Config.Digest != "" {
		exists, err := remote.Repo().Exists(ctx, manifest.Config)
		if err != nil {
			return nil, 0, err
		}
		if exists {
			layersToPull = append(layersToPull, manifest.Config)
		}
	}

	filteredComponents, err := getFilteredComponents(ctx, remote, manifest, pkg.OptionalComponents)
	if err != nil {
		return nil, 0, err
	}

	// go through manifest layers and add to layersToPull as appropriate
	var imgIndex ocispec.Index

	// map layer digests to their annotations, ensure annotations are included bc sometimes image layers don't have them
	// and we use them to determine if a layer should be cached or not
	layerTitleAnnotations := map[string]string{}

	for _, desc := range manifest.Layers {
		descAnnotationTitle := desc.Annotations[ocispec.AnnotationTitle]
		layerTitleAnnotations[desc.Digest.Encoded()] = descAnnotationTitle
		if descAnnotationTitle == "images/index.json" {
			imgIndex, err = handleImgIndex(ctx, remote, desc)
			if err != nil {
				return nil, 0, err
			}
			layersToPull = append(layersToPull, desc)
		} else if strings.HasPrefix(descAnnotationTitle, "components/") {
			if shouldInclude := utils.IncludeComponent(descAnnotationTitle, filteredComponents); shouldInclude {
				layersToPull = append(layersToPull, desc)
			}
		} else if !strings.Contains(descAnnotationTitle, config.BlobsDir) {
			// not a blob or component, add to layersToPull
			layersToPull = append(layersToPull, desc)
		}
	}

	// get only image manifests that are part of req'd + selected components
	manifestsToInclude, err := FilterImageIndex(filteredComponents, imgIndex)
	if err != nil {
		return nil, 0, err
	}

	// Grab the full descriptor graph for included images. Entries in images/index.json can be
	// either image manifests or nested multi-platform image indexes.
	seenImageDescriptors := map[string]struct{}{}
	for _, desc := range manifestsToInclude {
		imageDescriptors, err := collectImageDescriptors(ctx, remote.Repo().Blobs(), desc, seenImageDescriptors)
		if err != nil {
			return nil, 0, err
		}
		layersToPull = append(layersToPull, imageDescriptors...)
	}

	// loop through layersToPull and add up bytes and set title annotations
	for i, layer := range layersToPull {
		if layer.Digest == "" {
			return nil, 0, fmt.Errorf("descriptor with media type %q has an empty digest", layer.MediaType)
		}
		title, hasTitle := layerTitleAnnotations[layer.Digest.Encoded()]
		if layer.Annotations == nil && hasTitle {
			layersToPull[i].Annotations = map[string]string{ocispec.AnnotationTitle: title}
		}
		estPkgBytes += layer.Size
	}

	return layersToPull, estPkgBytes, nil
}

// CopyLayers uses ORAS to copy layers from a remote repo to a local OCI store
func CopyLayers(layersToPull []ocispec.Descriptor, estimatedBytes int64, tmpDstDir string, repo *remote.Repository, target oras.Target, artifactName string) (ocispec.Descriptor, error) { //nolint:revive
	// copy Zarf pkg
	copyOpts := CreateCopyOpts(layersToPull, config.CommonOptions.OCIConcurrency)
	// Create a thread to update a progress bar as we save the package to disk
	doneSaving := make(chan error)

	// Grab tmpDirSize and add it to the estimatedBytes, otherwise the progress bar will be off
	// because as multiple packages are pulled into the tmpDir, RenderProgressBarForLocalDirWrite continues to
	// add their size which results in strange MB ratios
	tmpDirSize, err := helpers.GetDirSize(tmpDstDir)
	if err != nil {
		return ocispec.Descriptor{}, err
	}

	expectedTotalSize := estimatedBytes + tmpDirSize

	go utils.RenderProgressBarForLocalDirWrite(tmpDstDir, expectedTotalSize, doneSaving, "Pulling: "+artifactName, "Successfully pulled: "+artifactName)

	rootDesc, err := oras.Copy(context.TODO(), repo, repo.Reference.String(), target, "", copyOpts)

	doneSaving <- err
	<-doneSaving

	if err != nil {
		return ocispec.Descriptor{}, err
	}
	return rootDesc, nil
}

// collectImageDescriptors recursively collects an image manifest or index and all of its
// successors. The seen map is shared across roots to avoid copying duplicate image blobs.
func collectImageDescriptors(ctx context.Context, fetcher content.Fetcher, desc ocispec.Descriptor, seen map[string]struct{}) ([]ocispec.Descriptor, error) {
	if desc.Digest == "" {
		return nil, fmt.Errorf("image descriptor with media type %q has an empty digest", desc.MediaType)
	}
	if err := desc.Digest.Validate(); err != nil {
		return nil, fmt.Errorf("invalid image descriptor digest %q: %w", desc.Digest, err)
	}

	digest := desc.Digest.String()
	if _, ok := seen[digest]; ok {
		return nil, nil
	}
	seen[digest] = struct{}{}

	successors, err := content.Successors(ctx, fetcher, desc)
	if err != nil {
		return nil, fmt.Errorf("unable to get successors for image descriptor %s: %w", desc.Digest, err)
	}

	descriptors := []ocispec.Descriptor{desc}
	for _, successor := range successors {
		nestedDescriptors, err := collectImageDescriptors(ctx, fetcher, successor, seen)
		if err != nil {
			return nil, err
		}
		descriptors = append(descriptors, nestedDescriptors...)
	}
	return descriptors, nil
}

func handleImgIndex(ctx context.Context, fetcher BundleLayerFetcher, desc ocispec.Descriptor) (ocispec.Index, error) {
	indexBytes, err := fetcher.FetchLayer(ctx, desc)
	if err != nil {
		return ocispec.Index{}, err
	}

	var index ocispec.Index
	if err := json.Unmarshal(indexBytes, &index); err != nil {
		return ocispec.Index{}, err
	}
	return index, nil
}

func getFilteredComponents(ctx context.Context, fetcher BundleLayerFetcher, manifest oci.Manifest, optionalComponents []string) ([]api.Component, error) {
	// get Zarf pkg from manifest
	for _, desc := range manifest.Layers {
		if desc.Annotations[ocispec.AnnotationTitle] == config.ZarfYAML {
			zarfYAMLBytes, err := fetcher.FetchLayer(ctx, desc)
			if err != nil {
				return nil, err
			}
			zarfPkg, err := utils.ReadPackageYAMLBytes(zarfYAMLBytes)
			if err != nil {
				return nil, err
			}
			return filterComponents(zarfPkg, optionalComponents)
		}
	}
	return filterComponents(api.Package{}, optionalComponents)
}

func filterComponents(zarfPkg api.Package, optionalComponents []string) ([]api.Component, error) {
	filtered, err := filters.Apply(zarfPkg, filters.ForDeploy(strings.Join(optionalComponents, ",")))
	if err != nil {
		return nil, err
	}
	return filtered.Components, nil
}
