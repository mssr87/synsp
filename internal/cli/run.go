// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/mssr87/gofant"
	"github.com/mssr87/gofant/pfantio"
)

type inputRecord struct {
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

type sourceRecord struct {
	DatasetStrategy string                    `json:"dataset_strategy,omitempty"`
	Mode            string                    `json:"mode"`
	InputDir        string                    `json:"input_dir,omitempty"`
	Preset          *datasetID                `json:"preset,omitempty"`
	Config          *inputRecord              `json:"config,omitempty"`
	Files           map[string]inputRecord    `json:"files"`
	PresetOverrides map[string]presetOverride `json:"preset_overrides,omitempty"`
}

type presetOverride struct {
	datasetID
	ExpectedSHA256    string `json:"expected_sha256"`
	ReplacementFile   string `json:"replacement_file,omitempty"`
	ReplacementConfig bool   `json:"replacement_config,omitempty"`
}

type runSource struct {
	grid   *pfantio.MOOGrid
	open   func(string) (io.ReadCloser, error)
	close  func() error
	check  func() error
	record sourceRecord
}

func synthesize(ctx context.Context, req request, report runReport, client *http.Client) error {
	if err := outputAvailable(req.out); err != nil {
		return err
	}
	var options gofant.RunOptions
	if req.native != nil {
		if err := req.native.validate(true); err != nil {
			return err
		}
		req.native.apply(&options)
		req.science.apply(&options)
		if err := validateNativeRange(options); err != nil {
			return err
		}
	}
	started := time.Now()
	report.statusf("Loading PFANT inputs")
	var source runSource
	var err error
	if req.preset != "" || len(req.datasets) != 0 {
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
	case req.native != nil:
		inputs, err = readPFANTCatalogs(source, &options)
	case req.scienceChanged:
		options, err = decodePFANTFile(source.open, "main.dat", gofant.ReadPFANTRunOptions)
		if err != nil {
			return err
		}
		req.science.apply(&options)
		if err := validateNativeRange(options); err != nil {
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
	source.record.Config = req.config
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
	options.Workers = req.workers
	options.Progress = report.synthesisProgress()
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
		fmt.Fprintf(report.stderr, "synsp: warning: %s\n", warning)
	}
	if err := writeBundle(ctx, req.out, source.record, options, result, warnings); err != nil {
		return err
	}
	if !report.quiet {
		samples := len(result.Spectrum.WavelengthsAngstrom)
		if result.Broadened != nil {
			samples = len(result.Broadened.WavelengthsAngstrom)
		}
		report.statusf("Wrote %d samples to %s (%s)", samples, req.out, time.Since(started).Round(time.Millisecond))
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
