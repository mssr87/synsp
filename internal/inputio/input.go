// SPDX-License-Identifier: GPL-3.0-or-later

package inputio

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

func IsHTTP(address string) bool {
	scheme, _, ok := strings.Cut(address, "://")
	return ok && (strings.EqualFold(scheme, "http") || strings.EqualFold(scheme, "https"))
}

func PublicURL(address string) string {
	parsed, err := url.Parse(address)
	if err != nil {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery, parsed.Fragment, parsed.RawFragment = "", "", ""
	parsed.ForceQuery = false
	return parsed.String()
}

// HTTP and catalog errors may include signed absolute or relative URLs.
var diagnosticURL = regexp.MustCompile(`(?i)https?://[^\s"'<>]+|[^\s"'()<>]+\?[^\s"'()<>]*`)

func RedactDiagnostic(message string) string {
	return diagnosticURL.ReplaceAllStringFunc(message, PublicURL)
}

type HTTPSource struct {
	URL         string
	ResolvedURL string
	ETag        string
}

func OpenHTTP(ctx context.Context, client *http.Client, address string) (io.ReadCloser, HTTPSource, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, HTTPSource{}, err
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, HTTPSource{}, err
	}
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, HTTPSource{}, fmt.Errorf("GET %s: HTTP status %d", PublicURL(address), response.StatusCode)
	}
	record := HTTPSource{URL: address, ETag: response.Header.Get("ETag")}
	if response.Request != nil && response.Request.URL.String() != address {
		record.ResolvedURL = response.Request.URL.String()
	}
	return response.Body, record, nil
}

// ContextReader checks cancellation before each read.
type ContextReader struct {
	Context context.Context
	Reader  io.Reader
}

func (r ContextReader) Read(p []byte) (int, error) {
	if err := r.Context.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}
