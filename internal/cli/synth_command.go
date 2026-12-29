// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/spf13/cobra"

	"github.com/mssr87/synsp/internal/synthesis"
)

func synthCommand(client *http.Client, cacheDir *string) *cobra.Command {
	var req synthesis.Request
	var quiet, verbose bool
	var gridIndexFlag, targetsPath string
	var concurrent int
	var readScience func() bool
	files := synthesis.FileOptions()
	cmd := &cobra.Command{
		Use:   "synth [experiment.yaml ...]",
		Short: "Synthesize spectra from experiment files, presets, or PFANT inputs",
		Long: `Synthesize stellar spectra from experiment files, presets, or PFANT inputs.

Use --input-dir for standard PFANT filenames, or supply every required file
explicitly. File flags override the directory defaults and accept local paths
or HTTP(S) URLs. Remote grids require byte ranges and a strong ETag.
Use --grid-index with a remote grid URL to load a trusted companion index.
Use --preset and --version for a manifest-pinned PFANT setup. File flags
also override preset inputs. With a preset, supply --abundances and
--dissociation together. To run offline, prepare the setup with datasets
pull, then use --offline. Use --remote-only to load remote inputs without
opening a persistent dataset cache.

Pass one or more YAML experiment files to select input paths and scientific
settings. Choose experiment files, --preset, or --input-dir as the base. A native
settings block replaces main.dat. Scientific flags override the base settings.
Use --targets with one experiment file to apply per-row CSV overrides after the flags.

Multiple experiment files or a targets CSV write one bundle per experiment and
summary.json under --out. The worker budget is shared across active experiments.
Experiments using compatible datasets share prepared inputs.

Supply --molecules for a single catalog or --molecule-list for a list.
List entries resolve relative to --input-dir when supplied, or relative to
the list itself. The dissociation table is optional.

The output directory contains spectrum.csv and run.json. The CSV uses wavelength
in angstroms and an absolute spectrum and continuum in unscaled cgs per hertz.
Normalized flux is dimensionless. A positive FWHM enables Gaussian
broadening in angstroms, and the CSV uses the processed spectrum when enabled.
The metadata records whether the absolute columns are disk-integrated flux
or specific intensity at a disk position.`,
		Example: `  synsp synth --preset arcturus --out ./run
  synsp synth experiment.yaml --workers 8 --out ./native-run
  synsp synth experiments/*.yaml --workers 8 --concurrent-targets 2 --out ./results
  synsp synth experiment.yaml --targets targets.csv --out ./exploration
  synsp synth --input-dir ./pfant-run --out ./local-run
  synsp synth -i ./pfant-run -g https://example.org/grid.moo -a ./custom-abonds.dat -o ./custom-run`,
		Args: cobra.ArbitraryArgs,
		ValidArgsFunction: func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
			if (len(args) > 0 && cmd.Flags().Changed("targets")) || cmd.Flags().Changed("preset") || cmd.Flags().Changed("input-dir") {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return []string{"yaml", "yml"}, cobra.ShellCompDirectiveFilterFileExt
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && (cmd.Flags().Changed("preset") || cmd.Flags().Changed("input-dir")) {
				return errors.New("choose one base input: experiment files, --preset, or --input-dir")
			}
			if cmd.Flags().Changed("preset") && req.Preset == "" {
				return errors.New("--preset requires a name")
			}
			if cmd.Flags().Changed("input-dir") && req.Preset != "" {
				return errors.New("choose either --preset or --input-dir")
			}
			if cmd.Flags().Changed("targets") && (len(args) != 1 || targetsPath == "") {
				return errors.New("--targets requires a CSV path and exactly one experiment file")
			}
			req.ScienceChanged = readScience()
			req.CacheDir = *cacheDir
			requests := make([]synthesis.Request, 0, max(1, len(args)))
			if len(args) == 0 {
				args = []string{""}
			} else {
				for _, path := range args {
					if path == "" {
						return errors.New("provide a nonempty experiment file path")
					}
				}
			}
			for _, path := range args {
				request, err := synthesisRequest(cmd, req, path, gridIndexFlag, files)
				if err != nil {
					return err
				}
				requests = append(requests, request)
			}
			report := runReport{stderr: cmd.ErrOrStderr(), quiet: quiet, verbose: verbose}
			return synthesis.Run(cmd.Context(), requests, targetsPath, concurrent, report.synthesis(), client)
		},
	}
	flags := cmd.Flags()
	readScience = registerScienceFlags(flags, &req.Science)
	flags.StringVarP(&req.InputDir, "input-dir", "i", "", "Directory supplying default PFANT inputs")
	flags.StringVar(&req.Preset, "preset", "", "Published PFANT setup to resolve through the dataset manifest")
	flags.StringVar(&req.Version, "version", synthesis.DefaultPresetVersion, "Exact preset version")
	flags.BoolVar(&req.Offline, "offline", false, "Disable network access and use local inputs or a prepared dataset cache")
	flags.BoolVar(&req.RemoteOnly, "remote-only", false, "Use remote inputs without accessing the persistent dataset cache")
	for _, file := range files {
		flags.StringP(file.Flag, file.Short, "", fmt.Sprintf("%s path or HTTP(S) URL (overrides %s)", file.Description, file.Filename))
	}
	flags.StringVarP(&req.Out, "out", "o", "", "New directory for spectrum.csv and run.json (must not exist)")
	flags.StringVar(&gridIndexFlag, "grid-index", "", "Trusted header index path or HTTP(S) URL for a direct HTTP(S) grid")
	flags.IntVarP(&req.Workers, "workers", "j", 1, "Total GoFANT worker budget across experiments")
	flags.IntVar(&concurrent, "concurrent-targets", 1, "Maximum number of experiments in flight")
	flags.StringVar(&targetsPath, "targets", "", "CSV parameter overrides for one experiment file")
	cmd.MarkFlagFilename("targets", "csv")
	flags.BoolVarP(&quiet, "quiet", "q", false, "Show only warnings and errors")
	flags.BoolVarP(&verbose, "verbose", "v", false, "Show input activity, timings, and synthesis interval counts")
	cmd.MarkFlagsMutuallyExclusive("quiet", "verbose")
	cmd.MarkFlagsMutuallyExclusive("offline", "remote-only")
	return cmd
}

