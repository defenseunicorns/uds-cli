// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	bundleinternal "github.com/defenseunicorns/uds-cli/internal/bundle"
	"github.com/defenseunicorns/uds-cli/internal/redact"
	internalzarf "github.com/defenseunicorns/uds-cli/internal/zarf"
	"github.com/defenseunicorns/uds-cli/pkg/bundle/spec"
	"github.com/zarf-dev/zarf/src/api"
	"github.com/zarf-dev/zarf/src/api/convert"
	"github.com/zarf-dev/zarf/src/api/v1beta1"
	"github.com/zarf-dev/zarf/src/pkg/packager"
	"github.com/zarf-dev/zarf/src/pkg/packager/filters"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"

	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	helmutil "helm.sh/helm/v4/pkg/chart/common/util"
)

func newPackageLayout(t *testing.T, pkg api.Package) *layout.PackageLayout {
	t.Helper()
	result := &layout.PackageLayout{}
	result.SetName(pkg.Metadata.Name)
	require.NoError(t, result.Filter(packageComponentSelection(pkg.Components)))
	return result
}

func newV1beta1PackageLayout(t *testing.T) *layout.PackageLayout {
	t.Helper()
	result := &layout.PackageLayout{}
	definition := convert.PackageFromV1beta1(v1beta1.Package{
		APIVersion: v1beta1.APIVersion,
		Kind:       v1beta1.ZarfPackageConfig,
		Metadata:   v1beta1.PackageMetadata{Name: "beta-package"},
		Components: []v1beta1.Component{{
			Name: "main",
			ComponentSpec: v1beta1.ComponentSpec{
				Images: []v1beta1.Image{{Name: "example/image:v1", Source: "daemon"}},
				Import: v1beta1.ComponentImport{
					Local:  []v1beta1.ComponentImportLocal{{Path: "one.yaml"}, {Path: "two.yaml"}},
					Remote: []v1beta1.ComponentImportRemote{{URL: "oci://example.com/component"}},
				},
				Service: v1beta1.Service{Name: v1beta1.ServiceRegistry},
			},
		}},
	})
	result.SetName(definition.Metadata.Name)
	require.NoError(t, result.Filter(packageComponentSelection(definition.Components)))
	return result
}

func TestDeployWithSourceEnforcesDependencySafety(t *testing.T) {
	b := &spec.UDSBundle{
		UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
		Metadata: spec.Metadata{Name: "bundle"},
		Packages: []spec.Package{
			{Name: "core", Source: "oci://example.com/core:v1"},
			{Name: "app", Source: "oci://example.com/app:v1", DependsOn: []spec.PackageRef{{Name: "core"}}},
		},
	}

	_, err := Deploy(t.Context(), &DeploySource{Bundle: b}, DeployOptions{
		Config:   validValidationConfig(),
		Packages: []string{"app"},
	})

	require.ErrorContains(t, err, "unselected dependencies")
}

func TestDeployWithSourceChecksDependencySafetyBeforeResume(t *testing.T) {
	b := &spec.UDSBundle{
		UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
		Metadata: spec.Metadata{Name: "bundle"},
		Packages: []spec.Package{
			{Name: "core", Source: "oci://example.com/core:v1"},
			{Name: "app", Source: "oci://example.com/app:v1", DependsOn: []spec.PackageRef{{Name: "core"}}},
		},
	}
	_, err := Deploy(t.Context(), &DeploySource{Bundle: b}, DeployOptions{
		Config:   validValidationConfig(),
		Resume:   true,
		Packages: []string{"app"},
	})
	require.ErrorContains(t, err, "unselected dependencies")
}

func TestDeployWithSourceRejectsResumeWithoutPreparedSource(t *testing.T) {
	b := &spec.UDSBundle{
		UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
		Metadata: spec.Metadata{Name: "bundle"},
		Packages: []spec.Package{{Name: "pkg", Source: "oci://example.com/pkg:v1"}},
	}
	_, err := Deploy(t.Context(), &DeploySource{Bundle: b, Loader: staticPackageLayoutLoader{layout: &ZarfPackageLayout{}}}, DeployOptions{
		Config: validValidationConfig(),
		Resume: true,
	})

	require.ErrorIs(t, err, ErrResumeSourceNotPrepared)
}

func TestParallelHookInspectionsShareScope(t *testing.T) {
	ctx, scope := redact.WithScope(t.Context())
	for _, path := range []string{"one.tar.zst", "two.tar.zst"} {
		t.Run(path, func(t *testing.T) {
			t.Parallel()
			// Inspect registers the archive path before rejecting the missing config.
			_, err := Inspect(ctx, InspectOptions{Source: path})
			require.ErrorIs(t, err, ErrInvalidConfig)
			assert.Contains(t, scope.Values(), path)
			assert.Equal(t, "***", scope.Replace(path))
		})
	}
}

