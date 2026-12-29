// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	fixtureDatasetURL = "https://datasets.example.org"
	fixtureURLSecret  = "fixture-signature"
)

type datasetFixture struct {
	files         map[string][]byte
	manifest      datasetManifest
	mu            sync.Mutex
	fullRequests  map[string]int
	rangeRequests int
}

func newDatasetFixture(t *testing.T) *datasetFixture {
	t.Helper()
	f := &datasetFixture{files: testInputs(t, 0), manifest: make(datasetManifest), fullRequests: make(map[string]int)}
	f.files["grid.moo.index"] = makeGridIndex(t, f.files["grid.moo"], gridIndexETag)
	entry := func(name string) artifact {
		data := f.files[name]
		return artifact{URL: fixtureDatasetURL + "/" + name + "?signature=" + fixtureURLSecret, Size: new(int64(len(data))), SHA256: checksum(data)}
	}
	for _, preset := range []string{"arcturus", "second"} {
		pins := make(map[string]string)
		for key, name := range presetFilenames(preset) {
			if name == "main.dat" {
				continue
			}
			a := entry(name)
			if name == "grid.moo" {
				index := entry("grid.moo.index")
				a.HeaderIndex = &index
			}
			f.manifest[key] = map[string]artifact{defaultPresetVersion: a}
			pins[key] = defaultPresetVersion
		}
		main := entry("main.dat")
		main.Inputs = pins
		f.manifest["examples/"+preset] = map[string]artifact{defaultPresetVersion: main}
	}
	return f
}

