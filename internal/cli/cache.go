// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

var errArtifactIntegrity = errors.New("artifact integrity check failed")

type datasetCache struct {
	root     *os.Root
	client   *http.Client
	report   runReport
	progress func(datasetTransfer)
}

func openDatasetCache(dir string, client *http.Client, report runReport, create bool) (datasetCache, error) {
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return datasetCache{}, fmt.Errorf("locate user cache (or set --cache-dir): %w", err)
		}
		dir = filepath.Join(base, "synsp")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return datasetCache{}, err
	}
	if create {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return datasetCache{}, fmt.Errorf("create dataset cache: %w", err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		if !create && errors.Is(err, fs.ErrNotExist) {
			return datasetCache{}, fmt.Errorf("dataset cache is missing (run datasets pull to prepare it): %w", err)
		}
		return datasetCache{}, fmt.Errorf("open dataset cache: %w", err)
	}
	return datasetCache{root: root, client: client, report: report}, nil
}

func (a resolvedArtifact) public() resolvedArtifact {
	a.URL = publicURL(a.URL)
	if index := a.HeaderIndex; index != nil {
		publicIndex := *index
		publicIndex.URL = publicURL(index.URL)
		a.HeaderIndex = &publicIndex
	}
	return a
}

func (a resolvedArtifact) index() (resolvedArtifact, bool) {
	if a.HeaderIndex == nil {
		return resolvedArtifact{}, false
	}
	return resolvedArtifact{datasetID{a.Key + "#header_index", a.Version}, *a.HeaderIndex}, true
}

func (a resolvedArtifact) record() inputRecord {
	return inputRecord{
		URL: publicURL(a.URL), Dataset: a.Key, Version: a.Version, ExpectedSHA256: a.SHA256,
	}
}

func (c datasetCache) openRegular(name string) (*os.File, error) {
	info, err := c.root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("cache entry %q must be a regular file", name)
	}
	file, err := c.root.Open(name)
	if err != nil {
		return nil, err
	}
	current, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	if !current.Mode().IsRegular() {
		file.Close()
		return nil, fmt.Errorf("cache entry %q must be a regular file", name)
	}
	return file, nil
}

func blobPath(digest string) string {
	return filepath.Join("blobs", "sha256", digest)
}

func (c datasetCache) openVerified(ctx context.Context, a resolvedArtifact) (*os.File, inputRecord, error) {
	// Only canonical digest bytes may become a path component.
	raw, err := hex.DecodeString(a.SHA256)
	if err != nil || len(raw) != sha256.Size || a.SHA256 != hex.EncodeToString(raw) {
		return nil, inputRecord{}, fmt.Errorf("invalid cache digest for %s", a.datasetID)
	}
	name := blobPath(a.SHA256)
	file, err := c.openRegular(name)
	if err != nil {
		return nil, inputRecord{}, err
	}
	record := a.record()
	if err := c.copyWithProgress(ctx, a, "Verifying", io.Discard, file); err != nil {
		file.Close()
		return nil, inputRecord{}, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		return nil, inputRecord{}, err
	}
	record.Path = filepath.Join(c.root.Name(), name)
	record.SizeBytes, record.SHA256, record.ChecksumStatus = *a.Size, a.SHA256, "verified"
	return file, record, nil
}

func (c datasetCache) ensure(ctx context.Context, a resolvedArtifact, offline bool) (*os.File, inputRecord, error) {
	file, record, err := c.openVerified(ctx, a)
	if err == nil {
		return file, record, nil
	}
	if offline || (!errors.Is(err, fs.ErrNotExist) && !errors.Is(err, errArtifactIntegrity)) {
		return nil, inputRecord{}, fmt.Errorf("cached artifact %s: %w", a.datasetID, err)
	}
	c.report.statusf("Downloading %s", a.datasetID)
	body, _, err := a.download(ctx, c.client)
	if err != nil {
		return nil, inputRecord{}, err
	}
	defer body.Close()
	name := blobPath(a.SHA256)
	if err := c.publish(ctx, name, func(w io.Writer) error {
		return c.copyWithProgress(ctx, a, "Downloading", w, body)
	}); err != nil {
		return nil, inputRecord{}, fmt.Errorf("cache %s: %w", a.datasetID, err)
	}
	file, record, err = c.openVerified(ctx, a)
	if err != nil {
		return nil, inputRecord{}, fmt.Errorf("open verified artifact %s: %w", a.datasetID, err)
	}
	return file, record, nil
}

func (c datasetCache) copyWithProgress(ctx context.Context, a resolvedArtifact, phase string, dest io.Writer, src io.Reader) error {
	if c.progress == nil {
		return a.copyVerified(ctx, dest, src)
	}
	start := time.Now()
	update := datasetTransfer{ID: a.datasetID, Phase: phase, Total: *a.Size}
	reader := transferReader{Reader: src, notify: func(n int64) {
		update.Bytes, update.Elapsed = n, time.Since(start)
		c.progress(update)
	}}
	c.progress(update)
	err := a.copyVerified(ctx, dest, &reader)
	reader.notify(reader.bytes)
	return err
}

type transferReader struct {
	io.Reader
	notify func(int64)
	bytes  int64
	last   time.Time
}

func (r *transferReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	r.bytes += int64(n)
	if now := time.Now(); now.Sub(r.last) >= 100*time.Millisecond {
		r.last = now
		r.notify(r.bytes)
	}
	return n, err
}

func (a resolvedArtifact) download(ctx context.Context, client *http.Client) (io.ReadCloser, inputRecord, error) {
	// A complete MARCS grid can take much longer than a manifest or byte-range request.
	downloadClient := *client
	downloadClient.Timeout = 10 * time.Minute
	body, record, err := openHTTPInput(ctx, &downloadClient, a.URL)
	if err != nil {
		return nil, inputRecord{}, fmt.Errorf("download %s: %w", a.datasetID, err)
	}
	return body, record, nil
}

func (a resolvedArtifact) copyVerified(ctx context.Context, dest io.Writer, src io.Reader) error {
	digest := sha256.New()
	size := *a.Size
	n, err := io.Copy(io.MultiWriter(dest, digest), io.LimitReader(contextReader{ctx, src}, size+1))
	if err != nil {
		return err
	}
	if n != size {
		if n > size {
			return fmt.Errorf("%w: size exceeds expected %d bytes", errArtifactIntegrity, size)
		}
		return fmt.Errorf("%w: expected %d bytes, got %d", errArtifactIntegrity, size, n)
	}
	if actual := hex.EncodeToString(digest.Sum(nil)); actual != a.SHA256 {
		return fmt.Errorf("%w: expected SHA-256 %s, got %s", errArtifactIntegrity, a.SHA256, actual)
	}
	return ctx.Err()
}

// Writers stage independently. A reader observes the old file or an entire
// new file, and concurrent downloads of a digest publish identical bytes.
func (c datasetCache) publish(ctx context.Context, dest string, write func(io.Writer) error) error {
	dir := filepath.Dir(dest)
	if err := c.root.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	stage := filepath.Join(dir, ".synsp-"+rand.Text())
	file, err := c.root.OpenFile(stage, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer c.root.Remove(stage)
	if err := errors.Join(write(file), file.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.root.Rename(stage, dest)
}
