// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"strings"
)

type datasetAvailability string

const (
	datasetCached      datasetAvailability = "cached"
	datasetPartial     datasetAvailability = "partial"
	datasetRemote      datasetAvailability = "remote"
	datasetUnavailable datasetAvailability = "unavailable"
)

type datasetFileInfo struct {
	datasetID
	Bytes       int64            `json:"bytes"`
	Cache       string           `json:"cache"`
	URL         string           `json:"url"`
	SHA256      string           `json:"sha256"`
	HeaderIndex *datasetFileInfo `json:"header_index,omitempty"`
}

type datasetInfo struct {
	datasetFileInfo
	Category     string              `json:"category"`
	Status       datasetAvailability `json:"status"`
	Remote       bool                `json:"remote"`
	Range        bool                `json:"range_access"`
	Tracked      bool                `json:"saved_resolution"`
	Dependencies []datasetFileInfo   `json:"dependencies,omitempty"`
	Problem      string              `json:"problem,omitempty"`
}

type datasetCatalog struct {
	Items      []datasetInfo
	CacheBytes int64
	Online     bool
	Notice     string
	manifest   datasetManifest
}

const savedManifestPath = "manifest.json"

func (m datasetManager) list(ctx context.Context) ([]datasetInfo, error) {
	manifest, err := readManifest(ctx, m.client)
	if err != nil {
		return nil, err
	}
	cache, err := m.openStatusCache()
	if err != nil {
		return nil, err
	}
	if cache.root != nil {
		defer cache.root.Close()
	}
	return describeManifest(ctx, manifest, cache, true)
}

func (m datasetManager) info(ctx context.Context, selector datasetID) ([]string, []datasetInfo, error) {
	manifest, err := readManifest(ctx, m.client)
	if err != nil {
		return nil, nil, err
	}
	selector.Key = manifest.datasetKey(selector.Key)
	versions := sortedKeys(manifest[selector.Key])
	if len(versions) == 0 {
		return nil, nil, fmt.Errorf("dataset %s is absent from the manifest", selector.Key)
	}
	shown := versions
	if selector.Version != "" {
		if _, err := selectDatasetVersion(selector, versions); err != nil {
			return nil, nil, err
		}
		shown = []string{selector.Version}
	}
	cache, err := m.openStatusCache()
	if err != nil {
		return nil, nil, err
	}
	if cache.root != nil {
		defer cache.root.Close()
	}
	items := make([]datasetInfo, 0, len(shown))
	for _, version := range shown {
		resolution, err := manifest.resolve(datasetID{selector.Key, version})
		if err != nil {
			return nil, nil, err
		}
		items = append(items, describeResolution(resolution, cache, true))
	}
	return versions, items, nil
}

// browse refreshes the remote catalog or recomputes local status for the
// current catalog after an operation. Saved resolutions also work offline
// when no manifest snapshot has been downloaded.
func (m datasetManager) browse(ctx context.Context, previous datasetCatalog, refresh bool) (datasetCatalog, error) {
	current := previous
	if refresh {
		manifest, err := readManifest(ctx, m.client)
		if err == nil {
			current = datasetCatalog{manifest: manifest, Online: true}
			if err := m.saveManifest(ctx, manifest); err != nil {
				current.Notice = fmt.Sprintf("Could not save the offline catalog: %s", err)
			}
		} else {
			if ctx.Err() != nil {
				return previous, ctx.Err()
			}
			current.Online = false
			current.Notice = fmt.Sprintf("Manifest unavailable. Press r to retry. %s", err)
		}
	}
	cache, err := m.openStatusCache()
	if err != nil {
		return previous, err
	}
	if cache.root != nil {
		defer cache.root.Close()
	}
	if current.manifest == nil && cache.root != nil {
		file, err := cache.openRegular(savedManifestPath)
		if err == nil {
			err = readDatasetJSON(ctx, file, &current.manifest)
			file.Close()
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			current.manifest = nil
			current.Notice += fmt.Sprintf(" Saved catalog could not be read: %s", err)
		}
	}

	items, err := describeManifest(ctx, current.manifest, cache, current.Online)
	if err != nil {
		return previous, err
	}
	if cache.root != nil {
		items, err = includeSavedDatasets(ctx, items, cache)
		if err != nil {
			// A damaged resolution must not prevent browsing published datasets.
			current.Notice += fmt.Sprintf(" Saved resolutions could not be read: %s", err)
		}
		current.CacheBytes, err = cacheDiskUsage(ctx, cache)
		if err != nil {
			current.CacheBytes = -1
			current.Notice += fmt.Sprintf(" Cache size unavailable: %s", err)
		}
	}
	if err := ctx.Err(); err != nil {
		return previous, err
	}
	current.Items = items
	return current, nil
}

