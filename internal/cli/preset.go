// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"

	"github.com/mssr87/gofant/pfantio"
)

func openManagedInputs(ctx context.Context, client *http.Client, req request, report runReport) (runSource, error) {
	id := datasetID{"examples/" + strings.TrimPrefix(req.preset, "examples/"), req.version}
	var cache datasetCache
	var closeCache func() error
	ready := false
	defer func() {
		if !ready && closeCache != nil {
			closeCache()
		}
	}()

	var resolution datasetResolution
	var manifest datasetManifest
	var saved []datasetResolution
	var presetID *datasetID
	var err error
	strategy := "remote-only"
	open := func(a resolvedArtifact) (io.ReadCloser, inputRecord, error) {
		report.statusf("Downloading %s", a.datasetID)
		return openRemoteArtifact(ctx, client, a)
	}
	if !req.remoteOnly {
		cache, err = openDatasetCache(req.cacheDir, client, report, !req.offline)
		if err != nil {
			return runSource{}, err
		}
		lock, err := cache.lock(ctx, false)
		if err != nil {
			cache.root.Close()
			return runSource{}, err
		}
		closeCache = func() error { return errors.Join(lock.Close(), cache.root.Close()) }
		strategy = "hybrid"
		open = func(a resolvedArtifact) (io.ReadCloser, inputRecord, error) {
			return cache.ensure(ctx, a, req.offline)
		}
	}
	if req.offline {
		strategy = "offline"
	}
	preset := presetResolution{Files: make(map[string]resolvedArtifact)}
	if req.preset != "" {
		presetID = &id
	}
	if !req.offline {
		if presetID != nil {
			report.statusf("Resolving %s", id)
		} else {
			report.statusf("Resolving configured datasets")
		}
		manifest, err = readManifest(ctx, client)
		if err != nil {
			return runSource{}, err
		}
	}
	if presetID != nil {
		if req.offline {
			report.statusf("Resolving cached %s", id)
			resolution, err = cache.readResolution(ctx, resolutionPath(id))
			if err != nil {
				return runSource{}, fmt.Errorf("open saved resolution for %s (prepare it with datasets pull): %w", id, err)
			}
		} else {
			resolution, err = manifest.resolve(id)
			if err != nil {
				return runSource{}, err
			}
		}
		preset, err = resolution.preset()
		if err != nil {
			return runSource{}, err
		}
		saved = append(saved, resolution)
	}
	var overrides map[string]presetOverride
	if presetID != nil {
		overrides = presetOverrides(req, preset)
	}
	for _, filename := range sortedKeys(req.datasets) {
		pin := req.datasets[filename]
		if req.offline {
			resolution, err = cache.cachedResolution(ctx, pin, false)
		} else {
			resolution, err = manifest.resolve(pin)
		}
		if err != nil {
			return runSource{}, fmt.Errorf("resolve %s for %s: %w", pin, filename, err)
		}
		if original, ok := preset.Files[filename]; ok && original.datasetID != pin {
			if overrides == nil {
				overrides = make(map[string]presetOverride)
			}
			overrides[filename] = presetOverride{datasetID: original.datasetID, ExpectedSHA256: original.SHA256, ReplacementFile: filename}
			if filename == "grid.moo" {
				if index, ok := original.index(); ok {
					replacement := ""
					if resolution.Entries[0].HeaderIndex != nil {
						replacement = "grid.moo.index"
					}
					overrides["grid.moo.index"] = presetOverride{datasetID: index.datasetID, ExpectedSHA256: index.SHA256, ReplacementFile: replacement}
				}
			}
		}
		preset.Files[filename] = resolution.Entries[0]
		preset.Extra = append(preset.Extra, resolution.Entries[1:]...)
		saved = append(saved, resolution)
	}
	files := make(map[string]inputRecord)
	for _, artifact := range preset.Extra {
		// Retain provenance for declared dependencies without PFANT filenames.
		file, record, err := open(artifact)
		if err != nil {
			return runSource{}, err
		}
		if err := file.Close(); err != nil {
			return runSource{}, err
		}
		files["dataset:"+artifact.datasetID.String()] = record
	}
	var source runSource
	grid := preset.Files["grid.moo"]
	if req.overrides["grid.moo"] != "" {
		report.statusf("Preparing explicit atmosphere grid")
		source, err = openSelectedGrid(ctx, client, nil, req, report, files)
	} else {
		if !req.remoteOnly {
			source, err = cache.openCachedGrid(ctx, grid, req.offline, files)
		}
		if err == nil && source.grid == nil {
			report.statusf("Preparing remote atmosphere grid (%s)", grid.datasetID)
			source.grid, err = openPresetGridRanges(ctx, client, grid, files, open)
		}
	}
	if err != nil {
		return runSource{}, err
	}
	if _, selected := req.datasets["grid.moo"]; selected {
		for _, name := range []string{"grid.moo", "grid.moo.index"} {
			if record, ok := files[name]; ok {
				record.Override = true
				files[name] = record
			}
		}
	}

	if closeCache != nil {
		closeGrid := source.close
		source.close = func() error {
			if closeGrid != nil {
				return errors.Join(closeGrid(), closeCache())
			}
			return closeCache()
		}
	}
	if strategy == "hybrid" {
		checkGrid := source.check
		source.check = func() error {
			if checkGrid != nil {
				if err := checkGrid(); err != nil {
					return err
				}
			}
			for _, resolution := range saved {
				if err := cache.saveResolution(ctx, resolution); err != nil {
					return err
				}
			}
			return nil
		}
	}
	source.record = sourceRecord{Preset: presetID, DatasetStrategy: strategy, Files: files, PresetOverrides: overrides}
	source.open = pfantOpener(ctx, client, nil, req, report, files, func(name string) (io.ReadCloser, error) {
		artifact, ok := preset.Files[name]
		if !ok {
			// GoFANT probes mollist.dat before opening the catalog.
			return nil, fs.ErrNotExist
		}
		file, record, err := open(artifact)
		if err != nil {
			// A missing pin is a hard error, including for optional PFANT files.
			if errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("load pinned %s: %v", name, err)
			}
			return nil, fmt.Errorf("load pinned %s: %w", name, err)
		}
		_, record.Override = req.datasets[name]
		files[name] = record
		return file, nil
	})
	ready = true
	return source, nil
}

