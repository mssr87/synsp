// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mssr87/synsp/internal/synthesis"
	"github.com/mssr87/synsp/internal/testfixture"
)

const fixtureNativeSettings = `settings:
  temperature_k: 4500
  log_g: 2
  atmosphere_metallicity_dex: 0
  abundance_offset_dex: -0.6
  hydrogen_metallicity_dex: 0
  wavelength_start_angstrom: 5000
  wavelength_end_angstrom: 5002
  wavelength_step_angstrom: 0.05
  interval_width_angstrom: 1
  microturbulence_km_s: [1.5]
  gaussian_fwhm_angstrom: 0.2
`

func writeConfigFixture(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func compareSpectra(t *testing.T, left, right string) {
	t.Helper()
	first, err := os.ReadFile(filepath.Join(left, "spectrum.csv"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(filepath.Join(right, "spectrum.csv"))
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("spectra from %s and %s differ: %v", left, right, err)
	}
}

func TestNativeConfigWithoutMain(t *testing.T) {
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "inputs")
	if err := os.Mkdir(dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	data := testfixture.PFANT(t, 0.2)
	for name, contents := range data {
		writeConfigFixture(t, filepath.Join(dataDir, name), contents)
	}
	legacyOut := filepath.Join(dir, "legacy")
	checkRun(t, http.DefaultClient, []string{"synth", "--input-dir", dataDir, "--out", legacyOut}, legacyOut, "post_processed")
	if err := os.Remove(filepath.Join(dataDir, "main.dat")); err != nil {
		t.Fatal(err)
	}
	list := writeConfigFixture(t, filepath.Join(dataDir, "override.lst"), []byte("molecules.dat\n"))
	body := "version: 1\ninput_dir: inputs\ninputs:\n  molecules: missing.dat\n" + fixtureNativeSettings
	config := writeConfigFixture(t, filepath.Join(dir, "experiment.yaml"), []byte(body))
	out := filepath.Join(dir, "native")
	record := checkRun(t, http.DefaultClient, []string{
		"synth", config, "--molecule-list", list, "--out", out,
	}, out, "post_processed")
	compareSpectra(t, legacyOut, out)
	if record.Inputs.Config == nil || record.Inputs.Config.Path != config || record.Inputs.Config.SHA256 != testfixture.Checksum([]byte(body)) {
		t.Fatalf("missing config provenance: %+v", record.Inputs)
	}
	if _, ok := record.Inputs.Files["main.dat"]; ok {
		t.Fatal("native synthesis read main.dat")
	}
	if got := record.Inputs.Files["mollist.dat"]; !got.Override || got.Path != list {
		t.Fatalf("CLI molecular-list override was not applied: %+v", got)
	}
	explicit := `version: 1
inputs:
  grid: inputs/grid.moo
  ionization: inputs/absoru2.dat
  hydrogen-lines: inputs/hmap.dat
  atomic-lines: inputs/atoms.dat
  atomic-partitions: inputs/partit.dat
  molecules: inputs/molecules.dat
  abundances: inputs/abonds.dat
  dissociation: inputs/dissoc.dat
` + fixtureNativeSettings
	explicitConfig := writeConfigFixture(t, filepath.Join(dir, "explicit.yaml"), []byte(explicit))
	explicitOut := filepath.Join(dir, "explicit")
	checkRun(t, http.DefaultClient, []string{"synth", explicitConfig, "--offline", "--out", explicitOut}, explicitOut, "post_processed")
	compareSpectra(t, legacyOut, explicitOut)
}

func TestNativePresetAndExplicitZeroOverrides(t *testing.T) {
	f := testfixture.NewDatasets(t)
	f.Manifest["examples/arcturus"]["v2.0.0"] = f.Manifest["examples/arcturus"][synthesis.DefaultPresetVersion]
	client := &http.Client{Transport: testfixture.Transport(f.Serve)}
	dir := t.TempDir()
	grid := writeConfigFixture(t, filepath.Join(dir, "local-grid.moo"), f.Files["grid.moo"])
	settings := strings.Replace(fixtureNativeSettings, "atmosphere_metallicity_dex: 0", "atmosphere_metallicity_dex: -0.1", 1)
	body := "version: 1\npreset: arcturus\npreset_version: v2.0.0\ninputs:\n  grid: local-grid.moo\n" + settings
	config := writeConfigFixture(t, filepath.Join(dir, "experiment.yml"), []byte(body))
	out := filepath.Join(dir, "native")
	record := checkRun(t, client, []string{
		"synth", config, "--out", out, "--cache-dir", filepath.Join(dir, "cache"),
		"--metallicity", "0", "--abundance-offset", "0", "--gaussian-fwhm", "0", "--hydrogen-metallicity", "-0.25",
	}, out, "raw")
	if record.Inputs.Preset == nil || record.Inputs.Preset.Version != "v2.0.0" || record.Inputs.Files["grid.moo"].Path != grid {
		t.Fatalf("unexpected preset or YAML-relative grid: %+v", record.Inputs)
	}
	if f.FullRequests["main.dat"] != 0 || !record.Inputs.PresetOverrides["main.dat"].ReplacementConfig {
		t.Fatalf("native settings did not displace preset main.dat: %+v", record.Inputs)
	}
	got := record.Settings
	if got.AbundanceOffsetDex != 0 || got.AtmosphereFeHDex != 0 || got.HydrogenMetallicity == nil ||
		*got.HydrogenMetallicity != -0.25 || got.IntervalWidthAngstrom != 1 || record.Spectrum.FWHMAngstrom != 0 {
		t.Fatalf("incorrect flag precedence: %+v, spectrum %+v", got, record.Spectrum)
	}

	overrideGrid := writeConfigFixture(t, filepath.Join(dir, "override-grid.moo"), f.Files["grid.moo"])
	overrideOut := filepath.Join(dir, "override")
	override := checkRun(t, client, []string{
		"synth", "--version", "v1.0.0", "--out", overrideOut, config,
		"--grid", overrideGrid, "--metallicity", "0", "--gaussian-fwhm", "0",
		"--cache-dir", filepath.Join(dir, "cache"),
	}, overrideOut, "raw")
	if override.Inputs.Preset == nil || override.Inputs.Preset.Version != "v1.0.0" || override.Inputs.Files["grid.moo"].Path != overrideGrid {
		t.Fatalf("explicit version or file flag did not override YAML: %+v", override.Inputs)
	}
}

func TestLegacyScienceFlagsKeepMetallicitiesIndependent(t *testing.T) {
	f := testfixture.NewDatasets(t)
	client := &http.Client{Transport: testfixture.Transport(f.Serve)}
	dir := t.TempDir()
	args := []string{"synth", "--preset", "arcturus", "--cache-dir", filepath.Join(dir, "cache"), "--metallicity", "-0.25"}
	var stderr bytes.Buffer
	if code := run(t.Context(), append(args, "--out", filepath.Join(dir, "outside")), io.Discard, &stderr, client); code != 1 ||
		!strings.Contains(stderr.String(), "outside") {
		t.Fatalf("out-of-grid target did not fail by default (%d): %s", code, &stderr)
	}
	out := filepath.Join(dir, "endpoint")
	record := checkRun(t, client, append(args, "--allow-grid-endpoint", "--out", out), out, "raw")
	s := record.Settings
	if !record.OutsideGrid || len(record.Warnings) != 1 || s.AtmosphereFeHDex != -0.25 ||
		s.AbundanceOffsetDex != -0.6 || s.HydrogenMetallicity == nil || *s.HydrogenMetallicity != 0 {
		t.Fatalf("unexpected effective settings: %+v, warnings %v", s, record.Warnings)
	}
}

func TestInvalidNativeConfigFailsBeforeNetwork(t *testing.T) {
	client := &http.Client{Transport: testfixture.Transport(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("invalid configuration attempted a network request")
		http.Error(w, "unexpected request", http.StatusBadRequest)
	})}
	for _, tc := range []struct {
		name, yaml, want string
		flags            []string
	}{
		{"version", "version: 2\npreset: arcturus\n", "expected configuration version 1", nil},
		{"unknown field", "version: 1\npreset: arcturus\nsettings:\n  log_g_cgs: 2\n", "field log_g_cgs not found", nil},
		{"runtime settings", "version: 1\npreset: arcturus\nexecution:\n  workers: 8\n  access: offline\n", "remove the execution section and use --workers, --offline, or --remote-only at runtime", nil},
		{"extra document", "version: 1\npreset: arcturus\n---\nversion: 1\n", "one YAML document", nil},
		{"json", `{"version":1,"preset":"arcturus"}`, "must be YAML", nil},
		{"conflicting bases", "version: 1\npreset: arcturus\ninput_dir: inputs\n", "choose either preset or input_dir", nil},
		{"CLI input directory conflict", "version: 1\npreset: arcturus\n", "choose one base configuration source", []string{"--input-dir", "inputs"}},
		{"CLI preset conflict", "version: 1\ninput_dir: inputs\n", "choose one base configuration source", []string{"--preset", "arcturus"}},
		{"extra positional path", "version: 1\npreset: arcturus\n", "accepts at most 1 arg", []string{"other.yaml"}},
		{"missing required field", "version: 1\npreset: arcturus\nsettings: {}\n", "settings.temperature_k is required", nil},
		{"nonfinite flags", "version: 1\npreset: arcturus\n", "must be finite", []string{"--metallicity", "NaN"}},
		{"zero step", "version: 1\npreset: arcturus\n", "must be positive", []string{"--wavelength-step", "0"}},
		{"interval width", "version: 1\npreset: arcturus\n" + fixtureNativeSettings, "positive multiple", []string{"--interval-width", "0.07"}},
		{"sample count", "version: 1\npreset: arcturus\n" + fixtureNativeSettings, "sample limit", []string{"--wavelength-end", "60000"}},
		{"main conflict", "version: 1\npreset: arcturus\n" + fixtureNativeSettings, "choose either YAML settings or an explicit main.dat", []string{"--main", "main.dat"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			config := writeConfigFixture(t, filepath.Join(dir, "experiment.yaml"), []byte(tc.yaml))
			var stderr bytes.Buffer
			args := append([]string{"synth", config, "--cache-dir", filepath.Join(dir, "cache"), "--out", filepath.Join(dir, "run")}, tc.flags...)
			if code := run(t.Context(), args, io.Discard, &stderr, client); code != 1 || !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("invalid config returned %d: %s", code, &stderr)
			}
		})
	}
}
