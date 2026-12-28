// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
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

func openHTTPGrid(ctx context.Context, client *http.Client, address string) (*pfantio.MOOGrid, inputRecord, error) {
	ranges, err := httpio.OpenRange(ctx, client, address)
	if err != nil {
		return nil, inputRecord{}, fmt.Errorf("open remote MARCS grid (requires HTTP byte ranges and a strong ETag): %w", err)
	}
	grid, err := pfantio.ReadMOOGrid(ranges, ranges.Size())
	if err != nil {
		return nil, inputRecord{}, fmt.Errorf("read remote MARCS grid: %w", err)
	}
	return grid, inputRecord{URL: address, SizeBytes: ranges.Size(), ETag: ranges.ETag()}, nil
}

func readHTTPInput(ctx context.Context, client *http.Client, address string) ([]byte, inputRecord, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, inputRecord{}, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, inputRecord{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, inputRecord{}, fmt.Errorf("GET %s: %s", address, response.Status)
	}
	data, err := io.ReadAll(response.Body)
	record := inputRecord{URL: address, ETag: response.Header.Get("ETag")}
	if response.Request != nil && response.Request.URL.String() != address {
		record.ResolvedURL = response.Request.URL.String()
	}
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
