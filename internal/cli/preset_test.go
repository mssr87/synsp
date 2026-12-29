// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mssr87/gofant"
	"github.com/mssr87/gofant/atmosphere"
	"github.com/mssr87/gofant/synthesis"
)

func TestPresetWithExplicitPFANTFiles(t *testing.T) {
	f := newDatasetFixture(t)
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	main := testInputs(t, 0.2)["main.dat"]
	mainPath := write("custom-main.dat", main)
	listPath := write("custom-list.dat", []byte("CH.dat\n"))
	write("CH.dat", f.files["molecules.dat"])
	args := []string{
		"synth", "--preset", "arcturus", "--cache-dir", filepath.Join(dir, "cache"),
		"--main", mainPath, "--grid", write("custom.moo", f.files["grid.moo"]),
		"--abundances", write("custom-abonds.dat", f.files["abonds.dat"]),
		"--dissociation", write("custom-dissoc.dat", f.files["dissoc.dat"]),
		"--molecule-list", listPath,
	}
	client := &http.Client{Transport: testTransport(f.serve)}
	out := filepath.Join(dir, "online")
	online := checkRun(t, client, append(args, "--out", out), out, "post_processed")
	if online.Spectrum.FWHMAngstrom != 0.2 || online.Inputs.Preset == nil || online.Inputs.Preset.Version != "v1.0.0" || online.Warnings == nil || len(online.Warnings) != 0 {
		t.Fatalf("unexpected effective settings: %+v", online)
	}
	for _, name := range []string{"main.dat", "grid.moo", "grid.moo.index", "abonds.dat", "dissoc.dat", "molecules.dat"} {
		if f.fullRequests[name] != 0 {
			t.Errorf("downloaded displaced preset input %s", name)
		}
	}
	if f.rangeRequests != 0 {
		t.Fatal("local grid override made a range request")
	}
	replacements := map[string]string{
		"main.dat": "main.dat", "grid.moo": "grid.moo", "grid.moo.index": "",
		"abonds.dat": "abonds.dat", "dissoc.dat": "dissoc.dat", "molecules.dat": "mollist.dat",
	}
	if len(online.Inputs.PresetOverrides) != len(replacements) {
		t.Fatalf("unexpected overrides: %+v", online.Inputs.PresetOverrides)
	}
	for original, name := range replacements {
		override, ok := online.Inputs.PresetOverrides[original]
		if !ok || override.Version != "v1.0.0" || override.Key == "" || override.ExpectedSHA256 != checksum(f.files[original]) || override.ReplacementFile != name {
			t.Errorf("override of %s = %+v", original, override)
		}
		if name != "" {
			file := online.Inputs.Files[name]
			if !file.Override || file.Path == "" || file.SHA256 == "" || file.Dataset != "" || file.ChecksumStatus != "" {
				t.Errorf("explicit %s provenance = %+v", name, file)
			}
		}
	}
	if files := online.Inputs.Files; files["main.dat"].SHA256 != checksum(main) ||
		files["mollist.dat:CH.dat"].SHA256 != checksum(f.files["molecules.dat"]) ||
		files["atoms.dat"].ChecksumStatus != "verified" {
		t.Fatalf("incorrect effective input provenance: %+v", files)
	}

	denyNetwork := &http.Client{Transport: testTransport(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("offline override made a request to %s", r.URL.Host)
		http.Error(w, "unexpected request", http.StatusBadRequest)
	})}
	offlineOut := filepath.Join(dir, "offline")
	checkRun(t, denyNetwork, append(args, "--offline", "--out", offlineOut), offlineOut, "post_processed")
	first, err := os.ReadFile(filepath.Join(out, "spectrum.csv"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(filepath.Join(offlineOut, "spectrum.csv"))
	if err != nil || !bytes.Equal(first, second) {
		t.Fatalf("offline overrides produced a different spectrum: %v", err)
	}
}

func TestPresetOverrideValidation(t *testing.T) {
	client := &http.Client{Transport: testTransport(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("invalid overrides attempted a network request")
		http.Error(w, "unexpected request", http.StatusBadRequest)
	})}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--abundances", "abonds.dat"}, "supply --abundances and --dissociation together"},
		{[]string{"--dissociation", "dissoc.dat"}, "supply --abundances and --dissociation together"},
		{[]string{"--input-dir", "./pfant"}, "choose either --preset or --input-dir"},
		{[]string{"--offline", "--main", "https://example.org/main.dat"}, "--offline requires a local --main"},
		{[]string{"--remote-only", "--main", "./main.dat"}, "--remote-only requires an HTTP(S) --main"},
		{[]string{"--grid-index", "./grid.index"}, "--grid-index requires a direct HTTP(S) --grid URL"},
	} {
		t.Run(tc.want+"/"+strings.Join(tc.args, " "), func(t *testing.T) {
			var stderr bytes.Buffer
			args := append([]string{"synth", "--preset", "arcturus", "--out", filepath.Join(t.TempDir(), "run")}, tc.args...)
			if code := run(t.Context(), args, io.Discard, &stderr, client); code != 1 || !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("invalid preset returned %d: %s", code, &stderr)
			}
		})
	}
}

