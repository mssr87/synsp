// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mssr87/synsp/internal/buildinfo"
	"github.com/mssr87/synsp/internal/inputio"
	"github.com/mssr87/synsp/internal/synthesis"
	"github.com/mssr87/synsp/internal/testfixture"
)

func TestLocalSynthesis(t *testing.T) {
	var reported buildinfo.Info
	if err := json.Unmarshal([]byte(runDatasetCommand(t, http.DefaultClient, "version", "--json")), &reported); err != nil {
		t.Fatal(err)
	}
	if reported.SynSPVersion == "" || reported.GoFANTVersion == "" {
		t.Fatalf("version output is incomplete: %+v", reported)
	}

	for _, tc := range []struct {
		fwhm       float64
		processing string
	}{
		{0, "raw"},
		{0.2, "post_processed"},
	} {
		t.Run(tc.processing, func(t *testing.T) {
			dir := t.TempDir()
			files := testfixture.PFANT(t, tc.fwhm)
			for name, data := range files {
				if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			out := filepath.Join(dir, "result")
			args := []string{"synth", "-i", dir, "-o", out, "-j", "2"}
			gridPath := filepath.Join(dir, "grid.moo")
			if tc.fwhm > 0 {
				explicitGrid := filepath.Join(t.TempDir(), "explicit.moo")
				if err := os.Rename(gridPath, explicitGrid); err != nil {
					t.Fatal(err)
				}
				gridPath = explicitGrid
				args = append(args, "--grid", gridPath)
			}
			run := checkRun(t, http.DefaultClient, args, out, tc.processing)
			if run.Info != reported {
				t.Fatalf("bundle versions = %+v, version command = %+v", run.Info, reported)
			}
			grid := run.Inputs.Files["grid.moo"]
			if run.Inputs.Mode != "local" || grid.Path != gridPath || grid.Override != (tc.fwhm > 0) || grid.SHA256 != testfixture.Checksum(files["grid.moo"]) || run.Settings.Workers != 2 {
				t.Fatalf("unexpected provenance: %+v", run)
			}

			before, err := os.ReadFile(filepath.Join(out, "run.json"))
			if err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			if code := Run(t.Context(), args, &stdout, &stderr); code == 0 || !strings.Contains(stderr.String(), "already exists") {
				t.Fatalf("repeat returned %d, stderr %q", code, stderr.String())
			}
			after, err := os.ReadFile(filepath.Join(out, "run.json"))
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("rerun changed the existing bundle: %v", err)
			}
		})
	}
}

func TestSynthesisWithDirectGridURL(t *testing.T) {
	dir := t.TempDir()
	files := testfixture.PFANT(t, 0)
	grid := files["grid.moo"]
	files["grid.moo"] = []byte("invalid base grid")
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const gridURL = "https://grids.example.org/models/grid.moo?version=fixture"
	const etag = `"fixture-grid"`
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != gridURL || r.Header.Get("Range") == "" {
			t.Errorf("expected a grid range request, got %s %s", r.URL, r.Header.Get("Range"))
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Header().Set("ETag", etag)
		http.ServeContent(w, r, "grid.moo", time.Time{}, bytes.NewReader(grid))
	})
	client := &http.Client{Transport: testfixture.Transport(handler)}
	out := filepath.Join(dir, "result")
	args := []string{"synth", "--input-dir", dir, "--grid", gridURL, "--out", out}
	result := checkRun(t, client, args, out, "raw")
	record := result.Inputs.Files["grid.moo"]
	main := result.Inputs.Files["main.dat"]
	if result.Inputs.Mode != "hybrid" || result.Inputs.InputDir != dir ||
		record.URL != inputio.PublicURL(gridURL) || record.ETag != etag || record.SizeBytes != int64(len(grid)) ||
		!record.Override || record.SHA256 != "" ||
		main.Path != filepath.Join(dir, "main.dat") || main.SHA256 != testfixture.Checksum(files["main.dat"]) {
		t.Fatalf("unexpected direct grid provenance: %+v", result.Inputs)
	}
}

