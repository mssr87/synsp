// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"

	"github.com/mssr87/gofant"
	"go.yaml.in/yaml/v3"
)

type initSelection struct {
	preset, version, inputDir string
}

type configInitializer struct{ datasetManager }

func (i configInitializer) catalog(ctx context.Context) (datasetCatalog, error) {
	manifest, err := readManifest(ctx, i.client)
	catalog := datasetCatalog{manifest: manifest, Online: err == nil}
	if err != nil {
		catalog.Notice = "Remote manifest unavailable. Cached dataset metadata is shown where available."
	}
	// The initializer reads existing cache metadata without refreshing the cached manifest.
	return i.browse(ctx, catalog, false)
}

func (i configInitializer) prepare(ctx context.Context, selection initSelection, catalog datasetCatalog) (synthConfig, datasetResolution, error) {
	config := synthConfig{Version: 1, Settings: &scientificSettings{}}
	var resolution datasetResolution
	var reader io.ReadCloser
	if selection.preset != "" {
		id := datasetID{"examples/" + strings.TrimPrefix(selection.preset, "examples/"), selection.version}
		cache, err := i.openStatusCache()
		if err != nil {
			return config, resolution, err
		}
		if cache.root != nil {
			defer cache.root.Close()
		}
		if catalog.manifest == nil && !catalog.Online && catalog.Notice == "" {
			catalog, err = i.catalog(ctx)
			if err != nil {
				return config, resolution, err
			}
		}
		if catalog.Online {
			resolution, err = catalog.manifest.resolve(id)
		} else if cache.root != nil {
			resolution, err = cache.cachedResolution(ctx, id, false)
		} else {
			err = fmt.Errorf("preset %s requires the remote manifest or a saved local resolution", id)
		}
		if err != nil {
			return config, resolution, err
		}
		preset, err := resolution.preset()
		if err != nil {
			return config, resolution, err
		}
		main := preset.Files["main.dat"]
		if cache.root != nil {
			reader, _, err = cache.openVerified(ctx, main)
			if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errArtifactIntegrity) {
				return config, resolution, fmt.Errorf("read preset settings %s: %w", id, err)
			}
		}
		if reader == nil {
			if !catalog.Online {
				return config, resolution, fmt.Errorf("verified main.dat for %s is unavailable offline", id)
			}
			reader, _, err = openRemoteArtifact(ctx, i.client, main)
			if err != nil {
				return config, resolution, err
			}
		}
		config.Preset, config.PresetVersion = strings.TrimPrefix(id.Key, "examples/"), id.Version
	} else if selection.inputDir != "" {
		dir, err := filepath.Abs(selection.inputDir)
		if err != nil {
			return config, resolution, err
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			return config, resolution, fmt.Errorf("open PFANT input directory: %w", err)
		}
		defer root.Close()
		info, err := root.Stat("main.dat")
		if err != nil {
			return config, resolution, fmt.Errorf("locate PFANT main.dat: %w", err)
		}
		if !info.Mode().IsRegular() {
			return config, resolution, errors.New("PFANT main.dat must be a regular file")
		}
		reader, err = root.Open("main.dat")
		if err != nil {
			return config, resolution, fmt.Errorf("open PFANT main.dat: %w", err)
		}
		config.InputDir = dir
	} else {
		return config, resolution, nil
	}
	options, err := gofant.ReadPFANTRunOptions(contextReader{ctx, reader})
	if err := errors.Join(err, reader.Close()); err != nil {
		return config, resolution, fmt.Errorf("read PFANT main.dat: %w", err)
	}
	config.Settings = settingsFromPFANT(options)
	return config, resolution, nil
}

func settingsFromPFANT(o gofant.RunOptions) *scientificSettings {
	s := &scientificSettings{
		Temperature: &o.Target.TemperatureK, LogGravity: &o.Target.LogGravityCGS, Metallicity: &o.Target.FeH,
		Abundance: &o.Composition.AbundanceOffsetDex, Hydrogen: o.HydrogenMetallicityDex,
		Start: &o.Span.StartAngstrom, End: &o.Span.EndAngstrom, Step: &o.Span.StepAngstrom, Interval: &o.IntervalWidthAngstrom,
		Microturbulence: o.MicroturbulenceKMS, LogTau: o.MicroturbulenceLogTau,
	}
	if o.Broadening != nil {
		s.FWHM = &o.Broadening.FWHMAngstrom
		if o.Broadening.StepAngstrom != 0 {
			s.OutputStep = &o.Broadening.StepAngstrom
		}
	}
	if o.Flux.UseDiskPosition {
		s.Mu = &o.Flux.Mu
	}
	return s
}

