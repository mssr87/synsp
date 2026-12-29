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
	var gridIndexFlag string
	var readScience func() bool
	files := synthesis.FileOptions()
	cmd := &cobra.Command{
		Use:   "synth [experiment.yaml]",
		Short: "Synthesize one spectrum from YAML or PFANT inputs",
		Long: `Synthesize one stellar spectrum from PFANT or native YAML settings.

Use --input-dir for standard PFANT filenames, or supply every required file
explicitly. File flags override the directory defaults and accept local paths
or HTTP(S) URLs. Remote grids require byte ranges and a strong ETag.
Use --grid-index with a remote grid URL to load a trusted companion index.
Use --preset and --version for a manifest-pinned PFANT setup. File flags
also override preset inputs. With a preset, supply --abundances and
--dissociation together. To run offline, prepare the setup with datasets
pull, then use --offline. Use --remote-only to load remote inputs without
opening a persistent dataset cache.

Pass a versioned YAML configuration as the positional argument to select
input paths and optional native settings. Choose the YAML file, --preset,
or --input-dir as the base. A native settings block replaces main.dat.
An explicit scientific flag overrides the corresponding setting in any base.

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
  synsp synth --input-dir ./pfant-run --out ./local-run
  synsp synth -i ./pfant-run -g https://example.org/grid.moo -a ./custom-abonds.dat -o ./custom-run`,
		Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
			if len(args) > 0 || cmd.Flags().Changed("preset") || cmd.Flags().Changed("input-dir") {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return []string{"yaml", "yml"}, cobra.ShellCompDirectiveFilterFileExt
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 && (cmd.Flags().Changed("preset") || cmd.Flags().Changed("input-dir")) {
				return errors.New("choose one base configuration source: a YAML file, --preset, or --input-dir")
			}
			if cmd.Flags().Changed("preset") && req.Preset == "" {
				return errors.New("--preset requires a name")
			}
			if cmd.Flags().Changed("input-dir") && req.Preset != "" {
				return errors.New("choose either --preset or --input-dir")
			}
			req.Overrides = make(map[string]string)
			if len(args) > 0 {
				if args[0] == "" {
					return errors.New("provide a nonempty YAML configuration path")
				}
				if err := req.LoadConfig(args[0], cmd.Flags().Changed("version")); err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("version") && (req.Preset == "" || req.Version == "") {
				return errors.New("--version requires a nonempty version and a preset")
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
				if gridIndexFlag == "" {
					return errors.New("--grid-index requires a path or HTTP(S) URL")
				}
				req.GridIndex = gridIndexFlag
			}
			for _, file := range files {
				if !cmd.Flags().Changed(file.Flag) {
					continue
				}
				value, err := cmd.Flags().GetString(file.Flag)
				if err != nil {
					return err
				}
				if value == "" {
					return fmt.Errorf("--%s requires a path or HTTP(S) URL", file.Flag)
				}
				req.Overrides[file.Filename] = value
				delete(req.Datasets, file.Filename)
				if file.Filename == "mollist.dat" {
					delete(req.Datasets, "molecules.dat")
				}
			}
			req.ScienceChanged = readScience()
			req.CacheDir = *cacheDir
			report := runReport{stderr: cmd.ErrOrStderr(), quiet: quiet, verbose: verbose}
			return synthesis.Run(cmd.Context(), req, report.synthesis(), client)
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
	flags.IntVarP(&req.Workers, "workers", "j", 1, "Maximum number of GoFANT workers")
	flags.BoolVarP(&quiet, "quiet", "q", false, "Show only warnings and errors")
	flags.BoolVarP(&verbose, "verbose", "v", false, "Show input activity, timings, and synthesis interval counts")
	cmd.MarkFlagsMutuallyExclusive("quiet", "verbose")
	cmd.MarkFlagsMutuallyExclusive("offline", "remote-only")
	return cmd
}
