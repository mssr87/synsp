// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"fmt"
	"strings"

	"github.com/mssr87/synsp/internal/datasets"
)

type PresetInputs struct {
	Files map[string]datasets.ResolvedArtifact
	Extra []datasets.ResolvedArtifact
}

func PresetFiles(r datasets.Resolution) (PresetInputs, error) {
	preset := PresetInputs{Files: make(map[string]datasets.ResolvedArtifact)}
	name, ok := strings.CutPrefix(r.Key, "examples/")
	if !ok {
		return PresetInputs{}, fmt.Errorf("%s is not an example", r.Key)
	}
	fileNames := presetFilenames(name)
	for _, entry := range r.Entries {
		if file, ok := fileNames[entry.Key]; ok {
			if previous, exists := preset.Files[file]; exists {
				return PresetInputs{}, fmt.Errorf("example %s has conflicting pins for %s (%s and %s)", r.ID, file, previous.Version, entry.Version)
			}
			preset.Files[file] = entry
		} else {
			preset.Extra = append(preset.Extra, entry)
		}
	}
	for _, key := range sortedKeys(fileNames) {
		if file := fileNames[key]; preset.Files[file].Key == "" {
			return PresetInputs{}, fmt.Errorf("example %s has no pinned dependency %s (%s)", r.ID, key, file)
		}
	}
	return preset, nil
}

func presetFilenames(name string) map[string]string {
	files := map[string]string{"examples/" + name: "main.dat"}
	for _, role := range DatasetRoles() {
		key := role.Key
		if strings.HasSuffix(key, "/") {
			key += name
		}
		files[key] = role.Filename
	}
	return files
}
