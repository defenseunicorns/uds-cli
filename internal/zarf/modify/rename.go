// Copyright 2026 Defense Unicorns
// SPDX-License-Identifier: AGPL-3.0-or-later OR LicenseRef-Defense-Unicorns-Commercial

package modify

import (
	"context"
	"fmt"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/memory"
)

const (
	textRenameLimit     = 100
	textRenameSizeLimit = 1 << 20
	textRenameWorkLimit = 16 << 20
)

func detectRenames(ctx context.Context, changes []FileChange, texts diffTexts) ([]FileChange, error) {
	type identity struct {
		kind, digest string
		size         int64
	}
	type candidates struct{ deleted, added []int }
	exact := make(map[identity]*candidates)
	for i, change := range changes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if change.Before != nil && change.After != nil {
			continue
		}
		record := change.Before
		if record == nil {
			record = change.After
		}
		key := identity{kind: record.Kind, digest: record.Digest, size: record.Size}
		if exact[key] == nil {
			exact[key] = &candidates{}
		}
		if change.Before != nil {
			exact[key].deleted = append(exact[key].deleted, i)
		} else {
			exact[key].added = append(exact[key].added, i)
		}
	}
	mates := make(map[int]int)
	for key, group := range exact {
		// Binary and link duplicates do not establish which path was renamed.
		if key.kind != "text" && (len(group.deleted) != 1 || len(group.added) != 1) {
			continue
		}
		// Inventory order pairs duplicate text deterministically without building
		// Go-Git's quadratic exact-match name-similarity matrix.
		for i := range min(len(group.deleted), len(group.added)) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			before, after := group.deleted[i], group.added[i]
			mates[before], mates[after] = after, before
		}
	}
	if candidates := approximateCandidates(changes, mates); len(candidates) > 0 {
		store := memory.NewStorage()
		byPath := make(map[string]int, len(candidates))
		gitChanges := make(object.Changes, 0, len(candidates))
		for _, i := range candidates {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			change := changes[i]
			record := change.Before
			if record == nil {
				record = change.After
			}
			name := record.Path
			contents, err := texts.read(ctx, record, change.Before != nil, true)
			if err != nil {
				return nil, err
			}
			texts.candidates[name] = contents
			byPath[name] = i
			entry, err := textRenameEntry(store, name, contents)
			if err != nil {
				return nil, fmt.Errorf("preparing text rename candidate %q: %w", name, err)
			}
			candidate := &object.Change{}
			if change.Before != nil {
				candidate.From = entry
			} else {
				candidate.To = entry
			}
			gitChanges = append(gitChanges, candidate)
		}
		options := *object.DefaultDiffTreeOptions
		// Exact matches are already paired; only unmatched text at or below the
		// per-file size limit reaches Go-Git's bounded approximate comparison.
		options.RenameLimit = textRenameLimit
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		detected, err := object.DetectRenames(gitChanges, &options)
		if err != nil {
			return nil, fmt.Errorf("detecting text renames: %w", err)
		}
		for _, change := range detected {
			if change.From.Name != "" && change.To.Name != "" {
				before, after := byPath[change.From.Name], byPath[change.To.Name]
				mates[before], mates[after] = after, before
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(mates) == 0 {
		return changes, nil
	}
	result := make([]FileChange, 0, len(changes)-len(mates)/2)
	// Renames keep the deleted path's position, preserving inventory order.
	for i, change := range changes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if after, ok := mates[i]; ok {
			if change.Before == nil {
				continue
			}
			change.After = changes[after].After
		}
		result = append(result, change)
	}
	return result, nil
}

func approximateCandidates(changes []FileChange, mates map[int]int) []int {
	var candidates []int
	var deleted, added, deletedBytes, addedBytes int64
	for i, change := range changes {
		if _, matched := mates[i]; matched || change.Before != nil && change.After != nil {
			continue
		}
		record := change.Before
		if record == nil {
			record = change.After
		}
		if record.Kind != "text" || record.Size > textRenameSizeLimit {
			continue
		}
		if change.Before != nil {
			deleted++
			deletedBytes += record.Size
		} else {
			added++
			addedBytes += record.Size
		}
		// Go-Git scores every eligible pair synchronously and can rebuild the
		// destination index for each source. Charge both sides of every pair.
		if max(deleted, added) > textRenameLimit || deleted*addedBytes+added*deletedBytes > textRenameWorkLimit {
			return nil
		}
		candidates = append(candidates, i)
	}
	if deleted == 0 || added == 0 {
		return nil
	}
	return candidates
}

func textRenameEntry(store *memory.Storage, name string, contents []byte) (object.ChangeEntry, error) {
	blob := &plumbing.MemoryObject{}
	blob.SetType(plumbing.BlobObject)
	if _, err := blob.Write(contents); err != nil {
		return object.ChangeEntry{}, err
	}
	hash, err := store.SetEncodedObject(blob)
	if err != nil {
		return object.ChangeEntry{}, err
	}
	// The tree supplies content to Go-Git; ChangeEntry.Name keeps the inventory
	// path.
	entry := object.TreeEntry{Name: "content", Mode: filemode.Regular, Hash: hash}
	tree := &object.Tree{Entries: []object.TreeEntry{entry}}
	encoded := &plumbing.MemoryObject{}
	if err := tree.Encode(encoded); err != nil {
		return object.ChangeEntry{}, err
	}
	parent, err := object.DecodeTree(store, encoded)
	if err != nil {
		return object.ChangeEntry{}, err
	}
	return object.ChangeEntry{Name: name, Tree: parent, TreeEntry: entry}, nil
}