func (f *datasetFixture) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.String() == manifestURL {
		f.mu.Lock()
		f.fullRequests["manifest"]++
		f.mu.Unlock()
		json.NewEncoder(w).Encode(f.manifest)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	data, ok := f.files[name]
	if !ok || r.URL.Query().Get("signature") != fixtureURLSecret {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	if r.Header.Get("Range") != "" {
		f.rangeRequests++
	} else {
		f.fullRequests[name]++
	}
	f.mu.Unlock()
	if name == "grid.moo" {
		w.Header().Set("ETag", gridIndexETag)
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

func runDatasetCommand(t *testing.T, client *http.Client, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), args, &stdout, &stderr, client); code != 0 {
		t.Fatalf("%v returned %d: %s", args, code, &stderr)
	}
	return stdout.String()
}

func TestDatasetListAlignsColumns(t *testing.T) {
	f := newDatasetFixture(t)
	const longID = "composition/abundances/sun-asplund-2009-c-grevesse-o-stephen"
	f.manifest[longID] = f.manifest["composition/abundances/arcturus"]
	client := &http.Client{Transport: testTransport(f.serve)}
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
	f := newDatasetFixture(t)
	client := &http.Client{Transport: testTransport(f.serve)}
	cacheDir := t.TempDir()
	dir := t.TempDir()
	indexedOut := filepath.Join(dir, "indexed")
	indexed := checkRun(t, client, []string{"synth", "--preset", "arcturus", "--cache-dir", cacheDir, "--out", indexedOut}, indexedOut, "raw")
	if f.fullRequests["grid.moo"] != 0 || f.fullRequests["grid.moo.index"] != 1 || f.rangeRequests < 2 {
		t.Fatalf("remote grid requests: full=%v, ranges=%d", f.fullRequests, f.rangeRequests)
	}
	grid, index := indexed.Inputs.Files["grid.moo"], indexed.Inputs.Files["grid.moo.index"]
	if grid.ETag != gridIndexETag || grid.SHA256 != "" || grid.ExpectedSHA256 != checksum(f.files["grid.moo"]) || grid.ChecksumStatus != "not_checked" {
		t.Fatalf("unexpected ranged grid identity: %+v", grid)
	}
	if index.SHA256 != checksum(f.files["grid.moo.index"]) || index.ExpectedSHA256 != index.SHA256 || index.ChecksumStatus != "verified" {
		t.Fatalf("unexpected verified index identity: %+v", index)
	}
	datasetArgs := []string{"--cache-dir", cacheDir, "datasets"}
	runDatasetCommand(t, client, append(datasetArgs, "pull", "arcturus", "--version", "v1.0.0")...)
	runDatasetCommand(t, client, append(datasetArgs, "pull", "second")...)
	for name := range f.files {
		if n := f.fullRequests[name]; n != 1 {
			t.Fatalf("%s full downloads = %d, want 1 across both presets", name, n)
		}
	}

	denyNetwork := &http.Client{Transport: testTransport(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("offline run attempted request to %s", r.URL.Host)
		http.Error(w, "unexpected request", http.StatusBadRequest)
	})}
	runDatasetCommand(t, denyNetwork, append(datasetArgs, "verify", "second")...)
	out := filepath.Join(dir, "offline")
	offlineArgs := []string{"synth", "--preset", "second", "--offline", "--cache-dir", cacheDir, "--out", out}
	offline := checkRun(t, denyNetwork, offlineArgs, out, "raw")
	grid = offline.Inputs.Files["grid.moo"]
	if offline.Inputs.Mode != "local" || offline.Inputs.Preset == nil || *offline.Inputs.Preset != (datasetID{"examples/second", defaultPresetVersion}) ||
		grid.Dataset != "marcs/grid/barbuy-pfant" || grid.Version != defaultPresetVersion || grid.SHA256 != checksum(f.files["grid.moo"]) ||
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
	if bytes.Contains(read(filepath.Join(out, "run.json")), []byte(fixtureURLSecret)) ||
		bytes.Contains(read(filepath.Join(indexedOut, "run.json")), []byte(fixtureURLSecret)) {
		t.Fatal("run provenance contains a signed query")
	}
	pins, err := filepath.Glob(filepath.Join(cacheDir, "resolutions", "*.json"))
	if err != nil || len(pins) != 2 {
		t.Fatalf("saved resolutions: %v (%v)", pins, err)
	}
	for _, path := range pins {
		if bytes.Contains(read(path), []byte(fixtureURLSecret)) {
			t.Fatal("cached resolution contains a signed query")
		}
	}

	onlineOut := filepath.Join(dir, "warm")
	before := f.rangeRequests
	checkRun(t, client, []string{"synth", "--preset", "arcturus", "--cache-dir", cacheDir, "--out", onlineOut}, onlineOut, "raw")
	if f.rangeRequests != before || f.fullRequests["grid.moo"] != 1 {
		t.Fatalf("warm online run fetched grid data")
	}

	var stderr bytes.Buffer
	versions := f.manifest["composition/dissociation/second"]
	original := versions[defaultPresetVersion]
	changed := original
	changed.SHA256 = checksum([]byte("unavailable replacement"))
	versions[defaultPresetVersion] = changed
	if code := run(t.Context(), append(datasetArgs, "pull", "second"), io.Discard, &stderr, client); code != 1 || !strings.Contains(stderr.String(), "expected SHA-256") {
		t.Fatalf("failed pull returned %d: %s", code, &stderr)
	}
	versions[defaultPresetVersion] = original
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

func TestManifestResolutionRequiresExactPins(t *testing.T) {
	f := newDatasetFixture(t)
	if _, err := f.manifest.resolve(datasetID{"examples/arcturus", "1.0.0"}); err == nil || !strings.Contains(err.Error(), "examples/arcturus@1.0.0") {
		t.Fatalf("unpublished version returned %v", err)
	}
	main := f.manifest["examples/arcturus"][defaultPresetVersion]
	main.Inputs["extra/parent"] = defaultPresetVersion
	f.manifest["extra/parent"] = map[string]artifact{defaultPresetVersion: {
		URL: fixtureDatasetURL + "/parent", Size: new(int64), SHA256: checksum(nil), Inputs: map[string]string{"extra/dependency": "v2"},
	}}
	if _, err := f.manifest.resolve(datasetID{"examples/arcturus", defaultPresetVersion}); err == nil || !strings.Contains(err.Error(), "extra/dependency@v2") {
		t.Fatalf("missing transitive pin returned %v", err)
	}
	f.manifest["extra/dependency"] = map[string]artifact{"v2": {URL: fixtureDatasetURL + "/dependency", Size: new(int64), SHA256: checksum(nil)}}
	resolution, err := f.manifest.resolve(datasetID{"examples/arcturus", defaultPresetVersion})
	if err != nil {
		t.Fatal(err)
	}
	preset, err := resolution.preset()
	if err != nil || len(preset.Extra) != 2 || preset.Extra[1].Version != "v2" {
		t.Fatalf("transitive resolution = %+v, error = %v", preset.Extra, err)
	}
}

func TestPresetRejectsBadManagedIndex(t *testing.T) {
	f := newDatasetFixture(t)
	index := f.files["grid.moo.index"]
	f.files["grid.moo.index"] = append([]byte(nil), index...)
	f.files["grid.moo.index"][0] ^= 1
	client := &http.Client{Transport: testTransport(f.serve)}
	dir := t.TempDir()
	out := filepath.Join(dir, "run")
	var stderr bytes.Buffer
	args := []string{"synth", "--preset", "arcturus", "--cache-dir", filepath.Join(dir, "cache"), "--out", out}
	if code := run(t.Context(), args, io.Discard, &stderr, client); code != 1 || !strings.Contains(stderr.String(), "header_index") || !strings.Contains(stderr.String(), "expected SHA-256") {
		t.Fatalf("managed index failure returned %d: %s", code, &stderr)
	}
	if f.rangeRequests != 1 || f.fullRequests["grid.moo"] != 0 {
		t.Fatalf("invalid index triggered a grid fallback: full=%v, ranges=%d", f.fullRequests, f.rangeRequests)
	}
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("failed synthesis published output: %v", err)
	}
}

