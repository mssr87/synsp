// SPDX-License-Identifier: GPL-3.0-or-later

package testfixture

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mssr87/gofant/atmosphere"
	"github.com/mssr87/gofant/molecular"
	"github.com/mssr87/gofant/pfantio"
)

const GridETag = `"fixture-grid"`

func Checksum(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func PFANT(t *testing.T, fwhm float64) map[string][]byte {
	t.Helper()
	var catalog bytes.Buffer
	if err := pfantio.WriteMolecularCatalog(&catalog, []molecular.Species{{
		Name: "CH fixture", Elements: [2]string{"C", "H"}, Bands: []molecular.Band{{
			Lines: []molecular.Transition{{WavelengthAngstrom: 4830, HonlLondon: .5, J: 3}},
		}},
	}}); err != nil {
		t.Fatal(err)
	}
	return map[string][]byte{
		"grid.moo":      Grid(t),
		"main.dat":      fmt.Appendf(nil, "Synthetic atmosphere\n.T., 0.05, 1, 1, %g\n901\n1\n-10\n1.5\n4500 2 0 0 0\n.FALSE. 1\n-0.6\n\nflux\n5000 5002 1\n", fwhm),
		"absoru2.dat":   fmt.Appendf(nil, "%15s%15s\n%2d%2d\n%6d%16s%s\n%6s%16s%16s\n", "0.003", "0.1", 1, 0, 1, "8.25", "16.00", "    O1", "13.61", "0"),
		"hmap.dat":      []byte(""),
		"atoms.dat":     fmt.Appendf(nil, "%-2s1 %10.3f\n0 -1 0 0 0 0.1 0 1\n", "C", 4800.0),
		"partit.dat":    []byte(strings.Repeat(" ", 79) + "1\n"),
		"molecules.dat": catalog.Bytes(),
		"abonds.dat":    []byte("0 C  8.43\n1\n"),
		"dissoc.dat":    []byte("4 100 .005 1\n H 1 13.6 2 1 0\nHE 2 24.6 1 2 -1\n C 6 11.2 9 6 -3.5\n O 8 13.6 9 4 -3.3\n\n"),
	}
}

func Grid(t *testing.T) []byte {
	t.Helper()
	// A .moo record is a .mod header plus standard opacity, wavelengths,
	// layer-major absorption and scattering tables, and abundances.
	const headerSize, layers, waves = 1200, 56, 1071
	record := make([]byte, headerSize+8+4*(layers+waves+2*layers*waves+92))
	model := atmosphere.Model{
		Parameters: atmosphere.Parameters{TemperatureK: 4500, LogGravityCGS: 2},
		Layers:     make([]atmosphere.Layer, layers),
	}
	for i := range model.Layers {
		model.Layers[i] = atmosphere.Layer{
			LogTauRoss: -5 + float64(i)*.13, Theta: 1.3 - float64(i)*.008,
			ElectronPressure: 1 + float64(i), GasPressure: 10 + float64(i)*10,
			HydrogenColumn: float64(i+1) * 1e25,
		}
	}
	var header bytes.Buffer
	if err := pfantio.WriteModel(&header, model); err != nil {
		t.Fatal(err)
	}
	copy(record, header.Bytes()[:headerSize])
	put := func(offset int, value float32) {
		binary.LittleEndian.PutUint32(record[offset:], math.Float32bits(value))
	}
	put(headerSize, 5000)
	binary.LittleEndian.PutUint32(record[headerSize+4:], waves)
	offset := headerSize + 8
	for range layers {
		put(offset, 1)
		offset += 4
	}
	for i := range waves {
		put(offset, 4000+float32(i)*2)
		offset += 4
	}
	for range 2 * layers * waves {
		put(offset, .01)
		offset += 4
	}
	put(offset, 12)
	put(offset+4, 10.93)
	return record
}

type Transport http.HandlerFunc

func (h Transport) RoundTrip(request *http.Request) (*http.Response, error) {
	recorder := httptest.NewRecorder()
	h(recorder, request)
	return recorder.Result(), nil
}

func GridIndex(t *testing.T, grid []byte, etag string) []byte {
	t.Helper()
	var index bytes.Buffer
	if err := pfantio.WriteMOOHeaderIndex(&index, bytes.NewReader(grid), int64(len(grid)), etag); err != nil {
		t.Fatal(err)
	}
	return index.Bytes()
}
