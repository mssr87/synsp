// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/synthesis"
	"github.com/mssr87/synsp/internal/testfixture"
)

func runDatasetCommand(t *testing.T, client *http.Client, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), args, &stdout, &stderr, client); code != 0 {
		t.Fatalf("%v returned %d: %s", args, code, &stderr)
	}
	return stdout.String()
}

func TestDatasetListAlignsColumns(t *testing.T) {
	f := testfixture.NewDatasets(t)
	const longID = "composition/abundances/sun-asplund-2009-c-grevesse-o-stephen"
	f.Manifest[longID] = f.Manifest["composition/abundances/arcturus"]
	client := &http.Client{Transport: testfixture.Transport(f.Serve)}
	list := runDatasetCommand(t, client, "datasets", "list", "--cache-dir", t.TempDir())
	lines := strings.Split(strings.TrimSpace(list), "\n")
	header := lines[0]
	versionColumn, sizeColumn, cacheColumn := strings.Index(header, "VERSION"), strings.Index(header, "BYTES"), strings.Index(header, "CACHE")
	if strings.Contains(list, "\t") || !strings.Contains(list, longID) || versionColumn <= len(longID) || sizeColumn <= versionColumn || cacheColumn <= sizeColumn {
		t.Fatalf("unexpected table layout:\n%s", list)
	}
	for _, line := range lines[1:] {
		columns := strings.Fields(line)
		if len(columns) != 4 || len(line) <= cacheColumn ||
			!strings.HasPrefix(line[versionColumn:], columns[1]+" ") ||
			!strings.HasPrefix(line[sizeColumn:], columns[2]+" ") || line[cacheColumn:] != columns[3] {
			t.Fatalf("misaligned dataset row %q under %q", line, header)
		}
	}
}

func TestPresetCacheAndOfflineSynthesis(t *testing.T) {
	f := testfixture.NewDatasets(t)
	client := &http.Client{Transport: testfixture.Transport(f.Serve)}
	cacheDir := t.TempDir()
	dir := t.TempDir()
	indexedOut := filepath.Join(dir, "indexed")
	indexed := checkRun(t, client, []string{"synth", "--preset", "arcturus", "--cache-dir", cacheDir, "--out", indexedOut}, indexedOut, "raw")
	if f.FullRequests["grid.moo"] != 0 || f.FullRequests["grid.moo.index"] != 1 || f.RangeRequests < 2 {
		t.Fatalf("remote grid requests: full=%v, ranges=%d", f.FullRequests, f.RangeRequests)
	}
	grid, index := indexed.Inputs.Files["grid.moo"], indexed.Inputs.Files["grid.moo.index"]
	if grid.ETag != testfixture.GridETag || grid.SHA256 != "" || grid.ExpectedSHA256 != testfixture.Checksum(f.Files["grid.moo"]) || grid.ChecksumStatus != "not_checked" {
		t.Fatalf("unexpected ranged grid identity: %+v", grid)
	}
	if index.SHA256 != testfixture.Checksum(f.Files["grid.moo.index"]) || index.ExpectedSHA256 != index.SHA256 || index.ChecksumStatus != "verified" {
		t.Fatalf("unexpected verified index identity: %+v", index)
	}
	datasetArgs := []string{"--cache-dir", cacheDir, "datasets"}
	runDatasetCommand(t, client, append(datasetArgs, "pull", "arcturus", "--version", "v1.0.0")...)
	runDatasetCommand(t, client, append(datasetArgs, "pull", "second")...)
	for name := range f.Files {
		if n := f.FullRequests[name]; n != 1 {
			t.Fatalf("%s full downloads = %d, want 1 across both presets", name, n)
		}
	}

	denyNetwork := &http.Client{Transport: testfixture.Transport(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("offline run attempted request to %s", r.URL.Host)
		http.Error(w, "unexpected request", http.StatusBadRequest)
	})}
	runDatasetCommand(t, denyNetwork, append(datasetArgs, "verify", "second")...)
	out := filepath.Join(dir, "offline")
	offlineArgs := []string{"synth", "--preset", "second", "--offline", "--cache-dir", cacheDir, "--out", out}
	offline := checkRun(t, denyNetwork, offlineArgs, out, "raw")
	grid = offline.Inputs.Files["grid.moo"]
	if offline.Inputs.Mode != "local" || offline.Inputs.Preset == nil || *offline.Inputs.Preset != (datasets.ID{Key: "examples/second", Version: synthesis.DefaultPresetVersion}) ||
		grid.Dataset != "marcs/grid/barbuy-pfant" || grid.Version != synthesis.DefaultPresetVersion || grid.SHA256 != testfixture.Checksum(f.Files["grid.moo"]) ||
		grid.ChecksumStatus != "verified" || grid.ETag != "" {
		t.Fatalf("unexpected offline identity: %+v", offline.Inputs)
	}
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if !bytes.Equal(read(filepath.Join(indexedOut, "spectrum.csv")), read(filepath.Join(out, "spectrum.csv"))) {
		t.Fatal("range-based and offline spectra differ")
	}
	if bytes.Contains(read(filepath.Join(out, "run.json")), []byte(testfixture.URLSecret)) ||
		bytes.Contains(read(filepath.Join(indexedOut, "run.json")), []byte(testfixture.URLSecret)) {
		t.Fatal("run provenance contains a signed query")
	}
	pins, err := filepath.Glob(filepath.Join(cacheDir, "resolutions", "*.json"))
	if err != nil || len(pins) != 2 {
		t.Fatalf("saved resolutions: %v (%v)", pins, err)
	}
	for _, path := range pins {
		if bytes.Contains(read(path), []byte(testfixture.URLSecret)) {
			t.Fatal("cached resolution contains a signed query")
		}
	}

	onlineOut := filepath.Join(dir, "warm")
	before := f.RangeRequests
	checkRun(t, client, []string{"synth", "--preset", "arcturus", "--cache-dir", cacheDir, "--out", onlineOut}, onlineOut, "raw")
	if f.RangeRequests != before || f.FullRequests["grid.moo"] != 1 {
		t.Fatalf("warm online run fetched grid data")
	}

	var stderr bytes.Buffer
	versions := f.Manifest["composition/dissociation/second"]
	original := versions[synthesis.DefaultPresetVersion]
	changed := original
	changed.SHA256 = testfixture.Checksum([]byte("unavailable replacement"))
	versions[synthesis.DefaultPresetVersion] = changed
	if code := run(t.Context(), append(datasetArgs, "pull", "second"), io.Discard, &stderr, client); code != 1 || !strings.Contains(stderr.String(), "expected SHA-256") {
		t.Fatalf("failed pull returned %d: %s", code, &stderr)
	}
	versions[synthesis.DefaultPresetVersion] = original
	runDatasetCommand(t, denyNetwork, append(datasetArgs, "verify", "second")...)
	stderr.Reset()

	missing := offline.Inputs.Files["dissoc.dat"].Path
	if err := os.Remove(missing); err != nil {
		t.Fatal(err)
	}
	offlineArgs[len(offlineArgs)-1] = filepath.Join(dir, "missing")
	if code := run(t.Context(), offlineArgs, io.Discard, &stderr, denyNetwork); code != 1 || !strings.Contains(stderr.String(), "composition/dissociation/second") {
		t.Fatalf("missing dependency returned %d: %s", code, &stderr)
	}
	if _, err := os.Stat(offlineArgs[len(offlineArgs)-1]); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed offline run published output: %v", err)
	}
}