func TestManifestRequiresArtifactSize(t *testing.T) {
	var entry artifact
	data := `{"url":"https://datasets.example.org/empty","sha256":"` + checksum(nil) + `"}`
	if err := json.Unmarshal([]byte(data), &entry); err != nil {
		t.Fatal(err)
	}
	if err := entry.normalize(); err == nil {
		t.Fatal("accepted a missing artifact size")
	}
}

func TestCacheDoesNotFollowEscapingDirectory(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "blobs")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	client := &http.Client{Transport: testTransport(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("data"))
	})}
	cache, err := openDatasetCache(dir, client, runReport{quiet: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.root.Close()
	a := resolvedArtifact{datasetID{"test/path", "v1"}, artifact{URL: fixtureDatasetURL, Size: new(int64(4)), SHA256: checksum([]byte("data"))}}
	if _, _, err := cache.ensure(t.Context(), a, false); err == nil {
		t.Fatal("cache accepted a directory symlink outside its root")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("cache touched the symlink target: %v (%v)", entries, err)
	}
}

func TestCacheDownloadFailuresAndRetry(t *testing.T) {
	data := []byte("intact")
	a := resolvedArtifact{datasetID{"test/artifact", "v1"}, artifact{URL: fixtureDatasetURL + "?signature=" + fixtureURLSecret, Size: new(int64(len(data))), SHA256: checksum(data)}}
	for _, tc := range []struct {
		name, body, want string
		status           int
		cancel           bool
	}{
		{"short", "few", "expected 6 bytes", 200, false},
		{"long", "too much", "size exceeds", 200, false},
		{"digest", "damagd", "expected SHA-256", 200, false},
		{"status", "", "HTTP status 502", 502, false},
		{"canceled", "intact", "context canceled", 200, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			body, status, cancelResponse := tc.body, tc.status, tc.cancel
			client := &http.Client{Transport: testTransport(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				io.WriteString(w, body)
				if cancelResponse {
					cancel()
				}
			})}
			cache, err := openDatasetCache(t.TempDir(), client, runReport{quiet: true}, true)
			if err != nil {
				t.Fatal(err)
			}
			defer cache.root.Close()
			_, _, err = cache.ensure(ctx, a, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), fixtureURLSecret) {
				t.Fatalf("download error = %v, expected %q without URL secret", err, tc.want)
			}
			entries, err := filepath.Glob(filepath.Join(cache.root.Name(), "blobs", "sha256", "*"))
			if err != nil || len(entries) != 0 {
				t.Fatalf("failed download left cache entries: %v (%v)", entries, err)
			}
			body, status, cancelResponse = string(data), 200, false
			file, _, err := cache.ensure(t.Context(), a, false)
			if err != nil {
				t.Fatal(err)
			}
			file.Close()
			if err := os.WriteFile(filepath.Join(cache.root.Name(), "blobs", "sha256", a.SHA256), []byte("broken"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, _, err := cache.ensure(t.Context(), a, true); !errors.Is(err, errArtifactIntegrity) {
				t.Fatalf("offline verification accepted corrupt bytes: %v", err)
			}
			file, _, err = cache.ensure(t.Context(), a, false)
			if err != nil {
				t.Fatalf("online retry did not repair corrupt cache: %v", err)
			}
			file.Close()
		})
	}
}