func TestPackageDeployHookReceivesBundleDirectory(t *testing.T) {
	var gotDir string
	hookErr := errors.New("stop after hook")
	_, err := Deploy(t.Context(), &DeploySource{
		BundlePath: "/tmp/bundle/bundle.uds.hcl",
		Bundle: &spec.UDSBundle{
			UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
			Metadata: spec.Metadata{Name: "bundle"},
			Packages: []spec.Package{{Name: "pkg", Source: "oci://example.com/pkg:v1"}},
		},
		Loader: staticPackageLayoutLoader{layout: &ZarfPackageLayout{}},
	}, DeployOptions{
		Config: validValidationConfig(),
		PackageDeployHooks: PackageDeployHooks{PreDeploy: func(_ context.Context, _ *spec.Package, _ *ZarfPackageLayout, opts *DeployPackageOptions) error {
			gotDir = opts.BundleDir
			return hookErr
		}},
	})

	require.ErrorIs(t, err, hookErr)
	assert.Equal(t, "/tmp/bundle", gotDir)
}

func TestApplyArtifactValuesFilesClearsMissingPackages(t *testing.T) {
	b := &spec.UDSBundle{Packages: []spec.Package{
		{Name: "present", ValuesFiles: []string{"stale.yaml"}},
		{Name: "missing", ValuesFiles: []string{"also-stale.yaml"}},
	}}

	err := applyArtifactValuesFiles(b, map[string][]string{
		"present": {filepath.Join("/tmp/work", "values", "present", "0.yaml")},
	}, filepath.Join("/tmp", "work"))

	require.NoError(t, err)
	assert.Equal(t, []string{filepath.Join("values", "present", "0.yaml")}, b.Packages[0].ValuesFiles)
	assert.Empty(t, b.Packages[1].ValuesFiles)
}

func TestRemoveUsesParsedBundleWithoutPath(t *testing.T) {
	_, err := Remove(t.Context(), &DeploySource{
		Bundle: &spec.UDSBundle{
			UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
			Metadata: spec.Metadata{},
			Packages: []spec.Package{{Name: "pkg", Source: "oci://example.com/pkg:v1"}},
		},
	}, RemoveOptions{
		Config: validValidationConfig(),
	})

	require.ErrorContains(t, err, "metadata.name")
}

func TestCountRemovalResults(t *testing.T) {
	removed, skipped := countRemovalResults([]RemovePackageResult{
		{Name: "removed", Status: RemovePackageStatusRemoved},
		{Name: "skipped", Status: RemovePackageStatusSkipped},
		{Name: "also-removed", Status: RemovePackageStatusRemoved},
	})

	assert.Equal(t, 2, removed)
	assert.Equal(t, 1, skipped)
}

func TestPublicPackageHookConvertsLayoutMutations(t *testing.T) {
	hooks := toZarfPackageHooks(PackageDeployHooks{PreDeploy: func(_ context.Context, _ *spec.Package, pkgLayout *ZarfPackageLayout, _ *DeployPackageOptions) error {
		pkgLayout.PackageDefinition.RemoveImages()
		pkgLayout.SetDeployedDigest("sha256:registry")
		return nil
	}})
	zarfLayout := newPackageLayout(t, api.Package{Components: []api.Component{{
		Name:          "main",
		Images:        []api.Image{{Name: "example/image:v1"}},
		ImageArchives: []api.ImageArchive{{Path: "images.tar", Images: []api.ArchiveImage{{Name: "example/image:v1"}}}},
	}}})
	internalOpts := toZarfDeployPackageOptions(DeployPackageOptions{Config: validValidationConfig(), BundleDir: t.TempDir()})

	require.NoError(t, hooks.PreDeploy(t.Context(), &spec.Package{}, zarfLayout, &packager.DeployOptions{}, &internalOpts))
	assert.Empty(t, zarfLayout.Definition().Components[0].Images)
	assert.Empty(t, zarfLayout.Definition().Components[0].ImageArchives)
	assert.Equal(t, "sha256:registry", zarfLayout.Digest())
}

