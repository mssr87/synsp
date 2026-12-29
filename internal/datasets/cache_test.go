// SPDX-License-Identifier: GPL-3.0-or-later

package datasets_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/testfixture"
)

func TestCacheDoesNotFollowEscapingDirectory(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, "blobs")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	client := &http.Client{Transport: testfixture.Transport(func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte("data"))
	})}
	cache, err := datasets.OpenCache(dir, client, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	a := datasets.ResolvedArtifact{ID: datasets.ID{Key: "test/path", Version: "v1"}, Artifact: datasets.Artifact{URL: testfixture.DatasetURL, Size: new(int64(4)), SHA256: testfixture.Checksum([]byte("data"))}}
	if _, err := cache.Ensure(t.Context(), a, false, nil); err == nil {
		t.Fatal("cache accepted a directory symlink outside its root")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("cache touched the symlink target: %v (%v)", entries, err)
	}
}

func TestCacheDownloadFailuresAndRetry(t *testing.T) {
	data := []byte("intact")
	a := datasets.ResolvedArtifact{ID: datasets.ID{Key: "test/artifact", Version: "v1"}, Artifact: datasets.Artifact{URL: testfixture.DatasetURL + "?signature=" + testfixture.URLSecret, Size: new(int64(len(data))), SHA256: testfixture.Checksum(data)}}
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
			client := &http.Client{Transport: testfixture.Transport(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				io.WriteString(w, body)
				if cancelResponse {
					cancel()
				}
			})}
			cache, err := datasets.OpenCache(t.TempDir(), client, true)
			if err != nil {
				t.Fatal(err)
			}
			defer cache.Close()
			_, err = cache.Ensure(ctx, a, false, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), testfixture.URLSecret) {
				t.Fatalf("download error = %v, expected %q without URL secret", err, tc.want)
			}
			entries, err := filepath.Glob(filepath.Join(cache.Dir(), "blobs", "sha256", "*"))
			if err != nil || len(entries) != 0 {
				t.Fatalf("failed download left cache entries: %v (%v)", entries, err)
			}
			body, status, cancelResponse = string(data), 200, false
			file, err := cache.Ensure(t.Context(), a, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			file.Close()
			if err := os.WriteFile(filepath.Join(cache.Dir(), "blobs", "sha256", a.SHA256), []byte("broken"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := cache.Ensure(t.Context(), a, true, nil); !errors.Is(err, datasets.ErrIntegrity) {
				t.Fatalf("offline verification accepted corrupt bytes: %v", err)
			}
			file, err = cache.Ensure(t.Context(), a, false, nil)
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
	a := datasets.ResolvedArtifact{ID: datasets.ID{Key: "test/concurrent", Version: "v1"}, Artifact: datasets.Artifact{URL: testfixture.DatasetURL, Size: new(int64(len(data))), SHA256: testfixture.Checksum(data)}}
	entered, release := make(chan struct{}, 2), make(chan struct{})
	client := &http.Client{Transport: testfixture.Transport(func(w http.ResponseWriter, r *http.Request) {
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
			cache, err := datasets.OpenCache(dir, client, true)
			if err == nil {
				defer cache.Close()
				var file *os.File
				file, err = cache.Ensure(ctx, a, false, nil)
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

func TestCacheRemovalWaitsForSharedUsers(t *testing.T) {
	cache, err := datasets.OpenCache(t.TempDir(), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	defer cache.Close()
	reader, err := cache.Lock(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	secondReader, err := cache.Lock(t.Context(), false)
	if err != nil {
		t.Fatal(err)
	}
	defer secondReader.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if lock, err := cache.Lock(ctx, true); !errors.Is(err, context.DeadlineExceeded) {
		if lock != nil {
			lock.Close()
		}
		t.Fatalf("removal acquired an active cache or returned unexpected error: %v", err)
	}
	if err := errors.Join(reader.Close(), secondReader.Close()); err != nil {
		t.Fatal(err)
	}
	exclusive, err := cache.Lock(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	exclusive.Close()
}
