// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/mssr87/synsp/internal/inputio"
)

var targetID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
var deviceName = regexp.MustCompile(`^(con|prn|aux|nul|com[0-9]|lpt[0-9])$`)

func safeTargetID(id string) bool {
	name := strings.ToLower(id)
	stem, _, _ := strings.Cut(name, ".")
	return targetID.MatchString(id) && !deviceName.MatchString(stem) && !strings.HasSuffix(name, ".") &&
		name != "summary.json" && !strings.HasSuffix(name, ".synsp-lock")
}

type target struct {
	id       string
	line     int
	settings Settings
}

func readTargets(ctx context.Context, path string) ([]target, InputRecord, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, InputRecord{}, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, InputRecord{}, err
	}
	if !info.Mode().IsRegular() {
		return nil, InputRecord{}, errors.New("targets must be a regular CSV file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, InputRecord{}, err
	}
	defer file.Close()
	digest := sha256.New()
	var size byteCounter
	reader := csv.NewReader(io.TeeReader(inputio.ContextReader{Context: ctx, Reader: file}, io.MultiWriter(digest, &size)))
	header, err := reader.Read()
	if err != nil {
		return nil, InputRecord{}, fmt.Errorf("read CSV header: %w", err)
	}
	idColumn := -1
	columns := make(map[string]bool)
	known := map[string]bool{"id": true, "microturbulence_km_s": true, "allow_grid_endpoint": true}
	for _, number := range new(Settings).Numbers() {
		known[number.Key] = true
	}
	for i, name := range header {
		name = strings.TrimSpace(name)
		if name == "metallicity_dex" {
			name = "atmosphere_metallicity_dex"
		}
		if !known[name] {
			return nil, InputRecord{}, fmt.Errorf("unknown target column %q", name)
		}
		if columns[name] {
			return nil, InputRecord{}, fmt.Errorf("duplicate target column %q", name)
		}
		if name == "id" {
			idColumn = i
		}
		columns[name], header[i] = true, name
	}
	if idColumn < 0 {
		return nil, InputRecord{}, errors.New("targets CSV requires an id column")
	}
	var targets []target
	for {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, InputRecord{}, err
		}
		line, _ := reader.FieldPos(0)
		t := target{id: strings.TrimSpace(row[idColumn]), line: line}
		if !safeTargetID(t.id) {
			return nil, InputRecord{}, fmt.Errorf("CSV line %d: unsafe target ID %q", line, t.id)
		}
		if err := parseTargetSettings(&t.settings, header, row); err != nil {
			return nil, InputRecord{}, fmt.Errorf("CSV line %d, target %q: %w", line, t.id, err)
		}
		targets = append(targets, t)
	}
	if len(targets) == 0 {
		return nil, InputRecord{}, errors.New("targets CSV contains no target rows")
	}
	return targets, InputRecord{Path: path, SizeBytes: int64(size), SHA256: fmt.Sprintf("%x", digest.Sum(nil))}, nil
}

func parseTargetSettings(settings *Settings, columns, row []string) error {
	values := make(map[string]**float64)
	for _, number := range settings.Numbers() {
		values[number.Key] = number.Value
	}
	for i, name := range columns {
		value := strings.TrimSpace(row[i])
		if value == "" || name == "id" {
			continue
		}
		if name == "allow_grid_endpoint" {
			if value != "true" && value != "false" {
				return fmt.Errorf("%s requires true or false", name)
			}
			settings.AllowEndpoint = new(value == "true")
			continue
		}
		number, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return fmt.Errorf("%s requires a number, got %q", name, value)
		}
		if name == "microturbulence_km_s" {
			settings.Microturbulence = []float64{number}
		} else {
			*values[name] = &number
		}
	}
	return settings.Validate(false)
}
