// SPDX-License-Identifier: GPL-3.0-or-later

package synthesis

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/mssr87/gofant"
	"github.com/mssr87/gofant/pfantio"

	"github.com/mssr87/synsp/internal/datasets"
)

type InputRecord struct {
	Path           string `json:"path,omitempty"`
	URL            string `json:"url,omitempty"`
	ResolvedURL    string `json:"resolved_url,omitempty"`
	SizeBytes      int64  `json:"size_bytes"`
	SHA256         string `json:"sha256,omitempty"`
	ExpectedSHA256 string `json:"expected_sha256,omitempty"`
	ChecksumStatus string `json:"checksum_status,omitempty"`
	Dataset        string `json:"dataset,omitempty"`
	Version        string `json:"version,omitempty"`
	ETag           string `json:"etag,omitempty"`
	Override       bool   `json:"override,omitempty"`
}

type SourceRecord struct {
	DatasetStrategy string                    `json:"dataset_strategy,omitempty"`
	Mode            string                    `json:"mode"`
	InputDir        string                    `json:"input_dir,omitempty"`
	Preset          *datasets.ID              `json:"preset,omitempty"`
	Config          *InputRecord              `json:"config,omitempty"`
	Files           map[string]InputRecord    `json:"files"`
	PresetOverrides map[string]PresetOverride `json:"preset_overrides,omitempty"`
}

type PresetOverride struct {
	datasets.ID
	ExpectedSHA256    string `json:"expected_sha256"`
	ReplacementFile   string `json:"replacement_file,omitempty"`
	ReplacementConfig bool   `json:"replacement_config,omitempty"`
}

type runSource struct {
	grid   *pfantio.MOOGrid
	open   func(string) (io.ReadCloser, error)
	close  func() error
	check  func() error
	record SourceRecord
}

func Run(ctx context.Context, req Request, report Progress, client *http.Client) error {
	if err := req.Validate(); err != nil {
		return err
	}
	if err := req.Science.Validate(false); err != nil {
		return err
	}
	if err := outputAvailable(req.Out); err != nil {
		return err
	}
	var options gofant.RunOptions
	if req.Native != nil {
		if err := req.Native.Validate(true); err != nil {
			return err
		}
		req.Native.Apply(&options)
		req.Science.Apply(&options)
		if err := ValidateRange(options); err != nil {
			return err
		}
	}
	started := time.Now()
	report.statusf("Loading PFANT inputs")
	var source runSource
	var err error
	if req.Preset != "" || len(req.Datasets) != 0 {
		source, err = openManagedInputs(ctx, client, req, report)
	} else {
		source, err = openInputs(ctx, client, req, report)
	}
	if err != nil {
		return err
	}
	defer func() {
		if source.close != nil {
			source.close()
		}
	}()

	var inputs gofant.Inputs
	switch {
	case req.Native != nil:
		inputs, err = readPFANTCatalogs(source, &options)
	case req.ScienceChanged:
		options, err = decodePFANTFile(source.open, "main.dat", gofant.ReadPFANTRunOptions)
		if err != nil {
			return err
		}
		req.Science.Apply(&options)
		if err := ValidateRange(options); err != nil {
			return err
		}
		inputs, err = readPFANTCatalogs(source, &options)
	default:
		inputs, options, err = gofant.ReadPFANTRun(gofant.PFANTRunFiles{
			Open: source.open, Grid: source.grid.Grid(), LoadOpacity: source.grid.ReadOpacity,
		})
	}
	if err != nil {
		return err
	}
	source.record.Config = req.Config
	var local, remote bool
	for _, file := range source.record.Files {
		local = local || file.Path != ""
		remote = remote || (file.URL != "" && file.Path == "")
	}
	switch {
	case local && remote:
		source.record.Mode = "hybrid"
	case remote:
		source.record.Mode = "remote"
	default:
		source.record.Mode = "local"
	}
	options.Workers = req.Workers
	options.Progress = report.Intervals
	report.statusf("Synthesizing spectrum")
	report.detailf("GoFANT worker limit: %d", options.Workers)
	result, err := inputs.Run(ctx, options)
	if err != nil {
		return err
	}
	if source.check != nil {
		if err := source.check(); err != nil {
			return err
		}
	}
	if source.close != nil {
		err := source.close()
		source.close = nil
		if err != nil {
			return err
		}
	}
	warnings := runWarnings(result)
	for _, warning := range warnings {
		if report.Warning != nil {
			report.Warning(warning)
		}
	}
	if err := writeBundle(ctx, req.Out, source.record, options, result, warnings); err != nil {
		return err
	}
	if report.Completed != nil {
		samples := len(result.Spectrum.WavelengthsAngstrom)
		if result.Broadened != nil {
			samples = len(result.Broadened.WavelengthsAngstrom)
		}
		report.Completed(req.Out, samples, time.Since(started).Round(time.Millisecond))
	}
	return nil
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
