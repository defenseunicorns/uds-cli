// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

// Package bundle implements UDS bundle deployment functionality.
package bundle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/defenseunicorns/uds-cli/internal/artifact"
	bundleinternal "github.com/defenseunicorns/uds-cli/internal/bundle"
	"github.com/defenseunicorns/uds-cli/internal/logger"
	"github.com/defenseunicorns/uds-cli/internal/redact"
	internalzarf "github.com/defenseunicorns/uds-cli/internal/zarf"
	"github.com/defenseunicorns/uds-cli/pkg/bundle/spec"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	"github.com/zarf-dev/zarf/src/pkg/packager"
	"github.com/zarf-dev/zarf/src/pkg/packager/layout"
	oras "oras.land/oras-go/v2"
)

// DeployPackageOptions contains package deployment context passed to hooks.
type DeployPackageOptions struct {
	// Config supplies variables, temporary-directory settings, and logging
	// configuration. Deploy populates it from DeployOptions.Config.
	Config             *UDSBundleConfig
	BundleDir          string
	PackageDeployHooks PackageDeployHooks
	// IsPartial reports whether the loaded layout omits checksum-referenced layers.
	IsPartial bool
	Streams   iostreams.IOStreams
}

// ZarfPackageLayoutLoadOptions carries options for loading a Zarf package layout.
type ZarfPackageLayoutLoadOptions struct {
	Streams   iostreams.IOStreams
	IsPartial bool
}

// ZarfPackageLayoutLoader prepares a Zarf package layout for a bundle package.
// Implementations must stage a complete Zarf package in dstDir. They may pull
// from pkg.Source, copy from an extracted bundle artifact, or populate dstDir
// from another source. The adapter loads the staged package to preserve Zarf's
// private deployment state before applying supported public layout mutations.
// An empty Layout.PackageDefinition.Metadata.Name leaves the staged name intact.
type ZarfPackageLayoutLoader interface {
	LoadPackageLayout(ctx context.Context, pkg *spec.Package, dstDir string, opts ZarfPackageLayoutLoadOptions) (*ZarfPackageLayoutLoadResult, error)
}

// ZarfPackageLayoutLoadResult contains a loaded layout and metadata discovered while loading it.
type ZarfPackageLayoutLoadResult struct {
	Layout    ZarfPackageLayout
	IsPartial bool
}

// PackageDeployHooks provides deployment process extensibility on a per-package basis.
type PackageDeployHooks struct {
	// PreDeploy enables customization just before a package deploys. It runs after
	// layout loading and before the cluster deploy. Changes to
	// pkgLayout.PackageDefinition.Metadata.Name, Metadata.Annotations, and
	// Components are copied to the loaded Zarf layout before deployment. Other
	// definition fields, including Metadata.Version and Variables, cannot be
	// changed through this hook. Changes to packageOpts.Config, BundleDir,
	// IsPartial, and Streams are applied before deployment, except that changes to
	// Config.Options.ZarfInit are rejected. A non-nil error aborts the package
	// deploy; the cluster deploy is not called and PostDeploy is skipped.
	//
	// Zarf init options are shared by all init packages in this deployment.
	// To change them, use the bundle-level [BundleDeployHooks.PreDeploy] hook,
	// which runs before any per-package hooks.
	//
	// PreDeploy and PostDeploy are captured before PreDeploy runs, so changing
	// packageOpts.PackageDeployHooks here has no effect. Use
	// BundleDeployHooks.PreDeploy to install per-package hooks dynamically.
	//
	// PreDeploy may run concurrently with PreDeploy for other packages in the
	// same DAG level; implementations must be concurrency-safe.
	PreDeploy func(ctx context.Context, pkg *spec.Package, pkgLayout *ZarfPackageLayout, packageOpts *DeployPackageOptions) error

	// PostDeploy enables tracking successfully deployed packages. It runs after a
	// successful cluster deploy and is not called when PreDeploy or deployment
	// returns an error. It may run concurrently with PostDeploy for other
	// packages in the same DAG level; implementations must be concurrency-safe.
	PostDeploy func(ctx context.Context, pkg *spec.Package) error
}