//nolint:staticcheck // Verify isolation of supported v1alpha1 compatibility fields.
func TestPublicPackageHookCannotChangeUnsupportedDefinitionFields(t *testing.T) {
	dir := t.TempDir()
	const zarfYAML = `metadata:
  name: test
  version: 0.0.1
  aggregateChecksum: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
build:
  migrations: [original]
  registryOverrides:
    registry.example: original
  versionRequirements:
    - version: 0.87.0
      reason: original
  differential: true
  differentialPackageVersion: 0.86.0
  provenanceFiles: [original.sig]
  differentialMissing: [original-component]
  signed: true
values:
  files: [original.yaml]
documentation:
  guide: original.md
variables:
  - name: GREETING
    default: original
constants:
  - name: CONSTANT
    value: original
components: []
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "zarf.yaml"), []byte(zarfYAML), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "checksums.txt"), nil, 0o600))
	zarfLayout, err := layout.LoadFromDir(t.Context(), dir, layout.PackageLayoutOptions{IsPartial: true, VerificationStrategy: layout.VerifyNever})
	require.NoError(t, err)
	definition := zarfLayout.Definition()
	require.Len(t, definition.Variables, 1)
	require.Len(t, definition.Constants, 1)
	require.NotEmpty(t, definition.Build.Migrations)
	require.NotNil(t, definition.Build.Signed)
	require.NotNil(t, definition.Build.Differential)
	originalMigration := definition.Build.Migrations[0]
	originalDifferential := *definition.Build.Differential

	hooks := toZarfPackageHooks(PackageDeployHooks{PreDeploy: func(_ context.Context, _ *spec.Package, pkgLayout *ZarfPackageLayout, _ *DeployPackageOptions) error {
		pkgLayout.PackageDefinition.Variables[0].Default = "changed"
		pkgLayout.PackageDefinition.Constants[0].Value = "changed"
		pkgLayout.PackageDefinition.Values.Files[0] = "changed.yaml"
		pkgLayout.PackageDefinition.Attachments["guide"] = "changed.md"
		pkgLayout.PackageDefinition.Build.Migrations[0] = "changed"
		pkgLayout.PackageDefinition.Build.RegistryOverrides["registry.example"] = "changed"
		pkgLayout.PackageDefinition.Build.VersionRequirements[0].Reason = "changed"
		pkgLayout.PackageDefinition.Build.ProvenanceFiles[0] = "changed.sig"
		pkgLayout.PackageDefinition.Build.DifferentialMissing[0] = "changed-component"
		pkgLayout.PackageDefinition.Build.Differential.FromVersion = "changed-version"
		*pkgLayout.PackageDefinition.Build.Signed = false
		return nil
	}})
	internalOpts := toZarfDeployPackageOptions(DeployPackageOptions{Config: validValidationConfig(), BundleDir: t.TempDir()})

	require.NoError(t, hooks.PreDeploy(t.Context(), &spec.Package{}, zarfLayout, &packager.DeployOptions{}, &internalOpts))
	definition = zarfLayout.Definition()
	assert.Equal(t, "original", definition.Variables[0].Default)
	assert.Equal(t, "original", definition.Constants[0].Value)
	assert.Equal(t, "original.yaml", definition.Values.Files[0])
	assert.Equal(t, "original.md", definition.Attachments["guide"])
	assert.Equal(t, originalMigration, definition.Build.Migrations[0])
	assert.Equal(t, "original", definition.Build.RegistryOverrides["registry.example"])
	assert.Equal(t, "original", definition.Build.VersionRequirements[0].Reason)
	assert.Equal(t, "original.sig", definition.Build.ProvenanceFiles[0])
	assert.Equal(t, "original-component", definition.Build.DifferentialMissing[0])
	assert.Equal(t, originalDifferential, *definition.Build.Differential)
	assert.True(t, *definition.Build.Signed)
}

func TestPublicPackageHookPreservesV1beta1Fields(t *testing.T) {
	hooks := toZarfPackageHooks(PackageDeployHooks{PreDeploy: func(_ context.Context, _ *spec.Package, pkgLayout *ZarfPackageLayout, _ *DeployPackageOptions) error {
		pkg := convert.PackageToV1beta1(pkgLayout.PackageDefinition)
		pkg.Components[0].Images[0].Name = "updated/image:v1"
		pkgLayout.PackageDefinition = convert.PackageFromV1beta1(pkg)
		return nil
	}})
	zarfLayout := newV1beta1PackageLayout(t)
	internalOpts := toZarfDeployPackageOptions(DeployPackageOptions{Config: validValidationConfig(), BundleDir: t.TempDir()})

	require.NoError(t, hooks.PreDeploy(t.Context(), &spec.Package{}, zarfLayout, &packager.DeployOptions{}, &internalOpts))

	component := zarfLayout.AsV1beta1().Components[0]
	assert.Equal(t, "updated/image:v1", component.Images[0].Name)
	assert.Equal(t, v1beta1.ImageSourceDaemon, component.Images[0].Source)
	assert.Len(t, component.Import.Local, 2)
	assert.Len(t, component.Import.Remote, 1)
	assert.Equal(t, v1beta1.ServiceRegistry, component.Service.Name)
}

func TestPublicPackageLayoutLoaderPreservesV1beta1Fields(t *testing.T) {
	publicLayout := fromZarfPackageLayout(newV1beta1PackageLayout(t))
	converted, err := toZarfPackageLayoutForDeploy(publicLayout)
	require.NoError(t, err)
	assert.Equal(t, "beta-package", converted.Definition().Metadata.Name)

	component := converted.AsV1beta1().Components[0]
	assert.Equal(t, v1beta1.ImageSourceDaemon, component.Images[0].Source)
	assert.Len(t, component.Import.Local, 2)
	assert.Len(t, component.Import.Remote, 1)
	assert.Equal(t, v1beta1.ServiceRegistry, component.Service.Name)
}

func TestPublicPackageLayoutPreservesComponentSelection(t *testing.T) {
	for _, tt := range []struct {
		name           string
		apply          bool
		selectors      string
		wantSelectors  []string
		wantComponents []string
	}{
		{name: "unselected", wantComponents: []string{"main", "optional", "unused"}},
		{name: "default selection", apply: true, wantComponents: []string{"main"}},
		{name: "ordered repeated selectors", apply: true, selectors: " OPTIONAL, -unused, optional ", wantSelectors: []string{"optional", "-unused", "optional"}, wantComponents: []string{"main", "optional"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			const contents = `kind: ZarfPackageConfig
metadata:
  name: test
  version: 0.0.1
  aggregateChecksum: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
components:
  - name: main
    required: true
  - name: optional
  - name: unused
`
			require.NoError(t, os.WriteFile(filepath.Join(dir, "zarf.yaml"), []byte(contents), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "checksums.txt"), nil, 0o600))
			original, err := layout.LoadFromDir(t.Context(), dir, layout.PackageLayoutOptions{IsPartial: true, VerificationStrategy: layout.VerifyNever})
			require.NoError(t, err)
			if tt.apply {
				require.NoError(t, original.Filter(filters.ForDeploy(tt.selectors)))
			}
			publicLayout := fromZarfPackageLayout(original)
			for _, conversion := range []string{"staged loader", "in memory", "hook"} {
				t.Run(conversion, func(t *testing.T) {
					var converted *layout.PackageLayout
					switch conversion {
					case "staged loader":
						loader := packageLayoutLoaderAdapter{loader: staticPackageLayoutLoader{layout: publicLayout}}
						result, err := loader.LoadPackageLayout(t.Context(), &spec.Package{Name: "test"}, dir, internalzarf.LoadOptions{IsPartial: true})
						require.NoError(t, err)
						converted = &result.Layout
					case "in memory":
						converted, err = toZarfPackageLayoutForDeploy(publicLayout)
						require.NoError(t, err)
					case "hook":
						converted = original
						hooks := toZarfPackageHooks(PackageDeployHooks{PreDeploy: func(_ context.Context, _ *spec.Package, pkg *ZarfPackageLayout, _ *DeployPackageOptions) error {
							pkg.PackageDefinition.RemoveImages()
							return nil
						}})
						opts := toZarfDeployPackageOptions(DeployPackageOptions{Config: validValidationConfig()})
						require.NoError(t, hooks.PreDeploy(t.Context(), &spec.Package{}, converted, &packager.DeployOptions{}, &opts))
					}
					definition := converted.Definition()
					selectors, applied := definition.ComponentSelectors()
					assert.Equal(t, tt.apply, applied)
					assert.Equal(t, tt.wantSelectors, selectors)
					var names []string
					for _, component := range definition.Components {
						names = append(names, component.Name)
					}
					assert.Equal(t, tt.wantComponents, names)
				})
			}
		})
	}
}

func TestPrepareDeploySourceFindsAdjacentDefaults(t *testing.T) {
	dir := t.TempDir()
	defaultsPath := filepath.Join(dir, "defaults.uds.hcl")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bundle.uds.hcl"), []byte(""), 0o600))
	require.NoError(t, os.WriteFile(defaultsPath, []byte("variables = {}"), 0o600))

	source, err := PrepareDeploySource(t.Context(), iostreams.IOStreams{}, dir, t.TempDir(), "")
	require.NoError(t, err)
	require.NoError(t, source.Close())
	assert.Equal(t, defaultsPath, source.DefaultsPath)
	assert.True(t, source.resumePrepared)
}

func TestAdjacentDefaultsPathPropagatesStatErrors(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "not-a-directory")
	require.NoError(t, os.WriteFile(parent, nil, 0o600))

	defaultsPath, err := bundleinternal.AdjacentDefaultsPath(parent)

	require.Error(t, err)
	assert.Empty(t, defaultsPath)
}

func TestPublicPackageHookPreservesPartialMetadata(t *testing.T) {
	var partial bool
	hooks := toZarfPackageHooks(PackageDeployHooks{PreDeploy: func(_ context.Context, _ *spec.Package, _ *ZarfPackageLayout, opts *DeployPackageOptions) error {
		partial = opts.IsPartial
		return nil
	}})
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "zarf.yaml"), []byte("metadata:\n  name: test\n  version: 0.0.1\n  aggregateChecksum: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\ncomponents: []\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "checksums.txt"), nil, 0o600))
	layout, err := layout.LoadFromDir(t.Context(), dir, layout.PackageLayoutOptions{IsPartial: true, VerificationStrategy: layout.VerifyNever})
	require.NoError(t, err)

	internalOpts := toZarfDeployPackageOptions(DeployPackageOptions{Config: validValidationConfig(), BundleDir: dir})
	internalOpts.IsPartial = true
	require.NoError(t, hooks.PreDeploy(t.Context(), &spec.Package{}, layout, &packager.DeployOptions{}, &internalOpts))
	assert.True(t, partial)
}

func TestApplyPublicPackageLayoutUsesHookDefinition(t *testing.T) {
	dst := newPackageLayout(t, api.Package{Components: []api.Component{{
		Name:      "main",
		Manifests: []api.Manifest{{Name: "manifest.yaml"}},
		Charts:    []api.Chart{{Name: "chart"}},
	}}})
	src := fromZarfPackageLayout(dst)
	src.PackageDefinition.Components = src.PackageDefinition.Components[:0]

	require.NoError(t, applyPublicPackageLayout(dst, src))

	assert.Empty(t, dst.Definition().Components)
}

func TestDeployOptionsPropagateArchitectureOverrideToPackages(t *testing.T) {
	for _, skip := range []bool{false, true} {
		config := validValidationConfig()
		config.Options.SkipArchitectureCheck = skip
		opts := toZarfDeployOptions(DeployOptions{Config: config}, nil)
		called := false
		opts.PackageDeployFn = func(_ context.Context, _ *spec.Package, packageOpts internalzarf.DeployPackageOptions) error {
			called = true
			assert.Equal(t, skip, packageOpts.Config.Options.SkipArchitectureCheck)
			return nil
		}
		b := &spec.UDSBundle{
			UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
			Metadata: spec.Metadata{Name: "bundle"},
			Packages: []spec.Package{{Name: "app", Source: "oci://example.com/app:v1"}},
		}

		_, err := internalzarf.NewZarfDeployer(iostreams.IOStreams{}, nil).DeployBundle(t.Context(), b, opts)

		require.NoError(t, err)
		assert.True(t, called)
	}
}

func TestDeployOptionsPropagateZarfSettingsToPackages(t *testing.T) {
	opts := toZarfDeployOptions(DeployOptions{
		Config:      validValidationConfig(),
		ZarfTimeout: 4 * time.Minute,
		ZarfRetries: 1,
	}, nil)
	called := false
	opts.PackageDeployFn = func(_ context.Context, _ *spec.Package, packageOpts internalzarf.DeployPackageOptions) error {
		called = true
		assert.Equal(t, 4*time.Minute, packageOpts.ZarfTimeout)
		assert.Equal(t, 1, packageOpts.ZarfRetries)
		return nil
	}
	b := &spec.UDSBundle{
		UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
		Metadata: spec.Metadata{Name: "bundle"},
		Packages: []spec.Package{{Name: "app", Source: "oci://example.com/app:v1"}},
	}

	_, err := internalzarf.NewZarfDeployer(iostreams.IOStreams{}, nil).DeployBundle(t.Context(), b, opts)

	require.NoError(t, err)
	assert.True(t, called)
}

func TestBundlePreDeployArchitectureOverridePropagatesToPackages(t *testing.T) {
	config := validValidationConfig()
	opts := toZarfDeployOptions(DeployOptions{
		Config: config,
		BundleDeployHooks: BundleDeployHooks{PreDeploy: func(_ context.Context, _ *spec.UDSBundle, opts *DeployOptions) error {
			opts.Config.Options.SkipArchitectureCheck = true
			return nil
		}},
	}, nil)
	called := false
	opts.PackageDeployFn = func(_ context.Context, _ *spec.Package, packageOpts internalzarf.DeployPackageOptions) error {
		called = true
		assert.True(t, packageOpts.Config.Options.SkipArchitectureCheck)
		return nil
	}
	b := &spec.UDSBundle{
		UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
		Metadata: spec.Metadata{Name: "bundle"},
		Packages: []spec.Package{{Name: "app", Source: "oci://example.com/app:v1"}},
	}

	_, err := internalzarf.NewZarfDeployer(iostreams.IOStreams{}, nil).DeployBundle(t.Context(), b, opts)

	require.NoError(t, err)
	assert.True(t, called)
}

func TestDeployRejectsArchitectureOverrideForInit(t *testing.T) {
	pkgDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "zarf.yaml"), []byte("kind: ZarfInitConfig\nmetadata:\n  name: init\n  architecture: amd64\n  aggregateChecksum: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\ncomponents: []\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "checksums.txt"), nil, 0o600))
	config := validValidationConfig()
	config.Options.SkipArchitectureCheck = true

	_, err := Deploy(t.Context(), &DeploySource{
		Bundle: &spec.UDSBundle{
			UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
			Metadata: spec.Metadata{Name: "bundle"},
			Packages: []spec.Package{{Name: "init", Source: pkgDir}},
		},
	}, DeployOptions{Config: config})

	require.ErrorIs(t, err, ErrDeployBundle)
	require.ErrorIs(t, err, internalzarf.ErrDeployPackage)
}

func TestBundlePreDeployCopiesConfigMutations(t *testing.T) {
	config := &UDSBundleConfig{Options: &ConfigOptions{LogLevel: "info", Concurrency: 2, ZarfInit: &ZarfInitOptions{AgentMutationPolicy: "all"}}}
	internal := toZarfDeployOptions(DeployOptions{
		Config: config,
		BundleDeployHooks: BundleDeployHooks{
			PreDeploy: func(_ context.Context, _ *spec.UDSBundle, opts *DeployOptions) error {
				opts.Config.Options.LogLevel = "debug"
				opts.Config.Options.Concurrency = 4
				opts.Config.Options.SkipArchitectureCheck = true
				opts.Config.Options.ZarfInit.AgentMutationPolicy = "labeled"
				return nil
			},
		},
	}, nil)

	require.NoError(t, internal.BundleDeployHooks.PreDeploy(t.Context(), &spec.UDSBundle{}, &internal))
	assert.Equal(t, "debug", internal.Config.Options.LogLevel)
	assert.Equal(t, 4, internal.Config.Options.Concurrency)
	assert.True(t, internal.Config.Options.SkipArchitectureCheck)
	assert.Equal(t, "labeled", internal.Config.Options.ZarfInit.AgentMutationPolicy)
	assert.Equal(t, "all", config.Options.ZarfInit.AgentMutationPolicy)
}

func TestSensitiveVariablesSurvivePublicAndZarfConfigConversion(t *testing.T) {
	config := &UDSBundleConfig{
		Options:            &ConfigOptions{LogLevel: "info"},
		Variables:          Variables{"token": "canary"},
		SensitiveVariables: map[string]bool{"token": true},
	}

	zarfConfig := toZarfConfig(config)
	require.Equal(t, "canary", zarfConfig.Variables["token"])
	require.Equal(t, map[string]bool{"token": true}, zarfConfig.SensitiveVariables)
	assert.Equal(t, map[string]bool{"token": true}, fromZarfConfig(zarfConfig).SensitiveVariables)

	internal := internalzarf.UDSBundleConfig{SensitiveVariables: map[string]bool{"token": true}}
	assert.Equal(t, map[string]bool{"token": true}, toInternalConfig(fromZarfConfig(&internal)).SensitiveVariables)
}

func TestDeployPackageRedactsNestedSensitiveVariables(t *testing.T) {
	var logs bytes.Buffer
	previousWriter := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previousWriter) })

	const canary = "nested-sensitive-canary"
	bundleDir := t.TempDir()
	writeMinimalZarfPackage(t, filepath.Join(bundleDir, "pkg"))
	require.NoError(t, os.WriteFile(filepath.Join(bundleDir, "values.yaml"), []byte("password: {{ .vars.registry.password }}"), tmpFilePerm))

	config := validValidationConfig()
	config.Variables = Variables{"registry": Variables{"password": canary}}
	config.SensitiveVariables = map[string]bool{"registry": true}
	var hookRegistry any
	opts := toZarfDeployPackageOptions(DeployPackageOptions{
		Config:    config,
		BundleDir: bundleDir,
		PackageDeployHooks: PackageDeployHooks{PreDeploy: func(_ context.Context, _ *spec.Package, _ *ZarfPackageLayout, opts *DeployPackageOptions) error {
			hookRegistry = opts.Config.Variables["registry"]
			return nil
		}},
	})
	opts.ClusterDeployFn = func(_ context.Context, _ *layout.PackageLayout, opts *packager.DeployOptions, _ bool) error {
		assert.Equal(t, canary, opts.Values["password"])
		helmutil.CoalesceTables(map[string]any{"password": map[string]any{}}, opts.Values)
		return nil
	}

	pkg := &spec.Package{Name: "test", Source: "pkg", ValuesFiles: []string{"values.yaml"}}
	err := internalzarf.NewZarfDeployer(iostreams.IOStreams{}, nil).DeployPackage(t.Context(), pkg, opts)

	require.NoError(t, err)
	assert.Equal(t, Variables{"password": canary}, hookRegistry)
	assert.Contains(t, logs.String(), "Ignoring non-table value (***)")
	assert.NotContains(t, logs.String(), canary)
}

func TestPackagePreDeployRejectsNilConfig(t *testing.T) {
	internalOpts := toZarfDeployPackageOptions(DeployPackageOptions{Config: validValidationConfig(), BundleDir: t.TempDir()})
	hooks := toZarfPackageHooks(PackageDeployHooks{
		PreDeploy: func(_ context.Context, _ *spec.Package, _ *ZarfPackageLayout, opts *DeployPackageOptions) error {
			opts.Config = nil
			return nil
		},
	})
	internalLayout := &layout.PackageLayout{}

	err := hooks.PreDeploy(t.Context(), &spec.Package{}, internalLayout, &packager.DeployOptions{}, &internalOpts)

	assert.Error(t, err)
}

func TestPackagePreDeployPreservesZarfInitOptions(t *testing.T) {
	for _, tt := range []struct {
		name          string
		before, after *ZarfInitOptions
		wantError     bool
	}{
		{name: "omitted"},
		{name: "equal copy", before: &ZarfInitOptions{AgentMutationPolicy: "all"}, after: &ZarfInitOptions{AgentMutationPolicy: "all"}},
		{name: "added", after: &ZarfInitOptions{}, wantError: true},
		{name: "removed", before: &ZarfInitOptions{}, wantError: true},
		{name: "changed", before: &ZarfInitOptions{AgentMutationPolicy: "all"}, after: &ZarfInitOptions{AgentMutationPolicy: "labeled"}, wantError: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			config := validValidationConfig()
			config.Options.ZarfInit = tt.before
			opts := toZarfDeployPackageOptions(DeployPackageOptions{Config: config})
			hooks := toZarfPackageHooks(PackageDeployHooks{
				PreDeploy: func(_ context.Context, _ *spec.Package, _ *ZarfPackageLayout, opts *DeployPackageOptions) error {
					opts.Config.Options.ZarfInit = tt.after
					return nil
				},
			})

			err := hooks.PreDeploy(t.Context(), &spec.Package{}, &layout.PackageLayout{}, &packager.DeployOptions{}, &opts)
			if tt.wantError {
				require.ErrorIs(t, err, ErrPackageHookChangedZarfInit)
				require.ErrorIs(t, err, ErrInvalidConfig)
				require.ErrorContains(t, err, "use BundleDeployHooks.PreDeploy")
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestPublicPreDeployReceivesStagedDirectory(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "zarf.yaml"), []byte("metadata:\n  name: test\n  version: 0.0.1\n  aggregateChecksum: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\ncomponents: []\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "checksums.txt"), nil, 0o600))
	internalOpts := toZarfDeployPackageOptions(DeployPackageOptions{Config: validValidationConfig(), BundleDir: dir})
	internalOpts.PackageDeployHooks = toZarfPackageHooks(PackageDeployHooks{
		PreDeploy: func(_ context.Context, _ *spec.Package, pkgLayout *ZarfPackageLayout, _ *DeployPackageOptions) error {
			assert.Equal(t, dir, pkgLayout.dirPath)
			return nil
		},
	})
	internalLayout, err := layout.LoadFromDir(t.Context(), dir, layout.PackageLayoutOptions{
		IsPartial:            true,
		VerificationStrategy: layout.VerifyNever,
	})
	require.NoError(t, err)

	err = internalOpts.PackageDeployHooks.PreDeploy(
		t.Context(), &spec.Package{}, internalLayout, &packager.DeployOptions{}, &internalOpts,
	)
	require.NoError(t, err)
}

func TestPublicPreDeployPreservesRename(t *testing.T) {
	internalOpts := toZarfDeployPackageOptions(DeployPackageOptions{Config: validValidationConfig(), BundleDir: t.TempDir()})
	internalOpts.PackageDeployHooks = toZarfPackageHooks(PackageDeployHooks{
		PreDeploy: func(_ context.Context, _ *spec.Package, pkgLayout *ZarfPackageLayout, _ *DeployPackageOptions) error {
			pkgLayout.PackageDefinition.Components[0].Name = "renamed"
			return nil
		},
	})
	internalLayout := newPackageLayout(t, api.Package{Components: []api.Component{
		{Name: "original", Manifests: []api.Manifest{{Name: "manifest.yaml"}}},
	}})

	err := internalOpts.PackageDeployHooks.PreDeploy(
		t.Context(), &spec.Package{}, internalLayout, &packager.DeployOptions{}, &internalOpts,
	)
	require.NoError(t, err)
	assert.Equal(t, "renamed", internalLayout.Definition().Components[0].Name)
	assert.Equal(t, "manifest.yaml", internalLayout.Definition().Components[0].Manifests[0].Name)
}

func TestPackageLayoutLoaderAdapterPreservesStagedPrivateDeploymentData(t *testing.T) {
	dir := t.TempDir()
	const zarfYAML = `kind: ZarfPackageConfig
metadata:
  name: test
  version: 0.0.1
  aggregateChecksum: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855
components:
  - name: main
    required: true
    charts:
      - name: chart
        version: 1.0.0
        url: https://example.com/charts
    manifests:
      - name: manifests
        files:
          - manifest.yaml
    files:
      - source: file.txt
        target: /tmp/file.txt
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "zarf.yaml"), []byte(zarfYAML), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "checksums.txt"), nil, 0o600))

	stagedLayout, err := layout.LoadFromDir(t.Context(), dir, layout.PackageLayoutOptions{
		IsPartial: true, VerificationStrategy: layout.VerifyNever,
	})
	require.NoError(t, err)
	loader := packageLayoutLoaderAdapter{loader: staticPackageLayoutLoader{
		layout: fromZarfPackageLayout(stagedLayout),
	}}
	result, err := loader.LoadPackageLayout(t.Context(), &spec.Package{Name: "test"}, dir, internalzarf.LoadOptions{IsPartial: true})
	require.NoError(t, err)
	assert.Equal(t, "test", result.Layout.Definition().Metadata.Name)
	components := result.Layout.Definition().Components
	require.Len(t, components, 1)
	component := components[0]
	assert.Equal(t, "chart", component.Charts[0].Name)
	assert.Equal(t, "manifests", component.Manifests[0].Name)
	assert.Equal(t, "/tmp/file.txt", component.Files[0].Destination)
}

