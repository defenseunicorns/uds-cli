// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/defenseunicorns/uds-cli/internal/artifact"
	"github.com/defenseunicorns/uds-cli/internal/logger"
	udsoci "github.com/defenseunicorns/uds-cli/internal/oci"
	"github.com/defenseunicorns/uds-cli/internal/printer"
	"github.com/defenseunicorns/uds-cli/pkg/bundle"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	"github.com/spf13/cobra"
)

// DeployOptions holds options for artifact deployment.
type DeployOptions struct {
	BundlePath           string
	Packages             []string
	Force                bool
	Resume               bool
	Variables            []string
	SkipValuesValidation bool
	Config               *bundle.UDSBundleConfig
	Verification         VerifyOptions
	Printer              printer.ResourcePrinter

	flags      CLIFlags
	pullBundle func(context.Context, string, string, bundle.PullOptions) (*bundle.PullResult, error)
	runDeploy  deployRunnerFunc
	isUnsigned func(context.Context, string, *bundle.UDSBundleConfig) (bool, error)

	iostreams.IOStreams
}

// NewDeployOptions returns artifact deploy options with default values.
func NewDeployOptions(streams iostreams.IOStreams) *DeployOptions {
	return &DeployOptions{
		IOStreams:  streams,
		pullBundle: bundle.Pull,
		runDeploy:  runDeploy,
	}
}

// NewDeployCommand creates the artifact deploy command.
func NewDeployCommand(streams iostreams.IOStreams) *cobra.Command {
	o := NewDeployOptions(streams)

	cmd := &cobra.Command{
		Use:   "deploy <bundle-artifact>",
		Short: "Deploy a created bundle artifact to Kubernetes",
		Long: `Deploy a created UDS bundle artifact to a Kubernetes cluster.

The required bundle-artifact can be a local .tar.zst file or an OCI reference.
Local and pulled OCI artifacts are integrity-verified before package deployment.

Bundle directories and bundle.uds.hcl files are development
inputs and must use uds bundle dev deploy instead.`,
		Example: `  # Deploy a local bundle artifact
  uds bundle deploy uds-bundle-example-amd64-0.1.0.tar.zst

  # Pull and deploy an OCI bundle artifact
  uds bundle deploy oci://ghcr.io/example/bundle:1.0.0

  # Deploy selected packages with confirmation
  uds bundle deploy bundle.tar.zst --packages nginx,podinfo --prompt`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := o.Complete(cmd, args); err != nil {
				return err
			}
			if err := o.Validate(); err != nil {
				return err
			}
			return o.Run(cmd.Context())
		},
	}

	addDeployFlags(cmd, &o.Packages, &o.Force, &o.Resume, &o.Variables, &o.SkipValuesValidation)
	addVerificationFlags(cmd, &o.Verification, true)

	return WithHCLDiagnostics(cmd, &o.IOStreams)
}

func addDeployFlags(cmd *cobra.Command, packages *[]string, force *bool, resume *bool, variables *[]string, skipValuesValidation *bool) {
	cmd.Flags().StringSliceVarP(packages, "packages", "p", nil, "specific packages to deploy (comma-separated)")
	cmd.Flags().BoolVarP(force, "force", "f", false, "deploy packages even if their dependencies are not selected")
	cmd.Flags().BoolVarP(resume, "resume", "r", false, "skip packages already deployed successfully")
	cmd.Flags().StringArrayVarP(variables, "set", "s", nil, "set a deploy-time variable using key=value")
	cmd.Flags().BoolVar(skipValuesValidation, "skip-values-validation", false, "skip validating merged bundle values against values.schema.json")
	cmd.Flags().Bool("skip-architecture-check", false, "skip package-to-cluster architecture compatibility checks; intended for development and testing, not recommended for production")
}

// Complete fills artifact deploy options from command-line arguments.
func (o *DeployOptions) Complete(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		o.BundlePath = args[0]
	}
	o.flags = SnapshotFlags(cmd)
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	config, _, err := NewConfigResolver().resolveBase(ctx, o.IOStreams, o.flags)
	if err != nil {
		return err
	}
	o.Config = config
	o.Verification.Config = config

	p, err := ResolvePrinter(cmd)
	if err != nil {
		return err
	}
	o.Printer = p
	return nil
}

// Validate validates artifact deploy options without modifying state.
func (o *DeployOptions) Validate() error {
	if err := ValidateArtifactReference(o.BundlePath); err != nil {
		return err
	}
	if !o.Verification.SkipSignatureVerification {
		policy, err := o.Verification.policy()
		if err != nil && !o.Verification.isMissingPolicy(policy, err) {
			return err
		}
	}
	return nil
}

func (o *DeployOptions) policyForArtifactDeploy(ctx context.Context) (bundle.VerificationPolicy, error) {
	policy, err := o.Verification.policy()
	if err == nil || !o.Verification.isMissingPolicy(policy, err) {
		return policy, err
	}

	isUnsigned := o.isUnsigned
	if isUnsigned == nil {
		isUnsigned = func(ctx context.Context, source string, config *bundle.UDSBundleConfig) (bool, error) {
			return artifactIsUnsigned(ctx, source, config, o.IOStreams)
		}
	}
	unsigned, detectErr := isUnsigned(ctx, o.BundlePath, o.Config)
	if detectErr != nil {
		return policy, fmt.Errorf("checking bundle signature: %w", detectErr)
	}
	if !unsigned {
		return policy, err
	}

	return bundle.VerificationPolicy{}, errors.New("bundle is not signed, if you wish to deploy this unsigned bundle, re-run with --skip-signature-verification")
}

