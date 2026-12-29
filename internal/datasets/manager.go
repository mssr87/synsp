// SPDX-License-Identifier: GPL-3.0-or-later

package datasets

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"time"
)

type Manager struct {
	Client   *http.Client
	CacheDir string
}

type Action string

const (
	Pull   Action = "pull"
	Verify Action = "verify"
	Remove Action = "remove"
)

type Transfer struct {
	ID          ID
	Phase       string
	Bytes       int64
	Total       int64
	Elapsed     time.Duration
	File, Files int
	Started     bool
}

func (m Manager) OpenStatusCache() (Cache, error) {
	cache, err := OpenCache(m.CacheDir, m.Client, false)
	if errors.Is(err, fs.ErrNotExist) {
		return Cache{}, nil
	}
	return cache, err
}

type OperationResult struct {
	ID       ID
	CacheDir string
	Removed  int
}

func (m Manager) Perform(ctx context.Context, selector ID, action Action, progress func(Transfer)) (OperationResult, error) {
	pull, remove := action == Pull, action == Remove
	cache, err := OpenCache(m.CacheDir, m.Client, pull)
	if err != nil {
		return OperationResult{}, err
	}
	defer cache.root.Close()
	lock, err := cache.Lock(ctx, remove)
	if err != nil {
		return OperationResult{}, err
	}
	defer lock.Close()

	var resolution Resolution
	if pull {
		manifest, err := ReadManifest(ctx, m.Client)
		if err != nil {
			return OperationResult{}, err
		}
		id, err := manifest.SelectID(selector)
		if err != nil {
			return OperationResult{}, err
		}
		resolution, err = manifest.Resolve(id)
		if err != nil {
			return OperationResult{}, err
		}
	} else {
		resolution, err = cache.FindResolution(ctx, selector, remove)
		if err != nil {
			return OperationResult{}, err
		}
	}
	if remove {
		count, err := cache.removeResolution(ctx, resolution)
		return OperationResult{ID: resolution.ID, Removed: count}, err
	}
	files := resolution.artifacts()
	seen := make(map[string]bool)
	files = slices.DeleteFunc(files, func(artifact ResolvedArtifact) bool {
		// Identical bytes with the same size need only one integrity check per operation.
		key := fmt.Sprintf("%s:%d", artifact.SHA256, *artifact.Size)
		duplicate := seen[key]
		seen[key] = true
		return duplicate
	})
	for i, artifact := range files {
		var report func(Transfer)
		if progress != nil {
			report = func(update Transfer) {
				update.File, update.Files = i+1, len(files)
				progress(update)
			}
		}
		input, err := cache.Ensure(ctx, artifact, !pull, report)
		if err != nil {
			return OperationResult{}, err
		}
		if err := input.Close(); err != nil {
			return OperationResult{}, err
		}
	}
	if pull {
		if err := cache.SaveResolution(ctx, resolution); err != nil {
			return OperationResult{}, err
		}
	}
	return OperationResult{ID: resolution.ID, CacheDir: cache.Dir()}, nil
}
