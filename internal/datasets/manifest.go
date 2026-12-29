// SPDX-License-Identifier: GPL-3.0-or-later

package datasets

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

	"github.com/mssr87/synsp/internal/inputio"
)

const (
	ManifestURL      = "https://data.mssr87.org/gofant/manifest.json"
	maxManifestBytes = 8 << 20
)

type Artifact struct {
	URL         string            `json:"url"`
	Size        *int64            `json:"size"`
	SHA256      string            `json:"sha256"`
	Inputs      map[string]string `json:"inputs,omitempty"`
	HeaderIndex *Artifact         `json:"header_index,omitempty"`
}

type ID struct {
	Key     string `json:"key"`
	Version string `json:"version"`
}

type ResolvedArtifact struct {
	ID
	Artifact
}

type Resolution struct {
	ID
	Entries []ResolvedArtifact `json:"artifacts"`
}

type Manifest map[string]map[string]Artifact

func ReadManifest(ctx context.Context, client *http.Client) (Manifest, error) {
	body, _, err := inputio.OpenHTTP(ctx, client, ManifestURL)
	if err != nil {
		return nil, fmt.Errorf("fetch dataset manifest: %w", err)
	}
	defer body.Close()
	var manifest Manifest
	if err := readDatasetJSON(ctx, body, &manifest); err != nil {
		return nil, fmt.Errorf("decode dataset manifest: %w", err)
	}
	if manifest == nil {
		return nil, fmt.Errorf("decode dataset manifest: expected a JSON object")
	}
	return manifest, nil
}

func readDatasetJSON(ctx context.Context, reader io.Reader, target any) error {
	data, err := io.ReadAll(io.LimitReader(inputio.ContextReader{Context: ctx, Reader: reader}, maxManifestBytes+1))
	if err != nil {
		return err
	}
	if len(data) > maxManifestBytes {
		return fmt.Errorf("dataset JSON exceeds %d bytes", maxManifestBytes)
	}
	return json.Unmarshal(data, target)
}

func (id ID) String() string { return id.Key + "@" + id.Version }

func ParseSelector(value, flagVersion string) (ID, error) {
	key, version, explicit := strings.Cut(value, "@")
	if key == "" || (explicit && (version == "" || strings.Contains(version, "@"))) ||
		(explicit && flagVersion != "") {
		return ID{}, fmt.Errorf("specify a dataset ID with at most one version (ID[@VERSION])")
	}
	if !explicit {
		version = flagVersion
	}
	return ID{key, version}, nil
}

func selectDatasetVersion(selector ID, versions []string) (ID, error) {
	if selector.Version != "" {
		if !slices.Contains(versions, selector.Version) {
			return ID{}, fmt.Errorf("dataset %s is unavailable (available versions: %s)", selector, strings.Join(versions, ", "))
		}
		return selector, nil
	}
	if len(versions) == 1 {
		selector.Version = versions[0]
		return selector, nil
	}
	return ID{}, fmt.Errorf("choose an exact version for %s from %s", selector.Key, strings.Join(versions, ", "))
}

func (m Manifest) DatasetKey(key string) string {
	if _, ok := m[key]; !ok && !strings.Contains(key, "/") {
		if example := "examples/" + key; m[example] != nil {
			return example
		}
	}
	return key
}

func (m Manifest) SelectID(selector ID) (ID, error) {
	selector.Key = m.DatasetKey(selector.Key)
	versions := sortedKeys(m[selector.Key])
	if len(versions) == 0 {
		return ID{}, fmt.Errorf("dataset %s is absent from the manifest", selector.Key)
	}
	return selectDatasetVersion(selector, versions)
}

func (m Manifest) Resolve(root ID) (Resolution, error) {
	resolution := Resolution{ID: root}
	seen := make(map[ID]bool)
	visiting := make(map[ID]bool)
	var visit func(ID) error
	visit = func(id ID) error {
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
		resolution.Entries = append(resolution.Entries, ResolvedArtifact{id, entry})
		for _, key := range sortedKeys(entry.Inputs) {
			if err := visit(ID{key, entry.Inputs[key]}); err != nil {
				return fmt.Errorf("dependency of %s: %w", id, err)
			}
		}
		delete(visiting, id)
		return nil
	}
	if err := visit(root); err != nil {
		return Resolution{}, err
	}
	return resolution, nil
}

func (r Resolution) artifacts() []ResolvedArtifact {
	files := slices.Clone(r.Entries)
	for _, file := range r.Entries {
		if index, ok := file.Index(); ok {
			files = append(files, index)
		}
	}
	return files
}

func (a *Artifact) normalize() error {
	parsed, err := url.Parse(a.URL)
	if err != nil || !inputio.IsHTTP(a.URL) || parsed.Hostname() == "" {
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
