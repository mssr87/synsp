// SPDX-License-Identifier: GPL-3.0-or-later

package datasets_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/testfixture"
)

type datasetTestRoundTripper func(*http.Request) (*http.Response, error)

func (transport datasetTestRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestDatasetManagerCancelsStreamingPull(t *testing.T) {
	f := testfixture.NewDatasets(t)
	client := &http.Client{Transport: datasetTestRoundTripper(func(request *http.Request) (*http.Response, error) {
		if request.URL.String() == datasets.ManifestURL {
			return testfixture.Transport(f.Serve).RoundTrip(request)
		}
		reader, writer := io.Pipe()
		go func() {
			if _, err := writer.Write(f.Files["atoms.dat"][:1]); err != nil {
				writer.CloseWithError(err)
				return
			}
			<-request.Context().Done()
			writer.CloseWithError(request.Context().Err())
		}()
		return &http.Response{StatusCode: http.StatusOK, Body: reader, Request: request}, nil
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	manager := datasets.Manager{Client: client, CacheDir: dir}
	selector := datasets.ID{Key: "atomic/line-catalog/pfant", Version: "v1.0.0"}
	var transferred bool
	_, err := manager.Perform(ctx, selector, datasets.Pull, func(update datasets.Transfer) {
		if update.Phase == "Downloading" && update.Bytes > 0 {
			transferred = true
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) || !transferred {
		t.Fatalf("expected cancellation after transfer progress, got %v (progress: %v)", err, transferred)
	}
	files, err := os.ReadDir(filepath.Join(dir, "blobs", "sha256"))
	if err != nil || len(files) != 0 {
		t.Fatalf("canceled transfer left files: %v (%v)", files, err)
	}
	if files, err := os.ReadDir(filepath.Join(dir, "resolutions")); err != nil && !errors.Is(err, fs.ErrNotExist) || len(files) != 0 {
		t.Fatalf("canceled transfer published a resolution: %v (%v)", files, err)
	}
}

func TestDatasetCatalogFallsBackOffline(t *testing.T) {
	f := testfixture.NewDatasets(t)
	dir := t.TempDir()
	manager := datasets.Manager{Client: &http.Client{Transport: testfixture.Transport(f.Serve)}, CacheDir: dir}
	const key = "atomic/line-catalog/pfant"
	online, err := manager.Browse(t.Context(), datasets.Catalog{}, true)
	if err != nil || !online.Online || len(online.Items) == 0 {
		t.Fatalf("online catalog: %v (%v)", online.Online, err)
	}
	if _, err := manager.Perform(t.Context(), datasets.ID{Key: key, Version: "v1.0.0"}, datasets.Pull, nil); err != nil {
		t.Fatal(err)
	}
	manager.Client = &http.Client{Transport: testfixture.Transport(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "fixture offline", http.StatusServiceUnavailable)
	})}
	offline, err := manager.Browse(t.Context(), datasets.Catalog{}, true)
	if err != nil || offline.Online || offline.Notice == "" || offline.CacheBytes < int64(len(f.Files["atoms.dat"])) {
		t.Fatalf("offline catalog: %+v (%v)", offline, err)
	}
	got := make(map[string]datasets.Availability)
	for _, row := range offline.Items {
		got[row.Key] = row.Status
	}
	if got[key] != datasets.Cached || got["examples/arcturus"] != datasets.Partial || got["marcs/grid/barbuy-pfant"] != datasets.Unavailable {
		t.Fatalf("offline availability: %v", got)
	}
	// A legacy cache with only saved resolutions is also browsable.
	if err := os.Remove(filepath.Join(dir, "manifest.json")); err != nil {
		t.Fatal(err)
	}
	offline, err = manager.Browse(t.Context(), datasets.Catalog{}, true)
	if err != nil || len(offline.Items) != 1 || offline.Items[0].Key != key || !offline.Items[0].Tracked {
		t.Fatalf("resolution-only catalog: %+v (%v)", offline, err)
	}
}
