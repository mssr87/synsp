// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mssr87/gofant"
	"github.com/mssr87/gofant/atmosphere"
	fantSpectrum "github.com/mssr87/gofant/synthesis"
)

func TestRunBundleRecordsWarning(t *testing.T) {
	result := gofant.Result{
		Selection: atmosphere.Selection{Outside: true},
		Spectrum: fantSpectrum.Spectrum{
			WavelengthsAngstrom: []float64{5000}, Flux: []float64{1}, Continuum: []float64{1}, Normalized: []float64{1},
		},
	}
	out := filepath.Join(t.TempDir(), "run")
	if err := writeBundle(t.Context(), out, SourceRecord{}, gofant.RunOptions{}, result, runWarnings(result)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, "run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var record RunRecord
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	if !record.OutsideGrid || len(record.Warnings) != 1 || !strings.Contains(record.Warnings[0], "used a grid endpoint") {
		t.Fatalf("missing atmosphere warning: %+v", record)
	}
}
