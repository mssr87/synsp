// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"strings"

	"github.com/mssr87/gofant/pfantio"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/inputio"
)

// managedStore keeps one manifest snapshot and cache lease for the invocation.
type managedStore struct {
	client   *http.Client
	cache    datasets.Cache
	close    func() error
	manifest datasets.Manifest
	saved    map[datasets.ID]bool
}

type managedPlan struct {
	inputs PresetInputs
	record SourceRecord
	saved  []datasets.Resolution
}

func (store *managedStore) plan(ctx context.Context, req Request, report Progress) (managedPlan, error) {
	if !req.RemoteOnly && store.close == nil {
		cache, err := datasets.OpenCache(req.CacheDir, store.client, !req.Offline)
		if err != nil {
			return managedPlan{}, err
		}
		lock, err := cache.Lock(ctx, false)
		if err != nil {
			cache.Close()
			return managedPlan{}, err
		}
		store.cache = cache
		store.close = func() error { return errors.Join(lock.Close(), cache.Close()) }
	}
	strategy := "hybrid"
	if req.Offline {
		strategy = "offline"
	} else if req.RemoteOnly {
		strategy = "remote-only"
	}
	id := datasets.ID{Key: "examples/" + strings.TrimPrefix(req.Preset, "examples/"), Version: req.Version}
	var resolution datasets.Resolution
	var saved []datasets.Resolution
	var presetID *datasets.ID
	var err error
	preset := PresetInputs{Files: make(map[string]datasets.ResolvedArtifact)}
	if req.Preset != "" {
		presetID = &id
	}
	if !req.Offline {
		if presetID != nil {
			report.statusf("Resolving %s", id)
		} else {
			report.statusf("Resolving configured datasets")
		}
		if store.manifest == nil {
			store.manifest, err = datasets.ReadManifest(ctx, store.client)
			if err != nil {
				return managedPlan{}, err
			}
		}
	}
	if presetID != nil {
		if req.Offline {
			report.statusf("Resolving cached %s", id)
			resolution, err = store.cache.LoadResolution(ctx, id)
			if err != nil {
				return managedPlan{}, fmt.Errorf("open saved resolution for %s (prepare it with datasets pull): %w", id, err)
			}
		} else {
			resolution, err = store.manifest.Resolve(id)
			if err != nil {
				return managedPlan{}, err
			}
		}
		preset, err = PresetFiles(resolution)
		if err != nil {
			return managedPlan{}, err
		}
		saved = append(saved, resolution)
	}
	var overrides map[string]PresetOverride
	if presetID != nil {
		overrides = presetOverrides(req, preset)
	}
	for _, filename := range sortedKeys(req.Datasets) {
		pin := req.Datasets[filename]
		if req.Offline {
			resolution, err = store.cache.FindResolution(ctx, pin, false)
		} else {
			resolution, err = store.manifest.Resolve(pin)
		}
		if err != nil {
			return managedPlan{}, fmt.Errorf("resolve %s for %s: %w", pin, filename, err)
		}
		if original, ok := preset.Files[filename]; ok && original.ID != pin {
			if overrides == nil {
				overrides = make(map[string]PresetOverride)
			}
			overrides[filename] = PresetOverride{ID: original.ID, ExpectedSHA256: original.SHA256, ReplacementFile: filename}
			if filename == "grid.moo" {
				if index, ok := original.Index(); ok {
					replacement := ""
					if resolution.Entries[0].HeaderIndex != nil {
						replacement = "grid.moo.index"
					}
					overrides["grid.moo.index"] = PresetOverride{ID: index.ID, ExpectedSHA256: index.SHA256, ReplacementFile: replacement}
				}
			}
		}
		preset.Files[filename] = resolution.Entries[0]
		preset.Extra = append(preset.Extra, resolution.Entries[1:]...)
		saved = append(saved, resolution)
	}
	return managedPlan{
		inputs: preset, saved: saved,
		record: SourceRecord{Preset: presetID, DatasetStrategy: strategy, PresetOverrides: overrides},
	}, nil
}