func (m datasetManager) saveManifest(ctx context.Context, manifest datasetManifest) error {
	cache, err := openDatasetCache(m.dir, m.client, runReport{quiet: true}, true)
	if err != nil {
		return err
	}
	defer cache.root.Close()
	// Store the published schema with public URLs. Pull always fetches fresh request URLs.
	public := make(datasetManifest)
	for key, versions := range manifest {
		public[key] = make(map[string]artifact)
		for version, entry := range versions {
			public[key][version] = (resolvedArtifact{datasetID{key, version}, entry}).public().artifact
		}
	}
	return cache.publish(ctx, savedManifestPath, func(w io.Writer) error {
		return json.NewEncoder(w).Encode(public)
	})
}

func describeManifest(ctx context.Context, manifest datasetManifest, cache datasetCache, online bool) ([]datasetInfo, error) {
	items := make([]datasetInfo, 0)
	for _, key := range sortedKeys(manifest) {
		for _, version := range sortedKeys(manifest[key]) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			id := datasetID{key, version}
			resolution, err := manifest.resolve(id)
			if err != nil {
				entry := manifest[key][version]
				detail := datasetInfo{
					datasetFileInfo: datasetFileInfo{datasetID: id, Cache: "invalid", URL: publicURL(entry.URL), SHA256: entry.SHA256},
					Category:        datasetCategory(key), Status: datasetUnavailable, Problem: err.Error(),
				}
				if entry.Size != nil {
					detail.Bytes = *entry.Size
				}
				items = append(items, detail)
				continue
			}
			items = append(items, describeResolution(resolution, cache, online))
		}
	}
	return items, nil
}

func describeResolution(resolution datasetResolution, cache datasetCache, online bool) datasetInfo {
	root := resolution.Entries[0]
	info := datasetInfo{
		datasetFileInfo: describeArtifact(root, cache),
		Category:        datasetCategory(root.Key),
		Remote:          online,
	}
	for _, dependency := range resolution.Entries[1:] {
		info.Dependencies = append(info.Dependencies, describeArtifact(dependency, cache))
	}
	cached, total := 0, 0
	for _, entry := range resolution.Entries {
		total++
		if cache.cacheStatus(entry.artifact) == "cached" {
			cached++
		}
		if index, ok := entry.index(); ok {
			total++
			if cache.cacheStatus(index.artifact) == "cached" {
				cached++
			}
			if address, err := url.Parse(entry.URL); err == nil && strings.HasSuffix(address.Path, ".moo") {
				info.Range = true
			}
		}
	}
	switch {
	case cached == total:
		info.Status = datasetCached
	case cached > 0:
		info.Status = datasetPartial
	case online:
		info.Status = datasetRemote
	default:
		info.Status = datasetUnavailable
	}
	return info
}

func describeArtifact(entry resolvedArtifact, cache datasetCache) datasetFileInfo {
	file := datasetFileInfo{
		datasetID: entry.datasetID,
		Bytes:     *entry.Size,
		Cache:     cache.cacheStatus(entry.artifact),
		URL:       publicURL(entry.URL),
		SHA256:    entry.SHA256,
	}
	if index, ok := entry.index(); ok {
		detail := describeArtifact(index, cache)
		file.HeaderIndex = &detail
	}
	return file
}

func datasetCategory(key string) string {
	category, _, _ := strings.Cut(key, "/")
	return category
}

func includeSavedDatasets(ctx context.Context, items []datasetInfo, cache datasetCache) ([]datasetInfo, error) {
	saved, err := cache.resolutions(ctx)
	if err != nil {
		return items, err
	}
	positions := make(map[datasetID]int, len(items))
	for i, item := range items {
		positions[item.datasetID] = i
	}
	// Put exact saved roots ahead of dependency-only fallback records.
	for _, resolution := range saved {
		if i, ok := positions[resolution.datasetID]; ok {
			items[i].Tracked = true
		} else {
			detail := describeResolution(resolution, cache, false)
			detail.Tracked = true
			positions[detail.datasetID] = len(items)
			items = append(items, detail)
		}
	}
	for _, root := range saved {
		manifest := root.manifest()
		for _, dependency := range root.Entries[1:] {
			if _, ok := positions[dependency.datasetID]; ok {
				continue
			}
			resolution, err := manifest.resolve(dependency.datasetID)
			if err != nil {
				return items, err
			}
			positions[dependency.datasetID] = len(items)
			items = append(items, describeResolution(resolution, cache, false))
		}
	}
	return items, nil
}

func cacheDiskUsage(ctx context.Context, cache datasetCache) (int64, error) {
	var size int64
	err := fs.WalkDir(cache.root.FS(), ".", func(_ string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if entry.Type().IsRegular() {
			info, err := entry.Info()
			if errors.Is(err, fs.ErrNotExist) { // A temporary download may have just been published.
				return nil
			}
			if err != nil {
				return err
			}
			size += info.Size()
		}
		return nil
	})
	return size, err
}
