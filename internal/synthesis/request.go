// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/inputio"
)

const DefaultPresetVersion = "v1.0.0"

type FileOption struct {
	Flag, Short, Filename, Description string
	RequiredWithoutDir                 bool
}

func FileOptions() []FileOption {
	return []FileOption{
		{"grid", "g", "grid.moo", "MARCS atmosphere grid", true},
		{"main", "m", "main.dat", "PFANT run settings", true},
		{"ionization", "I", "absoru2.dat", "Ionization table", true},
		{"hydrogen-lines", "H", "hmap.dat", "Hydrogen line catalog", true},
		{"atomic-lines", "A", "atoms.dat", "Atomic line catalog", true},
		{"atomic-partitions", "p", "partit.dat", "Atomic partition tables", true},
		{"abundances", "a", "abonds.dat", "Elemental abundances", true},
		{"dissociation", "d", "dissoc.dat", "Dissociation table", false},
		{"molecules", "M", "molecules.dat", "Molecular catalog", false},
		{"molecule-list", "l", "mollist.dat", "Molecular catalog list", false},
	}
}

type Request struct {
	InputDir, Out             string
	Preset, Version, CacheDir string
	Offline, RemoteOnly       bool
	GridIndex                 string
	Workers                   int
	Overrides                 map[string]string
	Datasets                  map[string]datasets.ID
	Config                    *InputRecord
	Native                    *Settings
	Science                   Settings
	ScienceChanged            bool
}

func (r Request) Validate() error {
	switch {
	case r.Offline && r.RemoteOnly:
		return errors.New("choose either --offline or --remote-only")
	case r.Out == "":
		return errors.New("--out is required")
	case r.Workers < 1:
		return errors.New("--workers must be at least 1")
	}
	return r.ValidateInputs()
}

// ValidateInputs checks input sources independently of output and worker settings.
func (r Request) ValidateInputs() error {
	files := FileOptions()
	switch {
	case r.Overrides["molecules.dat"] != "" && r.Overrides["mollist.dat"] != "":
		return errors.New("choose either --molecules or --molecule-list")
	case r.GridIndex != "" && !inputio.IsHTTP(r.Overrides["grid.moo"]):
		return errors.New("--grid-index requires a direct HTTP(S) --grid URL")
	case r.Native != nil && r.Overrides["main.dat"] != "":
		return errors.New("choose either YAML settings or an explicit main.dat input")
	}
	if r.Preset != "" && len(r.Datasets) == 0 && (r.Overrides["abonds.dat"] != "") != (r.Overrides["dissoc.dat"] != "") {
		return errors.New("with --preset, supply --abundances and --dissociation together")
	}
	if len(r.Datasets) != 0 {
		abundances, dissociation := r.Datasets["abonds.dat"], r.Datasets["dissoc.dat"]
		localAbund, localDissoc := r.Overrides["abonds.dat"] != "", r.Overrides["dissoc.dat"] != ""
		if (r.Preset != "" && localAbund != localDissoc) ||
			((abundances.Key != "" || dissociation.Key != "") &&
				(strings.TrimPrefix(abundances.Key, "composition/abundances/") != strings.TrimPrefix(dissociation.Key, "composition/dissociation/") || abundances.Version != dissociation.Version)) {
			return errors.New("select matching abundances and dissociation datasets at the same version, or supply both composition files")
		}
	}
	if r.Offline {
		for _, file := range files {
			if inputio.IsHTTP(r.Overrides[file.Filename]) {
				return fmt.Errorf("--offline requires a local --%s input", file.Flag)
			}
		}
	}
	if r.RemoteOnly {
		if r.InputDir != "" || (r.GridIndex != "" && !inputio.IsHTTP(r.GridIndex)) {
			return errors.New("--remote-only requires HTTP(S) inputs")
		}
		for _, file := range files {
			if location := r.Overrides[file.Filename]; location != "" && !inputio.IsHTTP(location) {
				return fmt.Errorf("--remote-only requires an HTTP(S) --%s URL", file.Flag)
			}
		}
	}
	if r.InputDir != "" || r.Preset != "" {
		return nil
	}
	var missing []string
	for _, file := range files {
		if file.Filename == "main.dat" && r.Native != nil {
			continue
		}
		if file.RequiredWithoutDir && r.Overrides[file.Filename] == "" && r.Datasets[file.Filename].Key == "" {
			missing = append(missing, "--"+file.Flag)
		}
	}
	if r.Overrides["molecules.dat"] == "" && r.Overrides["mollist.dat"] == "" && r.Datasets["molecules.dat"].Key == "" {
		missing = append(missing, "--molecules or --molecule-list")
	}
	if len(missing) != 0 {
		return fmt.Errorf("supply --input-dir or provide the missing flags: %s", strings.Join(missing, ", "))
	}
	return nil
}
