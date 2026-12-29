// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/inputio"
)

type Config struct {
	Version       int               `yaml:"version"`
	Preset        string            `yaml:"preset,omitempty"`
	PresetVersion string            `yaml:"preset_version,omitempty"`
	InputDir      string            `yaml:"input_dir,omitempty"`
	Inputs        map[string]string `yaml:"inputs,omitempty"`
	Datasets      map[string]string `yaml:"datasets,omitempty"`
	Settings      *Settings         `yaml:"settings,omitempty"`
}

func ReadConfig(path string) (Config, InputRecord, error) {
	var config Config
	path, err := filepath.Abs(path)
	if err != nil {
		return config, InputRecord{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return config, InputRecord{}, err
	}
	if !info.Mode().IsRegular() {
		return config, InputRecord{}, errors.New("experiment file must be a regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return config, InputRecord{}, err
	}
	defer file.Close()
	const maxConfigBytes = 1 << 20
	data, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil {
		return config, InputRecord{}, err
	}
	if len(data) > maxConfigBytes {
		return config, InputRecord{}, errors.New("experiment file exceeds 1 MiB")
	}
	if json.Valid(data) {
		return config, InputRecord{}, errors.New("experiment file must be YAML")
	}
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(&config); err != nil {
		if strings.Contains(err.Error(), "field execution not found in type "+reflect.TypeFor[Config]().String()) {
			return config, InputRecord{}, errors.New("remove the execution section and use --workers, --offline, or --remote-only at runtime")
		}
		return config, InputRecord{}, err
	}
	if err := decoder.Decode(new(yaml.Node)); err == nil {
		return config, InputRecord{}, errors.New("experiment file must contain one YAML document")
	} else if !errors.Is(err, io.EOF) {
		return config, InputRecord{}, err
	}
	if config.Version != 1 {
		return config, InputRecord{}, fmt.Errorf("expected experiment file version 1, got %d", config.Version)
	}
	record := InputRecord{Path: path, SizeBytes: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	return config, record, nil
}

func (r *Request) LoadConfig(path string, versionExplicit bool) error {
	config, record, err := ReadConfig(path)
	if err != nil {
		return fmt.Errorf("read experiment file %q: %w", path, err)
	}
	r.Config = &record
	return r.ApplyConfig(config, filepath.Dir(record.Path), versionExplicit)
}

func (r *Request) ApplyConfig(config Config, base string, versionExplicit bool) error {
	if config.Preset != "" && config.InputDir != "" {
		return errors.New("in the experiment file, choose either preset or input_dir")
	}
	if inputio.IsHTTP(config.InputDir) {
		return errors.New("in the experiment file, input_dir must be a local directory")
	}
	if config.InputDir != "" && len(config.Datasets) != 0 {
		return errors.New("in the experiment file, use explicit inputs to mix local files and published datasets")
	}
	if config.PresetVersion != "" {
		if config.Preset == "" {
			return errors.New("in the experiment file, preset_version requires preset")
		}
		if !versionExplicit {
			r.Version = config.PresetVersion
		}
	}
	r.Preset = config.Preset
	if config.InputDir != "" {
		r.InputDir = configPath(base, config.InputDir)
	}
	r.Native = config.Settings
	names := map[string]string{"grid-index": "grid-index"}
	for _, option := range FileOptions() {
		names[option.Flag] = option.Filename
	}
	for _, option := range sortedKeys(config.Inputs) {
		address := config.Inputs[option]
		name, ok := names[option]
		if !ok {
			return fmt.Errorf("unknown experiment file inputs field %q", option)
		}
		if address == "" {
			return fmt.Errorf("experiment file inputs.%s requires a path or HTTP(S) URL", option)
		}
		if name == "grid-index" {
			r.GridIndex = configPath(base, address)
		} else {
			r.Overrides[name] = configPath(base, address)
		}
	}
	if len(config.Datasets) > 0 {
		r.Datasets = make(map[string]datasets.ID)
		for _, role := range sortedKeys(config.Datasets) {
			pin, err := datasets.ParseSelector(config.Datasets[role], "")
			if err != nil || pin.Version == "" || pin.Version == "latest" || !DatasetFitsRole(role, pin.Key) {
				return fmt.Errorf("datasets.%s requires a compatible dataset with an exact ID@VERSION", role)
			}
			name := names[role]
			if r.Overrides[name] != "" || (name == "molecules.dat" && r.Overrides["mollist.dat"] != "") {
				return fmt.Errorf("choose either inputs or datasets for %s", role)
			}
			r.Datasets[name] = pin
		}
	}
	if r.Overrides["molecules.dat"] != "" && r.Overrides["mollist.dat"] != "" {
		return errors.New("in the experiment file inputs, choose either molecules or molecule-list")
	}
	return nil
}

func configPath(base, address string) string {
	if inputio.IsHTTP(address) || filepath.IsAbs(address) {
		return address
	}
	return filepath.Join(base, address)
}
