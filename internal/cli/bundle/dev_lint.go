// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/defenseunicorns/uds-cli/internal/bundle/analysis"
	bundlepkg "github.com/defenseunicorns/uds-cli/pkg/bundle"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	"github.com/spf13/cobra"
)

// DevLintOptions holds CLI inputs for checking a saved bundle definition.
type DevLintOptions struct {
	BundlePath string
	Config     *bundlepkg.UDSBundleConfig
	Output     string
	iostreams.IOStreams

	configPath        string
	configFlagChanged bool
}

// NewDevLintOptions returns options for the dev lint command.
func NewDevLintOptions(streams iostreams.IOStreams) *DevLintOptions {
	return &DevLintOptions{IOStreams: streams}
}

// NewDevLintCommand creates the single-bundle source lint command.
func NewDevLintCommand(streams iostreams.IOStreams) *cobra.Command {
	o := NewDevLintOptions(streams)
	cmd := &cobra.Command{
		Use:   "lint [bundle-definition]",
		Short: "Check a bundle definition and its values templates",
		Long: `Check a saved bundle definition without building or deploying it.

Accepts a directory containing bundle.uds.hcl or a direct definition path;
defaults to the current directory. Nested bundles are not searched.
Adjacent defaults.uds.hcl loads automatically; config loads only with --config.
Lint checks that referenced values files exist and contain valid template syntax,
but does not execute templates or require deployment variables.
Lint prints text output and rejects non-text output formats.`,
		Args: cobra.MaximumNArgs(1),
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
	return WithHCLDiagnostics(cmd, &o.IOStreams)
}

// Complete collects CLI settings and resolves the base configuration.
func (o *DevLintOptions) Complete(cmd *cobra.Command, args []string) error {
	o.BundlePath = "."
	if len(args) > 0 {
		o.BundlePath = args[0]
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	flags := SnapshotFlags(cmd)
	config, configPath, err := NewConfigResolver().resolveBase(ctx, o.IOStreams, flags)
	if err != nil {
		return err
	}
	o.Config = config
	o.configPath = configPath
	if flag := cmd.Flag("config"); flag != nil {
		o.configFlagChanged = flag.Changed
	}
	if flag := cmd.Flag("output"); flag != nil {
		o.Output = flag.Value.String()
	}
	return nil
}

// Validate checks lint-specific CLI inputs.
func (o *DevLintOptions) Validate() error {
	if strings.TrimSpace(o.BundlePath) == "" {
		return fmt.Errorf("bundle path must not be empty: %w", ErrInvalidArgument)
	}
	if o.configFlagChanged && strings.TrimSpace(o.configPath) == "" {
		return fmt.Errorf("--config must not be empty: %w", ErrInvalidArgument)
	}
	if o.Output != "text" {
		return fmt.Errorf("--output %q is not supported by bundle dev lint; use text: %w", o.Output, ErrInvalidArgument)
	}
	return ValidateBundlePath(o.BundlePath)
}

// Run checks sources, prints their diagnostics, and returns a failure when found.
func (o *DevLintOptions) Run(ctx context.Context) error {
	diagnostics, err := analysis.Lint(ctx, o.BundlePath, o.Config.Options.Architecture)
	if err != nil {
		return err
	}
	if len(diagnostics) == 0 {
		_, err := fmt.Fprintln(o.Out(), "No issues found.")
		return err
	}
	cwd, cwdErr := os.Getwd()
	for _, diagnostic := range diagnostics {
		path := diagnostic.Path
		if cwdErr == nil {
			if relative, err := filepath.Rel(cwd, path); err == nil && filepath.IsLocal(relative) {
				path = relative
			}
		}
		location := filepath.ToSlash(path)
		if diagnostic.Line > 0 {
			location += fmt.Sprintf(":%d", diagnostic.Line)
			if diagnostic.Column > 0 {
				location += fmt.Sprintf(":%d", diagnostic.Column)
			}
		}
		if _, err := fmt.Fprintf(o.Out(), "%s: %s\n", location, diagnostic.Message); err != nil {
			return fmt.Errorf("write lint result: %w", err)
		}
	}
	return fmt.Errorf("lint found %d error(s): %w", len(diagnostics), ErrLintFailed)
}
