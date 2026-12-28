// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/mssr87/gofant/httpio"
	"github.com/mssr87/gofant/pfantio"
)

func isHTTP(address string) bool {
	scheme, _, ok := strings.Cut(address, "://")
	return ok && (strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https"))
}

type gridIndexSource struct {
	location string
	expected *indexIdentity // From a manifest declaration when using a managed grid.
}

type indexIdentity struct {
	size   int64
	sha256 string
}

func openHTTPGrid(ctx context.Context, client *http.Client, address string, index gridIndexSource, files map[string]inputRecord) (*pfantio.MOOGrid, error) {
	ranges, err := httpio.OpenRange(ctx, client, address)
	if err != nil {
		return nil, fmt.Errorf("open remote MARCS grid (requires HTTP byte ranges and a strong ETag): %w", err)
	}
	files["grid.moo"] = inputRecord{URL: address, SizeBytes: ranges.Size(), ETag: ranges.ETag(), Override: true}
	if index.location != "" || index.expected != nil {
		grid, indexRecord, err := readIndexedGrid(ctx, client, ranges, index)
		if err != nil {
			return nil, fmt.Errorf("remote MARCS grid header index: %w", err)
		}
		files["grid.moo.index"] = indexRecord
		return grid, nil
	}
	grid, err := pfantio.ReadMOOGrid(ranges, ranges.Size())
	if err != nil {
		return nil, fmt.Errorf("read remote MARCS grid: %w", err)
	}
	return grid, nil
}

func readIndexedGrid(ctx context.Context, client *http.Client, ranges *httpio.RangeReader, source gridIndexSource) (*pfantio.MOOGrid, inputRecord, error) {
	address, expected := source.location, source.expected
	if expected != nil {
		digest, err := hex.DecodeString(expected.sha256)
		if !isHTTP(address) || expected.size <= 0 || expected.size >= ranges.Size() || err != nil || len(digest) != sha256.Size {
			return nil, inputRecord{}, fmt.Errorf("invalid manifest header index URL, size, or SHA-256")
		}
	}
	var body io.ReadCloser
	var record inputRecord
	if isHTTP(address) {
		var err error
		body, record, err = openHTTPInput(ctx, client, address)
		if err != nil {
			return nil, record, err
		}
		defer body.Close()
	} else {
		file, path, err := openLocalInput(nil, "", address)
		if err != nil {
			return nil, record, err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return nil, record, err
		}
		if !info.Mode().IsRegular() {
			return nil, record, fmt.Errorf("%q must be a regular file", path)
		}
		body, record.Path = file, path
	}
	record.Override = expected == nil
	var index io.Reader = contextReader{ctx, body}
	var counter byteCounter
	digest := sha256.New()
	if expected != nil {
		data, err := io.ReadAll(io.LimitReader(index, expected.size+1))
		if err != nil {
			return nil, record, err
		}
		record.SizeBytes = int64(len(data))
		if record.SizeBytes != expected.size {
			return nil, record, fmt.Errorf("index size differs from manifest size %d", expected.size)
		}
		record.SHA256 = fmt.Sprintf("%x", sha256.Sum256(data))
		record.ExpectedSHA256 = expected.sha256
		if !strings.EqualFold(record.SHA256, record.ExpectedSHA256) {
			return nil, record, fmt.Errorf("index SHA-256 differs from manifest (got %s, expected %s)", record.SHA256, record.ExpectedSHA256)
		}
		index = contextReader{ctx, bytes.NewReader(data)}
	} else {
		index = io.TeeReader(index, io.MultiWriter(digest, &counter))
	}
	grid, err := pfantio.ReadMOOGridWithIndex(ranges, ranges.Size(), ranges.ETag(), index)
	if err != nil {
		return nil, record, err
	}
	if expected == nil {
		record.SHA256 = fmt.Sprintf("%x", digest.Sum(nil))
		record.SizeBytes = int64(counter)
	}
	return grid, record, ctx.Err()
}

type byteCounter int64

func (n *byteCounter) Write(p []byte) (int, error) {
	*n += byteCounter(len(p))
	return len(p), nil
}

func openHTTPInput(ctx context.Context, client *http.Client, address string) (io.ReadCloser, inputRecord, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, inputRecord{}, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, inputRecord{}, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, inputRecord{}, fmt.Errorf("GET %s: %s", address, response.Status)
	}
	record := inputRecord{URL: address, ETag: response.Header.Get("ETag")}
	if response.Request != nil && response.Request.URL.String() != address {
		record.ResolvedURL = response.Request.URL.String()
	}
	return response.Body, record, nil
}

func readHTTPInput(ctx context.Context, client *http.Client, address string) ([]byte, inputRecord, error) {
	body, record, err := openHTTPInput(ctx, client, address)
	if err != nil {
		return nil, record, err
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	return data, record, err
}

func readHTTPListEntry(ctx context.Context, client *http.Client, list inputRecord, name string) ([]byte, inputRecord, error) {
	address := list.URL
	if list.ResolvedURL != "" {
		address = list.ResolvedURL
	}
	base, err := url.Parse(address)
	if err != nil {
		return nil, inputRecord{}, err
	}
	ref, err := url.Parse(name)
	if err != nil || ref.IsAbs() || ref.Host != "" || ref.Path == "" || strings.HasPrefix(ref.Path, "/") {
		return nil, inputRecord{}, fmt.Errorf("expected a relative molecular catalog path, got %q", name)
	}
	return readHTTPInput(ctx, client, base.ResolveReference(ref).String())
}
