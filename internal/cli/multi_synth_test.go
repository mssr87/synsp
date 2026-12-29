// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mssr87/synsp/internal/synthesis"
	"github.com/mssr87/synsp/internal/testfixture"
)

type experimentStatus struct {
	ID     string                 `json:"id"`
	Output string                 `json:"output"`
	Status string                 `json:"status"`
	Error  string                 `json:"error"`
	Config *synthesis.InputRecord `json:"config"`
}

func readOutputJSON[T any](t *testing.T, path string) T {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var value T
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatal(err)
	}
	return value
}

func TestMultipleExperimentsShareCompatibleInputs(t *testing.T) {
	f := testfixture.NewDatasets(t)
	abundances := []byte("0 C  8.03\n1\n")
	f.Files["second-abonds.dat"] = abundances
	entry := f.Manifest["composition/abundances/second"]["v1.0.0"]
	entry.URL = strings.Replace(entry.URL, "/abonds.dat", "/second-abonds.dat", 1)
	entry.SHA256, entry.Size = testfixture.Checksum(abundances), new(int64(len(abundances)))
	f.Manifest["composition/abundances/second"]["v1.0.0"] = entry
	const atomicCatalog = "atomic/line-catalog/pfant"
	atom := f.Manifest[atomicCatalog]["v1.0.0"]
	f.Manifest[atomicCatalog]["v2.0.0"] = atom
	root := f.Manifest["examples/arcturus"]["v1.0.0"]
	other := root
	other.Inputs = make(map[string]string)
	for key, version := range root.Inputs {
		other.Inputs[key] = version
	}
	other.Inputs[atomicCatalog] = "v2.0.0"
	f.Manifest["examples/arcturus"]["v2.0.0"] = other
	client := &http.Client{Transport: testfixture.Transport(f.Serve)}

	dir := t.TempDir()
	first := writeConfigFixture(t, filepath.Join(dir, "arcturus.yaml"), []byte("version: 1\npreset: arcturus\n"))
	second := writeConfigFixture(t, filepath.Join(dir, "second.yml"), []byte("version: 1\npreset: second\n"))
	third := writeConfigFixture(t, filepath.Join(dir, "different-version.yaml"), []byte("version: 1\npreset: arcturus\npreset_version: v2.0.0\n"))
	out := filepath.Join(dir, "results")
	args := []string{"synth", first, third, second, "--remote-only", "--workers", "4", "--concurrent-targets", "2", "--out", out}
	runDatasetCommand(t, client, args...)
	counts := f.FullRequests
	if counts["manifest"] != 1 || counts["grid.moo"] != 0 || f.RangeRequests != 4 ||
		counts["grid.moo.index"] != 2 || counts["atoms.dat"] != 2 || counts["partit.dat"] != 2 ||
		counts["main.dat"] != 3 || counts["abonds.dat"] != 2 || counts["second-abonds.dat"] != 1 {
		t.Fatalf("expected one preparation for each exact catalog group and a distinct composition per pin, got %v and %d ranges", counts, f.RangeRequests)
	}

	summary := readOutputJSON[struct {
		Workers     int                `json:"workers"`
		Concurrent  int                `json:"concurrent_targets"`
		Experiments []experimentStatus `json:"experiments"`
	}](t, filepath.Join(out, "summary.json"))
	if summary.Workers != 4 || summary.Concurrent != 2 || len(summary.Experiments) != 3 {
		t.Fatalf("unexpected execution summary: %+v", summary)
	}
	for i, tc := range []struct {
		id, path, atomicVersion, abundance string
	}{
		{"arcturus", first, "v1.0.0", testfixture.Checksum(f.Files["abonds.dat"])},
		{"different-version", third, "v2.0.0", testfixture.Checksum(f.Files["abonds.dat"])},
		{"second", second, "v1.0.0", testfixture.Checksum(abundances)},
	} {
		item := summary.Experiments[i]
		if item.ID != tc.id || item.Status != "succeeded" || item.Output != tc.id || item.Config == nil || item.Config.Path != tc.path {
			t.Fatalf("summary row %d: %+v", i, item)
		}
		bundle := filepath.Join(out, tc.id)
		record := readOutputJSON[synthesis.RunRecord](t, filepath.Join(bundle, "run.json"))
		if record.Inputs.JobID != tc.id || record.Inputs.Files["atoms.dat"].Version != tc.atomicVersion ||
			record.Inputs.Files["abonds.dat"].SHA256 != tc.abundance {
			t.Fatalf("provenance for %s: %+v", tc.id, record.Inputs)
		}
		single := filepath.Join(dir, "single-"+tc.id)
		checkRun(t, client, []string{"synth", tc.path, "--remote-only", "--out", single}, single, "raw")
		compareSpectra(t, bundle, single)
	}
}

