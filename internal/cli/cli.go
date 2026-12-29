// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

type fileOption struct {
	flag, short, filename, description string
	requiredWithoutDir                 bool
}

var synthFileOptions = []fileOption{
	{"grid", "g", "grid.moo", "MARCS atmosphere grid", true},
	{"main", "m", "main.dat", "PFANT run settings", true},
	{"ionization", "I", "absoru2.dat", "Ionization table", true},
	{"hydrogen-lines", "H", "hmap.dat", "Hydrogen line catalog", true},
	{"atomic-lines", "A", "atoms.dat", "Atomic line catalog", true},
	{"atomic-partitions", "p", "partit.dat", "Atomic partition tables", true},
	{"abundances", "a", "abonds.dat", "Elemental abundances", true},
	{"dissociation", "d", "dissoc.dat", "Dissociation table", false},
	{"molecules", "M", "molecules.dat", "Molecular catalog", false},
	{"molecule-list", "l", "mollist.dat", "Molecular catalog list", false},
}

type request struct {
	inputDir, out             string
	preset, version, cacheDir string
	offline, remoteOnly       bool
	gridIndex                 string
	workers                   int
	quiet, verbose            bool
	overrides                 map[string]string
	datasets                  map[string]datasetID
	config                    *inputRecord
	native                    *scientificSettings
	science                   scientificSettings
	scienceChanged            bool
}

func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return run(ctx, args, stdout, stderr, &http.Client{Timeout: 2 * time.Minute})
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer, client *http.Client) int {
	cmd := command(client)
	cmd.SetArgs(args)
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	if err := cmd.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(stderr, "synsp:", diagnosticURL.ReplaceAllStringFunc(err.Error(), publicURL))
		if errors.Is(err, context.Canceled) {
			return 130
		}
		return 1
	}
	return 0
}

func command(client *http.Client) *cobra.Command {
	root := &cobra.Command{
		Use:           "synsp",
		Short:         "Synthesize stellar spectra with GoFANT",
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	var req request
	var configFile, gridIndexFlag string
	var readScience func() bool
	root.PersistentFlags().StringVar(&req.cacheDir, "cache-dir", "", "Dataset cache directory (defaults to the user cache directory)")
	files := synthFileOptions
	synth := &cobra.Command{
		Use:   "synth",
		Short: "Synthesize one spectrum from caller-selected PFANT inputs",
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

Use --config to load a versioned YAML configuration with input paths and
optional native settings. A native settings block replaces main.dat. An
explicit scientific flag overrides the corresponding setting in any base.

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
  synsp synth --config experiment.yaml --out ./native-run
  synsp synth --input-dir ./pfant-run --out ./local-run
  synsp synth -i ./pfant-run -g https://example.org/grid.moo -a ./custom-abonds.dat -o ./custom-run`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("preset") && req.preset == "" {
				return errors.New("--preset requires a name")
			}
			if cmd.Flags().Changed("input-dir") && req.preset != "" {
				return errors.New("choose either --preset or --input-dir")
			}
			req.overrides = make(map[string]string)
			if cmd.Flags().Changed("config") {
				if configFile == "" {
					return errors.New("--config requires a YAML file path")
				}
				if cmd.Flags().Changed("preset") || cmd.Flags().Changed("input-dir") {
					return errors.New("with --config, select preset or input_dir in the YAML file")
				}
				if err := req.loadConfig(configFile, files, cmd.Flags().Changed("version")); err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("version") && (req.preset == "" || req.version == "") {
				return errors.New("--version requires a nonempty version and a preset")
			}
			if cmd.Flags().Changed("molecules") {
				delete(req.overrides, "mollist.dat")
			}
			if cmd.Flags().Changed("molecule-list") {
				delete(req.overrides, "molecules.dat")
			}
			if cmd.Flags().Changed("grid") {
				req.gridIndex = ""
			}
			if cmd.Flags().Changed("grid-index") {
				if gridIndexFlag == "" {
					return errors.New("--grid-index requires a path or HTTP(S) URL")
				}
				req.gridIndex = gridIndexFlag
			}
			for _, file := range files {
				if !cmd.Flags().Changed(file.flag) {
					continue
				}
				value, err := cmd.Flags().GetString(file.flag)
				if err != nil {
					return err
				}
				if value == "" {
					return fmt.Errorf("--%s requires a path or HTTP(S) URL", file.flag)
				}
				req.overrides[file.filename] = value
				delete(req.datasets, file.filename)
				if file.filename == "mollist.dat" {
					delete(req.datasets, "molecules.dat")
				}
			}
			if err := req.validate(files); err != nil {
				return err
			}
			req.scienceChanged = readScience()
			if err := req.science.validate(false); err != nil {
				return err
			}
			report := runReport{stderr: cmd.ErrOrStderr(), quiet: req.quiet, verbose: req.verbose}
			return synthesize(cmd.Context(), req, report, client)
		},
	}
	flags := synth.Flags()
	flags.StringVar(&configFile, "config", "", "Path to a versioned YAML synthesis configuration")
	readScience = registerScienceFlags(flags, &req.science)
	flags.StringVarP(&req.inputDir, "input-dir", "i", "", "Directory supplying default PFANT inputs")
	flags.StringVar(&req.preset, "preset", "", "Published PFANT setup to resolve through the dataset manifest")
	flags.StringVar(&req.version, "version", defaultPresetVersion, "Exact preset version")
	flags.BoolVar(&req.offline, "offline", false, "Disable network access and use local inputs or a prepared dataset cache")
	flags.BoolVar(&req.remoteOnly, "remote-only", false, "Use remote inputs without accessing the persistent dataset cache")
	for _, file := range files {
		flags.StringP(file.flag, file.short, "", fmt.Sprintf("%s path or HTTP(S) URL (overrides %s)", file.description, file.filename))
	}
	flags.StringVarP(&req.out, "out", "o", "", "New directory for spectrum.csv and run.json (must not exist)")
	flags.StringVar(&gridIndexFlag, "grid-index", "", "Trusted header index path or HTTP(S) URL for a direct HTTP(S) grid")
	flags.IntVarP(&req.workers, "workers", "j", 1, "Maximum number of GoFANT workers")
	flags.BoolVarP(&req.quiet, "quiet", "q", false, "Show only warnings and errors")
	flags.BoolVarP(&req.verbose, "verbose", "v", false, "Show input activity, timings, and synthesis interval counts")
	synth.MarkFlagsMutuallyExclusive("quiet", "verbose")
	synth.MarkFlagsMutuallyExclusive("offline", "remote-only")
	root.AddCommand(synth, datasetsCommand(client, &req.cacheDir), initCommand(client, &req.cacheDir))
	return root
}