// BundleDeployHooks provides deployment process extensibility at the bundle scope.
type BundleDeployHooks struct {
	// PreDeploy runs once after the source is prepared and packages are selected,
	// but before any package deploys. The hook can update opts.Config or install
	// per-package hooks through opts.PackageDeployHooks. Any Zarf init options
	// set here apply to all init packages in the deployment.
	//
	// Deploy validates the resulting configuration before deploying packages.
	// The hook cannot change the prepared source, package selection, or which
	// bundle hooks run. If PreDeploy returns an error, no packages are deployed
	// and PostDeploy is skipped.
	PreDeploy func(ctx context.Context, b *spec.UDSBundle, opts *DeployOptions) error
	// PostDeploy runs once after every selected package deploys successfully.
	PostDeploy func(ctx context.Context, b *spec.UDSBundle) error
}

// DeploySource abstracts the bundle definition, optional parsed bundle, and
// source-specific package loading behavior. It owns temporary resources created
// while preparing an artifact source.
type DeploySource struct {
	// BundlePath is the absolute path to the bundle definition file (bundle.uds.hcl).
	BundlePath string
	// DefaultsPath is an optional defaults.uds.hcl path associated with the source.
	DefaultsPath string
	// ValuesSchema is the optional bundle values schema in JSON. When nil and
	// declared by the bundle, Deploy reads the adjacent values.schema.json file.
	ValuesSchema []byte
	// Bundle is an optional parsed bundle. Prepared artifact sources populate it
	// with deploy-ready values file paths; nil means Deploy parses BundlePath.
	Bundle *spec.UDSBundle
	// Loader overrides how package layouts are obtained; nil means use the default source loader.
	Loader ZarfPackageLayoutLoader

	sensitiveValues  []string // marks discovered while preparing an artifact in a separate operation
	packageZarfNames map[string]string
	resumePrepared   bool
	requiresLoader   bool
	close            func() error
}

// Close releases any temporary resources allocated during source preparation.
func (s *DeploySource) Close() error {
	if s == nil || s.close == nil {
		return nil
	}
	return s.close()
}

// DeployOptions contains options for deploying an entire bundle.
type DeployOptions struct {
	Config   *UDSBundleConfig
	Packages []string
	// ZarfTimeout limits Helm and component health-check operations in each package.
	// Zero uses Zarf's default.
	ZarfTimeout time.Duration
	// ZarfRetries is the maximum number of attempts for Zarf retryable operations.
	// Zero uses Zarf's default; one disables retries.
	ZarfRetries int
	// Force bypasses ValidateDeploySafety, allowing selected packages to deploy
	// even when required dependencies are absent.
	Force bool
	// Resume skips packages already recorded by Zarf as the exact intended deployment.
	Resume bool
	// SkipValuesValidation skips validating merged bundle values against the values schema.
	SkipValuesValidation bool
	BundleDeployHooks    BundleDeployHooks
	PackageDeployHooks   PackageDeployHooks
	Streams              iostreams.IOStreams
}

// DeployResult represents the output of a bundle deploy operation.
type DeployResult struct {
	BundleName string                `json:"bundleName" yaml:"bundleName" text:"Bundle Name"`
	Packages   []DeployPackageResult `json:"packages" yaml:"packages" text:"Packages"`
}

// DeployPackageResult represents a package successfully deployed as part of a bundle.
type DeployPackageResult struct {
	Name string `json:"name" yaml:"name" text:"Name"`
}

