// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mssr87/gofant/atmosphere"
	"github.com/mssr87/gofant/molecular"
	"github.com/mssr87/gofant/pfantio"
)

func TestLocalSynthesis(t *testing.T) {
	for _, tc := range []struct {
		fwhm       float64
		processing string
	}{
		{0, "raw"},
		{0.2, "post_processed"},
	} {
		t.Run(tc.processing, func(t *testing.T) {
			dir := t.TempDir()
			files := testInputs(t, tc.fwhm)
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
			grid := run.Inputs.Files["grid.moo"]
			if run.Inputs.Mode != "local" || grid.Path != gridPath || grid.Override != (tc.fwhm > 0) || grid.SHA256 != checksum(files["grid.moo"]) || run.Settings.Workers != 2 {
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
	files := testInputs(t, 0)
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
	client := &http.Client{Transport: testTransport(handler)}
	out := filepath.Join(dir, "result")
	args := []string{"synth", "--input-dir", dir, "--grid", gridURL, "--out", out}
	result := checkRun(t, client, args, out, "raw")
	record := result.Inputs.Files["grid.moo"]
	main := result.Inputs.Files["main.dat"]
	if result.Inputs.Mode != "hybrid" || result.Inputs.InputDir != dir ||
		record.URL != publicURL(gridURL) || record.ETag != etag || record.SizeBytes != int64(len(grid)) ||
		!record.Override || record.SHA256 != "" ||
		main.Path != filepath.Join(dir, "main.dat") || main.SHA256 != checksum(files["main.dat"]) {
		t.Fatalf("unexpected direct grid provenance: %+v", result.Inputs)
	}
}

func TestInputOverrides(t *testing.T) {
	dir := t.TempDir()
	files := testInputs(t, 0)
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
	client := &http.Client{Transport: testTransport(handler)}
	out := filepath.Join(dir, "result")
	args := []string{"synth", "--input-dir", dir, "--abundances", abundancesURL, "--molecules", catalog, "--out", out}
	result := checkRun(t, client, args, out, "raw")
	resolved := result.Inputs.Files
	if record := resolved["abonds.dat"]; record.URL != abundancesURL || !record.Override || record.SHA256 != checksum(abundances) {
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
	data := testInputs(t, 0)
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
	client := &http.Client{Transport: testTransport(handler)}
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
				record.URL != tc.catalogURL || record.SHA256 != checksum(data["molecules.dat"]) ||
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
	client := &http.Client{Transport: testTransport(handler)}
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
	for name, data := range testInputs(t, 0) {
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

func checkRun(t *testing.T, client *http.Client, args []string, out, processing string) runRecord {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), args, &stdout, &stderr, client); code != 0 || stdout.Len() != 0 {
		t.Fatalf("synthesis returned %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	data, err := os.ReadFile(filepath.Join(out, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var run runRecord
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

func checksum(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func testInputs(t *testing.T, fwhm float64) map[string][]byte {
	t.Helper()
	var catalog bytes.Buffer
	if err := pfantio.WriteMolecularCatalog(&catalog, []molecular.Species{{
		Name: "CH fixture", Elements: [2]string{"C", "H"}, Bands: []molecular.Band{{
			Lines: []molecular.Transition{{WavelengthAngstrom: 4830, HonlLondon: .5, J: 3}},
		}},
	}}); err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{
		"grid.moo":      testGrid(t),
		"main.dat":      fmt.Appendf(nil, "Synthetic atmosphere\n.T., 0.05, 1, 1, %g\n901\n1\n-10\n1.5\n4500 2 0 0 0\n.FALSE. 1\n-0.6\n\nflux\n5000 5002 1\n", fwhm),
		"absoru2.dat":   fmt.Appendf(nil, "%15s%15s\n%2d%2d\n%6d%16s%s\n%6s%16s%16s\n", "0.003", "0.1", 1, 0, 1, "8.25", "16.00", "    O1", "13.61", "0"),
		"hmap.dat":      []byte(""),
		"atoms.dat":     fmt.Appendf(nil, "%-2s1 %10.3f\n0 -1 0 0 0 0.1 0 1\n", "C", 4800.0),
		"partit.dat":    []byte(strings.Repeat(" ", 79) + "1\n"),
		"molecules.dat": catalog.Bytes(),
		"abonds.dat":    []byte("0 C  8.43\n1\n"),
		"dissoc.dat":    []byte("4 100 .005 1\n H 1 13.6 2 1 0\nHE 2 24.6 1 2 -1\n C 6 11.2 9 6 -3.5\n O 8 13.6 9 4 -3.3\n\n"),
	}
}

func testGrid(t *testing.T) []byte {
	t.Helper()
	// A .moo record is a .mod header plus standard opacity, wavelengths,
	// layer-major absorption and scattering tables, and abundances.
	const headerSize, layers, waves = 1200, 56, 1071
	record := make([]byte, headerSize+8+4*(layers+waves+2*layers*waves+92))
	model := atmosphere.Model{
		Parameters: atmosphere.Parameters{TemperatureK: 4500, LogGravityCGS: 2},
		Layers:     make([]atmosphere.Layer, layers),
	}
	for i := range model.Layers {
		model.Layers[i] = atmosphere.Layer{
			LogTauRoss: -5 + float64(i)*.13, Theta: 1.3 - float64(i)*.008,
			ElectronPressure: 1 + float64(i), GasPressure: 10 + float64(i)*10,
			HydrogenColumn: float64(i+1) * 1e25,
		}
	}
	var header bytes.Buffer
	if err := pfantio.WriteModel(&header, model); err != nil {
		t.Fatal(err)
	}
	copy(record, header.Bytes()[:headerSize])
	put := func(offset int, value float32) {
		binary.LittleEndian.PutUint32(record[offset:], math.Float32bits(value))
	}
	put(headerSize, 5000)
	binary.LittleEndian.PutUint32(record[headerSize+4:], waves)
	offset := headerSize + 8
	for range layers {
		put(offset, 1)
		offset += 4
	}
	for i := range waves {
		put(offset, 4000+float32(i)*2)
		offset += 4
	}
	for range 2 * layers * waves {
		put(offset, .01)
		offset += 4
	}
	put(offset, 12)
	put(offset+4, 10.93)
	return record
}

type testTransport http.HandlerFunc

func (h testTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	h(recorder, request)
	return recorder.Result(), nil
}