func TestInputOverrides(t *testing.T) {
	dir := t.TempDir()
	files := testfixture.PFANT(t, 0)
	const abundancesURL = "https://example.org/abundances.dat"
	abundances := files["abonds.dat"]
	files["abonds.dat"] = []byte("invalid base abundances")
	files["mollist.dat"] = []byte("missing-catalog.dat\n")
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	catalog := filepath.Join(t.TempDir(), "custom-molecules.dat")
	if err := os.WriteFile(catalog, files["molecules.dat"], 0o600); err != nil {
		t.Fatal(err)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != abundancesURL {
			t.Errorf("unexpected input request: %s", r.URL)
			http.Error(w, "unexpected request", http.StatusBadRequest)
			return
		}
		w.Write(abundances)
	})
	client := &http.Client{Transport: testfixture.Transport(handler)}
	out := filepath.Join(dir, "result")
	args := []string{"synth", "--input-dir", dir, "--abundances", abundancesURL, "--molecules", catalog, "--out", out}
	result := checkRun(t, client, args, out, "raw")
	resolved := result.Inputs.Files
	if record := resolved["abonds.dat"]; record.URL != abundancesURL || !record.Override || record.SHA256 != testfixture.Checksum(abundances) {
		t.Fatalf("unexpected abundances provenance: %+v", record)
	}
	if record := resolved["molecules.dat"]; record.Path != catalog || !record.Override {
		t.Fatalf("unexpected molecular catalog provenance: %+v", record)
	}
	if _, ok := resolved["mollist.dat"]; ok {
		t.Fatal("explicit molecular catalog did not bypass the default list")
	}

	missing := filepath.Join(dir, "missing-dissociation.dat")
	failedOut := filepath.Join(dir, "failed")
	args[len(args)-1] = failedOut
	args = append(args, "--dissociation", missing)
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), args, &stdout, &stderr, client); code == 0 || !strings.Contains(stderr.String(), "explicit input") ||
		!strings.Contains(stderr.String(), missing) {
		t.Fatalf("missing override returned %d, stderr %q", code, stderr.String())
	}
	if _, err := os.Stat(failedOut); !os.IsNotExist(err) {
		t.Fatalf("failed run left an output path: %v", err)
	}
}

func TestSynthesisWithOnlyRemoteFiles(t *testing.T) {
	data := testfixture.PFANT(t, 0)
	const base = "https://example.org/pfant/"
	const etag = `"fixture-grid"`
	data["lists/mollist.dat"] = []byte("catalogs/CH.dat?signature=private-test\n")
	data["lists/catalogs/CH.dat"] = data["molecules.dat"]
	// Supply abundances for every element used by GoFANT's dissociation fallback.
	var abundances bytes.Buffer
	for _, element := range strings.Fields("HE C N O A NA MG AL SI P S CA SC TI FE NI CU") {
		fmt.Fprintf(&abundances, "0%2s%6.3f\n", element, 8.0)
	}
	abundances.WriteString("1\n")
	data["fallback-abonds.dat"] = abundances.Bytes()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/pfant/")
		content, ok := data[name]
		if !ok {
			t.Errorf("unexpected input download %s", r.URL)
			http.NotFound(w, r)
			return
		}
		if name == "grid.moo" {
			w.Header().Set("ETag", etag)
		}
		if name == "lists/catalogs/CH.dat" && r.URL.Query().Get("signature") != "private-test" {
			t.Error("molecular catalog request did not retain the signature")
		}
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(content))
	})
	client := &http.Client{Transport: testfixture.Transport(handler)}
	for _, tc := range []struct{ flag, file, catalogKey, catalogURL string }{
		{"-M", "molecules.dat", "molecules.dat", base + "molecules.dat"},
		{"-l", "lists/mollist.dat", "mollist.dat:catalogs/CH.dat", base + "lists/catalogs/CH.dat"},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "result")
			args := []string{"synth", "-o", out,
				"-g", base + "grid.moo", "-m", base + "main.dat",
				"-I", base + "absoru2.dat", "-H", base + "hmap.dat",
				"-A", base + "atoms.dat", "-p", base + "partit.dat",
				tc.flag, base + tc.file,
			}
			if tc.flag == "-M" {
				args = append(args, "--remote-only", "-a", base+"abonds.dat", "-d", base+"dissoc.dat")
			} else {
				args = append(args, "-a", base+"fallback-abonds.dat")
			}
			result := checkRun(t, client, args, out, "raw")
			record := result.Inputs.Files[tc.catalogKey]
			if result.Inputs.Mode != "remote" || result.Inputs.InputDir != "" ||
				record.URL != tc.catalogURL || record.SHA256 != testfixture.Checksum(data["molecules.dat"]) ||
				result.Inputs.Files["grid.moo"].ETag != etag {
				t.Fatalf("unexpected remote provenance: %+v", result.Inputs)
			}
		})
	}
}

func TestSynthesisRequiresExplicitInputsWithoutDirectory(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid request attempted a download: %s", r.URL)
	})
	client := &http.Client{Transport: testfixture.Transport(handler)}
	out := filepath.Join(t.TempDir(), "result")
	var stdout, stderr bytes.Buffer
	args := []string{"synth", "--grid", "https://example.org/grid.moo", "--out", out}
	code := run(t.Context(), args, &stdout, &stderr, client)
	if message := stderr.String(); code == 0 || !strings.Contains(message, "--main") ||
		!strings.Contains(message, "--molecules or --molecule-list") || strings.Contains(message, "--dissociation") {
		t.Fatalf("incomplete overrides returned %d, stderr %q", code, message)
	}
}

