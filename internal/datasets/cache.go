// SPDX-License-Identifier: GPL-3.0-or-later

package datasets

import (
	"bytes"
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

	"github.com/mssr87/synsp/internal/inputio"
)

var ErrIntegrity = errors.New("artifact integrity check failed")

type Cache struct {
	root   *os.Root
	client *http.Client
}

func OpenCache(dir string, client *http.Client, create bool) (Cache, error) {
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return Cache{}, fmt.Errorf("locate user cache (or set --cache-dir): %w", err)
		}
		dir = filepath.Join(base, "synsp")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return Cache{}, err
	}
	if create {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return Cache{}, fmt.Errorf("create dataset cache: %w", err)
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		if !create && errors.Is(err, fs.ErrNotExist) {
			return Cache{}, fmt.Errorf("dataset cache is missing (run datasets pull to prepare it): %w", err)
		}
		return Cache{}, fmt.Errorf("open dataset cache: %w", err)
	}
	return Cache{root: root, client: client}, nil
}

func (a ResolvedArtifact) public() ResolvedArtifact {
	a.URL = inputio.PublicURL(a.URL)
	if index := a.HeaderIndex; index != nil {
		publicIndex := *index
		publicIndex.URL = inputio.PublicURL(index.URL)
		a.HeaderIndex = &publicIndex
	}
	return a
}

func (a ResolvedArtifact) Index() (ResolvedArtifact, bool) {
	if a.HeaderIndex == nil {
		return ResolvedArtifact{}, false
	}
	return ResolvedArtifact{ID{a.Key + "#header_index", a.Version}, *a.HeaderIndex}, true
}

func (c Cache) Available() bool { return c.root != nil }
func (c Cache) Close() error    { return c.root.Close() }
func (c Cache) Dir() string     { return c.root.Name() }

func (c Cache) openRegular(name string) (*os.File, error) {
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

func (c Cache) OpenVerified(ctx context.Context, a ResolvedArtifact) (*os.File, error) {
	return c.openVerified(ctx, a, nil)
}

func (c Cache) openVerified(ctx context.Context, a ResolvedArtifact, progress func(Transfer)) (*os.File, error) {
	// Only canonical digest bytes may become a path component.
	raw, err := hex.DecodeString(a.SHA256)
	if err != nil || len(raw) != sha256.Size || a.SHA256 != hex.EncodeToString(raw) {
		return nil, fmt.Errorf("invalid cache digest for %s", a.ID)
	}
	name := blobPath(a.SHA256)
	file, err := c.openRegular(name)
	if err != nil {
		return nil, err
	}
	if err := copyWithProgress(ctx, a, "Verifying", io.Discard, file, progress); err != nil {
		file.Close()
		return nil, err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		file.Close()
		return nil, err
	}
	return file, nil
}

func (c Cache) Ensure(ctx context.Context, a ResolvedArtifact, offline bool, progress func(Transfer)) (*os.File, error) {
	file, err := c.openVerified(ctx, a, progress)
	if err == nil {
		return file, nil
	}
	if offline || (!errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrIntegrity)) {
		return nil, fmt.Errorf("cached artifact %s: %w", a.ID, err)
	}
	if progress != nil {
		progress(Transfer{ID: a.ID, Phase: "Downloading", Total: *a.Size, Started: true})
	}
	body, _, err := a.download(ctx, c.client)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	name := blobPath(a.SHA256)
	if err := c.publish(ctx, name, func(w io.Writer) error {
		return copyWithProgress(ctx, a, "Downloading", w, body, progress)
	}); err != nil {
		return nil, fmt.Errorf("cache %s: %w", a.ID, err)
	}
	file, err = c.openVerified(ctx, a, progress)
	if err != nil {
		return nil, fmt.Errorf("open verified artifact %s: %w", a.ID, err)
	}
	return file, nil
}

func copyWithProgress(ctx context.Context, a ResolvedArtifact, phase string, dest io.Writer, src io.Reader, progress func(Transfer)) error {
	if progress == nil {
		return a.copyVerified(ctx, dest, src)
	}
	start := time.Now()
	update := Transfer{ID: a.ID, Phase: phase, Total: *a.Size}
	reader := transferReader{Reader: src, notify: func(n int64) {
		update.Bytes, update.Elapsed = n, time.Since(start)
		progress(update)
	}}
	progress(update)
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

func (a ResolvedArtifact) download(ctx context.Context, client *http.Client) (io.ReadCloser, inputio.HTTPSource, error) {
	// A complete MARCS grid can take much longer than a manifest or byte-range request.
	downloadClient := *client
	downloadClient.Timeout = 10 * time.Minute
	body, record, err := inputio.OpenHTTP(ctx, &downloadClient, a.URL)
	if err != nil {
		return nil, inputio.HTTPSource{}, fmt.Errorf("download %s: %w", a.ID, err)
	}
	return body, record, nil
}

// OpenRemote loads and verifies a complete artifact without modifying the cache.
func (a ResolvedArtifact) OpenRemote(ctx context.Context, client *http.Client) (io.ReadCloser, inputio.HTTPSource, error) {
	body, source, err := a.download(ctx, client)
	if err != nil {
		return nil, inputio.HTTPSource{}, err
	}
	defer body.Close()
	var data bytes.Buffer
	if err := a.copyVerified(ctx, &data, body); err != nil {
		return nil, inputio.HTTPSource{}, fmt.Errorf("verify %s: %w", a.ID, err)
	}
	return io.NopCloser(&data), source, nil
}

func (a ResolvedArtifact) copyVerified(ctx context.Context, dest io.Writer, src io.Reader) error {
	digest := sha256.New()
	size := *a.Size
	n, err := io.Copy(io.MultiWriter(dest, digest), io.LimitReader(inputio.ContextReader{Context: ctx, Reader: src}, size+1))
	if err != nil {
		return err
	}
	if n != size {
		if n > size {
			return fmt.Errorf("%w: size exceeds expected %d bytes", ErrIntegrity, size)
		}
		return fmt.Errorf("%w: expected %d bytes, got %d", ErrIntegrity, size, n)
	}
	if actual := hex.EncodeToString(digest.Sum(nil)); actual != a.SHA256 {
		return fmt.Errorf("%w: expected SHA-256 %s, got %s", ErrIntegrity, a.SHA256, actual)
	}
	return ctx.Err()
}

// Writers stage independently. A reader observes the old file or an entire
// new file, and concurrent downloads of a digest publish identical bytes.
func (c Cache) publish(ctx context.Context, dest string, write func(io.Writer) error) error {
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