func TestPresetWithCustomRemoteGrid(t *testing.T) {
	f := newDatasetFixture(t)
	grid := f.files["grid.moo"]
	const remote = "https://custom.example.org"
	const etag = `"custom-grid"`
	index := makeGridIndex(t, grid, etag)
	var indexRequests int
	client := &http.Client{Transport: testTransport(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "custom.example.org" {
			f.serve(w, r)
			return
		}
		if r.URL.Path == "/grid.index" {
			indexRequests++
			w.Write(index)
			return
		}
		w.Header().Set("ETag", etag)
		http.ServeContent(w, r, "grid.moo", time.Time{}, bytes.NewReader(grid))
	})}
	dir := t.TempDir()
	for _, name := range []string{"unindexed", "indexed"} {
		out := filepath.Join(dir, name)
		args := []string{"synth", "--preset", "arcturus", "--cache-dir", filepath.Join(dir, "cache"), "--grid", remote + "/grid.moo", "--out", out}
		if name == "indexed" {
			args = append(args, "--grid-index", remote+"/grid.index")
		}
		record := checkRun(t, client, args, out, "raw")
		if grid := record.Inputs.Files["grid.moo"]; !grid.Override || grid.URL != remote+"/grid.moo" || grid.ETag != etag || grid.ExpectedSHA256 != "" {
			t.Fatalf("custom grid was not used: %+v", grid)
		}
		indexRecord, exists := record.Inputs.Files["grid.moo.index"]
		replacement := record.Inputs.PresetOverrides["grid.moo.index"].ReplacementFile
		if name == "indexed" {
			if !exists || !indexRecord.Override || indexRecord.SHA256 != checksum(index) || replacement != "grid.moo.index" || indexRequests != 1 {
				t.Fatalf("expected the explicit index: %+v, replacement %q, downloads %d", indexRecord, replacement, indexRequests)
			}
		} else if exists || replacement != "" || indexRequests != 0 {
			t.Fatalf("the unindexed override used an index: %+v", record.Inputs)
		}
	}
	if f.rangeRequests != 0 || f.fullRequests["grid.moo.index"] != 0 {
		t.Fatal("custom grid accessed the managed grid or index")
	}
}

func TestRunBundleRecordsWarning(t *testing.T) {
	result := gofant.Result{
		Selection: atmosphere.Selection{Outside: true},
		Spectrum: synthesis.Spectrum{
			WavelengthsAngstrom: []float64{5000}, Flux: []float64{1}, Continuum: []float64{1}, Normalized: []float64{1},
		},
	}
	out := filepath.Join(t.TempDir(), "run")
	if err := writeBundle(t.Context(), out, sourceRecord{}, gofant.RunOptions{}, result, runWarnings(result)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var record runRecord
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	if !record.OutsideGrid || len(record.Warnings) != 1 || !strings.Contains(record.Warnings[0], "used a grid endpoint") {
		t.Fatalf("missing atmosphere warning: %+v", record)
	}
}