func (store *managedStore) openArtifact(ctx context.Context, req Request, report Progress, a datasets.ResolvedArtifact) (io.ReadCloser, InputRecord, error) {
	if req.RemoteOnly {
		report.statusf("Downloading %s", a.ID)
		return openRemoteArtifact(ctx, store.client, a)
	}
	file, err := store.cache.Ensure(ctx, a, req.Offline, func(update datasets.Transfer) {
		if update.Started {
			report.statusf("Downloading %s", update.ID)
		}
	})
	if err != nil {
		return nil, InputRecord{}, err
	}
	return file, cachedRecord(a, file), nil
}

func (store *managedStore) openGrid(ctx context.Context, req Request, report Progress, plan managedPlan, files map[string]InputRecord) (gridSource, error) {
	open := func(a datasets.ResolvedArtifact) (io.ReadCloser, InputRecord, error) {
		return store.openArtifact(ctx, req, report, a)
	}
	var source gridSource
	var err error
	grid := plan.inputs.Files["grid.moo"]
	if req.Overrides["grid.moo"] != "" {
		report.statusf("Preparing explicit atmosphere grid")
		source, err = openSelectedGrid(ctx, store.client, nil, req, report, files)
	} else {
		if !req.RemoteOnly {
			source, err = openCachedGrid(ctx, store.cache, grid, req.Offline, report, files)
		}
		if err == nil && source.grid == nil {
			report.statusf("Preparing remote atmosphere grid (%s)", grid.ID)
			source.grid, err = openPresetGridRanges(ctx, store.client, grid, files, open)
		}
	}
	if err != nil {
		return gridSource{}, err
	}
	if _, selected := req.Datasets["grid.moo"]; selected {
		for _, name := range []string{"grid.moo", "grid.moo.index"} {
			if record, ok := files[name]; ok {
				record.Override = true
				files[name] = record
			}
		}
	}

	return source, nil
}

func (store *managedStore) opener(ctx context.Context, req Request, report Progress, plan managedPlan, files map[string]InputRecord) func(string) (io.ReadCloser, error) {
	return pfantOpener(ctx, store.client, nil, req, report, files, func(name string) (io.ReadCloser, error) {
		artifact, ok := plan.inputs.Files[name]
		if !ok {
			// GoFANT probes mollist.dat before opening the catalog.
			return nil, fs.ErrNotExist
		}
		file, record, err := store.openArtifact(ctx, req, report, artifact)
		if err != nil {
			// A missing pin is a hard error, including for optional PFANT files.
			if errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("load pinned %s: %v", name, err)
			}
			return nil, fmt.Errorf("load pinned %s: %w", name, err)
		}
		_, record.Override = req.Datasets[name]
		files[name] = record
		return file, nil
	})
}

func (store *managedStore) save(ctx context.Context, plan managedPlan) error {
	if plan.record.DatasetStrategy != "hybrid" {
		return nil
	}
	if store.saved == nil {
		store.saved = make(map[datasets.ID]bool)
	}
	for _, resolution := range plan.saved {
		if !store.saved[resolution.ID] {
			if err := store.cache.SaveResolution(ctx, resolution); err != nil {
				return err
			}
			store.saved[resolution.ID] = true
		}
	}
	return nil
}