// Deploy deploys a UDS bundle to a Kubernetes cluster.
// It delegates bundle-level deployment (DAG traversal, ordering, parallelism,
// and concurrency limits) to the deployment adapter.
// Sensitive backend deployments redact exact known values in process-wide standard
// Go logs without serializing deployments. Transformed values may not match.
// Callers must not reconfigure global logging during deployment.
func Deploy(ctx context.Context, source *DeploySource, opts DeployOptions) (*DeployResult, error) {
	ctx, scope := redact.Bind(ctx, &opts.Streams)
	if opts.Config != nil && len(opts.Config.SensitiveVariables) > 0 {
		scope.Add(toInternalVariables(opts.Config.Variables).SensitiveValues(opts.Config.SensitiveVariables)...)
	}
	if source != nil {
		scope.Add(source.sensitiveValues...)
	}
	if err := opts.Validate(); err != nil {
		return nil, scope.Error(err)
	}
	if source == nil {
		return nil, scope.Errorf("source is required: %w", ErrSourceRequired)
	}
	if source.BundlePath == "" && source.Bundle == nil {
		return nil, scope.Errorf("source must provide BundlePath or Bundle: %w", ErrBundleInputRequired)
	}
	if source.requiresLoader && source.Loader == nil {
		return nil, scope.Error(ErrPackageLayoutLoaderRequired)
	}
	if source.DefaultsPath != "" {
		config, err := applyEmbeddedDefaults(ctx, opts.Config, source.DefaultsPath, source.Loader != nil)
		if err != nil {
			return nil, scope.Errorf("%w: applying embedded defaults: %w", ErrDeployBundle, err)
		}
		opts.Config = config
	}

	s := logger.Bind(opts.Streams, opts.Config.Options.LogLevel)

	b := source.Bundle
	if b == nil {
		s.Debug("parsing bundle", "path", source.BundlePath)
		var err error
		if source.Loader != nil {
			var bundleBytes []byte
			bundleBytes, err = os.ReadFile(source.BundlePath)
			if err == nil {
				b, err = bundleinternal.NewHCLParser(opts.Config.Options.Architecture, s).ParseBundleBytes(ctx, bundleBytes)
			}
		} else {
			b, err = parseBundleFile(ctx, opts.Config.Options.Architecture, s, source.BundlePath)
		}
		if err != nil {
			return nil, scope.Errorf("%w: failed to parse bundle: %w", ErrDeployBundle, err)
		}
		s.Debug("bundle parsed", "name", b.Metadata.Name, "packages", len(b.Packages))
	}
	if err := b.Validate(); err != nil {
		return nil, scope.Errorf("%w: bundle validation failed: %w", ErrDeployBundle, err)
	}
	if opts.SkipValuesValidation {
		s.Warn("skipping bundle values validation")
	} else {
		schemaData := source.ValuesSchema
		if schemaData == nil && b.Metadata.Values.Schema != "" {
			if source.BundlePath == "" {
				return nil, scope.Errorf("%w: bundle path is required to read %s", ErrDeployBundle, bundleinternal.ValuesSchemaFileName)
			}
			var err error
			schemaData, err = bundleinternal.ReadValuesSchemaFile(filepath.Dir(source.BundlePath))
			if err != nil {
				return nil, scope.Errorf("%w: loading values schema: %w", ErrDeployBundle, err)
			}
		}
		if err := ValidateAgainstValuesSchema(ctx, schemaData, opts.Config.Variables); err != nil {
			return nil, scope.Errorf("%w: %w", ErrDeployBundle, err)
		}
	}
	if !opts.Force {
		if err := validateDeploySafety(ctx, s, b, opts.Packages); err != nil {
			return nil, scope.Errorf("%w: unable to deploy safely: %w", ErrDeployBundle, err)
		}
	}
	if opts.Resume && !source.resumePrepared {
		return nil, scope.Errorf("%w: call PrepareDeploySource before deploying with resume", ErrResumeSourceNotPrepared)
	}

	deployer := newZarfDeployer(s, source.Loader)
	result, err := deployer.deployBundle(ctx, b, opts, source)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && !errors.Is(err, ctxErr) {
			err = errors.Join(err, ctxErr)
		}
		return result, scope.Errorf("%w %q: %w", ErrDeployBundle, b.Metadata.Name, err)
	}
	if err := ctx.Err(); err != nil {
		return result, scope.Errorf("%w %q: %w", ErrDeployBundle, b.Metadata.Name, err)
	}
	if result == nil {
		return nil, scope.Errorf("%w: deployer returned no result", ErrDeployBundle)
	}
	s.Info("bundle deployed", "name", result.BundleName, "packages", len(result.Packages))
	return result, nil
}

type zarfDeployer struct {
	deployer *internalzarf.ZarfDeployer
	streams  iostreams.IOStreams
}

func newZarfDeployer(streams iostreams.IOStreams, loader ZarfPackageLayoutLoader) *zarfDeployer {
	var internalLoader internalzarf.PackageLayoutLoader
	if loader != nil {
		internalLoader = packageLayoutLoaderAdapter{loader: loader}
	}
	return &zarfDeployer{deployer: internalzarf.NewZarfDeployer(streams, internalLoader), streams: streams}
}

