// SPDX-License-Identifier: GPL-3.0-or-later

package datasets

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"strings"

	"github.com/mssr87/synsp/internal/inputio"
)

type Availability string

const (
	Cached      Availability = "cached"
	Partial     Availability = "partial"
	Remote      Availability = "remote"
	Unavailable Availability = "unavailable"
)

type FileInfo struct {
	ID
	Bytes       int64     `json:"bytes"`
	Cache       string    `json:"cache"`
	URL         string    `json:"url"`
	SHA256      string    `json:"sha256"`
	HeaderIndex *FileInfo `json:"header_index,omitempty"`
}

type Info struct {
	FileInfo
	Category     string       `json:"category"`
	Status       Availability `json:"status"`
	Remote       bool         `json:"remote"`
	Range        bool         `json:"range_access"`
	Tracked      bool         `json:"saved_resolution"`
	Dependencies []FileInfo   `json:"dependencies,omitempty"`
	Problem      string       `json:"problem,omitempty"`
}

type Catalog struct {
	Items      []Info
	CacheBytes int64
	Online     bool
	Notice     string
	manifest   Manifest
}

// Inspect refreshes the catalog for read-only callers such as experiment file generation.
func (m Manager) Inspect(ctx context.Context) (Catalog, error) {
	manifest, err := ReadManifest(ctx, m.Client)
	catalog := Catalog{manifest: manifest, Online: err == nil}
	if err != nil {
		catalog.Notice = "Remote manifest unavailable. Cached dataset metadata is shown where available."
	}
	return m.Browse(ctx, catalog, false)
}

func (c Catalog) HasManifest() bool                 { return c.manifest != nil }
func (c Catalog) Resolve(id ID) (Resolution, error) { return c.manifest.Resolve(id) }

const savedManifestPath = "manifest.json"

func (m Manager) List(ctx context.Context) ([]Info, error) {
	manifest, err := ReadManifest(ctx, m.Client)
	if err != nil {
		return nil, err
	}
	cache, err := m.OpenStatusCache()
	if err != nil {
		return nil, err
	}
	if cache.root != nil {
		defer cache.root.Close()
	}
	return describeManifest(ctx, manifest, cache, true)
}

func (m Manager) Info(ctx context.Context, selector ID) ([]string, []Info, error) {
	manifest, err := ReadManifest(ctx, m.Client)
	if err != nil {
		return nil, nil, err
	}
	selector.Key = manifest.DatasetKey(selector.Key)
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
	cache, err := m.OpenStatusCache()
	if err != nil {
		return nil, nil, err
	}
	if cache.root != nil {
		defer cache.root.Close()
	}
	items := make([]Info, 0, len(shown))
	for _, version := range shown {
		resolution, err := manifest.Resolve(ID{selector.Key, version})
		if err != nil {
			return nil, nil, err
		}
		items = append(items, describeResolution(resolution, cache, true))
	}
	return versions, items, nil
}

// Browse refreshes the remote catalog or recomputes local status for the
// current catalog after an operation. Saved resolutions also work offline
// when no manifest snapshot has been downloaded.
func (m Manager) Browse(ctx context.Context, previous Catalog, refresh bool) (Catalog, error) {
	current := previous
	if refresh {
		manifest, err := ReadManifest(ctx, m.Client)
		if err == nil {
			current = Catalog{manifest: manifest, Online: true}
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
	cache, err := m.OpenStatusCache()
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

func (m Manager) saveManifest(ctx context.Context, manifest Manifest) error {
	cache, err := OpenCache(m.CacheDir, m.Client, true)
	if err != nil {
		return err
	}
	defer cache.root.Close()
	// Store the published schema with public URLs. Pull always fetches fresh request URLs.
	public := make(Manifest)
	for key, versions := range manifest {
		public[key] = make(map[string]Artifact)
		for version, entry := range versions {
			public[key][version] = (ResolvedArtifact{ID{key, version}, entry}).public().Artifact
		}
	}
	return cache.publish(ctx, savedManifestPath, func(w io.Writer) error {
		return json.NewEncoder(w).Encode(public)
	})
}

func describeManifest(ctx context.Context, manifest Manifest, cache Cache, online bool) ([]Info, error) {
	items := make([]Info, 0)
	for _, key := range sortedKeys(manifest) {
		for _, version := range sortedKeys(manifest[key]) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			id := ID{key, version}
			resolution, err := manifest.Resolve(id)
			if err != nil {
				entry := manifest[key][version]
				detail := Info{
					FileInfo: FileInfo{ID: id, Cache: "invalid", URL: inputio.PublicURL(entry.URL), SHA256: entry.SHA256},
					Category: datasetCategory(key), Status: Unavailable, Problem: err.Error(),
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

func describeResolution(resolution Resolution, cache Cache, online bool) Info {
	root := resolution.Entries[0]
	info := Info{
		FileInfo: describeArtifact(root, cache),
		Category: datasetCategory(root.Key),
		Remote:   online,
	}
	for _, dependency := range resolution.Entries[1:] {
		info.Dependencies = append(info.Dependencies, describeArtifact(dependency, cache))
	}
	cached, total := 0, 0
	for _, entry := range resolution.Entries {
		total++
		if cache.cacheStatus(entry.Artifact) == "cached" {
			cached++
		}
		if index, ok := entry.Index(); ok {
			total++
			if cache.cacheStatus(index.Artifact) == "cached" {
				cached++
			}
			if address, err := url.Parse(entry.URL); err == nil && strings.HasSuffix(address.Path, ".moo") {
				info.Range = true
			}
		}
	}
	switch {
	case cached == total:
		info.Status = Cached
	case cached > 0:
		info.Status = Partial
	case online:
		info.Status = Remote
	default:
		info.Status = Unavailable
	}
	return info
}

func describeArtifact(entry ResolvedArtifact, cache Cache) FileInfo {
	file := FileInfo{
		ID:     entry.ID,
		Bytes:  *entry.Size,
		Cache:  cache.cacheStatus(entry.Artifact),
		URL:    inputio.PublicURL(entry.URL),
		SHA256: entry.SHA256,
	}
	if index, ok := entry.Index(); ok {
		detail := describeArtifact(index, cache)
		file.HeaderIndex = &detail
	}
	return file
}

func datasetCategory(key string) string {
	category, _, _ := strings.Cut(key, "/")
	return category
}

func includeSavedDatasets(ctx context.Context, items []Info, cache Cache) ([]Info, error) {
	saved, err := cache.resolutions(ctx)
	if err != nil {
		return items, err
	}
	positions := make(map[ID]int, len(items))
	for i, item := range items {
		positions[item.ID] = i
	}
	// Put exact saved roots ahead of dependency-only fallback records.
	for _, resolution := range saved {
		if i, ok := positions[resolution.ID]; ok {
			items[i].Tracked = true
		} else {
			detail := describeResolution(resolution, cache, false)
			detail.Tracked = true
			positions[detail.ID] = len(items)
			items = append(items, detail)
		}
	}
	for _, root := range saved {
		manifest := root.manifest()
		for _, dependency := range root.Entries[1:] {
			if _, ok := positions[dependency.ID]; ok {
				continue
			}
			resolution, err := manifest.Resolve(dependency.ID)
			if err != nil {
				return items, err
			}
			positions[dependency.ID] = len(items)
			items = append(items, describeResolution(resolution, cache, false))
		}
	}
	return items, nil
}

func cacheDiskUsage(ctx context.Context, cache Cache) (int64, error) {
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
