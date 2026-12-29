// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gofrs/flock"
)

// Readers and downloaders can share the cache. Removal takes the exclusive
// lock so its reference scan also protects in-progress downloads and runs.
func (c datasetCache) lock(ctx context.Context, exclusive bool) (*flock.Flock, error) {
	const name = ".cache.lock"
	if info, err := c.root.Lstat(name); err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("cache lock must be a regular file")
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	lock := flock.New(filepath.Join(c.root.Name(), name))
	try := lock.TryRLockContext
	if exclusive {
		try = lock.TryLockContext
	}
	if _, err := try(ctx, 100*time.Millisecond); err != nil {
		return nil, fmt.Errorf("lock dataset cache: %w", err)
	}
	return lock, nil
}

func resolutionPath(id datasetID) string {
	return filepath.Join("resolutions", fmt.Sprintf("%x.json", sha256.Sum256([]byte(id.Key+"\x00"+id.Version))))
}

func (c datasetCache) saveResolution(ctx context.Context, resolution datasetResolution) error {
	// Saved resolutions need only public identity, so keep request credentials in memory.
	saved := datasetResolution{datasetID: resolution.datasetID}
	for _, entry := range resolution.Entries {
		saved.Entries = append(saved.Entries, entry.public())
	}
	if err := c.publish(ctx, resolutionPath(saved.datasetID), func(w io.Writer) error {
		return json.NewEncoder(w).Encode(saved)
	}); err != nil {
		return fmt.Errorf("save resolution for %s: %w", saved.datasetID, err)
	}
	return nil
}

func (c datasetCache) readResolution(ctx context.Context, path string) (datasetResolution, error) {
	file, err := c.openRegular(path)
	if err != nil {
		return datasetResolution{}, err
	}
	defer file.Close()
	var saved struct {
		datasetResolution
		// Older SynSP caches stored these entries by their PFANT filenames.
		Files map[string]resolvedArtifact `json:"files"`
		Extra []resolvedArtifact          `json:"extra"`
	}
	if err := readDatasetJSON(ctx, file, &saved); err != nil {
		return datasetResolution{}, fmt.Errorf("read saved resolution %s: %w", path, err)
	}
	if saved.Key == "" || saved.Version == "" || resolutionPath(saved.datasetID) != path {
		return datasetResolution{}, fmt.Errorf("invalid saved resolution identity in %s", path)
	}
	if len(saved.Entries) == 0 && strings.HasPrefix(saved.Key, "examples/") {
		main := saved.Files["main.dat"]
		main.Inputs = make(map[string]string)
		for _, file := range saved.Files {
			if file.datasetID != saved.datasetID {
				main.Inputs[file.Key] = file.Version
				saved.Entries = append(saved.Entries, file)
			}
		}
		for _, file := range saved.Extra {
			main.Inputs[file.Key] = file.Version
			saved.Entries = append(saved.Entries, file)
		}
		saved.Entries = append(saved.Entries, main)
	}
	resolution, err := saved.manifest().resolve(saved.datasetID)
	if err != nil || len(resolution.Entries) != len(saved.Entries) {
		if err == nil {
			err = fmt.Errorf("resolution contains duplicate or unreferenced artifacts")
		}
		return datasetResolution{}, fmt.Errorf("invalid saved resolution for %s: %w", saved.datasetID, err)
	}
	return resolution, nil
}

func (r datasetResolution) manifest() datasetManifest {
	m := make(datasetManifest)
	for _, entry := range r.Entries {
		if m[entry.Key] == nil {
			m[entry.Key] = make(map[string]artifact)
		}
		m[entry.Key][entry.Version] = entry.artifact
	}
	return m
}

func (c datasetCache) resolutions(ctx context.Context) ([]datasetResolution, error) {
	dir, err := c.root.Open("resolutions")
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	var resolutions []datasetResolution
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".json") {
			resolution, err := c.readResolution(ctx, filepath.Join("resolutions", entry.Name()))
			if err != nil {
				return nil, err
			}
			resolutions = append(resolutions, resolution)
		}
	}
	return resolutions, nil
}

func (c datasetCache) cachedResolution(ctx context.Context, selector datasetID, rootsOnly bool) (datasetResolution, error) {
	roots, err := c.resolutions(ctx)
	if err != nil {
		return datasetResolution{}, err
	}
	index := make(datasetManifest)
	for _, root := range roots {
		entries := root.Entries
		if rootsOnly {
			entries = entries[:1]
		}
		for _, entry := range entries {
			if index[entry.Key] == nil {
				index[entry.Key] = make(map[string]artifact)
			}
			index[entry.Key][entry.Version] = entry.artifact
		}
	}
	selector.Key = index.datasetKey(selector.Key)
	versions := sortedKeys(index[selector.Key])
	if len(versions) == 0 {
		return datasetResolution{}, fmt.Errorf("%s has no saved dataset resolution", selector.Key)
	}
	id, err := selectDatasetVersion(selector, versions)
	if err != nil {
		return datasetResolution{}, fmt.Errorf("select cached dataset: %w", err)
	}
	for _, root := range roots {
		if root.datasetID == id {
			return root, nil
		}
	}
	var selection datasetResolution
	for _, root := range roots {
		m := root.manifest()
		if _, ok := m[id.Key][id.Version]; !ok {
			continue
		}
		candidate, err := m.resolve(id)
		if err != nil {
			return datasetResolution{}, err
		}
		if len(selection.Entries) != 0 && !slices.EqualFunc(selection.Entries, candidate.Entries, sameArtifactContent) {
			return datasetResolution{}, fmt.Errorf("conflicting cached resolutions for %s; pull its exact version directly", id)
		}
		selection = candidate
	}
	return selection, nil
}

func sameArtifactContent(a, b resolvedArtifact) bool {
	if a.datasetID != b.datasetID || a.SHA256 != b.SHA256 || *a.Size != *b.Size || !maps.Equal(a.Inputs, b.Inputs) {
		return false
	}
	if a.HeaderIndex == nil || b.HeaderIndex == nil {
		return a.HeaderIndex == b.HeaderIndex
	}
	return a.HeaderIndex.SHA256 == b.HeaderIndex.SHA256 && *a.HeaderIndex.Size == *b.HeaderIndex.Size
}

func (c datasetCache) removeResolution(ctx context.Context, target datasetResolution) (int, error) {
	roots, err := c.resolutions(ctx)
	if err != nil {
		return 0, err
	}
	retained := make(map[string]bool)
	for _, root := range roots {
		if root.datasetID != target.datasetID {
			for _, file := range root.artifacts() {
				retained[file.SHA256] = true
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := c.root.Remove(resolutionPath(target.datasetID)); err != nil {
		return 0, err
	}
	removed := 0
	var removeErr error
	for _, file := range target.artifacts() {
		if retained[file.SHA256] {
			continue
		}
		retained[file.SHA256] = true
		err := c.root.Remove(blobPath(file.SHA256))
		if err == nil {
			removed++
		} else if !errors.Is(err, fs.ErrNotExist) {
			removeErr = errors.Join(removeErr, fmt.Errorf("remove cached %s: %w", file.datasetID, err))
		}
	}
	return removed, removeErr
}

func (c datasetCache) cacheStatus(a artifact) string {
	if c.root == nil {
		return "missing"
	}
	info, err := c.root.Lstat(blobPath(a.SHA256))
	if errors.Is(err, fs.ErrNotExist) {
		return "missing"
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != *a.Size {
		return "invalid"
	}
	return "cached"
}