func (d *zarfDeployer) deployBundle(ctx context.Context, b *spec.UDSBundle, opts DeployOptions, source *DeploySource) (*DeployResult, error) {
	if err := validateDirectDeployOptions(opts, b); err != nil {
		return nil, err
	}
	if source == nil && !opts.Force {
		if err := validateDeploySafety(ctx, d.streams, b, opts.Packages); err != nil {
			return nil, err
		}
	}
	internalOpts := toZarfDeployOptions(opts, source)
	if opts.Resume && source != nil {
		switch loader := source.Loader.(type) {
		case nil:
			sourceLoader := internalzarf.NewSourcePackageLayoutLoader(*toZarfConfig(opts.Config).Options, filepath.Dir(source.BundlePath))
			d.deployer.Loader = sourceLoader
			internalOpts.SpecLoader = sourceLoader
		case *extractedArtifactPackageLayoutLoader:
			internalOpts.SpecLoader = loader.loader
		}
	}
	result, err := d.deployer.DeployBundle(ctx, b, internalOpts)
	if result == nil {
		return nil, err
	}
	packages := make([]DeployPackageResult, len(result.Packages))
	for i, name := range result.Packages {
		packages[i] = DeployPackageResult{Name: name}
	}
	return &DeployResult{BundleName: result.BundleName, Packages: packages}, err
}

func validateDirectDeployOptions(opts DeployOptions, b *spec.UDSBundle) error {
	if err := validateConfig(opts.Config); err != nil {
		return err
	}
	if b == nil {
		return fmt.Errorf("bundle is required")
	}
	return nil
}

func toZarfConfig(cfg *UDSBundleConfig) *internalzarf.UDSBundleConfig {
	if cfg == nil {
		return nil
	}
	var options *bundleinternal.ConfigOptions
	if cfg.Options != nil {
		converted := toInternalConfigOptions(*cfg.Options)
		options = &converted
	}
	return &internalzarf.UDSBundleConfig{Options: options, Variables: toInternalVariables(cfg.Variables), SensitiveVariables: cfg.SensitiveVariables}
}

func fromZarfConfig(cfg *internalzarf.UDSBundleConfig) *UDSBundleConfig {
	if cfg == nil {
		return nil
	}
	var options *ConfigOptions
	if cfg.Options != nil {
		converted := fromInternalConfigOptions(*cfg.Options)
		options = &converted
	}
	return &UDSBundleConfig{Options: options, Variables: fromInternalVariables(cfg.Variables), SensitiveVariables: cfg.SensitiveVariables}
}

func toZarfDeployPackageOptions(opts DeployPackageOptions) internalzarf.DeployPackageOptions {
	return internalzarf.DeployPackageOptions{
		Config:             toZarfConfig(opts.Config),
		BundleDir:          opts.BundleDir,
		PackageDeployHooks: toZarfPackageHooks(opts.PackageDeployHooks),
		IsPartial:          opts.IsPartial,
		Streams:            opts.Streams,
	}
}

func fromZarfDeployPackageOptions(opts internalzarf.DeployPackageOptions) DeployPackageOptions {
	return DeployPackageOptions{
		Config:    fromZarfConfig(opts.Config),
		BundleDir: opts.BundleDir,
		IsPartial: opts.IsPartial,
		Streams:   opts.Streams,
	}
}

