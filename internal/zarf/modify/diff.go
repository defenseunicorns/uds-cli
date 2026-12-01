// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package modify

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/defenseunicorns/uds-cli/internal/filesystem"
	gitdiff "github.com/go-git/go-git/v5/plumbing/format/diff"
	"github.com/go-git/go-git/v5/utils/diff"
	"github.com/sergi/go-diff/diffmatchpatch"
)

const (
	inlinePatchBudget = 16 << 20
	maxMatchLines     = 100_000
)

// DiffResult describes the source package identity and changes from its baseline.
// Changes are sorted by path.
type DiffResult struct {
	PackageDigest string
	SourceHint    string
	Changes       []FileChange
}

// FileChange describes an added, deleted, modified, or renamed source path.
// At least one of Before and After must be present; they retain the original
// and current paths and metadata.
// Patch contains inline text changes. TextOmitted marks a text change reported
// by metadata only because its patch exceeds the remaining inline budget.
type FileChange struct {
	Before      *FileRecord
	After       *FileRecord
	Patch       *TextPatch
	TextOmitted bool
}

// Path returns the original path when present, otherwise the added path.
func (c FileChange) Path() string {
	if c.Before != nil {
		return c.Before.Path
	}
	return c.After.Path
}

// Status reports whether the file was added, deleted, modified, or renamed.
func (c FileChange) Status() string {
	switch {
	case c.Before == nil:
		return "added"
	case c.After == nil:
		return "deleted"
	case c.Before.Path != c.After.Path:
		return "renamed"
	default:
		return "modified"
	}
}

// Diff compares source against its disassembly baseline without writing to either
// tree or accessing the original package. Invalid baselines never yield partial results.
func Diff(ctx context.Context, sourceDir string) (DiffResult, error) {
	if strings.TrimSpace(sourceDir) == "" {
		return DiffResult{}, fmt.Errorf("source directory is required")
	}
	root, err := filesystem.OpenRoot(sourceDir)
	if err != nil {
		return DiffResult{}, fmt.Errorf("opening source directory: %w", err)
	}
	defer root.Close()
	metadata, err := readDisassemblyMetadata(root)
	if err != nil {
		return DiffResult{}, err
	}
	if err := validateDisassemblyMetadata(metadata); err != nil {
		return DiffResult{}, err
	}
	baseline, err := root.OpenRoot(BaselineDir)
	if err != nil {
		return DiffResult{}, fmt.Errorf("opening text baseline: %w; restore the original .uds directory", err)
	}
	defer baseline.Close()
	working, err := inventory(ctx, root)
	if err != nil {
		return DiffResult{}, err
	}
	changes, err := compareInventories(ctx, metadata.Files, working)
	if err != nil {
		return DiffResult{}, err
	}
	texts := diffTexts{baseline: baseline, working: root, candidates: make(map[string][]byte)}
	changes, err = detectRenames(ctx, changes, texts)
	if err != nil {
		return DiffResult{}, err
	}
	result := DiffResult{PackageDigest: metadata.PackageDigest, SourceHint: metadata.SourceHint}
	budget := int64(inlinePatchBudget)
	for _, change := range changes {
		if err := ctx.Err(); err != nil {
			return DiffResult{}, err
		}
		unchanged := change.Before != nil && change.After != nil && *change.Before == *change.After
		// Unchanged text and exact text renames still require baseline validation,
		// but neither contributes bytes to the report.
		if unchanged {
			if _, err := texts.read(ctx, change.Before, true, false); err != nil {
				return DiffResult{}, err
			}
			continue
		}
		remaining := budget
		exactText := sameText(change.Before, change.After)
		if !exactText {
			for _, record := range []*FileRecord{change.Before, change.After} {
				if record != nil && record.Kind == "text" {
					if record.Size > remaining {
						change.TextOmitted = true
						break
					}
					remaining -= record.Size
				}
			}
		}
		keep := !exactText && !change.TextOmitted
		oldText, err := texts.read(ctx, change.Before, true, keep)
		if err != nil {
			return DiffResult{}, err
		}
		newText, err := texts.read(ctx, change.After, false, keep)
		if err != nil {
			return DiffResult{}, err
		}
		if keep {
			lines := textLines(oldText) + textLines(newText)
			// Short lines also cost memory: Go-Git creates per-line hunk
			// operations in addition to retaining the text itself.
			remaining -= 64 * int64(lines)
			change.TextOmitted = remaining < 0
			if !change.TextOmitted {
				change.Patch, err = textPatch(ctx, change, oldText, newText, lines)
				if err != nil {
					return DiffResult{}, fmt.Errorf("comparing text for %q: %w", change.Path(), err)
				}
				budget = remaining
			}
		}
		result.Changes = append(result.Changes, change)
	}
	if err := ctx.Err(); err != nil {
		return DiffResult{}, err
	}
	return result, nil
}

func compareInventories(ctx context.Context, baseline, working []FileRecord) ([]FileChange, error) {
	var changes []FileChange
	for before, after := 0, 0; before < len(baseline) || after < len(working); {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var change FileChange
		switch {
		case after == len(working) || before < len(baseline) && baseline[before].Path < working[after].Path:
			change = FileChange{Before: &baseline[before]}
			before++
		case before == len(baseline) || working[after].Path < baseline[before].Path:
			change = FileChange{After: &working[after]}
			after++
		default:
			change = FileChange{Before: &baseline[before], After: &working[after]}
			before++
			after++
		}
		changes = append(changes, change)
	}
	return changes, nil
}