func TestPackageLayoutLoaderAdapterPreservesPartialLayout(t *testing.T) {
	dir := t.TempDir()
	missingFileDigest := sha256.Sum256([]byte("optional component"))
	checksums := []byte(hex.EncodeToString(missingFileDigest[:]) + " components/optional.tar\n")
	checksum := sha256.Sum256(checksums)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "zarf.yaml"), []byte("metadata:\n  name: test\n  version: 0.0.1\n  aggregateChecksum: "+hex.EncodeToString(checksum[:])+"\ncomponents: []\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "checksums.txt"), checksums, 0o600))

	loader := packageLayoutLoaderAdapter{loader: staticPackageLayoutLoader{
		layout:    &ZarfPackageLayout{dirPath: dir, digest: "sha256:registry"},
		isPartial: true,
	}}
	result, err := loader.LoadPackageLayout(t.Context(), &spec.Package{Name: "test"}, dir, internalzarf.LoadOptions{})
	require.NoError(t, err)
	assert.True(t, result.IsPartial)
	assert.Equal(t, "sha256:registry", result.Layout.Digest())
}

func TestPackageLayoutLoaderAdapterRequiresStagedPackage(t *testing.T) {
	loader := packageLayoutLoaderAdapter{loader: staticPackageLayoutLoader{
		layout:      &ZarfPackageLayout{},
		skipStaging: true,
	}}

	_, err := loader.LoadPackageLayout(t.Context(), &spec.Package{Name: "test"}, t.TempDir(), internalzarf.LoadOptions{})
	require.ErrorContains(t, err, "loading package layout staged")
}

