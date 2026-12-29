// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/mssr87/gofant/pfantio"

	"github.com/mssr87/synsp/internal/inputio"
)

func openInputs(ctx context.Context, client *http.Client, req Request, report Progress) (runSource, error) {
	var inputDir string
	var root *os.Root
	var err error
	if req.InputDir != "" {
		inputDir, err = filepath.Abs(req.InputDir)
		if err != nil {
			return runSource{}, err
		}
		root, err = os.OpenRoot(inputDir)
		if err != nil {
			return runSource{}, fmt.Errorf("open PFANT input directory: %w", err)
		}
	}
	files := make(map[string]InputRecord)
	source, err := openSelectedGrid(ctx, client, root, req, report, files)
	if err != nil {
		if root != nil {
			err = errors.Join(err, root.Close())
		}
		return runSource{}, err
	}
	if root != nil {
		closeGrid := source.close
		source.close = func() error {
			if closeGrid == nil {
				return root.Close()
			}
			return errors.Join(closeGrid(), root.Close())
		}
	}
	source.record = SourceRecord{InputDir: inputDir, Files: files}
	source.open = pfantOpener(ctx, client, root, req, report, files, nil)
	return source, nil
}

func openSelectedGrid(ctx context.Context, client *http.Client, root *os.Root, req Request, report Progress, files map[string]InputRecord) (runSource, error) {
	var source runSource
	var err error
	address := req.Overrides["grid.moo"]
	started := time.Now()
	if inputio.IsHTTP(address) {
		report.detailf("Preparing remote atmosphere grid (grid.moo)")
		source.grid, err = openHTTPGrid(ctx, client, address, req.GridIndex, files)
	} else {
		report.detailf("Reading local atmosphere grid (grid.moo)")
		var record InputRecord
		source, record, err = openLocalGrid(ctx, root, address)
		record.Override = address != ""
		files["grid.moo"] = record
	}
	if err == nil {
		report.detailf("Prepared grid.moo in %s", time.Since(started).Round(time.Millisecond))
	}
	return source, err
}

// Reuse explicit file and molecular-list handling for both input workflows.
func pfantOpener(ctx context.Context, client *http.Client, root *os.Root, req Request, report Progress, files map[string]InputRecord, pinned func(string) (io.ReadCloser, error)) func(string) (io.ReadCloser, error) {
	var list *moleculeListReader
	remoteListKeys := make(map[string]string)
	return func(name string) (io.ReadCloser, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key := name
		label := name
		override := req.Overrides[name]
		started := time.Now()
		var data []byte
		var record InputRecord
		var err error
		// GoFANT opens referenced catalogs before closing the list reader.
		listEntry := list != nil && !list.closed
		if listEntry {
			if root == nil {
				key = "mollist.dat:" + name
			}
			override = ""
			if root == nil && files["mollist.dat"].URL != "" {
				label = inputio.PublicURL(name)
				key = remoteListKeys[name]
				if key == "" {
					base := "mollist.dat:" + label
					key = base
					for suffix := 2; files[key].URL != ""; suffix++ {
						key = fmt.Sprintf("%s#%d", base, suffix)
					}
					remoteListKeys[name] = key
				}
				report.detailf("Downloading molecular catalog %q", label)
			}
			data, record, err = readListEntry(ctx, client, root, files["mollist.dat"], name)
		} else {
			if name == "mollist.dat" && req.Overrides["molecules.dat"] != "" {
				return nil, fs.ErrNotExist
			}
			if override == "" && pinned != nil {
				return pinned(name)
			}
			if inputio.IsHTTP(override) {
				report.detailf("Downloading %s", name)
			}
			data, record, err = readInput(ctx, client, root, name, override)
		}
		if err != nil {
			if override != "" && errors.Is(err, fs.ErrNotExist) {
				// The SDK uses ErrNotExist to fall back for optional inputs.
				return nil, fmt.Errorf("explicit input %q was not found: %v", override, err)
			}
			return nil, err
		}
		record.SizeBytes = int64(len(data))
		record.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
		record.Override = override != ""
		if previous, ok := files[key]; ok && previous != record {
			return nil, fmt.Errorf("PFANT input %q changed during loading", label)
		}
		files[key] = record
		report.detailf("Read %q (%d bytes) in %s", label, record.SizeBytes, time.Since(started).Round(time.Millisecond))
		reader := bytes.NewReader(data)
		if name == "mollist.dat" && !listEntry {
			list = &moleculeListReader{Reader: reader}
			return list, nil
		}
		return io.NopCloser(reader), nil
	}
}

