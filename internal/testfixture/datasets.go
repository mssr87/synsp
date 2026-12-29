// SPDX-License-Identifier: GPL-3.0-or-later

package testfixture

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/synthesis"
)

const (
	DatasetURL = "https://datasets.example.org"
	URLSecret  = "fixture-signature"
)

type Datasets struct {
	Files         map[string][]byte
	Manifest      datasets.Manifest
	mu            sync.Mutex
	FullRequests  map[string]int
	RangeRequests int
}

func NewDatasets(t *testing.T) *Datasets {
	t.Helper()
	f := &Datasets{Files: PFANT(t, 0), Manifest: make(datasets.Manifest), FullRequests: make(map[string]int)}
	f.Files["grid.moo.index"] = GridIndex(t, f.Files["grid.moo"], GridETag)
	entry := func(name string) datasets.Artifact {
		data := f.Files[name]
		return datasets.Artifact{URL: DatasetURL + "/" + name + "?signature=" + URLSecret, Size: new(int64(len(data))), SHA256: Checksum(data)}
	}
	for _, preset := range []string{"arcturus", "second"} {
		pins := make(map[string]string)
		for _, role := range synthesis.DatasetRoles() {
			key := role.Key
			if strings.HasSuffix(key, "/") {
				key += preset
			}
			a := entry(role.Filename)
			if role.Filename == "grid.moo" {
				index := entry("grid.moo.index")
				a.HeaderIndex = &index
			}
			f.Manifest[key] = map[string]datasets.Artifact{synthesis.DefaultPresetVersion: a}
			pins[key] = synthesis.DefaultPresetVersion
		}
		main := entry("main.dat")
		main.Inputs = pins
		f.Manifest["examples/"+preset] = map[string]datasets.Artifact{synthesis.DefaultPresetVersion: main}
	}
	return f
}

func (f *Datasets) Serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.String() == datasets.ManifestURL {
		f.mu.Lock()
		f.FullRequests["manifest"]++
		f.mu.Unlock()
		json.NewEncoder(w).Encode(f.Manifest)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	data, ok := f.Files[name]
	if !ok || r.URL.Query().Get("signature") != URLSecret {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	if r.Header.Get("Range") != "" {
		f.RangeRequests++
	} else {
		f.FullRequests[name]++
	}
	f.mu.Unlock()
	if name == "grid.moo" {
		w.Header().Set("ETag", GridETag)
	}
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}
