// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package bundle

import (
	"errors"
	"fmt"
	"io"

	internalbundle "github.com/defenseunicorns/uds-cli/internal/bundle"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	"github.com/spf13/cobra"
)

// NewConfigCommand creates the bundle configuration parent command.
func NewConfigCommand(streams iostreams.IOStreams) *cobra.Command {
	cmd := &cobra.Command{Use: "config", Short: "Manage bundle configuration"}
	cmd.AddCommand(NewConfigRenderCommand(streams))
	return cmd
}

// NewConfigRenderCommand creates the command that renders a bundle configuration into static HCL.
func NewConfigRenderCommand(streams iostreams.IOStreams) *cobra.Command {
	var output string
	var force, includeSensitive bool
	cmd := &cobra.Command{
		Use:   "render <config.uds.hcl>",
		Short: "Render a bundle configuration",
		Long: `Evaluate a bundle configuration into static HCL without merging defaults.

Values marked with sensitive(), including nested values, require both
--include-sensitive and --output-file. The file retains sensitive() wrappers
but stores the values as plaintext.

Use --output-file to write to a file instead of stdout. Even unmarked file()
contents can contain plaintext secrets.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("output") {
				return errors.New("--output is not supported by config render; use --output-file")
			}
			if cmd.Flags().Changed("output-file") && output == "" {
				return errors.New("--output-file must not be empty")
			}
			if includeSensitive && output == "" {
				return errors.New("--include-sensitive requires --output-file")
			}
			result, err := internalbundle.RenderBundleConfigFile(args[0], includeSensitive)
			if errors.Is(err, internalbundle.ErrSensitiveConfigOutput) {
				return fmt.Errorf("render config: %w; use --include-sensitive and --output-file", err)
			}
			if err != nil {
				return fmt.Errorf("render config: %w", err)
			}
			if output == "" {
				n, err := streams.Out().Write(result)
				if err != nil {
					return fmt.Errorf("write rendered config: %w", err)
				}
				if n != len(result) {
					return fmt.Errorf("write rendered config: %w", io.ErrShortWrite)
				}
				return nil
			}
			cleanupWarning, err := internalbundle.PublishRenderedConfig(args[0], output, result, force)
			if cleanupWarning != nil {
				// Do not report a command failure after the output was published.
				_, _ = fmt.Fprintf(streams.ErrOut(), "warning: %v\n", cleanupWarning)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&output, "output-file", "", "write rendered config to a file instead of stdout")
	cmd.Flags().BoolVar(&includeSensitive, "include-sensitive", false, "allow marked sensitive values in file output (requires --output-file)")
	cmd.Flags().BoolVar(&force, "force", false, "replace an existing output file")
	return cmd
}