type moleculeListReader struct {
	*bytes.Reader
	closed bool
}

func (r *moleculeListReader) Close() error {
	r.closed = true
	return nil
}

func readListEntry(ctx context.Context, client *http.Client, root *os.Root, list InputRecord, name string) ([]byte, InputRecord, error) {
	if root != nil {
		return readInput(ctx, client, root, name, "")
	}
	if list.URL != "" {
		return readHTTPListEntry(ctx, client, list, name)
	}
	dir, err := os.OpenRoot(filepath.Dir(list.Path))
	if err != nil {
		return nil, InputRecord{}, err
	}
	defer dir.Close()
	return readInput(ctx, client, dir, name, "")
}

func readInput(ctx context.Context, client *http.Client, root *os.Root, name, override string) ([]byte, InputRecord, error) {
	if inputio.IsHTTP(override) {
		return readHTTPInput(ctx, client, override)
	}
	file, path, err := openLocalInput(root, name, override)
	if err != nil {
		return nil, InputRecord{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, InputRecord{}, err
	}
	if !info.Mode().IsRegular() {
		return nil, InputRecord{}, fmt.Errorf("PFANT input %q must be a regular file", path)
	}
	data, err := io.ReadAll(inputio.ContextReader{Context: ctx, Reader: file})
	return data, InputRecord{Path: path}, err
}

// Open defaults within the PFANT directory and explicit paths from the shell's working directory.
func openLocalInput(root *os.Root, name, override string) (*os.File, string, error) {
	if override == "" {
		if root == nil {
			return nil, "", fs.ErrNotExist
		}
		file, err := root.Open(name)
		return file, filepath.Join(root.Name(), name), err
	}
	path, err := filepath.Abs(override)
	if err != nil {
		return nil, "", err
	}
	file, err := os.Open(path)
	return file, path, err
}

func openLocalGrid(ctx context.Context, root *os.Root, override string) (runSource, InputRecord, error) {
	file, gridPath, err := openLocalInput(root, "grid.moo", override)
	if err != nil {
		return runSource{}, InputRecord{}, fmt.Errorf("open MARCS grid: %w", err)
	}
	opened := false
	defer func() {
		if !opened {
			file.Close()
		}
	}()
	info, err := file.Stat()
	if err != nil {
		return runSource{}, InputRecord{}, err
	}
	if !info.Mode().IsRegular() {
		return runSource{}, InputRecord{}, fmt.Errorf("MARCS grid %q must be a regular file", gridPath)
	}
	source, err := prepareLocalGrid(file, info, gridPath)
	if err != nil {
		return runSource{}, InputRecord{}, err
	}
	digest := sha256.New()
	n, err := io.Copy(digest, inputio.ContextReader{Context: ctx, Reader: io.NewSectionReader(file, 0, info.Size())})
	if err != nil {
		return runSource{}, InputRecord{}, fmt.Errorf("hash MARCS grid: %w", err)
	}
	if n != info.Size() {
		return runSource{}, InputRecord{}, fmt.Errorf("MARCS grid %q changed while reading", gridPath)
	}
	record := InputRecord{Path: gridPath, SizeBytes: n, SHA256: fmt.Sprintf("%x", digest.Sum(nil))}
	opened = true
	return source, record, nil
}

func prepareLocalGrid(file *os.File, info fs.FileInfo, path string) (runSource, error) {
	grid, err := pfantio.ReadMOOGrid(file, info.Size())
	if err != nil {
		return runSource{}, fmt.Errorf("read MARCS grid: %w", err)
	}
	return runSource{
		grid: grid, close: file.Close,
		check: func() error {
			current, err := file.Stat()
			if err != nil {
				return err
			}
			if current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
				return fmt.Errorf("MARCS grid %q changed during synthesis", path)
			}
			return nil
		},
	}, nil
}