// diffTexts holds only the verified bytes loaded early for approximate renames.
// Other text is read on demand, and verification alone does not retain bytes.
type diffTexts struct {
	baseline, working *os.Root
	candidates        map[string][]byte
}

func (t diffTexts) read(ctx context.Context, record *FileRecord, before, keep bool) ([]byte, error) {
	if record == nil || record.Kind != "text" {
		return nil, nil
	}
	if data, ok := t.candidates[record.Path]; ok {
		delete(t.candidates, record.Path)
		if keep {
			return data, nil
		}
		return nil, nil
	}
	root := t.working
	if before {
		root = t.baseline
	}
	var contents bytes.Buffer
	var dst io.Writer
	if keep {
		dst = &contents
	}
	if err := verifyRecordedText(ctx, root, *record, dst); err != nil {
		if canceled := ctx.Err(); canceled != nil {
			return nil, canceled
		}
		if before {
			return nil, fmt.Errorf("invalid text baseline: %w; restore the original .uds directory", err)
		}
		return nil, fmt.Errorf("source changed during comparison: %w; retry with a stable source tree", err)
	}
	return contents.Bytes(), nil
}

func sameText(before, after *FileRecord) bool {
	return before != nil && after != nil && before.Kind == "text" && after.Kind == "text" &&
		before.Size == after.Size && before.Digest == after.Digest
}

func textLines(text []byte) int {
	lines := bytes.Count(text, []byte{'\n'})
	if len(text) != 0 && text[len(text)-1] != '\n' {
		lines++
	}
	return lines
}

func textPatch(ctx context.Context, change FileChange, oldText, newText []byte, lines int) (*TextPatch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if bytes.Equal(oldText, newText) {
		return nil, nil
	}
	from, to := "/dev/null", "/dev/null"
	if change.Before != nil && change.Before.Kind == "text" {
		from = strconv.Quote("a/" + change.Before.Path)
	}
	if change.After != nil && change.After.Kind == "text" {
		to = strconv.Quote("b/" + change.After.Path)
	}
	patch := &TextPatch{header: fmt.Sprintf("--- %s\n+++ %s\n", from, to)}
	// Go-Git tokenizes before its timer starts, and its distinct line IDs must
	// fit in Unicode. The inline budget already bounds bytes; bypass the
	// tokenizer when the line count exceeds a safe matching input size.
	if len(oldText) == 0 || len(newText) == 0 || lines > maxMatchLines {
		if len(oldText) > 0 {
			patch.chunks = append(patch.chunks, diffmatchpatch.Diff{Type: diffmatchpatch.DiffDelete, Text: string(oldText)})
		}
		if len(newText) > 0 {
			patch.chunks = append(patch.chunks, diffmatchpatch.Diff{Type: diffmatchpatch.DiffInsert, Text: string(newText)})
		}
		return patch, nil
	}
	// Go-Git emits coarser chunks for unmatched regions if matching times out.
	matchBudget := 100 * time.Millisecond
	if deadline, ok := ctx.Deadline(); ok {
		matchBudget = min(matchBudget, time.Until(deadline))
		if matchBudget <= 0 {
			return nil, context.DeadlineExceeded
		}
	}
	patch.chunks = diff.DoWithTimeout(string(oldText), string(newText), matchBudget)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return patch, nil
}

// TextPatch supplies anonymous content to Go-Git's encoder. UDS owns the quoted
// path headers and SHA-256 inventory metadata; the encoder owns only the diff body.
type TextPatch struct {
	header string
	chunks []diffmatchpatch.Diff
}

// Body returns the patch without its path headers, applying transform to the
// chunk text if non-nil. It leaves the original patch unchanged.
func (p TextPatch) Body(transform func(string) string) TextPatch {
	p.header = ""
	if transform != nil {
		p.chunks = slices.Clone(p.chunks)
		for i := range p.chunks {
			p.chunks[i].Text = transform(p.chunks[i].Text)
		}
	}
	return p
}

func (p TextPatch) FilePatches() []gitdiff.FilePatch { return []gitdiff.FilePatch{p} }
func (p TextPatch) Message() string                  { return p.header }
func (p TextPatch) IsBinary() bool                   { return false }
func (p TextPatch) Files() (gitdiff.File, gitdiff.File) {
	return nil, nil
}
func (p TextPatch) Chunks() []gitdiff.Chunk {
	chunks := make([]gitdiff.Chunk, len(p.chunks))
	for i, chunk := range p.chunks {
		chunks[i] = textChunk{chunk}
	}
	return chunks
}

type textChunk struct {
	diffmatchpatch.Diff
}

func (c textChunk) Content() string { return c.Text }

func (c textChunk) Type() gitdiff.Operation {
	switch c.Diff.Type {
	case diffmatchpatch.DiffDelete:
		return gitdiff.Delete
	case diffmatchpatch.DiffInsert:
		return gitdiff.Add
	default:
		return gitdiff.Equal
	}
}
