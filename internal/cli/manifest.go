// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

const (
	manifestURL          = "https://data.mssr87.org/gofant/manifest.json"
	defaultPresetVersion = "v1.0.0"
	maxManifestBytes     = 8 << 20
)

type artifact struct {
	URL         string            `json:"url"`
	Size        *int64            `json:"size"`
	SHA256      string            `json:"sha256"`
	Inputs      map[string]string `json:"inputs,omitempty"`
	HeaderIndex *artifact         `json:"header_index,omitempty"`
}

type datasetID struct {
	Key     string `json:"key"`
	Version string `json:"version"`
}

type resolvedArtifact struct {
	datasetID
	artifact
}

type datasetResolution struct {
	datasetID
	Entries []resolvedArtifact `json:"artifacts"`
}

type presetResolution struct {
	Files map[string]resolvedArtifact
	Extra []resolvedArtifact
}

type datasetManifest map[string]map[string]artifact

func readManifest(ctx context.Context, client *http.Client) (datasetManifest, error) {
	body, _, err := openHTTPInput(ctx, client, manifestURL)
	if err != nil {
		return nil, fmt.Errorf("fetch dataset manifest: %w", err)
	}
	defer body.Close()
	var manifest datasetManifest
	if err := readDatasetJSON(ctx, body, &manifest); err != nil {
		return nil, fmt.Errorf("decode dataset manifest: %w", err)
	}
	if manifest == nil {
		return nil, fmt.Errorf("decode dataset manifest: expected a JSON object")
	}
	return manifest, nil
}

