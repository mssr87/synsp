// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mssr87/gofant/pfantio"
)

const (
	gridIndexETag    = `"fixture-grid"`
	gridIndexTestURL = "https://grid.example.org"
)

func makeGridIndex(t *testing.T, grid []byte, etag string) []byte {
	t.Helper()
	var index bytes.Buffer
	if err := pfantio.WriteMOOHeaderIndex(&index, bytes.NewReader(grid), int64(len(grid)), etag); err != nil {
		t.Fatal(err)
	}
	return index.Bytes()
}

func serveIndexGrid(w http.ResponseWriter, r *http.Request, grid []byte) {
	w.Header().Set("ETag", gridIndexETag)
	http.ServeContent(w, r, "grid.moo", time.Time{}, bytes.NewReader(grid))
}

func TestSynthesisWithGridIndex(t *testing.T) {
	const models = 12
	dir := t.TempDir()
	files := testInputs(t, 0)
	grid := bytes.Repeat(files["grid.moo"], models)
	files["grid.moo"] = grid
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	index := makeGridIndex(t, grid, gridIndexETag)
	var gridRequests, indexRequests atomic.Int64
	mux := http.NewServeMux()
	mux.HandleFunc("/grid.moo", func(w http.ResponseWriter, r *http.Request) {
		gridRequests.Add(1)
		serveIndexGrid(w, r, grid)
	})
	mux.HandleFunc("/headers", func(w http.ResponseWriter, _ *http.Request) {
		indexRequests.Add(1)
		w.Write(index)
	})
	client := &http.Client{Transport: testTransport(mux.ServeHTTP)}
	indexPath := filepath.Join(dir, "headers")
	if err := os.WriteFile(indexPath, index, 0o600); err != nil {
		t.Fatal(err)
	}

	var localSpectrum []byte
	var unindexedRequests int64
	for _, mode := range []struct {
		name              string
		grid, index       string
		wantIndexRequests int64
	}{
		{name: "local"},
		{name: "direct", grid: gridIndexTestURL + "/grid.moo"},
		{name: "HTTP index", grid: gridIndexTestURL + "/grid.moo", index: gridIndexTestURL + "/headers", wantIndexRequests: 1},
		{name: "local index", grid: gridIndexTestURL + "/grid.moo", index: indexPath},
	} {
		t.Run(mode.name, func(t *testing.T) {
			gridRequests.Store(0)
			indexRequests.Store(0)
			out := filepath.Join(t.TempDir(), "run")
			args := []string{"synth", "-i", dir, "-o", out}
			if mode.grid != "" {
				args = append(args, "--grid", mode.grid)
			}
			if mode.index != "" {
				args = append(args, "--grid-index", mode.index)
			}
			result := checkRun(t, client, args, out, "raw")
			spectrum, err := os.ReadFile(filepath.Join(out, "spectrum.csv"))
			if err != nil {
				t.Fatal(err)
			}
			if mode.grid == "" {
				localSpectrum = spectrum
			} else if !bytes.Equal(spectrum, localSpectrum) {
				t.Fatal("remote spectrum differs from local spectrum")
			}
			if got := indexRequests.Load(); got != mode.wantIndexRequests {
				t.Fatalf("index requests = %d, want %d", got, mode.wantIndexRequests)
			}
			provenance, hasIndex := result.Inputs.Files["grid.moo.index"]
			if mode.index == "" {
				if hasIndex {
					t.Fatalf("unexpected index provenance: %+v", provenance)
				}
				if mode.grid != "" {
					unindexedRequests = gridRequests.Load()
				}
				return
			}
			if removed := unindexedRequests - gridRequests.Load(); removed != models {
				t.Fatalf("index eliminated %d grid requests, want %d", removed, models)
			}
			gridRecord := result.Inputs.Files["grid.moo"]
			if gridRecord.ETag != gridIndexETag || gridRecord.SizeBytes != int64(len(grid)) || gridRecord.URL != mode.grid || gridRecord.SHA256 != "" || gridRecord.VerifiedSHA256 != "" {
				t.Fatalf("unexpected grid provenance: %+v", gridRecord)
			}
			if !hasIndex || provenance.Path+provenance.URL != mode.index || provenance.SHA256 != checksum(index) ||
				provenance.SizeBytes != int64(len(index)) || !provenance.Override || provenance.ExpectedSHA256 != "" || provenance.VerifiedSHA256 != "" {
				t.Fatalf("unexpected index provenance: %+v", provenance)
			}
		})
	}
}