func (r request) validate(files []fileOption) error {
	switch {
	case r.overrides["molecules.dat"] != "" && r.overrides["mollist.dat"] != "":
		return errors.New("choose either --molecules or --molecule-list")
	case r.out == "":
		return errors.New("--out is required")
	case r.workers < 1:
		return errors.New("--workers must be at least 1")
	case r.gridIndex != "" && !isHTTP(r.overrides["grid.moo"]):
		return errors.New("--grid-index requires a direct HTTP(S) --grid URL")
	case r.native != nil && r.overrides["main.dat"] != "":
		return errors.New("choose either YAML settings or an explicit main.dat input")
	}
	if r.preset != "" && len(r.datasets) == 0 && (r.overrides["abonds.dat"] != "") != (r.overrides["dissoc.dat"] != "") {
		return errors.New("with --preset, supply --abundances and --dissociation together")
	}
	if len(r.datasets) != 0 {
		abundances, dissociation := r.datasets["abonds.dat"], r.datasets["dissoc.dat"]
		localAbund, localDissoc := r.overrides["abonds.dat"] != "", r.overrides["dissoc.dat"] != ""
		if (r.preset != "" && localAbund != localDissoc) ||
			((abundances.Key != "" || dissociation.Key != "") &&
				(strings.TrimPrefix(abundances.Key, "composition/abundances/") != strings.TrimPrefix(dissociation.Key, "composition/dissociation/") || abundances.Version != dissociation.Version)) {
			return errors.New("select matching abundances and dissociation datasets at the same version, or supply both composition files")
		}
	}
	if r.offline {
		for _, file := range files {
			if isHTTP(r.overrides[file.filename]) {
				return fmt.Errorf("--offline requires a local --%s input", file.flag)
			}
		}
	}
	if r.remoteOnly {
		if r.inputDir != "" || (r.gridIndex != "" && !isHTTP(r.gridIndex)) {
			return errors.New("--remote-only requires HTTP(S) inputs")
		}
		for _, file := range files {
			if location := r.overrides[file.filename]; location != "" && !isHTTP(location) {
				return fmt.Errorf("--remote-only requires an HTTP(S) --%s URL", file.flag)
			}
		}
	}
	if r.inputDir != "" || r.preset != "" {
		return nil
	}
	var missing []string
	for _, file := range files {
		if file.filename == "main.dat" && r.native != nil {
			continue
		}
		if file.requiredWithoutDir && r.overrides[file.filename] == "" && r.datasets[file.filename].Key == "" {
			missing = append(missing, "--"+file.flag)
		}
	}
	if r.overrides["molecules.dat"] == "" && r.overrides["mollist.dat"] == "" && r.datasets["molecules.dat"].Key == "" {
		missing = append(missing, "--molecules or --molecule-list")
	}
	if len(missing) != 0 {
		return fmt.Errorf("supply --input-dir or provide the missing flags: %s", strings.Join(missing, ", "))
	}
	return nil
}