func TestPresetRejectsBadManagedIndex(t *testing.T) {
	f := testfixture.NewDatasets(t)
	index := f.Files["grid.moo.index"]
	f.Files["grid.moo.index"] = append([]byte(nil), index...)
	f.Files["grid.moo.index"][0] ^= 1
	client := &http.Client{Transport: testfixture.Transport(f.Serve)}
	dir := t.TempDir()
	out := filepath.Join(dir, "run")
	var stderr bytes.Buffer
	args := []string{"synth", "--preset", "arcturus", "--cache-dir", filepath.Join(dir, "cache"), "--out", out}
	if code := run(t.Context(), args, io.Discard, &stderr, client); code != 1 || !strings.Contains(stderr.String(), "header_index") || !strings.Contains(stderr.String(), "expected SHA-256") {
		t.Fatalf("managed index failure returned %d: %s", code, &stderr)
	}
	if f.RangeRequests != 1 || f.FullRequests["grid.moo"] != 0 {
		t.Fatalf("invalid index triggered a grid fallback: full=%v, ranges=%d", f.FullRequests, f.RangeRequests)
	}
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed synthesis published output: %v", err)
	}
}

func TestDatasetVersionsAndSharedRemoval(t *testing.T) {
	f := testfixture.NewDatasets(t)
	const grid = "marcs/grid/barbuy-pfant@v1.0.0"
	const catalog = "atomic/line-catalog/pfant"
	f.Files["atoms-v2.dat"] = []byte("second catalog payload")
	secondCatalog := datasets.Artifact{
		URL:  testfixture.DatasetURL + "/atoms-v2.dat?signature=" + testfixture.URLSecret,
		Size: new(int64(len(f.Files["atoms-v2.dat"]))), SHA256: testfixture.Checksum(f.Files["atoms-v2.dat"]),
	}
	f.Manifest[catalog]["v2.0.0"] = secondCatalog
	client := &http.Client{Transport: testfixture.Transport(f.Serve)}
	offline := &http.Client{Transport: testfixture.Transport(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("local dataset operation attempted network request: %s", r.URL.Host)
		http.Error(w, "unexpected request", http.StatusBadRequest)
	})}
	cache := t.TempDir()
	cmd := func(client *http.Client, args ...string) string {
		t.Helper()
		return runDatasetCommand(t, client, append([]string{"--cache-dir", cache, "datasets"}, args...)...)
	}
	cmd(client, "pull", grid)
	cmd(client, "pull", "examples/arcturus@v1.0.0")
	cmd(client, "pull", "examples/second@v1.0.0")
	cmd(client, "pull", catalog+"@v1.0.0")
	cmd(client, "pull", catalog+"@v2.0.0")
	if f.FullRequests["grid.moo"] != 1 || f.FullRequests["grid.moo.index"] != 1 || f.FullRequests["atoms.dat"] != 1 {
		t.Fatalf("shared artifacts were downloaded repeatedly: %v", f.FullRequests)
	}

	info := cmd(client, "info", catalog)
	for _, fragment := range []string{"Versions: v1.0.0, v2.0.0", catalog + "@v1.0.0", catalog + "@v2.0.0", "bytes, cached"} {
		if !strings.Contains(info, fragment) {
			t.Fatalf("info lacks %q: %s", fragment, info)
		}
	}
	info = cmd(client, "info", "examples/arcturus@v1.0.0")
	if !strings.Contains(info, "Dependency: "+grid) || !strings.Contains(info, "Header index:") {
		t.Fatalf("example info lacks pinned dependencies: %s", info)
	}
	var stderr bytes.Buffer
	if code := run(t.Context(), []string{"datasets", "pull", catalog, "--cache-dir", cache}, io.Discard, &stderr, client); code != 1 || !strings.Contains(stderr.String(), "choose an exact version") {
		t.Fatalf("ambiguous version returned %d: %s", code, &stderr)
	}

	cmd(offline, "verify", "molecular/line-catalog/pfant@v1.0.0")
	cmd(offline, "remove", "examples/arcturus@v1.0.0")
	cmd(offline, "verify", "examples/second")
	cmd(offline, "remove", "examples/second")
	cmd(offline, "verify", grid)
	cmd(offline, "verify", catalog+"@v1.0.0")
	cmd(offline, "remove", catalog+"@v1.0.0")
	cmd(offline, "verify", catalog+"@v2.0.0")
	if _, err := os.Stat(filepath.Join(cache, "blobs", "sha256", testfixture.Checksum(f.Files["atoms.dat"]))); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("removed unshared catalog still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, "blobs", "sha256", testfixture.Checksum(f.Files["main.dat"]))); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unshared example settings still exist: %v", err)
	}
	cmd(offline, "remove", grid)
	for _, name := range []string{"grid.moo", "grid.moo.index"} {
		if _, err := os.Stat(filepath.Join(cache, "blobs", "sha256", testfixture.Checksum(f.Files[name]))); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("removed grid artifact %s still exists: %v", name, err)
		}
	}
}