func synthesisRequest(cmd *cobra.Command, req synthesis.Request, path, gridIndex string, files []synthesis.FileOption) (synthesis.Request, error) {
	req.Overrides = make(map[string]string)
	if path != "" {
		if err := req.LoadConfig(path, cmd.Flags().Changed("version")); err != nil {
			return req, err
		}
	}
	if cmd.Flags().Changed("version") && (req.Preset == "" || req.Version == "") {
		return req, errors.New("--version requires a nonempty version and a preset")
	}
	if cmd.Flags().Changed("molecules") {
		delete(req.Overrides, "mollist.dat")
	}
	if cmd.Flags().Changed("molecule-list") {
		delete(req.Overrides, "molecules.dat")
	}
	if cmd.Flags().Changed("grid") {
		req.GridIndex = ""
	}
	if cmd.Flags().Changed("grid-index") {
		if gridIndex == "" {
			return req, errors.New("--grid-index requires a path or HTTP(S) URL")
		}
		req.GridIndex = gridIndex
	}
	for _, file := range files {
		if !cmd.Flags().Changed(file.Flag) {
			continue
		}
		value, err := cmd.Flags().GetString(file.Flag)
		if err != nil {
			return req, err
		}
		if value == "" {
			return req, fmt.Errorf("--%s requires a path or HTTP(S) URL", file.Flag)
		}
		req.Overrides[file.Filename] = value
		delete(req.Datasets, file.Filename)
		if file.Filename == "mollist.dat" {
			delete(req.Datasets, "molecules.dat")
		}
	}
	return req, nil
}