func TestTargetsInheritSettingsAndPreserveCompletedResults(t *testing.T) {
	f := testfixture.NewDatasets(t)
	client := &http.Client{Transport: testfixture.Transport(f.Serve)}
	dir := t.TempDir()
	config := writeConfigFixture(t, filepath.Join(dir, "experiment.yaml"), []byte("version: 1\npreset: arcturus\n"+fixtureNativeSettings))
	body := []byte("id,temperature_k,log_g,metallicity_dex,abundance_offset_dex\nfirst,,2,0,0\nsecond,4600,,,\nthird,,,,\n")
	targets := writeConfigFixture(t, filepath.Join(dir, "targets.csv"), body)
	out := filepath.Join(dir, "results")
	var stdout, stderr bytes.Buffer
	args := []string{"synth", config, "--targets", targets, "--abundance-offset", "0.1", "--remote-only", "--out", out}
	if code := run(t.Context(), args, &stdout, &stderr, client); code != 1 || stdout.Len() != 0 ||
		!strings.Contains(stderr.String(), `experiment "second"`) || !strings.Contains(stderr.String(), "outside") {
		t.Fatalf("failed synthesis returned %d, stdout %q, stderr %q", code, &stdout, &stderr)
	}
	summary := readOutputJSON[struct {
		Experiments []experimentStatus `json:"experiments"`
	}](t, filepath.Join(out, "summary.json"))
	var statuses []string
	for _, row := range summary.Experiments {
		statuses = append(statuses, row.Status)
	}
	if !reflect.DeepEqual(statuses, []string{"succeeded", "failed", "unexecuted"}) || summary.Experiments[1].Error == "" {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	record := readOutputJSON[synthesis.RunRecord](t, filepath.Join(out, "first", "run.json"))
	if record.Settings.AbundanceOffsetDex != 0 || record.Settings.EffectiveTemperatureK != 4500 ||
		record.Inputs.Target == nil || record.Inputs.Target.CSV.SHA256 != testfixture.Checksum(body) || record.Inputs.Target.Line != 2 {
		t.Fatalf("target overrides or provenance missing: %+v", record)
	}
	single := filepath.Join(dir, "single")
	checkRun(t, client, []string{"synth", config, "--remote-only", "--out", single}, single, "post_processed")
	compareSpectra(t, filepath.Join(out, "first"), single)
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 2 {
		t.Fatalf("failed or pending jobs left output: %v (%v)", entries, err)
	}
	stderr.Reset()
	if code := run(t.Context(), args, io.Discard, &stderr, client); code != 1 || !strings.Contains(stderr.String(), "already exists") {
		t.Fatalf("rerun returned %d: %s", code, &stderr)
	}
}

func TestMultipleExperimentsUsePreparedCacheOffline(t *testing.T) {
	fixture := testfixture.NewDatasets(t)
	online := &http.Client{Transport: testfixture.Transport(fixture.Serve)}
	offline := &http.Client{Transport: testfixture.Transport(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("offline execution attempted a network request")
		http.Error(w, "unexpected", http.StatusInternalServerError)
	})}
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	runDatasetCommand(t, online, "datasets", "pull", "examples/arcturus@v1.0.0", "--cache-dir", cache)
	yaml := []byte("version: 1\npreset: arcturus\n")
	first := writeConfigFixture(t, filepath.Join(dir, "first.yaml"), yaml)
	second := writeConfigFixture(t, filepath.Join(dir, "second.yaml"), yaml)
	out := filepath.Join(dir, "results")
	runDatasetCommand(t, offline, "synth", first, second, "--offline", "--cache-dir", cache, "--out", out)
	compareSpectra(t, filepath.Join(out, "first"), filepath.Join(out, "second"))
	for _, id := range []string{"first", "second"} {
		record := readOutputJSON[synthesis.RunRecord](t, filepath.Join(out, id, "run.json"))
		grid := record.Inputs.Files["grid.moo"]
		if record.Inputs.DatasetStrategy != "offline" || grid.Path == "" || grid.ChecksumStatus != "verified" {
			t.Fatalf("wrong offline provenance for %s: %+v", id, record.Inputs)
		}
	}
}

