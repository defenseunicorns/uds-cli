// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package packagecli

import (
	"context"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/defenseunicorns/uds-cli/internal/cli/terminal"
	"github.com/defenseunicorns/uds-cli/internal/zarf/modify"
	"github.com/defenseunicorns/uds-cli/pkg/iostreams"
	gitdiff "github.com/go-git/go-git/v5/plumbing/format/diff"
	"github.com/spf13/cobra"
)

// NewDiffCommand creates the package source change-report command.
func NewDiffCommand(streams iostreams.IOStreams) *cobra.Command {
	var noColor bool
	cmd := &cobra.Command{
		Use:   "diff <source-dir>",
		Short: "[alpha] Report changes against the disassembled package baseline",
		Long: "[alpha] Report local source changes without the original package or network access. " +
			"The report can include sensitive baseline text, including deleted content. " +
			"Both clean and changed reports return success.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			result, err := modify.Diff(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return printDiffReport(cmd.Context(), streams.Out(), result, streams.IsOutTerminal(), noColor)
		},
	}
	cmd.Flags().BoolVar(&noColor, "no-color", false, "disable color output")
	return cmd
}

func printDiffReport(ctx context.Context, out io.Writer, result modify.DiffResult, isTerminal, noColor bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var escape func(string) string
	if isTerminal {
		escape = terminal.EscapeText
	}
	var colors gitdiff.ColorConfig
	if isTerminal && !noColor {
		colors = gitdiff.NewColorConfig()
		colors[gitdiff.Func] = colors[gitdiff.Frag]
	}
	if _, err := fmt.Fprintf(out, "Package source: %q\nPackage digest: %s\n", result.SourceHint, result.PackageDigest); err != nil {
		return err
	}
	if len(result.Changes) == 0 {
		_, err := io.WriteString(out, "\nNo changes.\n")
		return err
	}
	encoder := gitdiff.NewUnifiedEncoder(out, gitdiff.DefaultContextLines).SetColor(colors)
	for _, change := range result.Changes {
		if err := ctx.Err(); err != nil {
			return err
		}
		var section strings.Builder
		section.WriteByte('\n')
		status := change.Status()
		title := fmt.Sprintf("%s %q", status, change.Path())
		if status == "renamed" {
			title = fmt.Sprintf("renamed %q -> %q", change.Before.Path, change.After.Path)
		}
		writeDiffLine(&section, colors, gitdiff.Meta, title)
		writeDiffMetadata(&section, colors, change)
		if change.Patch != nil {
			for header := range strings.SplitSeq(strings.TrimSuffix(change.Patch.Message(), "\n"), "\n") {
				writeDiffLine(&section, colors, gitdiff.Meta, header)
			}
		}
		if _, err := io.WriteString(out, section.String()); err != nil {
			return err
		}
		if change.Patch != nil {
			if err := encoder.Encode(change.Patch.Body(escape)); err != nil {
				return fmt.Errorf("encoding text diff for %q: %w", change.Path(), err)
			}
		}
	}
	return ctx.Err()
}

func writeDiffMetadata(report *strings.Builder, colors gitdiff.ColorConfig, change modify.FileChange) {
	before, after := change.Before, change.After
	paired := before != nil && after != nil
	typeChanged := paired && before.Kind != after.Kind
	if typeChanged {
		writeDiffLine(report, colors, gitdiff.Meta, "old type "+before.Kind)
		writeDiffLine(report, colors, gitdiff.Meta, "new type "+after.Kind)
	}
	if change.TextOmitted {
		writeDiffLine(report, colors, gitdiff.Meta, "Text patch omitted. Inspect these files relative to the worktree:")
		if before != nil && before.Kind == "text" {
			writeDiffLine(report, colors, gitdiff.Meta, fmt.Sprintf("original: %q", path.Join(modify.BaselineDir, before.Path)))
		}
		if after != nil && after.Kind == "text" {
			writeDiffLine(report, colors, gitdiff.Meta, fmt.Sprintf("working: %q", after.Path))
		}
	}
	for _, side := range []struct {
		prefix string
		record *modify.FileRecord
	}{
		{prefix: "old ", record: before},
		{prefix: "new ", record: after},
	} {
		record := side.record
		if record == nil {
			continue
		}
		prefix := side.prefix
		if !paired {
			prefix = ""
		}
		if record.Kind == "binary" || change.TextOmitted && record.Kind == "text" {
			if !paired || typeChanged || before.Size != after.Size {
				writeDiffLine(report, colors, gitdiff.Meta, fmt.Sprintf("%ssize %d bytes", prefix, record.Size))
			}
			if !paired || typeChanged || before.Digest != after.Digest {
				writeDiffLine(report, colors, gitdiff.Meta, prefix+record.Digest)
			}
		}
		if record.Kind == "symlink" && (!paired || typeChanged || before.Target != after.Target) {
			writeDiffLine(report, colors, gitdiff.Meta, fmt.Sprintf("%starget %q", prefix, record.Target))
		}
	}
	if change.Status() == "renamed" && paired && before.Kind == "binary" && after.Kind == "binary" && before.Digest == after.Digest {
		writeDiffLine(report, colors, gitdiff.Meta, before.Digest)
	}
}

func writeDiffLine(report *strings.Builder, colors gitdiff.ColorConfig, key gitdiff.ColorKey, line string) {
	report.WriteString(colors[key])
	report.WriteString(line)
	report.WriteString(colors.Reset(key))
	report.WriteByte('\n')
}