func TestPackageLayoutLoaderAdapterUsesSuppliedStagingDirectory(t *testing.T) {
	stagingDir := t.TempDir()
	ownedDir := t.TempDir()
	loader := packageLayoutLoaderAdapter{loader: staticPackageLayoutLoader{layout: &ZarfPackageLayout{dirPath: ownedDir}}}

	result, err := loader.LoadPackageLayout(t.Context(), &spec.Package{Name: "test"}, stagingDir, internalzarf.LoadOptions{})
	require.NoError(t, err)
	assert.Equal(t, stagingDir, result.Layout.DirPath())
	assert.DirExists(t, ownedDir)
}

type staticPackageLayoutLoader struct {
	layout      *ZarfPackageLayout
	isPartial   bool
	skipStaging bool
}

func (l staticPackageLayoutLoader) LoadPackageLayout(_ context.Context, _ *spec.Package, dstDir string, _ ZarfPackageLayoutLoadOptions) (*ZarfPackageLayoutLoadResult, error) {
	zarfYAML := filepath.Join(dstDir, "zarf.yaml")
	_, err := os.Stat(zarfYAML)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if errors.Is(err, os.ErrNotExist) && !l.skipStaging {
		const contents = "kind: ZarfPackageConfig\nmetadata:\n  name: test\n  version: 0.0.1\n  aggregateChecksum: e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855\ncomponents: []\n"
		if err := os.WriteFile(zarfYAML, []byte(contents), 0o600); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(dstDir, "checksums.txt"), nil, 0o600); err != nil {
			return nil, err
		}
	}
	return &ZarfPackageLayoutLoadResult{Layout: *l.layout, IsPartial: l.isPartial}, nil
}

