// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"slices"
	"time"
)

type datasetManager struct {
	client *http.Client
	dir    string
}

type datasetAction string

const (
	datasetPull   datasetAction = "pull"
	datasetVerify datasetAction = "verify"
	datasetRemove datasetAction = "remove"
)

type datasetTransfer struct {
	ID          datasetID
	Phase       string
	Bytes       int64
	Total       int64
	Elapsed     time.Duration
	File, Files int
}

func (m datasetManager) openStatusCache() (datasetCache, error) {
	cache, err := openDatasetCache(m.dir, m.client, runReport{quiet: true}, false)
	if errors.Is(err, fs.ErrNotExist) {
		return datasetCache{}, nil
	}
	return cache, err
}

func (m datasetManager) perform(ctx context.Context, selector datasetID, action datasetAction, report runReport, progress func(datasetTransfer)) (string, error) {
	pull, remove := action == datasetPull, action == datasetRemove
	cache, err := openDatasetCache(m.dir, m.client, report, pull)
	if err != nil {
		return "", err
	}
	defer cache.root.Close()
	lock, err := cache.lock(ctx, remove)
	if err != nil {
		return "", err
	}
	defer lock.Close()

	var resolution datasetResolution
	if pull {
		manifest, err := readManifest(ctx, m.client)
		if err != nil {
			return "", err
		}
		id, err := manifest.selectID(selector)
		if err != nil {
			return "", err
		}
		resolution, err = manifest.resolve(id)
		if err != nil {
			return "", err
		}
	} else {
		resolution, err = cache.cachedResolution(ctx, selector, remove)
		if err != nil {
			return "", err
		}
	}
	if remove {
		count, err := cache.removeResolution(ctx, resolution)
		return fmt.Sprintf("Removed %s and %d unshared cached files", resolution.datasetID, count), err
	}
	files := resolution.artifacts()
	seen := make(map[string]bool)
	files = slices.DeleteFunc(files, func(artifact resolvedArtifact) bool {
		// Identical bytes with the same size need only one integrity check per operation.
		key := fmt.Sprintf("%s:%d", artifact.SHA256, *artifact.Size)
		duplicate := seen[key]
		seen[key] = true
		return duplicate
	})
	for i, artifact := range files {
		if progress != nil {
			cache.progress = func(update datasetTransfer) {
				update.File, update.Files = i+1, len(files)
				progress(update)
			}
		}
		input, _, err := cache.ensure(ctx, artifact, !pull)
		if err != nil {
			return "", err
		}
		if err := input.Close(); err != nil {
			return "", err
		}
	}
	if pull {
		if err := cache.saveResolution(ctx, resolution); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("Verified %s in %s", resolution.datasetID, cache.root.Name()), nil
}
