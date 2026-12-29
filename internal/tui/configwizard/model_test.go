// SPDX-License-Identifier: GPL-3.0-or-later

package configwizard

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/experiment"
	"github.com/mssr87/synsp/internal/testfixture"
)

func TestInitWizardBackPreviewAndCancel(t *testing.T) {
	f := testfixture.NewDatasets(t)
	dir := t.TempDir()
	service := experiment.Initializer{Datasets: datasets.Manager{Client: &http.Client{Transport: testfixture.Transport(f.Serve)}, CacheDir: filepath.Join(dir, "cache")}}
	selection := experiment.Selection{Preset: "arcturus", Version: "v1.0.0"}
	catalog, err := service.Catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	config, resolution, err := service.Prepare(t.Context(), selection, catalog)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "experiment.yaml")
	model := newInitWizard(t.Context(), service, selection, path)
	model.catalog = catalog
	model.Update(wizardSourceResult{config: config, resolution: resolution, selection: selection})
	if model.stage != wizardDatasetChoice || *model.numbers["temperature_k"] != "4500" {
		t.Fatalf("preset wizard was not seeded: %+v", model)
	}
	model.advance()
	*model.numbers["temperature_k"] = "4510"
	model.advance()
	model.back()
	if model.stage != wizardAtmosphere || *model.numbers["temperature_k"] != "4510" {
		t.Fatal("back navigation lost the entered temperature")
	}
	*model.numbers["temperature_k"] = "4500"
	model.enter(wizardWavelength)
	*model.numbers["interval_width_angstrom"] = "0.07"
	model.advance()
	if model.stage != wizardWavelength || !strings.Contains(model.problem, "positive multiple") {
		t.Fatalf("invalid wavelength sampling advanced: %s", model.problem)
	}
	*model.numbers["interval_width_angstrom"] = "1"
	model.enter(wizardPost)
	model.advance()
	if model.stage != wizardReview || !strings.Contains(model.requirements(), "marcs/grid/barbuy-pfant@v1.0.0") {
		t.Fatal("review lacks the effective dataset pins")
	}
	model.advance()
	model.advance()
	expected, err := experiment.Render(config, path, false)
	if err != nil || model.stage != wizardPreview || !bytes.Equal(model.preview, expected) {
		t.Fatalf("interactive and non-interactive previews differ (%v):\n%s\n%s", err, model.preview, expected)
	}
	if err := os.WriteFile(path, []byte("existing"), 0o600); err != nil {
		t.Fatal(err)
	}
	model.advance()
	if model.stage != wizardConfirm || model.save {
		t.Fatal("existing file did not require confirmation")
	}
	_, cmd := model.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if cmd == nil || model.save {
		t.Fatal("cancel attempted to save")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "existing" {
		t.Fatalf("cancel changed output: %q (%v)", got, err)
	}
}
