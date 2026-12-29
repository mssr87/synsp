// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"
)

type synthConfig struct {
	Version       int                 `yaml:"version"`
	Preset        string              `yaml:"preset,omitempty"`
	PresetVersion string              `yaml:"preset_version,omitempty"`
	InputDir      string              `yaml:"input_dir,omitempty"`
	Inputs        map[string]string   `yaml:"inputs,omitempty"`
	Datasets      map[string]string   `yaml:"datasets,omitempty"`
	Settings      *scientificSettings `yaml:"settings,omitempty"`
}

func readSynthConfig(path string) (synthConfig, inputRecord, error) {
	var config synthConfig
	path, err := filepath.Abs(path)
	if err != nil {
		return config, inputRecord{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return config, inputRecord{}, err
	}
	if !info.Mode().IsRegular() {
		return config, inputRecord{}, errors.New("configuration must be a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return config, inputRecord{}, err
	}
	defer file.Close()
	const maxConfigBytes = 1 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil {
		return config, inputRecord{}, err
	}
	if len(data) > maxConfigBytes {
		return config, inputRecord{}, errors.New("configuration exceeds 1 MiB")
	}
	if json.Valid(data) {
		return config, inputRecord{}, errors.New("configuration must be YAML")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		if strings.Contains(err.Error(), "field execution not found in type cli.synthConfig") {
			return config, inputRecord{}, errors.New("remove the execution section and use --workers, --offline, or --remote-only at runtime")
		}
		return config, inputRecord{}, err
	}
	if err := decoder.Decode(new(yaml.Node)); err == nil {
		return config, inputRecord{}, errors.New("configuration must contain one YAML document")
	} else if !errors.Is(err, io.EOF) {
		return config, inputRecord{}, err
	}
	if config.Version != 1 {
		return config, inputRecord{}, fmt.Errorf("expected configuration version 1, got %d", config.Version)
	}
	record := inputRecord{Path: path, SizeBytes: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	return config, record, nil
}

func (r *request) loadConfig(path string, files []fileOption, versionExplicit bool) error {
	config, record, err := readSynthConfig(path)
	if err != nil {
		return fmt.Errorf("read --config %q: %w", path, err)
	}
	r.config = &record
	return r.applyConfig(config, filepath.Dir(record.Path), files, versionExplicit)
}

func (r *request) applyConfig(config synthConfig, base string, files []fileOption, versionExplicit bool) error {
	if config.Preset != "" && config.InputDir != "" {
		return errors.New("in --config, choose either preset or input_dir")
	}
	if isHTTP(config.InputDir) {
		return errors.New("in --config, input_dir must be a local directory")
	}
	if config.InputDir != "" && len(config.Datasets) != 0 {
		return errors.New("in --config, use explicit inputs to mix local files and published datasets")
	}
	if config.PresetVersion != "" {
		if config.Preset == "" {
			return errors.New("in --config, preset_version requires preset")
		}
		if !versionExplicit {
			r.version = config.PresetVersion
		}
	}
	r.preset = config.Preset
	if config.InputDir != "" {
		r.inputDir = configPath(base, config.InputDir)
	}
	r.native = config.Settings
	names := map[string]string{"grid-index": "grid-index"}
	for _, option := range files {
		names[option.flag] = option.filename
	}
	for _, option := range sortedKeys(config.Inputs) {
		address := config.Inputs[option]
		name, ok := names[option]
		if !ok {
			return fmt.Errorf("unknown --config inputs field %q", option)
		}
		if address == "" {
			return fmt.Errorf("--config inputs.%s requires a path or HTTP(S) URL", option)
		}
		if name == "grid-index" {
			r.gridIndex = configPath(base, address)
		} else {
			r.overrides[name] = configPath(base, address)
		}
	}
	if len(config.Datasets) > 0 {
		r.datasets = make(map[string]datasetID)
		for _, role := range sortedKeys(config.Datasets) {
			pin, err := parseDatasetSelector(config.Datasets[role], "")
			if err != nil || pin.Version == "" || pin.Version == "latest" || !datasetFitsRole(role, pin.Key) {
				return fmt.Errorf("datasets.%s requires a compatible dataset with an exact ID@VERSION", role)
			}
			name := names[role]
			if r.overrides[name] != "" || (name == "molecules.dat" && r.overrides["mollist.dat"] != "") {
				return fmt.Errorf("choose either inputs or datasets for %s", role)
			}
			r.datasets[name] = pin
		}
	}
	if r.overrides["molecules.dat"] != "" && r.overrides["mollist.dat"] != "" {
		return errors.New("in --config inputs, choose either molecules or molecule-list")
	}
	return nil
}

func configPath(base, address string) string {
	if isHTTP(address) || filepath.IsAbs(address) {
		return address
	}
	return filepath.Join(base, address)
}
