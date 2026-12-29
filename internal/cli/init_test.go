// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestInitPresetProducesEquivalentYAML(t *testing.T) {
	f := newDatasetFixture(t)
	client := &http.Client{Transport: testTransport(f.serve)}
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	data := runDatasetCommand(t, client, "init", "--cache-dir", cache, "--preset", "arcturus", "--out", "-")
	if !strings.Contains(data, "preset_version: v1.0.0") || !strings.Contains(data, "temperature_k: 4500 #") || strings.Contains(data, "\nexecution:") ||
		f.fullRequests["main.dat"] != 1 || len(f.fullRequests) != 2 || f.rangeRequests != 0 {
		t.Fatalf("unexpected initialization:\n%s\nrequests %v", data, f.fullRequests)
	}
	if _, err := os.Stat(cache); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("initializer changed the dataset cache: %v", err)
	}
	configFile := writeConfigFixture(t, filepath.Join(dir, "experiment.yaml"), []byte(data))
	config, _, err := readSynthConfig(configFile)
	if err != nil || config.Settings.Hydrogen == nil || *config.Settings.Hydrogen != 0 {
		t.Fatalf("explicit zero did not round-trip: %+v (%v)", config, err)
	}
	generated := filepath.Join(dir, "generated")
	record := checkRun(t, client, []string{"synth", "--config", configFile, "--cache-dir", cache, "--out", generated}, generated, "raw")
	if !record.Inputs.PresetOverrides["main.dat"].ReplacementConfig || f.fullRequests["main.dat"] != 1 {
		t.Fatalf("configured synthesis loaded preset main.dat: %+v", record.Inputs)
	}
	original := filepath.Join(dir, "original")
	checkRun(t, client, []string{"synth", "--preset", "arcturus", "--cache-dir", cache, "--out", original}, original, "raw")
	compareSpectra(t, generated, original)
}

func TestInitImportPathsAndOverwrite(t *testing.T) {
	dir := t.TempDir()
	dataDir, configDir := filepath.Join(dir, "pfant"), filepath.Join(dir, "config")
	for _, path := range []string{dataDir, configDir} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, data := range testInputs(t, 0.2) {
		writeConfigFixture(t, filepath.Join(dataDir, name), data)
	}
	configPath := filepath.Join(configDir, "experiment.yaml")
	runDatasetCommand(t, http.DefaultClient, "init", "--input-dir", dataDir, "--out", configPath)
	config, _, err := readSynthConfig(configPath)
	if err != nil || config.InputDir != "../pfant" {
		t.Fatalf("relative import path = %q (%v)", config.InputDir, err)
	}
	fromConfig, fromLegacy := filepath.Join(dir, "native"), filepath.Join(dir, "legacy")
	checkRun(t, http.DefaultClient, []string{"synth", "--config", configPath, "--out", fromConfig}, fromConfig, "post_processed")
	checkRun(t, http.DefaultClient, []string{"synth", "--input-dir", dataDir, "--out", fromLegacy}, fromLegacy, "post_processed")
	compareSpectra(t, fromConfig, fromLegacy)

	const previous = "existing work\n"
	writeConfigFixture(t, configPath, []byte(previous))
	var stderr bytes.Buffer
	if code := run(t.Context(), []string{"init", "--out", configPath}, io.Discard, &stderr, http.DefaultClient); code != 1 ||
		!strings.Contains(stderr.String(), "already exists") {
		t.Fatalf("overwrite refused with %d: %s", code, &stderr)
	}
	if got, err := os.ReadFile(configPath); err != nil || string(got) != previous {
		t.Fatalf("refused overwrite changed file: %q (%v)", got, err)
	}
	runDatasetCommand(t, http.DefaultClient, "init", "--force", "--out", configPath)
	if got, err := os.ReadFile(configPath); err != nil || !bytes.Contains(got, []byte("Required. Effective temperature in kelvin")) {
		t.Fatalf("generic template lacks required values: %s (%v)", got, err)
	}
	if config, _, err := readSynthConfig(configPath); err != nil || config.Settings.Temperature != nil || config.Settings.Step != nil {
		t.Fatalf("generic template invented settings: %+v (%v)", config, err)
	}
}