func toZarfPackageHooks(hooks PackageDeployHooks) internalzarf.PackageDeployHooks {
	var result internalzarf.PackageDeployHooks
	if hooks.PreDeploy != nil {
		result.PreDeploy = func(ctx context.Context, pkg *spec.Package, pkgLayout *layout.PackageLayout, _ *packager.DeployOptions, internalOpts *internalzarf.DeployPackageOptions) error {
			publicOpts := fromZarfDeployPackageOptions(*internalOpts)
			publicOpts.PackageDeployHooks = hooks
			publicLayout := fromZarfPackageLayout(pkgLayout)
			err := hooks.PreDeploy(ctx, pkg, publicLayout, &publicOpts)
			if applyErr := applyPublicPackageLayout(pkgLayout, publicLayout); applyErr != nil {
				return applyErr
			}
			if err != nil {
				return err
			}
			if internalOpts.Config != nil {
				if configErr := validateConfig(publicOpts.Config); configErr != nil {
					return configErr
				}
			}
			config := toZarfConfig(publicOpts.Config)
			// verify pre-deploy hooks did not modify zarf init
			if internalOpts.Config != nil && internalOpts.Config.Options != nil {
				before, after := internalOpts.Config.Options.ZarfInit, config.Options.ZarfInit
				addedOrRemoved := (before == nil) != (after == nil)
				valuesChanged := before != nil && after != nil && *before != *after
				if addedOrRemoved || valuesChanged {
					return fmt.Errorf("%w; use BundleDeployHooks.PreDeploy: %w", ErrPackageHookChangedZarfInit, ErrInvalidConfig)
				}
			}
			internalOpts.Config = config
			internalOpts.BundleDir = publicOpts.BundleDir
			internalOpts.PackageDeployHooks = toZarfPackageHooks(publicOpts.PackageDeployHooks)
			internalOpts.IsPartial = publicOpts.IsPartial
			internalOpts.Streams = publicOpts.Streams
			return nil
		}
	}
	result.PostDeploy = hooks.PostDeploy
	return result
}

func toZarfDeployOptions(opts DeployOptions, source *DeploySource) internalzarf.DeployOptions {
	bundlePath := ""
	bundleDir := ""
	if source != nil {
		bundlePath = source.BundlePath
		bundleDir = filepath.Dir(source.BundlePath)
	}
	internal := internalzarf.DeployOptions{
		Config:             toZarfConfig(opts.Config),
		BundlePath:         bundlePath,
		BundleDir:          bundleDir,
		Packages:           opts.Packages,
		Resume:             opts.Resume,
		ZarfTimeout:        opts.ZarfTimeout,
		ZarfRetries:        opts.ZarfRetries,
		PackageDeployHooks: toZarfPackageHooks(opts.PackageDeployHooks),
	}
	if opts.BundleDeployHooks.PreDeploy != nil {
		internal.BundleDeployHooks.PreDeploy = func(ctx context.Context, b *spec.UDSBundle, internalOpts *internalzarf.DeployOptions) error {
			publicOpts := opts
			publicOpts.Config = fromZarfConfig(internalOpts.Config)
			publicOpts.Packages = internalOpts.Packages
			if err := opts.BundleDeployHooks.PreDeploy(ctx, b, &publicOpts); err != nil {
				return err
			}
			if err := validateConfig(publicOpts.Config); err != nil {
				return err
			}
			internalOpts.Config = toZarfConfig(publicOpts.Config)
			internalOpts.PackageDeployHooks = toZarfPackageHooks(publicOpts.PackageDeployHooks)
			return nil
		}
	}
	internal.BundleDeployHooks.PostDeploy = opts.BundleDeployHooks.PostDeploy
	return internal
}

func applyEmbeddedDefaults(ctx context.Context, config *UDSBundleConfig, defaultsPath string, artifactSource bool) (*UDSBundleConfig, error) {
	var (
		defaults  bundleinternal.Variables
		sensitive map[string]bool
		err       error
	)
	if config == nil {
		return nil, fmt.Errorf("config must not be nil")
	}
	if !artifactSource {
		defaults, sensitive, err = bundleinternal.ParseDefaults(ctx, defaultsPath)
		if err != nil {
			return nil, fmt.Errorf("loading embedded defaults: %w", err)
		}
	} else {
		defaultsData, err := os.ReadFile(defaultsPath)
		if err != nil {
			return nil, fmt.Errorf("loading embedded defaults: %w", err)
		}
		defaults, sensitive, err = bundleinternal.ParseDefaultsBytes(ctx, defaultsData)
		if err != nil {
			return nil, fmt.Errorf("loading embedded defaults: %w", err)
		}
	}
	merged := *config
	resolved := bundleinternal.MergeVariables(defaults, toInternalVariables(config.Variables))
	merged.Variables = fromInternalVariables(resolved)
	merged.SensitiveVariables = bundleinternal.MergeSensitiveVariables(sensitive, config.SensitiveVariables)
	redact.FromContext(ctx).Add(resolved.SensitiveValues(merged.SensitiveVariables)...)
	return &merged, nil
}