func TestConcurrentCachePublication(t *testing.T) {
	dir := t.TempDir()
	data := []byte("one immutable payload")
	a := resolvedArtifact{datasetID{"test/concurrent", "v1"}, artifact{URL: fixtureDatasetURL, Size: new(int64(len(data))), SHA256: checksum(data)}}
	entered, release := make(chan struct{}, 2), make(chan struct{})
	client := &http.Client{Transport: testTransport(func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
			w.Write(data)
		case <-r.Context().Done():
		}
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			cache, err := openDatasetCache(dir, client, runReport{quiet: true}, true)
			if err == nil {
				defer cache.root.Close()
				var file *os.File
				file, _, err = cache.ensure(ctx, a, false)
				if err == nil {
					err = file.Close()
				}
			}
			errs <- err
		}()
	}
	for range 2 {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("concurrent downloads did not begin")
		}
	}
	close(release)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(filepath.Join(dir, "blobs", "sha256"))
	if err != nil || len(entries) != 1 || entries[0].Name() != a.SHA256 {
		t.Fatalf("cache entries after concurrent publish: %v (%v)", entries, err)
	}
}

func TestDatasetVersionsAndSharedRemoval(t *testing.T) {
	f := newDatasetFixture(t)
	const grid = "marcs/grid/barbuy-pfant@v1.0.0"
	const catalog = "atomic/line-catalog/pfant"
	f.files["atoms-v2.dat"] = []byte("second catalog payload")
	secondCatalog := artifact{
		URL:  fixtureDatasetURL + "/atoms-v2.dat?signature=" + fixtureURLSecret,
		Size: new(int64(len(f.files["atoms-v2.dat"]))), SHA256: checksum(f.files["atoms-v2.dat"]),
	}
	f.manifest[catalog]["v2.0.0"] = secondCatalog
	client := &http.Client{Transport: testTransport(f.serve)}
	offline := &http.Client{Transport: testTransport(func(w http.ResponseWriter, r *http.Request) {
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
	if f.fullRequests["grid.moo"] != 1 || f.fullRequests["grid.moo.index"] != 1 || f.fullRequests["atoms.dat"] != 1 {
		t.Fatalf("shared artifacts were downloaded repeatedly: %v", f.fullRequests)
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
	if _, err := os.Stat(filepath.Join(cache, blobPath(checksum(f.files["atoms.dat"])))); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("removed unshared catalog still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cache, blobPath(checksum(f.files["main.dat"])))); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("unshared example settings still exist: %v", err)
	}
	cmd(offline, "remove", grid)
	for _, name := range []string{"grid.moo", "grid.moo.index"} {
		if _, err := os.Stat(filepath.Join(cache, blobPath(checksum(f.files[name])))); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("removed grid artifact %s still exists: %v", name, err)
		}
	}
}

func TestRemoteOnlyPresetUsesNoPersistentCache(t *testing.T) {
	f := newDatasetFixture(t)
	client := &http.Client{Transport: testTransport(f.serve)}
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
	if record.Inputs.DatasetStrategy != "remote-only" || record.Inputs.Mode != "remote" || f.rangeRequests < 2 ||
		f.fullRequests["grid.moo"] != 0 || f.fullRequests["grid.moo.index"] != 1 {
		t.Fatalf("unexpected remote access: source=%+v, full=%v, ranges=%d", record.Inputs, f.fullRequests, f.rangeRequests)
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

func TestCacheRemovalWaitsForSharedUsers(t *testing.T) {
	cache, err := openDatasetCache(t.TempDir(), nil, runReport{}, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.root.Close()
	reader, err := cache.lock(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	secondReader, err := cache.lock(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer secondReader.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if lock, err := cache.lock(ctx, true); !errors.Is(err, context.DeadlineExceeded) {
		if lock != nil {
			lock.Close()
		}
		t.Fatalf("removal acquired an active cache or returned unexpected error: %v", err)
	}
	if err := errors.Join(reader.Close(), secondReader.Close()); err != nil {
		t.Fatal(err)
	}
	exclusive, err := cache.lock(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	exclusive.Close()
}
