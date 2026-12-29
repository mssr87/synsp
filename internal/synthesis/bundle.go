// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"

	"github.com/mssr87/gofant"

	"github.com/mssr87/synsp/internal/inputio"
)

type SettingsRecord struct {
	EffectiveTemperatureK float64   `json:"effective_temperature_k"`
	LogGravityCGS         float64   `json:"log_gravity_cgs"`
	AtmosphereFeHDex      float64   `json:"atmosphere_fe_h_dex"`
	AbundanceOffsetDex    float64   `json:"abundance_offset_dex"`
	HydrogenMetallicity   *float64  `json:"hydrogen_metallicity_dex"`
	StartAngstrom         float64   `json:"start_angstrom"`
	EndAngstrom           float64   `json:"end_angstrom"`
	StepAngstrom          float64   `json:"step_angstrom"`
	IntervalWidthAngstrom float64   `json:"interval_width_angstrom"`
	MicroturbulenceKMS    []float64 `json:"microturbulence_km_s"`
	MicroturbulenceLogTau []float64 `json:"microturbulence_log_tau,omitempty"`
	Workers               int       `json:"workers"`
	AllowGridEndpoint     bool      `json:"allow_grid_endpoint"`
}

type OutputRecord struct {
	Geometry       string   `json:"geometry"`
	DiskPositionMu *float64 `json:"disk_position_mu,omitempty"`
	AbsoluteUnit   string   `json:"absolute_unit"`
	NormalizedUnit string   `json:"normalized_unit"`
	WavelengthUnit string   `json:"wavelength_unit"`
	Processing     string   `json:"processing"`
	FWHMAngstrom   float64  `json:"gaussian_fwhm_angstrom"`
	StepAngstrom   float64  `json:"step_angstrom"`
	FirstAngstrom  float64  `json:"first_angstrom"`
	LastAngstrom   float64  `json:"last_angstrom"`
	Samples        int      `json:"samples"`
}

type RunRecord struct {
	SchemaVersion int            `json:"schema_version"`
	SynSPVersion  string         `json:"synsp_version"`
	SynSPRevision string         `json:"synsp_revision,omitempty"`
	SynSPModified bool           `json:"synsp_modified"`
	GoFANTVersion string         `json:"gofant_version"`
	Inputs        SourceRecord   `json:"inputs"`
	Settings      SettingsRecord `json:"settings"`
	ModelIndices  [8]int         `json:"model_indices_zero_based"`
	OutsideGrid   bool           `json:"outside_grid"`
	Spectrum      OutputRecord   `json:"spectrum"`
	Warnings      []string       `json:"warnings"`
}