func artifactIsUnsigned(ctx context.Context, source string, config *bundle.UDSBundleConfig, streams iostreams.IOStreams) (bool, error) {
	metadata, err := artifact.OpenMetadataSource(ctx, source, toInternalConfig(config), streams)
	if err != nil {
		return false, err
	}
	_, err = metadata.FetchSignatureEvidence(ctx)
	if errors.Is(err, udsoci.ErrBundleSignatureNotFound) {
		return true, nil
	}
	return false, err
}

// Run executes local or OCI artifact deployment.
func (o *DeployOptions) Run(ctx context.Context) error {
	o.IOStreams = logger.Bind(o.IOStreams, o.flags.LogLevel)

	baseConfig, _, err := NewConfigResolver().resolveBase(ctx, o.IOStreams, o.flags)
	if err != nil {
		return err
	}
	if err := applySetVariables(ctx, baseConfig, o.Variables); err != nil {
		return err
	}
	o.Config = baseConfig
	if o.Verification.Config == nil {
		o.Verification.Config = baseConfig
	}
	o.IOStreams = logger.Bind(o.IOStreams, baseConfig.Options.LogLevel)

	o.Info("preparing bundle for deployment")
	policy := bundle.VerificationPolicy{}
	if !o.Verification.SkipSignatureVerification {
		policy, err = o.policyForArtifactDeploy(ctx)
		if err != nil {
			return err
		}
	}

	var result *bundle.DeployResult
	runner := o.runDeploy
	if runner == nil {
		runner = runDeploy
	}
	if isOCIReference(o.BundlePath) {
		result, err = o.runOCIArtifact(ctx, runner, policy)
	} else {
		if !o.Verification.SkipSignatureVerification {
			err = bundle.Verify(ctx, bundle.VerifyOptions{
				Source:  o.BundlePath,
				Policy:  policy,
				Config:  baseConfig,
				TmpDir:  baseConfig.Options.TmpDir,
				Streams: o.IOStreams,
			})
			if err != nil {
				return err
			}
		}
		result, err = runner(ctx, o.IOStreams, baseConfig, deployOptions{
			bundlePath:           o.BundlePath,
			packages:             o.Packages,
			force:                o.Force,
			resume:               o.Resume,
			prompt:               o.flags.Prompt,
			skipValuesValidation: o.SkipValuesValidation,
		})
	}
	if err != nil {
		return err
	}
	if result == nil {
		return nil
	}
	return o.Printer.PrintObj(result, o.Out())
}

func (o *DeployOptions) runOCIArtifact(ctx context.Context, runner deployRunnerFunc, policy bundle.VerificationPolicy) (*bundle.DeployResult, error) {
	o.Info("pulling bundle for deployment", "ref", o.BundlePath)
	outputDir, err := os.MkdirTemp(o.Config.Options.TmpDir, "uds-bundle-oci-deploy-*")
	if err != nil {
		return nil, fmt.Errorf("%w under %q: %w", ErrCreateWorkspace, o.Config.Options.TmpDir, err)
	}
	defer func() {
		if cleanupErr := os.RemoveAll(outputDir); cleanupErr != nil {
			o.Warn("failed to remove OCI deploy workspace", "path", outputDir, "error", cleanupErr)
		}
	}()

	pullBundle := o.pullBundle
	if pullBundle == nil {
		pullBundle = bundle.Pull
	}
	result, err := pullBundle(ctx, o.BundlePath, outputDir, bundle.PullOptions{
		Config:                    o.Config,
		Verification:              policy,
		SkipSignatureVerification: o.Verification.SkipSignatureVerification,
		Streams:                   o.IOStreams,
	})
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, fmt.Errorf("puller returned no result: %w", ErrPullBundle)
	}
	if result.OutputPath == "" {
		return nil, fmt.Errorf("puller returned an empty output path: %w", ErrPullBundle)
	}
	artifactPath, err := validatePulledArtifact(outputDir, result.OutputPath)
	if err != nil {
		return nil, fmt.Errorf("%w %q into %q: %w", ErrPullBundle, o.BundlePath, outputDir, err)
	}

	return runner(ctx, o.IOStreams, o.Config, deployOptions{
		bundlePath:           artifactPath,
		packages:             o.Packages,
		force:                o.Force,
		resume:               o.Resume,
		prompt:               o.flags.Prompt,
		skipValuesValidation: o.SkipValuesValidation,
	})
}

func validatePulledArtifact(workspace, outputPath string) (string, error) {
	resolvedWorkspace, err := filepath.EvalSymlinks(workspace)
	if err != nil {
		return "", fmt.Errorf("resolving pull workspace: %w: %w", ErrResolvePath, err)
	}
	resolvedArtifact, err := filepath.EvalSymlinks(outputPath)
	if err != nil {
		return "", fmt.Errorf("resolving pulled artifact: %w: %w", ErrResolvePath, err)
	}
	rel, err := filepath.Rel(resolvedWorkspace, resolvedArtifact)
	if err != nil {
		return "", fmt.Errorf("checking pulled artifact location: %w: %w", ErrUnsafePullOutput, err)
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("puller returned an artifact outside its workspace: %s: %w", outputPath, ErrUnsafePullOutput)
	}
	info, err := os.Stat(resolvedArtifact)
	if err != nil {
		return "", fmt.Errorf("checking pulled artifact: %w: %w", ErrInvalidPath, err)
	}
	if !info.Mode().IsRegular() || !isTarZst(resolvedArtifact) {
		return "", fmt.Errorf("puller returned a non-artifact output path: %s: %w", outputPath, ErrUnsafePullOutput)
	}
	return resolvedArtifact, nil
}