func TestZarfRemoverRemoveBundleValidatesRemovalSafety(t *testing.T) {
	b := &spec.UDSBundle{
		UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
		Metadata: spec.Metadata{Name: "example"},
		Packages: []spec.Package{
			{Name: "core", Source: "oci://example/core:1"},
			{Name: "app", Source: "oci://example/app:1", DependsOn: []spec.PackageRef{{Name: "core"}}},
		},
	}

	result, err := newZarfRemover(iostreams.IOStreams{}).removeBundle(
		t.Context(), b, []string{"core"}, removePackageOptions{Config: newTestConfig()},
	)
	require.Error(t, err)
	assert.Nil(t, result)

	var dependencyErr *DependencyViolationError
	require.ErrorAs(t, err, &dependencyErr)
	assert.Equal(t, map[string][]string{"core": {"app"}}, dependencyErr.Violations)
}

func TestPublicAdaptersValidateOptionsBeforeOperationLogic(t *testing.T) {
	b := &spec.UDSBundle{
		Packages: []spec.Package{
			{Name: "core", Source: "oci://example/core:1"},
			{Name: "app", Source: "oci://example/app:1", DependsOn: []spec.PackageRef{{Name: "core"}}},
		},
	}

	tests := []struct {
		name string
		run  func() error
	}{
		{name: "pull bundle", run: func() error {
			_, err := Pull(t.Context(), "invalid", "", PullOptions{SkipSignatureVerification: true})
			return err
		}},
		{name: "push bundle", run: func() error {
			_, err := Push(t.Context(), "", "invalid", PushOptions{})
			return err
		}},
		{name: "deploy package", run: func() error {
			_, err := Deploy(t.Context(), &DeploySource{Bundle: b}, DeployOptions{})
			return err
		}},
		{name: "deploy bundle", run: func() error {
			_, err := Deploy(t.Context(), &DeploySource{Bundle: b}, DeployOptions{Packages: []string{"app"}})
			return err
		}},
		{name: "remove bundle", run: func() error {
			_, err := newZarfRemover(iostreams.IOStreams{}).removeBundle(
				t.Context(), b, []string{"core"}, removePackageOptions{},
			)
			return err
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.ErrorContains(t, tt.run(), "config is required")
		})
	}
}