func fromInternalVariables(variables bundleinternal.Variables) Variables {
	if variables == nil {
		return nil
	}
	result := make(Variables, len(variables))
	for key, value := range variables {
		result[key] = fromInternalVariableValue(value)
	}
	return result
}

func fromInternalVariableValue(value any) any {
	switch value := value.(type) {
	case bundleinternal.Variables:
		return fromInternalVariables(value)
	case map[string]any:
		return fromInternalVariables(bundleinternal.Variables(value))
	case []any:
		result := make([]any, len(value))
		for i, item := range value {
			result[i] = fromInternalVariableValue(item)
		}
		return result
	default:
		return value
	}
}

// PrepareDeploySource prepares a bundle directory or verified tar.zst artifact.
func PrepareDeploySource(ctx context.Context, streams iostreams.IOStreams, path, tmpDir, architecture string) (*DeploySource, error) {
	ctx, scope := redact.Bind(ctx, &streams)
	if path == "" {
		return nil, scope.Errorf("path must not be empty: %w", ErrSourceRequired)
	}
	if !artifact.IsTarZst(path) {
		bundlePath, err := filepath.Abs(bundleinternal.ResolveBundlePath(path))
		if err != nil {
			return nil, scope.Errorf("%w: resolving bundle path: %w", ErrPrepareDeploySource, err)
		}
		defaultsPath, err := bundleinternal.AdjacentDefaultsPath(filepath.Dir(bundlePath))
		if err != nil {
			return nil, scope.Errorf("%w: discovering adjacent defaults: %w", ErrPrepareDeploySource, err)
		}
		return &DeploySource{BundlePath: bundlePath, DefaultsPath: defaultsPath, resumePrepared: true}, nil
	}

	if tmpDir == "" {
		tmpDir = os.TempDir()
	}
	tmpDir, err := filepath.Abs(tmpDir)
	if err != nil {
		return nil, scope.Errorf("%w: resolving temporary directory: %w", ErrPrepareDeploySource, err)
	}
	workspaceDir, err := os.MkdirTemp(tmpDir, "uds-bundle-deploy-*")
	if err != nil {
		return nil, scope.Errorf("%w: creating workspace for bundle artifact: %w", ErrPrepareDeploySource, err)
	}
	cleanup := func() error { return os.RemoveAll(workspaceDir) }
	extracted, err := artifact.ExtractArtifact(ctx, streams, path, workspaceDir)
	if err != nil {
		_ = cleanup()
		return nil, scope.Errorf("%w: extracting bundle artifact: %w", ErrPrepareDeploySource, err)
	}
	bundleBytes, err := os.ReadFile(extracted.BundleDefPath)
	if err != nil {
		_ = cleanup()
		return nil, scope.Errorf("%w: reading extracted bundle definition: %w", ErrPrepareDeploySource, err)
	}
	preparedBundle, err := bundleinternal.NewHCLParser(architecture, streams).ParseBundleBytes(ctx, bundleBytes)
	if err != nil {
		_ = cleanup()
		return nil, scope.Errorf("%w: parsing extracted bundle definition: %w", ErrPrepareDeploySource, err)
	}
	defaultsPath, err := prepareMaterializedBundle(preparedBundle, extracted, path, "artifact")
	if err != nil {
		_ = cleanup()
		return nil, scope.Error(err)
	}

	artifactLoader := &extractedArtifactPackageLayoutLoader{loader: &internalzarf.ExtractedArtifactPackageLayoutLoader{
		OCIDir: extracted.OCIDir, PackageManifests: extracted.PackageManifests,
	}}
	source := &DeploySource{
		BundlePath:       extracted.BundleDefPath,
		DefaultsPath:     defaultsPath,
		Bundle:           preparedBundle,
		sensitiveValues:  scope.Values(),
		Loader:           artifactLoader,
		packageZarfNames: extracted.PackageZarfNames,
		resumePrepared:   true,
		close:            cleanup,
	}
	return source, nil
}