func TestSynthesisRejectsBadGridIndex(t *testing.T) {
	grid := testGrid(t)
	index := makeGridIndex(t, grid, gridIndexETag)
	for _, tc := range []struct {
		name  string
		index []byte
		want  string
	}{
		{"etag", makeGridIndex(t, grid, `"other-version"`), "source version differs"},
		{"size", makeGridIndex(t, bytes.Repeat(grid, 2), gridIndexETag), "records source size"},
		{"corrupt", append([]byte("broken"), index...), "unsupported .moo header index format"},
		{"truncated", index[:len(index)-1], "unexpected EOF"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("/grid.moo", func(w http.ResponseWriter, r *http.Request) { serveIndexGrid(w, r, grid) })
			mux.HandleFunc("/index", func(w http.ResponseWriter, _ *http.Request) { w.Write(tc.index) })
			client := &http.Client{Transport: testTransport(mux.ServeHTTP)}
			dir := t.TempDir()
			out := filepath.Join(dir, "run")
			var stderr bytes.Buffer
			args := []string{"synth", "-i", dir, "-o", out, "-g", gridIndexTestURL + "/grid.moo", "--grid-index", gridIndexTestURL + "/index"}
			if code := run(t.Context(), args, io.Discard, &stderr, client); code != 1 ||
				!strings.Contains(stderr.String(), "grid header index") || !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("synthesis returned %d, stderr %q", code, stderr.String())
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatalf("failed run left an output path: %v", err)
			}
		})
	}
}

func TestGridIndexFlagRequiresRemoteGrid(t *testing.T) {
	dir := t.TempDir()
	var stderr bytes.Buffer
	args := []string{"synth", "-i", dir, "-o", filepath.Join(dir, "run"), "--grid-index", "headers"}
	if code := Run(t.Context(), args, io.Discard, &stderr); code != 1 || !strings.Contains(stderr.String(), "--grid-index requires a direct HTTP(S) --grid URL") {
		t.Fatalf("synthesis returned %d, stderr %q", code, stderr.String())
	}
}

func TestSynthesisCancelsGridIndexDownload(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	grid := testGrid(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/grid.moo", func(w http.ResponseWriter, r *http.Request) { serveIndexGrid(w, r, grid) })
	mux.HandleFunc("/index", func(_ http.ResponseWriter, _ *http.Request) { cancel() })
	client := &http.Client{Transport: testTransport(mux.ServeHTTP)}
	dir := t.TempDir()
	out := filepath.Join(dir, "run")
	var stderr bytes.Buffer
	args := []string{"synth", "-i", dir, "-o", out, "-g", gridIndexTestURL + "/grid.moo", "--grid-index", gridIndexTestURL + "/index"}
	if code := run(ctx, args, io.Discard, &stderr, client); code != 130 || !strings.Contains(stderr.String(), "context canceled") {
		t.Fatalf("synthesis returned %d, stderr %q", code, stderr.String())
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("canceled run left an output path: %v", err)
	}
}

func TestManifestGridIndexIdentity(t *testing.T) {
	grid := testGrid(t)
	index := makeGridIndex(t, grid, gridIndexETag)
	mux := http.NewServeMux()
	mux.HandleFunc("/grid.moo", func(w http.ResponseWriter, r *http.Request) { serveIndexGrid(w, r, grid) })
	mux.HandleFunc("/index", func(w http.ResponseWriter, _ *http.Request) { w.Write(index) })
	client := &http.Client{Transport: testTransport(mux.ServeHTTP)}
	for _, tc := range []struct {
		name      string
		identity  indexIdentity
		wantError string
	}{
		{"match", indexIdentity{int64(len(index)), checksum(index)}, ""},
		{"size mismatch", indexIdentity{int64(len(index)) + 1, checksum(index)}, "index size differs"},
		{"digest mismatch", indexIdentity{int64(len(index)), checksum(grid)}, "index SHA-256 differs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := make(map[string]inputRecord)
			source := gridIndexSource{location: gridIndexTestURL + "/index", expected: &tc.identity}
			_, err := openHTTPGrid(t.Context(), client, gridIndexTestURL+"/grid.moo", source, files)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("error = %v, want %q", err, tc.wantError)
				}
				return
			}
			if record := files["grid.moo.index"]; err != nil || record.ExpectedSHA256 != checksum(index) || record.SHA256 != record.ExpectedSHA256 || record.Override {
				t.Fatalf("verified index provenance = %+v, error = %v", record, err)
			}
		})
	}
}