func TestExtractedArtifactPackageLayoutLoaderPackageStagingRoot(t *testing.T) {
	tests := []struct {
		name   string
		ociDir string
		want   string
	}{
		{name: "empty OCI directory", want: ""},
		{name: "OCI directory", ociDir: "/workspace/oci", want: "/workspace"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			loader := &extractedArtifactPackageLayoutLoader{loader: &internalzarf.ExtractedArtifactPackageLayoutLoader{OCIDir: tt.ociDir}}
			assert.Equal(t, tt.want, loader.PackageStagingRoot(t.Context()))
		})
	}
}

func TestDeployMasksHookErrorWithoutDefaults(t *testing.T) {
	config := validValidationConfig()
	config.Variables = Variables{"token": "private-token"}
	config.SensitiveVariables = map[string]bool{"token": true}
	source := &DeploySource{Bundle: &spec.UDSBundle{
		UDS:      spec.UDSBlock{BundleAPIVersion: "uds.dev/v1alpha1"},
		Metadata: spec.Metadata{Name: "bundle"},
		Packages: []spec.Package{{Name: "pkg", Source: "pkg"}},
	}}
	_, err := Deploy(t.Context(), source, DeployOptions{
		Config: config, Force: true,
		BundleDeployHooks: BundleDeployHooks{PreDeploy: func(_ context.Context, _ *spec.UDSBundle, opts *DeployOptions) error {
			return fmt.Errorf("hook received %s", opts.Config.Variables["token"])
		}},
	})
	require.ErrorContains(t, err, "hook received ***")
	assert.NotContains(t, err.Error(), "private-token")
}