func TestRejectAmbiguousOrInvalidExperimentsBeforeExecution(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"other", "third"} {
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	yaml := []byte("version: 1\npreset: arcturus\n" + fixtureNativeSettings)
	base := writeConfigFixture(t, filepath.Join(dir, "star.yaml"), yaml)
	collision := writeConfigFixture(t, filepath.Join(dir, "other", "STAR.yml"), yaml)
	different := writeConfigFixture(t, filepath.Join(dir, "third", "another.yaml"), yaml)
	client := &http.Client{Transport: testfixture.Transport(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("invalid experiments attempted a network request")
		http.Error(w, "unexpected", http.StatusInternalServerError)
	})}
	for _, tc := range []struct {
		name      string
		args      []string
		csv, want string
	}{
		{name: "duplicate filename stems", args: []string{base, collision}, want: "collides"},
		{name: "no single base", args: []string{base, different}, csv: "id\na\n", want: "exactly one experiment file"},
		{name: "preset only", args: []string{"--preset", "arcturus"}, csv: "id\na\n", want: "exactly one experiment file"},
		{name: "duplicate IDs", args: []string{base}, csv: "id\na\nA\n", want: "collides"},
		{name: "outside directory", args: []string{base}, csv: "id\n../a\n", want: "unsafe target ID"},
		{name: "reserved output", args: []string{base}, csv: "id\nsummary.json\n", want: "unsafe target ID"},
		{name: "unknown parameter", args: []string{base}, csv: "id,gravity\na,2\n", want: "unknown target column"},
		{name: "ambiguous metallicity", args: []string{base}, csv: "id,metallicity_dex,atmosphere_metallicity_dex\na,0,0\n", want: "duplicate target column"},
		{name: "non-finite value", args: []string{base}, csv: "id,log_g\na,NaN\n", want: "must be finite"},
		{name: "invalid inherited range", args: []string{base}, csv: "id,wavelength_end_angstrom\na,4999\n", want: "at or above start"},
		{name: "no rows", args: []string{base}, csv: "id,log_g\n", want: "no target rows"},
		{name: "zero concurrent targets", args: []string{base, "--concurrent-targets", "0"}, want: "must be at least 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "results")
			args := append([]string{"synth", "--out", out}, tc.args...)
			if tc.csv != "" {
				file := writeConfigFixture(t, filepath.Join(t.TempDir(), "targets.csv"), []byte(tc.csv))
				args = append(args, "--targets", file)
			}
			var stderr bytes.Buffer
			if code := run(t.Context(), args, io.Discard, &stderr, client); code != 1 || !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("invalid invocation returned %d: %s", code, &stderr)
			}
			if _, err := os.Lstat(out); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("invalid invocation created output: %v", err)
			}
		})
	}
}
