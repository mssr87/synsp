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

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/experiment"
	"github.com/mssr87/synsp/internal/synthesis"
	"github.com/mssr87/synsp/internal/testfixture"
)

func TestInitPresetProducesEquivalentYAML(t *testing.T) {
	f := testfixture.NewDatasets(t)
	client := &http.Client{Transport: testfixture.Transport(f.Serve)}
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	data := runDatasetCommand(t, client, "init", "-", "--cache-dir", cache, "--preset", "arcturus")
	if !strings.Contains(data, "preset_version: v1.0.0") || !strings.Contains(data, "temperature_k: 4500 #") || strings.Contains(data, "\nexecution:") ||
		f.FullRequests["main.dat"] != 1 || len(f.FullRequests) != 2 || f.RangeRequests != 0 {
		t.Fatalf("unexpected initialization:\n%s\nrequests %v", data, f.FullRequests)
	}
	if _, err := os.Stat(cache); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("initializer changed the dataset cache: %v", err)
	}
	configFile := writeConfigFixture(t, filepath.Join(dir, "experiment.yaml"), []byte(data))
	config, _, err := synthesis.ReadConfig(configFile)
	if err != nil || config.Settings.Hydrogen == nil || *config.Settings.Hydrogen != 0 {
		t.Fatalf("explicit zero did not round-trip: %+v (%v)", config, err)
	}
	generated := filepath.Join(dir, "generated")
	record := checkRun(t, client, []string{"synth", configFile, "--cache-dir", cache, "--out", generated}, generated, "raw")
	if !record.Inputs.PresetOverrides["main.dat"].ReplacementConfig || f.FullRequests["main.dat"] != 1 {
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
	for name, data := range testfixture.PFANT(t, 0.2) {
		writeConfigFixture(t, filepath.Join(dataDir, name), data)
	}
	configPath := filepath.Join(configDir, "experiment.yaml")
	runDatasetCommand(t, http.DefaultClient, "init", configPath, "--input-dir", dataDir)
	config, _, err := synthesis.ReadConfig(configPath)
	if err != nil || config.InputDir != "../pfant" {
		t.Fatalf("relative import path = %q (%v)", config.InputDir, err)
	}
	fromConfig, fromLegacy := filepath.Join(dir, "native"), filepath.Join(dir, "legacy")
	checkRun(t, http.DefaultClient, []string{"synth", configPath, "--out", fromConfig}, fromConfig, "post_processed")
	checkRun(t, http.DefaultClient, []string{"synth", "--input-dir", dataDir, "--out", fromLegacy}, fromLegacy, "post_processed")
	compareSpectra(t, fromConfig, fromLegacy)

	const previous = "existing work\n"
	writeConfigFixture(t, configPath, []byte(previous))
	var stderr bytes.Buffer
	if code := run(t.Context(), []string{"init", configPath}, io.Discard, &stderr, http.DefaultClient); code != 1 ||
		!strings.Contains(stderr.String(), "already exists") {
		t.Fatalf("overwrite refused with %d: %s", code, &stderr)
	}
	if got, err := os.ReadFile(configPath); err != nil || string(got) != previous {
		t.Fatalf("refused overwrite changed file: %q (%v)", got, err)
	}
	runDatasetCommand(t, http.DefaultClient, "init", "--force", configPath)
	if got, err := os.ReadFile(configPath); err != nil || !bytes.Contains(got, []byte("Required. Effective temperature in kelvin")) {
		t.Fatalf("generic template lacks required values: %s (%v)", got, err)
	}
	if config, _, err := synthesis.ReadConfig(configPath); err != nil || config.Settings.Temperature != nil || config.Settings.Step != nil {
		t.Fatalf("generic template invented settings: %+v (%v)", config, err)
	}
}

func TestInitRouting(t *testing.T) {
	for _, tc := range []struct {
		name                string
		args                []string
		tty, launched, fail bool
		destination         string
	}{
		{name: "bare terminal", tty: true, launched: true},
		{name: "bare pipe", fail: true},
		{name: "explicit stdout at terminal", args: []string{"-"}, tty: true},
		{name: "interactive preset and destination", args: []string{"experiment.yaml", "--interactive", "--preset", "arcturus"}, tty: true, launched: true, destination: "experiment.yaml"},
		{name: "interactive pipe", args: []string{"--interactive"}, fail: true},
		{name: "interactive stdout", args: []string{"--interactive", "-"}, tty: true, fail: true},
		{name: "extra positional destination", args: []string{"a.yaml", "b.yaml"}, tty: true, fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cache := t.TempDir()
			launched := false
			cmd := createInitCommand(http.DefaultClient, &cache, initTerminal{
				interactive: func(io.Reader, io.Writer) bool { return tc.tty },
				start: func(_ context.Context, _ experiment.Initializer, _ experiment.Selection, destination string, _ io.Reader, _ io.Writer) error {
					launched = true
					if destination != tc.destination {
						t.Errorf("wizard destination = %q, want %q", destination, tc.destination)
					}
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
	f := testfixture.NewDatasets(t)
	client := &http.Client{Transport: testfixture.Transport(f.Serve)}
	dir := t.TempDir()
	service := experiment.Initializer{Datasets: datasets.Manager{Client: client, CacheDir: filepath.Join(dir, "cache")}}
	config, resolution, err := service.Prepare(t.Context(), experiment.Selection{Preset: "arcturus", Version: synthesis.DefaultPresetVersion}, datasets.Catalog{})
	if err != nil {
		t.Fatal(err)
	}
	preset, err := synthesis.PresetFiles(resolution)
	if err != nil {
		t.Fatal(err)
	}
	config.Preset, config.PresetVersion = "", ""
	config.Datasets = make(map[string]string)
	for _, role := range synthesis.DatasetRoles() {
		config.Datasets[role.Name] = preset.Files[role.Filename].ID.String()
	}
	config.Settings.OutputStep = new(0.1)
	configPath := filepath.Join(dir, "experiment.yaml")
	data, err := experiment.Render(config, configPath, false)
	if err != nil {
		t.Fatal(err)
	}
	writeConfigFixture(t, configPath, data)
	out := filepath.Join(dir, "run")
	record := checkRun(t, client, []string{"synth", configPath, "--cache-dir", service.Datasets.CacheDir, "--workers", "2", "--remote-only", "--out", out}, out, "post_processed")
	grid := record.Inputs.Files["grid.moo"]
	if record.Inputs.DatasetStrategy != "remote-only" || record.Spectrum.StepAngstrom != 0.1 || record.Settings.Workers != 2 ||
		grid.Dataset != "marcs/grid/barbuy-pfant" || grid.Version != "v1.0.0" || f.FullRequests["grid.moo"] != 0 ||
		f.FullRequests["main.dat"] != 1 || f.RangeRequests == 0 {
		t.Fatalf("unexpected synthesis configuration: %+v, requests %v", record, f.FullRequests)
	}
}