// TargetDeploySourceOptions configures preparation from a read-only ORAS target.
type TargetDeploySourceOptions struct {
	Target oras.ReadOnlyTarget
	// Reference is a tag or digest understood by Target, not a full OCI URL.
	Reference string
	// Loader stages and verifies package layouts; it must be non-nil.
	Loader ZarfPackageLayoutLoader
	// TmpDir is the parent for a private workspace; empty uses os.TempDir.
	TmpDir string
	// Architecture selects the bundle child index; empty uses runtime.GOARCH.
	Architecture string
}

// PrepareDeploySourceFromTarget prepares a bundle from a read-only ORAS target.
// Close the returned source after use. Resume is not supported.
func PrepareDeploySourceFromTarget(ctx context.Context, streams iostreams.IOStreams, opts TargetDeploySourceOptions) (*DeploySource, error) {
	ctx, scope := redact.Bind(ctx, &streams)
	if opts.Target == nil {
		return nil, scope.Errorf("target is required: %w", ErrSourceRequired)
	}
	if opts.Reference == "" {
		return nil, scope.Errorf("reference is required: %w", ErrSourceRequired)
	}
	if opts.Loader == nil {
		return nil, scope.Error(ErrPackageLayoutLoaderRequired)
	}

	tmpDir := opts.TmpDir
	if tmpDir == "" {
		tmpDir = os.TempDir()
	}
	tmpDir, err := filepath.Abs(tmpDir)
	if err != nil {
		return nil, scope.Errorf("%w: resolving temporary directory: %w", ErrPrepareDeploySource, err)
	}
	workspaceDir, err := os.MkdirTemp(tmpDir, "uds-bundle-deploy-*")
	if err != nil {
		return nil, scope.Errorf("%w: creating workspace for bundle target: %w", ErrPrepareDeploySource, err)
	}
	cleanup := func() error { return os.RemoveAll(workspaceDir) }
	extracted, preparedBundle, err := artifact.MaterializeTargetDefinition(ctx, streams, opts.Target, opts.Reference, opts.Architecture, workspaceDir)
	if err != nil {
		_ = cleanup()
		return nil, scope.Errorf("%w: reading bundle target %q: %w", ErrPrepareDeploySource, opts.Reference, err)
	}
	defaultsPath, err := prepareMaterializedBundle(preparedBundle, extracted, opts.Reference, "target")
	if err != nil {
		_ = cleanup()
		return nil, scope.Error(err)
	}
	return &DeploySource{
		BundlePath:      extracted.BundleDefPath,
		DefaultsPath:    defaultsPath,
		Bundle:          preparedBundle,
		sensitiveValues: scope.Values(),
		Loader:          opts.Loader,
		requiresLoader:  true,
		close:           cleanup,
	}, nil
}

func prepareMaterializedBundle(preparedBundle *spec.UDSBundle, extracted *artifact.ExtractedBundle, source, kind string) (string, error) {
	valuesOverride, err := extracted.ValuesFilesByPackage()
	if err != nil {
		return "", fmt.Errorf("%w: collecting values files from %s: %w", ErrPrepareDeploySource, kind, err)
	}
	if err := applyArtifactValuesFiles(preparedBundle, valuesOverride, extracted.Dir); err != nil {
		return "", fmt.Errorf("%w from %q: %w", ErrPrepareDeploySource, source, err)
	}
	defaultsPath, err := bundleinternal.AdjacentDefaultsPath(filepath.Dir(extracted.BundleDefPath))
	if err != nil {
		return "", fmt.Errorf("%w: discovering adjacent defaults: %w", ErrPrepareDeploySource, err)
	}
	return defaultsPath, nil
}

func applyArtifactValuesFiles(b *spec.UDSBundle, valuesByPackage map[string][]string, bundleDir string) error {
	for i := range b.Packages {
		paths := valuesByPackage[b.Packages[i].Name]
		b.Packages[i].ValuesFiles = nil
		if paths == nil {
			continue
		}
		b.Packages[i].ValuesFiles = make([]string, len(paths))
		for j, path := range paths {
			var err error
			b.Packages[i].ValuesFiles[j], err = filepath.Rel(bundleDir, path)
			if err != nil {
				return fmt.Errorf("relating extracted values file path: %w", err)
			}
		}
	}
	return nil
}