func validateInitializedConfig(config synthConfig) error {
	if config.Settings == nil {
		return errors.New("enter the synthesis settings")
	}
	if err := config.Settings.validate(true); err != nil {
		return err
	}
	var options gofant.RunOptions
	config.Settings.apply(&options)
	if err := validateNativeRange(options); err != nil {
		return err
	}
	req := request{workers: 1, out: "results", overrides: make(map[string]string), version: defaultPresetVersion}
	if err := req.applyConfig(config, ".", synthFileOptions, false); err != nil {
		return err
	}
	return req.validate(synthFileOptions)
}

func renderInitializedConfig(config synthConfig, out string, template bool) ([]byte, error) {
	if !template {
		if err := validateInitializedConfig(config); err != nil {
			return nil, err
		}
	}
	config.Inputs = maps.Clone(config.Inputs)
	if out != "-" {
		base, err := filepath.Abs(filepath.Dir(out))
		if err != nil {
			return nil, err
		}
		relative := func(path string) string {
			if !filepath.IsAbs(path) {
				return path
			}
			if rel, err := filepath.Rel(base, path); err == nil {
				return filepath.ToSlash(rel)
			}
			return path
		}
		config.InputDir = relative(config.InputDir)
		for name, path := range config.Inputs {
			config.Inputs[name] = relative(path)
		}
	}
	var document yaml.Node
	if err := document.Encode(config); err != nil {
		return nil, err
	}
	document.HeadComment = "SynSP synthesis configuration."
	if template {
		document.HeadComment += "\nFill in the required settings and select a PFANT input directory, preset, or explicit input files."
		document.Content = append(document.Content[:2], append([]*yaml.Node{
			{Kind: yaml.ScalarNode, Value: "input_dir"},
			{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null", LineComment: "Path to the directory containing the PFANT data files."},
		}, document.Content[2:]...)...)
	}
	for n := 0; n < len(document.Content); n += 2 {
		key, node := document.Content[n].Value, document.Content[n+1]
		switch key {
		case "preset_version":
			node.LineComment = "Exact version of the published setup and its dependency pins."
		case "settings":
			for _, number := range config.Settings.numbers() {
				for j := 0; j < len(node.Content); j += 2 {
					if node.Content[j].Value != number.key {
						continue
					}
					value := node.Content[j+1]
					value.LineComment = number.help + "."
					if template && number.required {
						value.LineComment = "Required. " + value.LineComment
					}
				}
			}
			for j := 0; j < len(node.Content); j += 2 {
				if node.Content[j].Value == "microturbulence_km_s" {
					node.Content[j+1].Style = yaml.FlowStyle
					node.Content[j+1].LineComment = "Velocities in km/s. Supply one value for a uniform velocity."
					if template {
						node.Content[j+1].LineComment = "Required. " + node.Content[j+1].LineComment
					}
				}
			}
		}
	}
	return yaml.Marshal(&document)
}

func writeInitializedConfig(ctx context.Context, stdout io.Writer, destination string, data []byte, force bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if destination == "-" {
		_, err := stdout.Write(data)
		return err
	}
	if err := initDestinationAvailable(destination, force); err != nil {
		return err
	}
	stage, err := os.CreateTemp(filepath.Dir(destination), ".synsp-config-*")
	if err != nil {
		return fmt.Errorf("stage configuration: %w", err)
	}
	defer os.Remove(stage.Name())
	_, writeErr := stage.Write(data)
	if err := errors.Join(writeErr, stage.Close()); err != nil {
		return fmt.Errorf("write configuration: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if force {
		err = os.Rename(stage.Name(), destination)
	} else {
		err = os.Link(stage.Name(), destination)
	}
	if err != nil {
		return fmt.Errorf("publish configuration %q: %w", destination, err)
	}
	return nil
}

func initDestinationAvailable(destination string, force bool) error {
	info, err := os.Lstat(destination)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("output %q must be a regular file", destination)
	}
	if !force {
		return fmt.Errorf("output %q already exists: %w", destination, fs.ErrExist)
	}
	return nil
}