func readDatasetJSON(ctx context.Context, reader io.Reader, target any) error {
	data, err := io.ReadAll(io.LimitReader(contextReader{ctx, reader}, maxManifestBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxManifestBytes {
		return fmt.Errorf("dataset JSON exceeds %d bytes", maxManifestBytes)
	}
	return json.Unmarshal(data, target)
}

func (id datasetID) String() string { return id.Key + "@" + id.Version }

func parseDatasetSelector(value, flagVersion string) (datasetID, error) {
	key, version, explicit := strings.Cut(value, "@")
	if key == "" || (explicit && (version == "" || strings.Contains(version, "@"))) ||
		(explicit && flagVersion != "") {
		return datasetID{}, fmt.Errorf("specify a dataset ID with at most one version (ID[@VERSION])")
	}
	if !explicit {
		version = flagVersion
	}
	return datasetID{key, version}, nil
}

func selectDatasetVersion(selector datasetID, versions []string) (datasetID, error) {
	if selector.Version != "" {
		if !slices.Contains(versions, selector.Version) {
			return datasetID{}, fmt.Errorf("dataset %s is unavailable (available versions: %s)", selector, strings.Join(versions, ", "))
		}
		return selector, nil
	}
	if len(versions) == 1 {
		selector.Version = versions[0]
		return selector, nil
	}
	return datasetID{}, fmt.Errorf("choose an exact version for %s from %s", selector.Key, strings.Join(versions, ", "))
}

func (m datasetManifest) datasetKey(key string) string {
	if _, ok := m[key]; !ok && !strings.Contains(key, "/") {
		if example := "examples/" + key; m[example] != nil {
			return example
		}
	}
	return key
}

func (m datasetManifest) selectID(selector datasetID) (datasetID, error) {
	selector.Key = m.datasetKey(selector.Key)
	versions := sortedKeys(m[selector.Key])
	if len(versions) == 0 {
		return datasetID{}, fmt.Errorf("dataset %s is absent from the manifest", selector.Key)
	}
	return selectDatasetVersion(selector, versions)
}

func (m datasetManifest) resolve(root datasetID) (datasetResolution, error) {
	resolution := datasetResolution{datasetID: root}
	seen := make(map[datasetID]bool)
	visiting := make(map[datasetID]bool)
	var visit func(datasetID) error
	visit = func(id datasetID) error {
		if visiting[id] {
			return fmt.Errorf("cyclic dependency %s", id)
		}
		if seen[id] {
			return nil
		}
		entry, ok := m[id.Key][id.Version]
		if !ok || id.Key == "" || id.Version == "" {
			return fmt.Errorf("dataset %s is absent from the manifest", id)
		}
		if err := entry.normalize(); err != nil {
			return fmt.Errorf("dataset %s: %w", id, err)
		}
		seen[id], visiting[id] = true, true
		resolution.Entries = append(resolution.Entries, resolvedArtifact{id, entry})
		for _, key := range sortedKeys(entry.Inputs) {
			if err := visit(datasetID{key, entry.Inputs[key]}); err != nil {
				return fmt.Errorf("dependency of %s: %w", id, err)
			}
		}
		delete(visiting, id)
		return nil
	}
	if err := visit(root); err != nil {
		return datasetResolution{}, err
	}
	return resolution, nil
}

func (r datasetResolution) preset() (presetResolution, error) {
	preset := presetResolution{Files: make(map[string]resolvedArtifact)}
	name, ok := strings.CutPrefix(r.Key, "examples/")
	if !ok {
		return presetResolution{}, fmt.Errorf("%s is not an example", r.Key)
	}
	fileNames := presetFilenames(name)
	for _, entry := range r.Entries {
		if file, ok := fileNames[entry.Key]; ok {
			if previous, exists := preset.Files[file]; exists {
				return presetResolution{}, fmt.Errorf("example %s has conflicting pins for %s (%s and %s)", r.datasetID, file, previous.Version, entry.Version)
			}
			preset.Files[file] = entry
		} else {
			preset.Extra = append(preset.Extra, entry)
		}
	}
	for _, key := range sortedKeys(fileNames) {
		if file := fileNames[key]; preset.Files[file].Key == "" {
			return presetResolution{}, fmt.Errorf("example %s has no pinned dependency %s (%s)", r.datasetID, key, file)
		}
	}
	return preset, nil
}

func (r datasetResolution) artifacts() []resolvedArtifact {
	files := slices.Clone(r.Entries)
	for _, file := range r.Entries {
		if index, ok := file.index(); ok {
			files = append(files, index)
		}
	}
	return files
}

func presetFilenames(name string) map[string]string {
	return map[string]string{
		"examples/" + name:                 "main.dat",
		"marcs/grid/barbuy-pfant":          "grid.moo",
		"hydrogen/ionization/pfant":        "absoru2.dat",
		"hydrogen/line-catalog/pfant":      "hmap.dat",
		"atomic/line-catalog/pfant":        "atoms.dat",
		"atomic/partition-functions/pfant": "partit.dat",
		"composition/abundances/" + name:   "abonds.dat",
		"composition/dissociation/" + name: "dissoc.dat",
		"molecular/line-catalog/pfant":     "molecules.dat",
	}
}

func (a *artifact) normalize() error {
	parsed, err := url.Parse(a.URL)
	if err != nil || !isHTTP(a.URL) || parsed.Hostname() == "" {
		return fmt.Errorf("expected an absolute HTTP(S) artifact URL")
	}
	digest, err := hex.DecodeString(a.SHA256)
	if err != nil || len(digest) != sha256.Size || a.Size == nil || *a.Size < 0 || *a.Size == 1<<63-1 {
		return fmt.Errorf("invalid artifact size or SHA-256")
	}
	a.SHA256 = hex.EncodeToString(digest)
	if a.HeaderIndex != nil {
		index := *a.HeaderIndex
		if index.Size == nil || *index.Size <= 0 || *index.Size >= *a.Size || index.HeaderIndex != nil || len(index.Inputs) != 0 {
			return fmt.Errorf("invalid companion header index declaration")
		}
		if err := index.normalize(); err != nil {
			return fmt.Errorf("companion header index: %w", err)
		}
		a.HeaderIndex = &index
	}
	return nil
}

func sortedKeys[V any](entries map[string]V) []string {
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