func TestRemoteOnlyPresetUsesNoPersistentCache(t *testing.T) {
	f := testfixture.NewDatasets(t)
	client := &http.Client{Transport: testfixture.Transport(f.Serve)}
	dir := t.TempDir()
	cacheDir := filepath.Join(dir, "never-created")
	remoteOut := filepath.Join(dir, "remote")
	hybridOut := filepath.Join(dir, "hybrid")
	record := checkRun(t, client, []string{
		"synth", "--preset", "arcturus", "--remote-only", "--cache-dir", cacheDir, "--out", remoteOut,
	}, remoteOut, "raw")
	if _, err := os.Stat(cacheDir); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("remote-only mode touched the cache: %v", err)
	}
	if record.Inputs.DatasetStrategy != "remote-only" || record.Inputs.Mode != "remote" || f.RangeRequests < 2 ||
		f.FullRequests["grid.moo"] != 0 || f.FullRequests["grid.moo.index"] != 1 {
		t.Fatalf("unexpected remote access: source=%+v, full=%v, ranges=%d", record.Inputs, f.FullRequests, f.RangeRequests)
	}
	for name, entry := range record.Inputs.Files {
		if entry.Path != "" || entry.Dataset == "" || entry.Version != "v1.0.0" {
			t.Fatalf("unexpected remote provenance for %s: %+v", name, entry)
		}
		if name != "grid.moo" && (entry.ChecksumStatus != "verified" || entry.SHA256 != entry.ExpectedSHA256) {
			t.Fatalf("unverified remote artifact %s: %+v", name, entry)
		}
	}
	hybrid := checkRun(t, client, []string{
		"synth", "--preset", "arcturus", "--cache-dir", cacheDir, "--out", hybridOut,
	}, hybridOut, "raw")
	if hybrid.Inputs.DatasetStrategy != "hybrid" {
		t.Fatalf("strategy = %s", hybrid.Inputs.DatasetStrategy)
	}
	remote, err := os.ReadFile(filepath.Join(remoteOut, "spectrum.csv"))
	if err != nil {
		t.Fatal(err)
	}
	local, err := os.ReadFile(filepath.Join(hybridOut, "spectrum.csv"))
	if err != nil || !bytes.Equal(remote, local) {
		t.Fatalf("remote-only and hybrid spectra differ (%v)", err)
	}
}
