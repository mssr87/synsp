// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis_test

import (
	"strings"
	"testing"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/synthesis"
	"github.com/mssr87/synsp/internal/testfixture"
)

func TestPresetFilesUseExactPins(t *testing.T) {
	f := testfixture.NewDatasets(t)
	if _, err := f.Manifest.Resolve(datasets.ID{Key: "examples/arcturus", Version: "1.0.0"}); err == nil || !strings.Contains(err.Error(), "examples/arcturus@1.0.0") {
		t.Fatalf("unpublished version returned %v", err)
	}
	main := f.Manifest["examples/arcturus"][synthesis.DefaultPresetVersion]
	main.Inputs["extra/parent"] = synthesis.DefaultPresetVersion
	f.Manifest["extra/parent"] = map[string]datasets.Artifact{synthesis.DefaultPresetVersion: {
		URL: testfixture.DatasetURL + "/parent", Size: new(int64), SHA256: testfixture.Checksum(nil), Inputs: map[string]string{"extra/dependency": "v2"},
	}}
	if _, err := f.Manifest.Resolve(datasets.ID{Key: "examples/arcturus", Version: synthesis.DefaultPresetVersion}); err == nil || !strings.Contains(err.Error(), "extra/dependency@v2") {
		t.Fatalf("missing transitive pin returned %v", err)
	}
	f.Manifest["extra/dependency"] = map[string]datasets.Artifact{"v2": {URL: testfixture.DatasetURL + "/dependency", Size: new(int64), SHA256: testfixture.Checksum(nil)}}
	resolution, err := f.Manifest.Resolve(datasets.ID{Key: "examples/arcturus", Version: synthesis.DefaultPresetVersion})
	if err != nil {
		t.Fatal(err)
	}
	preset, err := synthesis.PresetFiles(resolution)
	if err != nil || len(preset.Extra) != 2 || preset.Extra[1].Version != "v2" {
		t.Fatalf("transitive resolution = %+v, error = %v", preset.Extra, err)
	}
}