func TestSynthesisLoggingModes(t *testing.T) {
	dir := t.TempDir()
	for name, data := range testfixture.PFANT(t, 0) {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		flag string
	}{
		{"default", ""},
		{"quiet", "-q"},
		{"verbose", "-v"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "result")
			args := []string{"synth", "-i", dir, "-o", out}
			if tc.flag != "" {
				args = append(args, tc.flag)
			}
			var stdout, stderr bytes.Buffer
			if code := Run(t.Context(), args, &stdout, &stderr); code != 0 || stdout.Len() != 0 {
				t.Fatalf("synthesis returned %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
			switch tc.flag {
			case "-v":
				for _, want := range []string{"Prepared grid.moo in", `Read "main.dat"`, "Synthesis intervals: 0/2", "Synthesis intervals: 2/2", "Wrote 41 samples to " + out} {
					if !strings.Contains(stderr.String(), want) {
						t.Errorf("verbose stderr missing %q: %s", want, stderr.String())
					}
				}
			case "-q":
				if stderr.Len() != 0 {
					t.Fatalf("expected silent stderr, got %q", stderr.String())
				}
			default:
				lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
				if len(lines) != 3 || lines[0] != "Loading PFANT inputs" ||
					lines[1] != "Synthesizing spectrum" || !strings.HasPrefix(lines[2], "Wrote 41 samples to "+out) {
					t.Fatalf("expected only the two stages and completion summary, got %q", stderr.String())
				}
			}
		})
	}

	t.Run("verbose single interval", func(t *testing.T) {
		settings, err := os.ReadFile(filepath.Join(dir, "main.dat"))
		if err != nil {
			t.Fatal(err)
		}
		settings = bytes.Replace(settings, []byte("5000 5002 1\n"), []byte("5000 5002 10\n"), 1)
		main := filepath.Join(dir, "single-interval.dat")
		if err := os.WriteFile(main, settings, 0o600); err != nil {
			t.Fatal(err)
		}
		out := filepath.Join(t.TempDir(), "result")
		var stdout, stderr bytes.Buffer
		args := []string{"synth", "-i", dir, "-m", main, "-o", out, "-v"}
		if code := Run(t.Context(), args, &stdout, &stderr); code != 0 {
			t.Fatalf("synthesis returned %d, stderr %q", code, stderr.String())
		}
		if message := stderr.String(); strings.Count(message, "Synthesis intervals:") != 1 ||
			!strings.Contains(message, "Synthesis intervals: 1/1\n") {
			t.Fatalf("expected one single-interval completion line, got %q", message)
		}
	})

	var stdout, stderr bytes.Buffer
	out := filepath.Join(dir, "unused")
	if code := Run(t.Context(), []string{"synth", "-i", dir, "-o", out, "-q", "-v"}, &stdout, &stderr); code == 0 ||
		!strings.Contains(stderr.String(), "quiet") || !strings.Contains(stderr.String(), "verbose") {
		t.Fatalf("conflicting flags returned %d, stderr %q", code, stderr.String())
	}
	stderr.Reset()
	if code := Run(t.Context(), []string{"synth", "-i", dir, "-o", dir, "-q"}, &stdout, &stderr); code == 0 ||
		!strings.Contains(stderr.String(), "already exists") {
		t.Fatalf("quiet failure returned %d, stderr %q", code, stderr.String())
	}
}

func checkRun(t *testing.T, client *http.Client, args []string, out, processing string) synthesis.RunRecord {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), args, &stdout, &stderr, client); code != 0 || stdout.Len() != 0 {
		t.Fatalf("synthesis returned %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	data, err := os.ReadFile(filepath.Join(out, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var run synthesis.RunRecord
	if err := json.Unmarshal(data, &run); err != nil {
		t.Fatal(err)
	}
	table, err := os.Open(filepath.Join(out, "spectrum.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer table.Close()
	rows, err := csv.NewReader(table).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if run.SchemaVersion != 1 || run.Spectrum.Processing != processing ||
		run.Spectrum.Samples < 2 || run.Spectrum.Samples != len(rows)-1 ||
		strings.Join(rows[0], ",") != "wavelength_angstrom,spectrum,continuum,normalized_flux" {
		t.Fatalf("unexpected spectrum metadata/CSV: %+v", run.Spectrum)
	}
	return run
}