func TestInitRouting(t *testing.T) {
	for _, tc := range []struct {
		name                string
		args                []string
		tty, launched, fail bool
	}{
		{"bare terminal", nil, true, true, false},
		{"bare pipe", nil, false, false, true},
		{"explicit output at terminal", []string{"--out", "-"}, true, false, false},
		{"interactive preset", []string{"--interactive", "--preset", "arcturus"}, true, true, false},
		{"interactive pipe", []string{"--interactive"}, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := t.TempDir()
			launched := false
			cmd := createInitCommand(http.DefaultClient, &cache, initTerminal{
				interactive: func(io.Reader, io.Writer) bool { return tc.tty },
				start: func(_ context.Context, _ configInitializer, _ initSelection, _ string, _ io.Reader, _ io.Writer) error {
					launched = true
					return nil
				},
			})
			cmd.SetIn(strings.NewReader(""))
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			cmd.SetArgs(append([]string{}, tc.args...))
			if err := cmd.ExecuteContext(t.Context()); (err != nil) != tc.fail || launched != tc.launched {
				t.Fatalf("launch = %t, error = %v", launched, err)
			}
		})
	}
}

func TestInitSelectedDatasetsWithRuntimeFlags(t *testing.T) {
	f := newDatasetFixture(t)
	client := &http.Client{Transport: testTransport(f.serve)}
	dir := t.TempDir()
	service := configInitializer{datasetManager{client: client, dir: filepath.Join(dir, "cache")}}
	config, resolution, err := service.prepare(t.Context(), initSelection{preset: "arcturus", version: defaultPresetVersion}, datasetCatalog{})
	if err != nil {
		t.Fatal(err)
	}
	preset, err := resolution.preset()
	if err != nil {
		t.Fatal(err)
	}
	config.Preset, config.PresetVersion = "", ""
	config.Datasets = make(map[string]string)
	for _, role := range configDatasetRoles {
		config.Datasets[role.name] = preset.Files[role.filename].datasetID.String()
	}
	config.Settings.OutputStep = new(0.1)
	configPath := filepath.Join(dir, "experiment.yaml")
	data, err := renderInitializedConfig(config, configPath, false)
	if err != nil {
		t.Fatal(err)
	}
	writeConfigFixture(t, configPath, data)
	out := filepath.Join(dir, "run")
	record := checkRun(t, client, []string{"synth", "--config", configPath, "--cache-dir", service.dir, "--workers", "2", "--remote-only", "--out", out}, out, "post_processed")
	grid := record.Inputs.Files["grid.moo"]
	if record.Inputs.DatasetStrategy != "remote-only" || record.Spectrum.StepAngstrom != 0.1 || record.Settings.Workers != 2 ||
		grid.Dataset != "marcs/grid/barbuy-pfant" || grid.Version != "v1.0.0" || f.fullRequests["grid.moo"] != 0 ||
		f.fullRequests["main.dat"] != 1 || f.rangeRequests == 0 {
		t.Fatalf("unexpected synthesis configuration: %+v, requests %v", record, f.fullRequests)
	}
}

func TestInitWizardBackPreviewAndCancel(t *testing.T) {
	f := newDatasetFixture(t)
	dir := t.TempDir()
	service := configInitializer{datasetManager{client: &http.Client{Transport: testTransport(f.serve)}, dir: filepath.Join(dir, "cache")}}
	selection := initSelection{preset: "arcturus", version: "v1.0.0"}
	catalog, err := service.catalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	config, resolution, err := service.prepare(t.Context(), selection, catalog)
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
	expected, err := renderInitializedConfig(config, path, false)
	if err != nil || model.stage != wizardPreview || !bytes.Equal(model.preview, expected) {
		t.Fatalf("interactive and non-interactive previews differ (%v):\n%s\n%s", err, model.preview, expected)
	}
	writeConfigFixture(t, path, []byte("existing"))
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

func TestInitCanceledWriteLeavesNoFiles(t *testing.T) {
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := writeInitializedConfig(ctx, io.Discard, filepath.Join(dir, "experiment.yaml"), []byte("version: 1\n"), false)
	entries, readErr := os.ReadDir(dir)
	if !errors.Is(err, context.Canceled) || readErr != nil || len(entries) != 0 {
		t.Fatalf("canceled write returned %v, directory entries %v (%v)", err, entries, readErr)
	}
}