func presetOverrides(req Request, preset PresetInputs) map[string]PresetOverride {
	if len(req.Overrides) == 0 && req.Native == nil {
		return nil
	}
	overrides := make(map[string]PresetOverride)
	for replacement := range req.Overrides {
		original := replacement
		if replacement == "mollist.dat" {
			original = "molecules.dat"
		}
		pin := preset.Files[original]
		overrides[original] = PresetOverride{ID: pin.ID, ExpectedSHA256: pin.SHA256, ReplacementFile: replacement}
	}
	if req.Native != nil {
		pin := preset.Files["main.dat"]
		overrides["main.dat"] = PresetOverride{ID: pin.ID, ExpectedSHA256: pin.SHA256, ReplacementConfig: true}
	}
	if req.Overrides["grid.moo"] != "" {
		if index, declared := preset.Files["grid.moo"].Index(); declared {
			replacement := ""
			if req.GridIndex != "" {
				replacement = "grid.moo.index"
			}
			overrides["grid.moo.index"] = PresetOverride{ID: index.ID, ExpectedSHA256: index.SHA256, ReplacementFile: replacement}
		}
	}
	return overrides
}

func openCachedGrid(ctx context.Context, c datasets.Cache, artifact datasets.ResolvedArtifact, offline bool, report Progress, files map[string]InputRecord) (gridSource, error) {
	file, err := c.OpenVerified(ctx, artifact)
	if err != nil {
		if !offline && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, datasets.ErrIntegrity)) {
			return gridSource{}, nil
		}
		return gridSource{}, fmt.Errorf("cached grid %s: %w", artifact.ID, err)
	}
	report.statusf("Preparing cached atmosphere grid (%s)", artifact.ID)
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return gridSource{}, err
	}
	record := cachedRecord(artifact, file)
	source, err := prepareLocalGrid(file, info, record.Path)
	if err != nil {
		file.Close()
		return gridSource{}, err
	}
	files["grid.moo"] = record
	return source, nil
}

func openRemoteArtifact(ctx context.Context, client *http.Client, artifact datasets.ResolvedArtifact) (io.ReadCloser, InputRecord, error) {
	body, observed, err := artifact.OpenRemote(ctx, client)
	if err != nil {
		return nil, InputRecord{}, err
	}
	record := pinnedRecord(artifact)
	record.SizeBytes, record.SHA256, record.ChecksumStatus = *artifact.Size, artifact.SHA256, "verified"
	record.ETag, record.ResolvedURL = observed.ETag, observed.ResolvedURL
	return body, record, nil
}

func openPresetGridRanges(ctx context.Context, client *http.Client, artifact datasets.ResolvedArtifact, files map[string]InputRecord, open func(datasets.ResolvedArtifact) (io.ReadCloser, InputRecord, error)) (*pfantio.MOOGrid, error) {
	ranges, err := openGridRanges(ctx, client, artifact.URL)
	if err != nil {
		return nil, err
	}
	if ranges.Size() != *artifact.Size {
		return nil, fmt.Errorf("remote grid %s has %d bytes, manifest expects %d", artifact.ID, ranges.Size(), *artifact.Size)
	}
	record := pinnedRecord(artifact)
	record.SizeBytes, record.ETag, record.ChecksumStatus = ranges.Size(), ranges.ETag(), "not_checked"
	files["grid.moo"] = record

	index, ok := artifact.Index()
	if !ok {
		return readRemoteGrid(ranges)
	}
	indexFile, indexRecord, err := open(index)
	if err != nil {
		return nil, err
	}
	defer indexFile.Close()
	grid, err := pfantio.ReadMOOGridWithIndex(ranges, ranges.Size(), ranges.ETag(), inputio.ContextReader{Context: ctx, Reader: indexFile})
	if err != nil {
		return nil, fmt.Errorf("remote MARCS grid header index %s: %w", index.ID, err)
	}
	files["grid.moo.index"] = indexRecord
	return grid, nil
}

func pinnedRecord(a datasets.ResolvedArtifact) InputRecord {
	return InputRecord{URL: inputio.PublicURL(a.URL), Dataset: a.Key, Version: a.Version, ExpectedSHA256: a.SHA256}
}
func cachedRecord(a datasets.ResolvedArtifact, file *os.File) InputRecord {
	record := pinnedRecord(a)
	record.Path, record.SizeBytes, record.SHA256, record.ChecksumStatus = file.Name(), *a.Size, a.SHA256, "verified"
	return record
}
