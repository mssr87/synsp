// SPDX-License-Identifier: GPL-3.0-or-later

package datasets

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
func (c Cache) Lock(ctx context.Context, exclusive bool) (*flock.Flock, error) {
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

func resolutionPath(id ID) string {
	return filepath.Join("resolutions", fmt.Sprintf("%x.json", sha256.Sum256([]byte(id.Key+"\x00"+id.Version))))
}

func (c Cache) SaveResolution(ctx context.Context, resolution Resolution) error {
	// Saved resolutions need only public identity, so keep request credentials in memory.
	saved := Resolution{ID: resolution.ID}
	for _, entry := range resolution.Entries {
		saved.Entries = append(saved.Entries, entry.public())
	}
	if err := c.publish(ctx, resolutionPath(saved.ID), func(w io.Writer) error {
		return json.NewEncoder(w).Encode(saved)
	}); err != nil {
		return fmt.Errorf("save resolution for %s: %w", saved.ID, err)
	}
	return nil
}

func (c Cache) LoadResolution(ctx context.Context, id ID) (Resolution, error) {
	return c.readResolution(ctx, resolutionPath(id))
}

func (c Cache) readResolution(ctx context.Context, path string) (Resolution, error) {
	file, err := c.openRegular(path)
	if err != nil {
		return Resolution{}, err
	}
	defer file.Close()
	var saved struct {
		Resolution
		// Older SynSP caches stored these entries by their PFANT filenames.
		Files map[string]ResolvedArtifact `json:"files"`
		Extra []ResolvedArtifact          `json:"extra"`
	}
	if err := readDatasetJSON(ctx, file, &saved); err != nil {
		return Resolution{}, fmt.Errorf("read saved resolution %s: %w", path, err)
	}
	if saved.Key == "" || saved.Version == "" || resolutionPath(saved.ID) != path {
		return Resolution{}, fmt.Errorf("invalid saved resolution identity in %s", path)
	}
	if len(saved.Entries) == 0 && strings.HasPrefix(saved.Key, "examples/") {
		main := saved.Files["main.dat"]
		main.Inputs = make(map[string]string)
		for _, file := range saved.Files {
			if file.ID != saved.ID {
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
	resolution, err := saved.manifest().Resolve(saved.ID)
	if err != nil || len(resolution.Entries) != len(saved.Entries) {
		if err == nil {
			err = fmt.Errorf("resolution contains duplicate or unreferenced artifacts")
		}
		return Resolution{}, fmt.Errorf("invalid saved resolution for %s: %w", saved.ID, err)
	}
	return resolution, nil
}

func (r Resolution) manifest() Manifest {
	m := make(Manifest)
	for _, entry := range r.Entries {
		if m[entry.Key] == nil {
			m[entry.Key] = make(map[string]Artifact)
		}
		m[entry.Key][entry.Version] = entry.Artifact
	}
	return m
}

func (c Cache) resolutions(ctx context.Context) ([]Resolution, error) {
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
	var resolutions []Resolution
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

func (c Cache) FindResolution(ctx context.Context, selector ID, rootsOnly bool) (Resolution, error) {
	roots, err := c.resolutions(ctx)
	if err != nil {
		return Resolution{}, err
	}
	index := make(Manifest)
	for _, root := range roots {
		entries := root.Entries
		if rootsOnly {
			entries = entries[:1]
		}
		for _, entry := range entries {
			if index[entry.Key] == nil {
				index[entry.Key] = make(map[string]Artifact)
			}
			index[entry.Key][entry.Version] = entry.Artifact
		}
	}
	selector.Key = index.DatasetKey(selector.Key)
	versions := sortedKeys(index[selector.Key])
	if len(versions) == 0 {
		return Resolution{}, fmt.Errorf("%s has no saved dataset resolution", selector.Key)
	}
	id, err := selectDatasetVersion(selector, versions)
	if err != nil {
		return Resolution{}, fmt.Errorf("select cached dataset: %w", err)
	}
	for _, root := range roots {
		if root.ID == id {
			return root, nil
		}
	}
	var selection Resolution
	for _, root := range roots {
		m := root.manifest()
		if _, ok := m[id.Key][id.Version]; !ok {
			continue
		}
		candidate, err := m.Resolve(id)
		if err != nil {
			return Resolution{}, err
		}
		if len(selection.Entries) != 0 && !slices.EqualFunc(selection.Entries, candidate.Entries, sameArtifactContent) {
			return Resolution{}, fmt.Errorf("conflicting cached resolutions for %s; pull its exact version directly", id)
		}
		selection = candidate
	}
	return selection, nil
}

func sameArtifactContent(a, b ResolvedArtifact) bool {
	if a.ID != b.ID || a.SHA256 != b.SHA256 || *a.Size != *b.Size || !maps.Equal(a.Inputs, b.Inputs) {
		return false
	}
	if a.HeaderIndex == nil || b.HeaderIndex == nil {
		return a.HeaderIndex == b.HeaderIndex
	}
	return a.HeaderIndex.SHA256 == b.HeaderIndex.SHA256 && *a.HeaderIndex.Size == *b.HeaderIndex.Size
}

func (c Cache) removeResolution(ctx context.Context, target Resolution) (int, error) {
	roots, err := c.resolutions(ctx)
	if err != nil {
		return 0, err
	}
	retained := make(map[string]bool)
	for _, root := range roots {
		if root.ID != target.ID {
			for _, file := range root.artifacts() {
				retained[file.SHA256] = true
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := c.root.Remove(resolutionPath(target.ID)); err != nil {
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
			removeErr = errors.Join(removeErr, fmt.Errorf("remove cached %s: %w", file.ID, err))
		}
	}
	return removed, removeErr
}

func (c Cache) cacheStatus(a Artifact) string {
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