func writeBundle(ctx context.Context, out string, source SourceRecord, options gofant.RunOptions, result gofant.Result, warnings []string) error {
	wavelengths, flux, continuum, normalized := result.Spectrum.WavelengthsAngstrom, result.Spectrum.Flux, result.Spectrum.Continuum, result.Spectrum.Normalized
	densityUnit := "Hz"
	output := OutputRecord{
		WavelengthUnit: "angstrom",
		NormalizedUnit: "1", Geometry: "disk_integrated_flux", Processing: "raw",
		StepAngstrom: options.Span.StepAngstrom,
	}
	if processed := result.Broadened; processed != nil {
		wavelengths, flux, continuum, normalized = processed.WavelengthsAngstrom, processed.Flux, processed.Continuum, processed.Normalized
		output.Processing = "post_processed"
		output.FWHMAngstrom = options.Broadening.FWHMAngstrom
		if options.Broadening.StepAngstrom != 0 {
			output.StepAngstrom = options.Broadening.StepAngstrom
		}
		if processed.FluxPerAngstrom {
			densityUnit = "angstrom"
		}
	}
	output.AbsoluteUnit = "erg s^-1 cm^-2 " + densityUnit + "^-1"
	if options.Flux.UseDiskPosition {
		output.Geometry = "specific_intensity"
		output.DiskPositionMu = &options.Flux.Mu
		output.AbsoluteUnit += " sr^-1"
	}
	n := len(wavelengths)
	if n == 0 || len(flux) != n || len(continuum) != n || len(normalized) != n {
		return errors.New("GoFANT returned an empty or inconsistent spectrum")
	}
	output.Samples = n
	output.FirstAngstrom, output.LastAngstrom = wavelengths[0], wavelengths[n-1]
	record := RunRecord{
		SchemaVersion: 1, Inputs: source, Spectrum: output, Warnings: warnings,
		ModelIndices: result.Selection.Indices, OutsideGrid: result.Selection.Outside,
		Settings: SettingsRecord{
			EffectiveTemperatureK: options.Target.TemperatureK,
			LogGravityCGS:         options.Target.LogGravityCGS,
			AtmosphereFeHDex:      options.Target.FeH,
			AbundanceOffsetDex:    options.Composition.AbundanceOffsetDex,
			HydrogenMetallicity:   options.HydrogenMetallicityDex,
			StartAngstrom:         options.Span.StartAngstrom,
			EndAngstrom:           options.Span.EndAngstrom,
			StepAngstrom:          options.Span.StepAngstrom,
			IntervalWidthAngstrom: options.IntervalWidthAngstrom,
			MicroturbulenceKMS:    options.MicroturbulenceKMS,
			MicroturbulenceLogTau: options.MicroturbulenceLogTau,
			Workers:               options.Workers,
			AllowGridEndpoint:     options.Atmosphere.AllowOutside,
		},
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		record.SynSPVersion = info.Main.Version
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				record.SynSPRevision = setting.Value
			case "vcs.modified":
				record.SynSPModified = setting.Value == "true"
			}
		}
		for _, dep := range info.Deps {
			if dep.Path == "github.com/mssr87/gofant" {
				record.GoFANTVersion = dep.Version
				if dep.Replace != nil {
					record.GoFANTVersion += " (replaced by " + dep.Replace.Path + " " + dep.Replace.Version + ")"
				}
				break
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	out = filepath.Clean(out)
	stage, err := os.MkdirTemp(filepath.Dir(out), ".synsp-")
	if err != nil {
		return fmt.Errorf("stage output bundle: %w", err)
	}
	defer os.RemoveAll(stage)

	if err := writeSpectrum(ctx, filepath.Join(stage, "spectrum.csv"), wavelengths, flux, continuum, normalized); err != nil {
		return fmt.Errorf("write spectrum.csv: %w", err)
	}
	for name, file := range record.Inputs.Files {
		file.URL = inputio.PublicURL(file.URL)
		file.ResolvedURL = inputio.PublicURL(file.ResolvedURL)
		record.Inputs.Files[name] = file
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return fmt.Errorf("encode run.json: %w", err)
	}
	if err := os.WriteFile(filepath.Join(stage, "run.json"), append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write run.json: %w", err)
	}

	// Serialize publication by SynSP processes targeting the same directory.
	lock := out + ".synsp-lock"
	if err := os.Mkdir(lock, 0o700); err != nil {
		return fmt.Errorf("reserve output directory %q: %w", out, err)
	}
	defer os.Remove(lock)
	if err := outputAvailable(out); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(stage, out); err != nil {
		return fmt.Errorf("publish output bundle: %w", err)
	}
	return nil
}

func writeSpectrum(ctx context.Context, path string, wavelengths, flux, continuum, normalized []float64) (err error) {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	writer := csv.NewWriter(file)
	if err := writer.Write([]string{"wavelength_angstrom", "spectrum", "continuum", "normalized_flux"}); err != nil {
		return err
	}
	var row [4]string
	for i, wavelength := range wavelengths {
		if err := ctx.Err(); err != nil {
			return err
		}
		for column, value := range [4]float64{wavelength, flux[i], continuum[i], normalized[i]} {
			if math.IsInf(value, 0) || math.IsNaN(value) {
				return fmt.Errorf("non-finite sample at data row %d, column %d", i+1, column+1)
			}
			row[column] = strconv.FormatFloat(value, 'g', -1, 64)
		}
		if err := writer.Write(row[:]); err != nil {
			return err
		}
	}
	writer.Flush()
	return writer.Error()
}

func runWarnings(result gofant.Result) []string {
	if result.Selection.Outside {
		return []string{fmt.Sprintf("atmosphere selection used a grid endpoint for an out-of-range target (model indices: %v)", result.Selection.Indices)}
	}
	return []string{}
}

func outputAvailable(path string) error {
	_, err := os.Lstat(path)
	switch {
	case err == nil:
		return fmt.Errorf("output path %q already exists", path)
	case !os.IsNotExist(err):
		return fmt.Errorf("check output path: %w", err)
	default:
		return nil
	}
}
