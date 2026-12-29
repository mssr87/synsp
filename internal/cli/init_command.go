// SPDX-License-Identifier: GPL-3.0-or-later

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/spf13/cobra"

	"github.com/mssr87/synsp/internal/datasets"
	"github.com/mssr87/synsp/internal/experiment"
	"github.com/mssr87/synsp/internal/synthesis"
	"github.com/mssr87/synsp/internal/tui/configwizard"
)

type initTerminal struct {
	interactive func(io.Reader, io.Writer) bool
	start       func(context.Context, experiment.Initializer, experiment.Selection, string, io.Reader, io.Writer) error
}

func initCommand(client *http.Client, cacheDir *string) *cobra.Command {
	return createInitCommand(client, cacheDir, initTerminal{isInteractiveTerminal, runInitWizard})
}

func createInitCommand(client *http.Client, cacheDir *string, terminal initTerminal) *cobra.Command {
	var selection experiment.Selection
	var interactive, force bool
	cmd := &cobra.Command{
		Use:   "init [experiment.yaml]",
		Short: "Generate an editable YAML synthesis configuration",
		Long: `Generate an editable YAML synthesis configuration.

Run without arguments in a terminal to open the wizard. Pass a destination
to generate YAML directly, or use - to print YAML to stdout. Use --interactive
with a destination to open the wizard with that path filled in.`,
		Example: `  synsp init
  synsp init experiment.yaml --preset arcturus
  synsp init imported.yaml --input-dir ./pfant-run
  synsp init - --preset arcturus`,
		Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: func(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return nil, cobra.ShellCompDirectiveDefault
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			in, stdout := cmd.InOrStdin(), cmd.OutOrStdout()
			var out string
			if len(args) > 0 {
				out = args[0]
				if out == "" {
					return errors.New("provide a nonempty destination path or - for stdout")
				}
			}
			if selection.Preset != "" && selection.InputDir != "" {
				return errors.New("choose either --preset or --input-dir")
			}
			if cmd.Flags().Changed("version") && (selection.Preset == "" || selection.Version == "" || selection.Version == "latest") {
				return errors.New("--version requires a preset and an exact version")
			}
			if (cmd.Flags().Changed("preset") && selection.Preset == "") || (cmd.Flags().Changed("input-dir") && selection.InputDir == "") {
				return errors.New("--preset and --input-dir require a value when provided")
			}
			service := experiment.Initializer{Datasets: datasets.Manager{Client: client, CacheDir: *cacheDir}}
			bare := len(args) == 0
			for _, name := range []string{"preset", "version", "input-dir", "interactive", "force"} {
				bare = bare && !cmd.Flags().Changed(name)
			}
			if interactive || (bare && terminal.interactive(in, stdout)) {
				if !terminal.interactive(in, stdout) {
					return errors.New("--interactive requires a terminal")
				}
				if out == "-" || force {
					return errors.New("interactive output requires a file and prompts before overwriting")
				}
				return terminal.start(cmd.Context(), service, selection, out, in, stdout)
			}
			if out == "" {
				return errors.New("provide a destination file or - for non-interactive initialization")
			}
			if out != "-" {
				if err := experiment.DestinationAvailable(out, force); err != nil {
					return err
				}
			}
			config, _, err := service.Prepare(cmd.Context(), selection, datasets.Catalog{})
			if err != nil {
				return err
			}
			data, err := experiment.Render(config, out, selection.Preset == "" && selection.InputDir == "")
			if err != nil {
				return err
			}
			if err := experiment.Write(cmd.Context(), stdout, out, data, force); err != nil {
				return err
			}
			if out != "-" {
				fmt.Fprintf(cmd.ErrOrStderr(), "Wrote %s\n", out)
			}
			return nil
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&selection.Preset, "preset", "", "Use the settings and dataset pins from a published preset")
	flags.StringVar(&selection.Version, "version", synthesis.DefaultPresetVersion, "Exact preset version")
	flags.StringVarP(&selection.InputDir, "input-dir", "i", "", "Import settings from a PFANT input directory")
	flags.BoolVar(&interactive, "interactive", false, "Open the configuration wizard")
	flags.BoolVar(&force, "force", false, "Replace an existing regular file in non-interactive mode")
	return cmd
}

func runInitWizard(ctx context.Context, service experiment.Initializer, selection experiment.Selection, out string, in io.Reader, stdout io.Writer) error {
	result, err := configwizard.Run(ctx, service, selection, out, in, stdout)
	if err != nil || result.Destination == "" {
		return err
	}
	if err := experiment.Write(ctx, stdout, result.Destination, result.YAML, result.Overwrite); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "Wrote %s\n", result.Destination)
	return err
}