func presetOverrides(req request, preset presetResolution) map[string]presetOverride {
	if len(req.overrides) == 0 && req.native == nil {
		return nil
	}
	overrides := make(map[string]presetOverride)
	for replacement := range req.overrides {
		original := replacement
		if replacement == "mollist.dat" {
			original = "molecules.dat"
		}
		pin := preset.Files[original]
		overrides[original] = presetOverride{datasetID: pin.datasetID, ExpectedSHA256: pin.SHA256, ReplacementFile: replacement}
	}
	if req.native != nil {
		pin := preset.Files["main.dat"]
		overrides["main.dat"] = presetOverride{datasetID: pin.datasetID, ExpectedSHA256: pin.SHA256, ReplacementConfig: true}
	}
	if req.overrides["grid.moo"] != "" {
		if index, declared := preset.Files["grid.moo"].index(); declared {
			replacement := ""
			if req.gridIndex != "" {
				replacement = "grid.moo.index"
			}
			overrides["grid.moo.index"] = presetOverride{datasetID: index.datasetID, ExpectedSHA256: index.SHA256, ReplacementFile: replacement}
		}
	}
	return overrides
}

func (c datasetCache) openCachedGrid(ctx context.Context, artifact resolvedArtifact, offline bool, files map[string]inputRecord) (runSource, error) {
	file, record, err := c.openVerified(ctx, artifact)
	if err != nil {
		if !offline && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, errArtifactIntegrity)) {
			return runSource{}, nil
		}
		return runSource{}, fmt.Errorf("cached grid %s: %w", artifact.datasetID, err)
	}
	c.report.statusf("Preparing cached atmosphere grid (%s)", artifact.datasetID)
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return runSource{}, err
	}
	source, err := prepareLocalGrid(file, info, record.Path)
	if err != nil {
		file.Close()
		return runSource{}, err
	}
	files["grid.moo"] = record
	return source, nil
}

func openRemoteArtifact(ctx context.Context, client *http.Client, artifact resolvedArtifact) (io.ReadCloser, inputRecord, error) {
	body, observed, err := artifact.download(ctx, client)
	if err != nil {
		return nil, inputRecord{}, err
	}
	defer body.Close()
	var data bytes.Buffer
	if err := artifact.copyVerified(ctx, &data, body); err != nil {
		return nil, inputRecord{}, fmt.Errorf("verify %s: %w", artifact.datasetID, err)
	}
	record := artifact.record()
	record.SizeBytes, record.SHA256, record.ChecksumStatus = *artifact.Size, artifact.SHA256, "verified"
	record.ETag, record.ResolvedURL = observed.ETag, observed.ResolvedURL
	return io.NopCloser(&data), record, nil
}

func openPresetGridRanges(ctx context.Context, client *http.Client, artifact resolvedArtifact, files map[string]inputRecord, open func(resolvedArtifact) (io.ReadCloser, inputRecord, error)) (*pfantio.MOOGrid, error) {
	ranges, err := openGridRanges(ctx, client, artifact.URL)
	if err != nil {
		return nil, err
	}
	if ranges.Size() != *artifact.Size {
		return nil, fmt.Errorf("remote grid %s has %d bytes, manifest expects %d", artifact.datasetID, ranges.Size(), *artifact.Size)
	}
	record := artifact.record()
	record.SizeBytes, record.ETag, record.ChecksumStatus = ranges.Size(), ranges.ETag(), "not_checked"
	files["grid.moo"] = record

	index, ok := artifact.index()
	if !ok {
		return readRemoteGrid(ranges)
	}
	indexFile, indexRecord, err := open(index)
	if err != nil {
		return nil, err
	}
	defer indexFile.Close()
	grid, err := pfantio.ReadMOOGridWithIndex(ranges, ranges.Size(), ranges.ETag(), contextReader{ctx, indexFile})
	if err != nil {
		return nil, fmt.Errorf("remote MARCS grid header index %s: %w", index.datasetID, err)
	}
	files["grid.moo.index"] = indexRecord
	return grid, nil
}
